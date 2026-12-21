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

		_, err := memBroker.PresenceAdd(channel, "session-1", "user-1", map[string]string{"name": "Alice"})
		require.NoError(t, err)
		_, err = memBroker.PresenceAdd(channel, "session-2", "user-2", map[string]string{"name": "Bob"})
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
