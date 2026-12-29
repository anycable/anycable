package pusher

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anycable/anycable-go/broker"
	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/mocks"
	"github.com/pusher/pusher-http-go/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestHttpHandler(t *testing.T) {
	handler := &mocks.Handler{}
	brokerMock := &mocks.Broker{}
	config := NewConfig()
	config.AppID = "my-app-id"
	config.AppKey = "my-app-key"
	config.Secret = "test-push"

	verifier := NewVerifier(config.AppKey, config.Secret)

	restAPI := NewRestAPI(handler, brokerMock, &config, slog.Default())

	payload := []byte(`{"name":"test-event","channel":"test-channel","data":"{\"message\":\"hello world\"}"}`)
	payloadMD5 := md5.Sum(payload) // #nosec G401

	broadcastPayload := []byte(`{"stream":"test-channel","data":"{\"event\":\"test-event\",\"data\":\"{\\\"message\\\":\\\"hello world\\\"}\"}"}`)

	handler.On(
		"HandleBroadcast",
		broadcastPayload,
	).Return(nil)

	t.Run("Handles broadcasts", func(t *testing.T) {
		authParams := "auth_key=" + config.AppKey +
			"&auth_timestamp=" + strconv.FormatInt(time.Now().Unix(), 10) +
			"&auth_version=1.0" +
			"&body_md5=" + fmt.Sprintf("%x", payloadMD5)

		stringToSign := "POST\n/events\n" + authParams
		authSignature := verifier.Sign(stringToSign)

		req, err := http.NewRequest("POST", "/events?"+authParams+"&auth_signature="+authSignature, strings.NewReader(string(payload)))
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		handler := http.HandlerFunc(restAPI.Handler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("Rejects unsupported methods", func(t *testing.T) {
		req, err := http.NewRequest("DELETE", "/", strings.NewReader(string(payload)))
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		handler := http.HandlerFunc(restAPI.Handler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
	})

	t.Run("Rejects when authorization data is incorrect", func(t *testing.T) {
		authParams := "auth_key=" + config.AppKey +
			"&body_md5=" + fmt.Sprintf("%x", payloadMD5) +
			"&auth_version=1.0" +
			"&auth_timestamp=" + strconv.FormatInt(time.Now().Unix(), 10)

		req, err := http.NewRequest("POST", "/events?"+authParams+"&auth_signature=qwewe123wqee1eqweqweqwe", strings.NewReader(string(payload)))
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		handler := http.HandlerFunc(restAPI.Handler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("Rejects when auth_timestamp is too far from current time", func(t *testing.T) {
		staleTimestamp := strconv.FormatInt(time.Now().Add(-15*time.Minute).Unix(), 10)
		authParams := "auth_key=" + config.AppKey +
			"&auth_timestamp=" + staleTimestamp +
			"&auth_version=1.0" +
			"&body_md5=" + fmt.Sprintf("%x", payloadMD5)

		stringToSign := "POST\n/events\n" + authParams
		authSignature := verifier.Sign(stringToSign)

		req, err := http.NewRequest("POST", "/events?"+authParams+"&auth_signature="+authSignature, strings.NewReader(string(payload)))
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		handler := http.HandlerFunc(restAPI.Handler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("Rejects when body does not match signature", func(t *testing.T) {
		authParams := "auth_key=" + config.AppKey +
			"&auth_timestamp=" + strconv.FormatInt(time.Now().Unix(), 10) +
			"&auth_version=1.0" +
			"&body_md5=" + fmt.Sprintf("%x", payloadMD5)

		stringToSign := "POST\n/events\n" + authParams
		authSignature := verifier.Sign(stringToSign)

		another_payload := []byte(`{"name":"test-event","channel":"test-channel","data":"{\"message\":\"hola!\"}"}`)

		req, err := http.NewRequest("POST", "/events?"+authParams+"&auth_signature="+authSignature, strings.NewReader(string(another_payload)))
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		handler := http.HandlerFunc(restAPI.Handler)
		handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("Rejects large body with invalid signature without reading it", func(t *testing.T) {
		smallConfig := config
		smallConfig.MaxBodySize = 16

		smallAPI := NewRestAPI(handler, brokerMock, &smallConfig, slog.Default())

		authParams := "auth_key=" + config.AppKey +
			"&auth_timestamp=" + strconv.FormatInt(time.Now().Unix(), 10) +
			"&auth_version=1.0" +
			"&body_md5=deadbeef"

		body := &countingReader{r: strings.NewReader(strings.Repeat("x", 1024))}

		req, err := http.NewRequest("POST", "/events?"+authParams+"&auth_signature=deadbeef", body)
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		http.HandlerFunc(smallAPI.Handler).ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code)
		assert.Equal(t, 0, body.n)
	})
}

func TestPostRejected(t *testing.T) {
	config := NewConfig()
	config.AppID = "app-id"
	config.AppKey = "app-key"
	config.Secret = "secret"

	verifier := NewVerifier(config.AppKey, config.Secret)
	event := `{"name":"greet","channel":"chat-1","data":"hi"}`

	for _, tt := range []struct {
		name string
		path string
		body string
		code int
	}{
		{"unsupported endpoint", "/apps/app-id/users/42/terminate_connections", event, http.StatusNotFound},
		{"nested path", "/apps/app-id/channels/chat-1/events", event, http.StatusNotFound},
		{"trailing slash", "/apps/app-id/events/", event, http.StatusNotFound},
		{"missing batch", "/apps/app-id/batch_events", event, http.StatusUnprocessableEntity},
		{"null body", "/apps/app-id/batch_events", `null`, http.StatusUnprocessableEntity},
		{"malformed batch", "/apps/app-id/batch_events", `{"batch":[` + event, http.StatusUnprocessableEntity},
		{"invalid batch entry", "/apps/app-id/batch_events", `{"batch":[` + event + `,{"channel":1}]}`, http.StatusUnprocessableEntity},
		{"null batch entry", "/apps/app-id/batch_events", `{"batch":[` + event + `,null]}`, http.StatusUnprocessableEntity},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// No calls are expected
			api := NewRestAPI(mocks.NewHandler(t), mocks.NewBroker(t), &config, slog.Default())

			authParams := "auth_key=" + config.AppKey +
				"&auth_timestamp=" + strconv.FormatInt(time.Now().Unix(), 10) +
				"&auth_version=1.0" +
				"&body_md5=" + fmt.Sprintf("%x", md5.Sum([]byte(tt.body))) // #nosec G401
			signature := verifier.Sign("POST\n" + tt.path + "\n" + authParams)

			for sig, code := range map[string]int{signature: tt.code, "invalid": http.StatusUnauthorized} {
				req := httptest.NewRequest(http.MethodPost, tt.path+"?"+authParams+"&auth_signature="+sig, strings.NewReader(tt.body))
				rr := httptest.NewRecorder()
				api.Handler(rr, req)

				assert.Equal(t, code, rr.Code)
			}
		})
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestGetUsersResponse(t *testing.T) {
	for _, tt := range []struct {
		name    string
		records []*common.PresenceEvent
		want    string
	}{
		{"empty channel", nil, `{"users":[]}`},
		{"channel with users", []*common.PresenceEvent{{ID: "<user>"}, {ID: "user-2"}}, `{"users":[{"id":"\u003cuser\u003e"},{"id":"user-2"}]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			brk := mocks.NewBroker(t)
			brk.On("SupportsPresence").Return(true)
			brk.On("PresenceInfo", "presence-room").Return(&common.PresenceInfo{Records: tt.records}, nil)
			config := NewConfig()
			api := NewRestAPI(mocks.NewHandler(t), brk, &config, slog.Default())

			req := httptest.NewRequest(http.MethodGet, "/channels/presence-room/users", nil)
			rr := httptest.NewRecorder()
			api.handleGetUsers(rr, req)

			assert.Equal(t, http.StatusOK, rr.Code)
			assert.Equal(t, "application/json", rr.Header().Get("Content-Type"))
			assert.Equal(t, tt.want, rr.Body.String())
		})
	}
}

type partialResponseWriter struct {
	*httptest.ResponseRecorder
	headerWrites int
}

func (w *partialResponseWriter) WriteHeader(status int) {
	w.headerWrites++
	w.ResponseRecorder.WriteHeader(status)
}

func (w *partialResponseWriter) Write(p []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(p[:min(1, len(p))])
	return n, io.ErrClosedPipe
}

func TestGetUsersWriteError(t *testing.T) {
	brk := mocks.NewBroker(t)
	brk.On("SupportsPresence").Return(true)
	brk.On("PresenceInfo", "presence-room").Return(&common.PresenceInfo{}, nil)
	var logs bytes.Buffer
	config := NewConfig()
	api := NewRestAPI(mocks.NewHandler(t), brk, &config, slog.New(slog.NewTextHandler(&logs, nil)))

	req := httptest.NewRequest(http.MethodGet, "/channels/presence-room/users", nil)
	w := &partialResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	api.handleGetUsers(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, w.headerWrites)
	assert.Equal(t, "{", w.Body.String())
	assert.Contains(t, logs.String(), "failed to write channel users")
	assert.Contains(t, logs.String(), io.ErrClosedPipe.Error())
}

func TestGetUsersIntegration(t *testing.T) {
	config := NewConfig()
	config.AppID = "app-id"
	config.AppKey = "app-key"
	config.Secret = "secret"

	bconf := broker.NewConfig()
	memBroker := broker.NewMemoryBroker(nil, nil, &bconf)
	require.NoError(t, memBroker.Start(nil))
	defer memBroker.Shutdown(context.Background()) // nolint:errcheck

	handler := &mocks.Handler{}
	restAPI := NewRestAPI(handler, memBroker, &config, slog.Default())

	server := httptest.NewServer(http.HandlerFunc(restAPI.Handler))
	defer server.Close()

	client := pusher.Client{
		AppID:   config.AppID,
		Key:     config.AppKey,
		Secret:  config.Secret,
		Cluster: "local",
		Host:    strings.TrimPrefix(server.URL, "http://"),
	}

	t.Run("Get users from presence channel with users", func(t *testing.T) {
		channel := "presence-room-1"

		_, err := memBroker.PresenceAdd(channel, "session-1", &common.PresenceEvent{ID: "user-1", Info: map[string]string{"name": "Alice"}})
		require.NoError(t, err)
		_, err = memBroker.PresenceAdd(channel, "session-2", &common.PresenceEvent{ID: "user-2", Info: map[string]string{"name": "Bob"}})
		require.NoError(t, err)

		users, err := client.GetChannelUsers(channel)
		require.NoError(t, err)

		assert.Len(t, users.List, 2)

		ids := []string{users.List[0].ID, users.List[1].ID}
		assert.Contains(t, ids, "user-1")
		assert.Contains(t, ids, "user-2")
	})

	t.Run("Get users from empty channel", func(t *testing.T) {
		channel := "presence-empty-room"

		users, err := client.GetChannelUsers(channel)
		require.NoError(t, err)

		assert.Len(t, users.List, 0)
	})

	t.Run("Get users from unknown channel", func(t *testing.T) {
		channel := "presence-unknown"

		users, err := client.GetChannelUsers(channel)
		require.NoError(t, err)

		assert.Len(t, users.List, 0)
	})

	t.Run("Get users from non-presence channel returns 400", func(t *testing.T) {
		channel := "private-room"

		_, err := client.GetChannelUsers(channel)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "400")
	})
}

func TestTriggerIntegration(t *testing.T) {
	config := NewConfig()
	config.AppID = "app-id"
	config.AppKey = "app-key"
	config.Secret = "secret"

	var broadcasts []string
	handler := &mocks.Handler{}
	handler.On("HandleBroadcast", mock.Anything).Run(func(args mock.Arguments) {
		broadcasts = append(broadcasts, string(args.Get(0).([]byte)))
	}).Return(nil)

	restAPI := NewRestAPI(handler, &mocks.Broker{}, &config, slog.Default())

	server := httptest.NewServer(http.HandlerFunc(restAPI.Handler))
	defer server.Close()

	client := pusher.Client{
		AppID:  config.AppID,
		Key:    config.AppKey,
		Secret: config.Secret,
		Host:   strings.TrimPrefix(server.URL, "http://"),
	}

	t.Run("Trigger", func(t *testing.T) {
		broadcasts = nil

		require.NoError(t, client.Trigger("chat-1", "greet", "hi"))

		assert.Equal(t, []string{`{"stream":"chat-1","data":"{\"event\":\"greet\",\"data\":\"hi\"}"}`}, broadcasts)
	})

	t.Run("Trigger empty batch", func(t *testing.T) {
		broadcasts = nil

		_, err := client.TriggerBatch([]pusher.Event{})
		require.NoError(t, err)

		assert.Empty(t, broadcasts)
	})

	t.Run("Trigger batch", func(t *testing.T) {
		broadcasts = nil
		socketID := "1234.1234"

		_, err := client.TriggerBatch([]pusher.Event{
			{Channel: "chat-1", Name: "greet", Data: "hi", SocketID: &socketID},
			{Channel: "chat-2", Name: "greet", Data: "hello"},
			{Channel: "chat-1", Name: "leave", Data: "bye"},
		})
		require.NoError(t, err)

		assert.Equal(t, []string{
			`{"stream":"chat-1","data":"{\"event\":\"greet\",\"data\":\"hi\"}","meta":{"exclude_socket":"1234.1234"}}`,
			`{"stream":"chat-2","data":"{\"event\":\"greet\",\"data\":\"hello\"}"}`,
			`{"stream":"chat-1","data":"{\"event\":\"leave\",\"data\":\"bye\"}"}`,
		}, broadcasts)
	})
}
