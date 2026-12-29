package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/encoders"
	"github.com/anycable/anycable-go/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type MockSession struct {
	sid         string
	identifiers string
	closed      bool
	closeMu     sync.Mutex
	encoder     encoders.JSON
	writeQueue  *utils.Queue[[]byte]
}

func (s *MockSession) GetID() string {
	return s.sid
}

func (s *MockSession) GetIdentifiers() string {
	if s.identifiers != "" {
		return s.identifiers
	}

	return s.sid
}

func (s *MockSession) Send(msg encoders.EncodedMessage) {
	payload := s.encodeMessage(msg)

	if s.writeQueue.Closed() {
		return
	}

	size := len(payload)

	item := utils.Item[[]byte]{Data: payload, Size: uint64(size)}

	if !s.writeQueue.Add(item) {
		return
	}
}

func (s *MockSession) DisconnectWithMessage(msg encoders.EncodedMessage, code string) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()

	if s.closed {
		return
	}

	s.Send(msg)
	s.closed = true
}

func (s *MockSession) Close() {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()

	if s.closed {
		return
	}

	s.writeQueue.Close()
	s.closed = true
}

func (s *MockSession) Closed() bool {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()

	return s.closed
}

func (s *MockSession) Read() ([]byte, error) {
	timer := time.After(100 * time.Millisecond)
	done := make(chan []byte, 1)
	stop := make(chan struct{})
	defer close(stop)

	go func() {
		for {
			item, ok := s.writeQueue.Remove()
			if ok {
				done <- item.Data
				return
			}

			select {
			case <-time.After(10 * time.Millisecond):
			case <-stop:
				return
			}
		}
	}()

	select {
	case <-timer:
		return nil, errors.New("Session hasn't received any messages")
	case msg := <-done:
		return msg, nil
	}
}

func (s *MockSession) ReadIndifinitely() {
	s.writeQueue.Wait()
	s.writeQueue.Remove()
}

func (s *MockSession) encodeMessage(msg encoders.EncodedMessage) []byte {
	if cm, ok := msg.(*encoders.CachedEncodedMessage); ok {
		frame, _ := cm.Fetch(
			s.encoder.ID(),
			s.encoder.Encode,
		)

		return frame.Payload
	}

	frame, _ := s.encoder.Encode(msg)
	return frame.Payload
}

func NewMockSession(sid string) *MockSession {
	return &MockSession{
		sid:        sid,
		writeQueue: utils.NewQueue[[]byte](16),
	}
}

func NewMockSessionWithIdentifiers(sid string, identifiers string) *MockSession {
	session := NewMockSession(sid)
	session.identifiers = identifiers

	return session
}

func TestUnsubscribeRaceConditions(t *testing.T) {
	hub := NewHub(2, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	session2 := NewMockSession("321")
	session3 := NewMockSession("213")

	hub.AddSession(session)
	hub.SubscribeSession(session, "test", "test_channel")

	hub.AddSession(session2)
	hub.SubscribeSession(session2, "test", "test_channel")

	hub.AddSession(session3)
	hub.SubscribeSession(session3, "test", "test_channel")

	hub.Broadcast("test", "hello")

	_, err := session.Read()
	assert.Nil(t, err)

	_, err = session2.Read()
	assert.Nil(t, err)

	_, err = session3.Read()
	assert.Nil(t, err)

	assert.Equal(t, 3, hub.Size(), "Connections size must be equal 2")

	go func() {
		hub.Broadcast("test", "pong")
		hub.RemoveSession(session)
		hub.Broadcast("test", "ping")
	}()

	go func() {
		hub.Broadcast("test", "bye-bye")
		hub.RemoveSession(session3)
		hub.Broadcast("test", "meow-meow")
	}()

	for i := 1; i < 5; i++ {
		_, err = session2.Read()
		assert.Nil(t, err)
	}

	_, err = session2.Read()
	assert.NotNil(t, err)

	assert.Equal(t, 1, hub.Size(), "Connections size must be equal 1")
}

func TestUnsubscribeSession(t *testing.T) {
	hub := NewHub(2, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	hub.AddSession(session)

	hub.SubscribeSession(session, "test", "test_channel")
	hub.SubscribeSession(session, "test2", "test_channel")

	hub.Broadcast("test", "\"hello\"")

	msg, err := session.Read()
	assert.Nil(t, err)
	assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"hello\"}", string(msg))

	hub.UnsubscribeSession(session, "test", "test_channel")

	hub.Broadcast("test", "\"goodbye\"")

	_, err = session.Read()
	assert.NotNil(t, err)

	hub.Broadcast("test2", "\"bye\"")

	msg, err = session.Read()
	assert.Nil(t, err)
	assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"bye\"}", string(msg))

	hub.unsubscribeSessionFromAllChannels(session)

	hub.Broadcast("test2", "\"goodbye\"")

	_, err = session.Read()
	assert.NotNil(t, err)
}

func TestUnsubscribeSessionFromChannel(t *testing.T) {
	hub := NewHub(2, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	hub.AddSession(session)

	hub.SubscribeSession(session, "test1", "test_channel")
	hub.SubscribeSession(session, "test2", "test_channel")
	hub.SubscribeSession(session, "test3", "other_channel")

	hub.Broadcast("test1", "\"hello1\"")
	msg, err := session.Read()
	assert.Nil(t, err)
	assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"hello1\"}", string(msg))

	hub.Broadcast("test2", "\"hello2\"")
	msg, err = session.Read()
	assert.Nil(t, err)
	assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"hello2\"}", string(msg))

	hub.Broadcast("test3", "\"hello3\"")
	msg, err = session.Read()
	assert.Nil(t, err)
	assert.Equal(t, "{\"identifier\":\"other_channel\",\"message\":\"hello3\"}", string(msg))

	hub.UnsubscribeSessionFromChannel(session, "test_channel")

	hub.Broadcast("test1", "\"goodbye1\"")
	_, err = session.Read()
	assert.NotNil(
		t,
		err,
		"Should not receive message from test1 after unsubscribing from test_channel",
	)

	hub.Broadcast("test2", "\"goodbye2\"")
	_, err = session.Read()
	assert.NotNil(
		t,
		err,
		"Should not receive message from test2 after unsubscribing from test_channel",
	)

	hub.Broadcast("test3", "\"still_here\"")
	msg, err = session.Read()
	assert.Nil(t, err)
	assert.Equal(t, "{\"identifier\":\"other_channel\",\"message\":\"still_here\"}", string(msg))
}

func TestSubscribeSession(t *testing.T) {
	hub := NewHub(2, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	hub.AddSession(session)

	t.Run("Subscribe to a single channel", func(t *testing.T) {
		hub.SubscribeSession(session, "test", "test_channel")

		hub.Broadcast("test", "\"hello\"")

		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"hello\"}", string(msg))
	})

	t.Run("Successful to the same stream from multiple channels", func(t *testing.T) {
		hub.SubscribeSession(session, "test", "test_channel")
		hub.SubscribeSession(session, "test", "test_channel2")

		hub.BroadcastMessage(&common.StreamMessage{
			Stream: "test",
			Data:   `{"z":2675291807195071852,"a":[1,2]}`,
			Offset: 42,
			Epoch:  "epoch",
			Meta:   &common.StreamMessageMetadata{BroadcastType: "custom"},
		})

		received := []string{}

		msg, err := session.Read()
		assert.Nil(t, err)
		received = append(received, string(msg))

		msg, err = session.Read()
		assert.Nil(t, err)
		received = append(received, string(msg))

		assert.Contains(t, received, `{"type":"custom","identifier":"test_channel","message":{"z":2675291807195071852,"a":[1,2]},"stream_id":"test","epoch":"epoch","offset":42}`)
		assert.Contains(t, received, `{"type":"custom","identifier":"test_channel2","message":{"z":2675291807195071852,"a":[1,2]},"stream_id":"test","epoch":"epoch","offset":42}`)
	})

	t.Run("Unsubscribe one of the channels sharing a stream", func(t *testing.T) {
		hub.UnsubscribeSession(session, "test", "test_channel")

		hub.Broadcast("test", "\"hello once\"")

		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel2\",\"message\":\"hello once\"}", string(msg))

		_, err = session.Read()
		assert.NotNil(t, err)
	})
}

func TestRemoteDisconnect(t *testing.T) {
	hub := NewHub(2, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	hub.AddSession(session)

	t.Run("Disconnect session", func(t *testing.T) {
		hub.RemoteDisconnect(&common.RemoteDisconnectMessage{Identifier: "123", Reconnect: false})

		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"type\":\"disconnect\",\"reason\":\"remote\",\"reconnect\":false}", string(msg))

		assert.True(t, session.Closed())
	})

	t.Run("Disconnect all sessions with the same identifiers", func(t *testing.T) {
		sessions := []*MockSession{
			NewMockSessionWithIdentifiers("s1", "user:42"),
			NewMockSessionWithIdentifiers("s2", "user:42"),
			NewMockSessionWithIdentifiers("s3", "user:42"),
		}

		for _, s := range sessions {
			hub.AddSession(s)
		}

		other := NewMockSessionWithIdentifiers("s4", "user:43")
		hub.AddSession(other)

		hub.RemoteDisconnect(&common.RemoteDisconnectMessage{Identifier: "user:42", Reconnect: false})

		for _, s := range sessions {
			msg, err := s.Read()
			require.NoError(t, err, "session %s hasn't been disconnected", s.GetID())
			assert.Equal(t, "{\"type\":\"disconnect\",\"reason\":\"remote\",\"reconnect\":false}", string(msg))

			assert.True(t, s.Closed())
		}

		assert.False(t, other.Closed())
	})
}

func TestBroadcastMessage(t *testing.T) {
	hub := NewHub(2, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	hub.AddSession(session)
	hub.SubscribeSession(session, "test", "test_channel")

	t.Run("Broadcast without stream data", func(t *testing.T) {
		hub.BroadcastMessage(&common.StreamMessage{Stream: "test", Data: "\"ciao\""})

		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"ciao\"}", string(msg))
	})

	t.Run("Broadcast JSON object", func(t *testing.T) {
		hub.BroadcastMessage(&common.StreamMessage{Stream: "test", Data: `{"text":"hello!"}`})

		msg, err := session.Read()
		require.NoError(t, err)
		assert.Equal(t, `{"identifier":"test_channel","message":{"text":"hello!"}}`, string(msg))
	})

	t.Run("Broadcast with stream data", func(t *testing.T) {
		hub.BroadcastMessage(&common.StreamMessage{Stream: "test", Data: "\"ciao\"", Epoch: "xyz", Offset: 2022})

		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"ciao\",\"stream_id\":\"test\",\"epoch\":\"xyz\",\"offset\":2022}", string(msg))
	})

	t.Run("Broadcast with exclude_socket", func(t *testing.T) {
		session2 := NewMockSession("234")
		hub.AddSession(session2)
		hub.SubscribeSession(session2, "test", "test_channel")

		hub.BroadcastMessage(&common.StreamMessage{Stream: "test", Data: "\"ciao\""})

		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"ciao\"}", string(msg))

		msg, err = session2.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"ciao\"}", string(msg))

		hub.BroadcastMessage(&common.StreamMessage{
			Stream: "test",
			Data:   "\"hoi!\"",
			Meta: &common.StreamMessageMetadata{
				ExcludeSocket: "234",
			},
		})

		msg, err = session.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"hoi!\"}", string(msg))

		msg, err = session2.Read()
		assert.Nil(t, msg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "hasn't received any messages")

		// With recovery token
		hub.BroadcastMessage(&common.StreamMessage{
			Stream: "test",
			Data:   "\"cha\"",
			Meta: &common.StreamMessageMetadata{
				ExcludeSocket: "123--secretto-tokeno",
			},
		})

		msg, err = session.Read()
		assert.Nil(t, msg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "hasn't received any messages")

		msg, err = session2.Read()
		assert.Nil(t, err)
		assert.Equal(t, "{\"identifier\":\"test_channel\",\"message\":\"cha\"}", string(msg))
	})
}

func TestBroadcastOrder(t *testing.T) {
	hub := NewHub(10, slog.Default())

	go hub.Run()
	defer hub.Shutdown()

	session := NewMockSession("123")
	hub.AddSession(session)
	hub.SubscribeSession(session, "test", "test_channel")

	session2 := NewMockSession("321")
	hub.AddSession(session2)
	hub.SubscribeSession(session2, "test2", "test2_channel")

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		for i := 1; i <= 5; i++ {
			hub.BroadcastMessage(&common.StreamMessage{Stream: "test", Data: fmt.Sprintf("%d", i)})
		}
		wg.Done()
	}()

	wg.Add(1)
	go func() {
		for i := 1; i <= 5; i++ {
			hub.BroadcastMessage(&common.StreamMessage{Stream: "test2", Data: fmt.Sprintf("%d", i)})
		}
		wg.Done()
	}()

	wg.Wait()

	for i := 1; i <= 5; i++ {
		msg, err := session.Read()
		assert.Nil(t, err)
		assert.Equal(t, fmt.Sprintf("{\"identifier\":\"test_channel\",\"message\":%d}", i), string(msg))
	}

	for i := 1; i <= 5; i++ {
		msg, err := session2.Read()
		assert.Nil(t, err)
		assert.Equal(t, fmt.Sprintf("{\"identifier\":\"test2_channel\",\"message\":%d}", i), string(msg))
	}
}

type broadcastBenchmarkSession struct {
	MockSession
}

func (s *broadcastBenchmarkSession) Send(msg encoders.EncodedMessage) {
	// Measure encoding and caching without queue or connection overhead.
	_ = s.encodeMessage(msg)
}

func BenchmarkBroadcastPayloadFanout(b *testing.B) {
	const item = `{"name":"Alice","id":2675291807195071852,"count":5,"items":[true,null,{"nested":"value"}]}`
	payloads := []struct {
		name string
		data string
	}{
		{"string", `"Hello\nthere"`},
		{"small", `{"event":"message","data":` + item + `}`},
		{"large", `{"event":"message","data":[` + strings.Repeat(item+",", 64) + `{}]}`},
	}
	for _, payload := range payloads {
		for _, identifiers := range []int{1, 32} {
			b.Run(fmt.Sprintf("%s/IDs=%d", payload.name, identifiers), func(b *testing.B) {
				gate := &Gate{streams: map[string]map[HubSession]map[string]bool{"stream": {}}}
				for i := range 32 {
					session := &broadcastBenchmarkSession{MockSession: MockSession{sid: fmt.Sprint(i)}}
					identifier := fmt.Sprintf("channel-%d", i%identifiers)
					gate.streams["stream"][session] = map[string]bool{identifier: true}
				}

				msg := &common.StreamMessage{Stream: "stream", Data: payload.data, Offset: 100, Epoch: "test"}
				b.ReportAllocs()
				for b.Loop() {
					gate.performBroadcast(msg)
				}
			})
		}
	}
}

type benchmarkConfig struct {
	hubPoolSize       int
	totalStreams      int
	totalSessions     int
	streamsPerSession int
	payload           string
}

func (bc benchmarkConfig) Inspect() string {
	payloadSize := len(bc.payload)

	var decoded string
	if err := json.Unmarshal([]byte(bc.payload), &decoded); err == nil {
		payloadSize = len(decoded)
	}

	return fmt.Sprintf(
		"pool=%d,streams=%d,sessions=%d,streams-per-session=%d,payload=%dB",
		bc.hubPoolSize,
		bc.totalStreams,
		bc.totalSessions,
		bc.streamsPerSession,
		payloadSize,
	)
}

func BenchmarkBroadcast(b *testing.B) {
	configs := []benchmarkConfig{}

	poolSizes := []int{128, 16, 2, 1}
	streamNums := [][]int{
		{1000, 10},
		{100, 10},
		{10, 3},
		{1, 1},
	}
	sessionsNum := []int{1000, 10000}
	payload := "\"A quick brow fox bla-bla-bla\""

	for _, streamNum := range streamNums {
		for _, poolSize := range poolSizes {
			for _, sessionNum := range sessionsNum {
				configs = append(configs, benchmarkConfig{poolSize, streamNum[0], sessionNum, streamNum[1], payload})
			}
		}
	}

	for _, config := range configs {
		b.Run(config.Inspect(), func(b *testing.B) {
			broadcastsPerStream := b.N / config.totalStreams
			messagesPerSession := config.streamsPerSession * broadcastsPerStream

			hub := NewHub(config.hubPoolSize, slog.Default())

			go hub.Run()
			defer hub.Shutdown()

			var wg sync.WaitGroup
			var streams []string

			for i := 0; i < config.totalStreams; i++ {
				stream := fmt.Sprintf("stream_%d", i)
				streams = append(streams, stream)
			}

			for i := 0; i < config.totalSessions; i++ {
				sid := fmt.Sprintf("%d", i)
				session := NewMockSession(sid)

				wg.Add(1)

				go func() {
					countdown := 0
					for {
						if countdown >= messagesPerSession {
							wg.Done()
							break
						}

						session.ReadIndifinitely() // nolint:errcheck
						countdown++
					}
				}()

				hub.AddSession(session)

				for j := 0; j < config.streamsPerSession; j++ {
					channel := fmt.Sprintf("test_channel%d", j)

					stream := streams[rand.Intn(len(streams))] // nolint:gosec

					hub.SubscribeSession(session, stream, channel)
				}
			}

			b.ResetTimer()

			for _, stream := range streams {
				for i := 0; i < broadcastsPerStream; i++ {
					hub.Broadcast(stream, config.payload)
				}
			}

			wg.Wait()
			b.StopTimer()
		})
	}
}

func TestZombieSessions(t *testing.T) {
	h := NewHub(2, slog.Default())
	go h.Run()
	defer h.Shutdown()

	revoked := make(chan string, 3)
	for _, sid := range []string{"first", "second", "expired"} {
		s := NewMockSessionWithIdentifiers(sid, "user")
		h.AddSession(s)
		ttl := time.Minute
		if sid == "expired" {
			ttl = -time.Second
		}
		h.AddZombieSession(sid, ttl, func(id string) (bool, error) {
			assert.Equal(t, sid, id)
			revoked <- id
			return true, nil
		})
		h.RemoveSession(s)
	}
	h.expireZombieSessions(time.Now())
	require.Len(t, h.zombies["user"], 2)
	require.Nil(t, h.FindByIdentifier("user"))

	active := NewMockSessionWithIdentifiers("active", "user")
	h.AddSession(active)
	h.RemoteDisconnect(&common.RemoteDisconnectMessage{Identifier: "user"})
	require.Eventually(t, func() bool { return active.Closed() && len(revoked) == 2 }, time.Second, time.Millisecond)
	assert.ElementsMatch(t, []string{"first", "second"}, []string{<-revoked, <-revoked})
	h.mu.RLock()
	assert.Empty(t, h.zombies)
	h.mu.RUnlock()
}
