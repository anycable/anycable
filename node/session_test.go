package node

import (
	"io"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/mocks"
	"github.com/anycable/anycable-go/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type sessionReadConn struct {
	mocks.MockConnection
	incoming chan []byte
}

func (c sessionReadConn) Read() ([]byte, error) {
	msg, ok := <-c.incoming
	if !ok {
		return nil, io.EOF
	}
	return msg, nil
}

func TestSessionServeAfterDecodeError(t *testing.T) {
	n := NewMockNode()
	conn := sessionReadConn{MockConnection: mocks.NewMockConnection(), incoming: make(chan []byte, 2)}
	s := NewSession(n, conn, "/cable", nil, "123")
	n.Authenticated(s, "user")
	done := make(chan struct{})
	require.NoError(t, s.Serve(func() { close(done) }))

	conn.incoming <- []byte(`{"command":`)
	conn.incoming <- []byte(`{"command":"ping"}`)
	reply, err := conn.MockConnection.Read()
	close(conn.incoming)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("read loop did not stop after EOF")
	}
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"pong"}`, string(reply))
	assert.True(t, s.IsClosed())
}

func TestSendRaceConditions(t *testing.T) {
	node := NewMockNode()
	var wg sync.WaitGroup

	for i := 1; i <= 10; i++ {
		session := NewMockSession("123", node)

		go func() {
			for {
				session.conn.Read() // nolint:errcheck
			}
		}()

		wg.Add(2)
		go func() {
			go func() {
				session.sendFrame(&ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte("hi!")})
				wg.Done()
			}()

			go func() {
				session.sendFrame(&ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte("bye")})
				wg.Done()
			}()
		}()

		wg.Add(2)
		go func() {
			go func() {
				session.sendFrame(&ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte("bye")})
				wg.Done()
			}()

			go func() {
				session.sendFrame(&ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte("why")})
				wg.Done()
			}()
		}()
	}

	wg.Wait()
}

func TestSessionSend(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("123", node)

	go func() {
		for i := 1; i <= 10; i++ {
			session.sendFrame(&ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte("bye")})
		}
	}()

	for i := 1; i <= 10; i++ {
		_, err := session.conn.Read()
		assert.Nil(t, err)
	}
}

func TestSessionDisconnect(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("123", node)
	session.closed = false
	session.connected.Store(true)

	go func() {
		session.sendFrame(&ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte("bye")})
		session.Disconnect("test", 1042)
	}()

	// Message frame
	_, err := session.conn.Read()
	assert.Nil(t, err)

	// Close frame
	_, err = session.conn.Read()
	assert.Nil(t, err)
}

func TestMergeEnv(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("123", node)

	istate := map[string]map[string]string{
		"test_channel": {
			"foo": "bar",
			"a":   "z",
		},
	}
	cstate := map[string]string{"_s_": "id=42"}
	origEnv := common.SessionEnv{ChannelStates: &istate, ConnectionState: &cstate}

	session.SetEnv(&origEnv)

	istate2 := map[string]map[string]string{
		"test_channel": {
			"foo": "baz",
		},
		"another_channel": {
			"wasting": "time",
		},
	}

	env := common.SessionEnv{ChannelStates: &istate2}

	cstate2 := map[string]string{"red": "end of silence"}

	env2 := common.SessionEnv{ConnectionState: &cstate2}

	var wg sync.WaitGroup

	wg.Add(2)

	go func() {
		session.MergeEnv(&env)
		wg.Done()
	}()

	go func() {
		session.MergeEnv(&env2)
		wg.Done()
	}()

	wg.Wait()

	assert.Equal(t, &origEnv, session.GetEnv())

	assert.Equal(t, "id=42", origEnv.GetConnectionStateField("_s_"))
	assert.Equal(t, "end of silence", origEnv.GetConnectionStateField("red"))

	assert.Equal(t, "baz", origEnv.GetChannelStateField("test_channel", "foo"))
	assert.Equal(t, "z", origEnv.GetChannelStateField("test_channel", "a"))
	assert.Equal(t, "time", origEnv.GetChannelStateField("another_channel", "wasting"))
}

func TestCacheEntry(t *testing.T) {
	session := Session{}

	session.subscriptions = NewSubscriptionState()
	session.subscriptions.AddChannel("chat_1")
	session.subscriptions.AddChannel("presence_1")

	session.subscriptions.AddChannelStream("chat_1", "a")
	session.subscriptions.AddChannelStream("chat_1", "b")
	session.subscriptions.AddChannelStream("presence_1", "z")

	session.env = common.NewSessionEnv("/cable", nil)
	session.SetIdentifiers("plastilin")
	session.env.MergeConnectionState(&map[string]string{"tenant": "x", "locale": "it"})
	session.env.MergeChannelState("chat_1", &map[string]string{"presence": "on"})

	session.MarkDisconnectable(true)

	cached, err := session.ToCacheEntry()
	require.NoError(t, err)

	new_session := Session{}
	new_session.subscriptions = NewSubscriptionState()
	new_session.env = common.NewSessionEnv("/cable", nil)

	err = new_session.RestoreFromCache(cached)
	require.NoError(t, err)

	assert.Equal(t, "plastilin", new_session.GetIdentifiers())

	assert.Contains(t, new_session.subscriptions.Channels(), "chat_1")
	assert.Contains(t, new_session.subscriptions.Channels(), "presence_1")
	assert.Contains(t, new_session.subscriptions.StreamsFor("chat_1"), "a")
	assert.Contains(t, new_session.subscriptions.StreamsFor("chat_1"), "b")
	assert.Contains(t, new_session.subscriptions.StreamsFor("presence_1"), "z")

	assert.Equal(t, "x", new_session.env.GetConnectionStateField("tenant"))
	assert.Equal(t, "it", new_session.env.GetConnectionStateField("locale"))
	assert.Equal(t, "on", new_session.env.GetChannelStateField("chat_1", "presence"))

	assert.True(t, new_session.IsDisconnectable())
}

func TestCacheEntryRestoreToken(t *testing.T) {
	session := BuildSession(nil, common.NewSessionEnv("/cable", nil))
	another := BuildSession(nil, common.NewSessionEnv("/cable", nil))

	require.Len(t, session.restoreToken, 26)
	require.NotEqual(t, session.restoreToken, another.restoreToken)

	cached, err := session.ToCacheEntry()
	require.NoError(t, err)

	entry, err := decodeCacheEntry(cached)
	require.NoError(t, err)

	assert.True(t, entry.verifyRestoreToken(session.restoreToken))
	assert.False(t, entry.verifyRestoreToken(another.restoreToken))
	assert.False(t, entry.verifyRestoreToken(""))

	// Entries without tokens (e.g., cached before tokens were introduced) are not restorable
	legacy, err := decodeCacheEntry([]byte(`{"ids":"plastilin"}`))
	require.NoError(t, err)
	assert.False(t, legacy.verifyRestoreToken(""))
}

func TestSignWelcome(t *testing.T) {
	session := BuildSession(nil, common.NewSessionEnv("/cable", nil))
	session.uid = "abc"
	signed := "abc--" + session.restoreToken

	for msg, expected := range map[string]string{
		`{"type":"welcome","sid":"abc"}`:                         `{"type":"welcome","sid":"` + signed + `"}`,
		`{ "type": "welcome", "sid": "abc", "restored": false }`: `{ "type": "welcome", "sid": "` + signed + `", "restored": false }`,
		`{"type":"welcome","sid":"` + signed + `"}`:              `{"type":"welcome","sid":"` + signed + `"}`,
		`{"type":"welcome"}`:                                     `{"type":"welcome"}`,
		`{"type":"welcome","sid":"abcd"}`:                        `{"type":"welcome","sid":"abcd"}`,
		`{"type":"welcome","sid":"other","id":"abc"}`:            `{"type":"welcome","sid":"other","id":"abc"}`,
		`{"type":"confirm_subscription","sid":"abc"}`:            `{"type":"confirm_subscription","sid":"abc"}`,
		`{"message":"abc"}`:                                      `{"message":"abc"}`,
		`welcome "abc"`:                                          `welcome "abc"`,
	} {
		assert.Equal(t, expected, session.signWelcome(msg))
	}
}

func TestCacheEntryEmptySession(t *testing.T) {
	session := Session{}
	session.subscriptions = NewSubscriptionState()
	session.env = common.NewSessionEnv("/cable", nil)

	cached, err := session.ToCacheEntry()
	require.NoError(t, err)

	new_session := Session{}
	new_session.subscriptions = NewSubscriptionState()
	new_session.env = common.NewSessionEnv("/cable", nil)

	err = new_session.RestoreFromCache(cached)
	require.NoError(t, err)
}

func TestCacheEntryUnrecoverable(t *testing.T) {
	session := Session{}
	session.subscriptions = NewSubscriptionState()
	session.env = common.NewSessionEnv("/cable", nil)
	session.MarkUnrecoverable()

	cached, err := session.ToCacheEntry()
	require.NoError(t, err)

	new_session := Session{}
	new_session.subscriptions = NewSubscriptionState()
	new_session.env = common.NewSessionEnv("/cable", nil)

	err = new_session.RestoreFromCache(cached)
	require.Error(t, err)
}

func TestMarkDisconnectable(t *testing.T) {
	session := Session{}

	session.MarkDisconnectable(false)

	assert.False(t, session.IsDisconnectable())

	session.MarkDisconnectable(true)

	assert.True(t, session.IsDisconnectable())

	session.MarkDisconnectable(false)

	assert.True(t, session.IsDisconnectable())
}

func TestSend__maxPendingSize(t *testing.T) {
	sendTestMessages := func(session *Session) {
		// Lock writing to populate the queue
		session.wmu.Lock()

		// This message is picked up by the writer routine, so it's not part of the queue
		session.Send(&common.Reply{Type: "message", Message: "test A"})
		time.Sleep(100 * time.Millisecond)

		// This message stays in the queue, size is 37 bytes (31 boilerplate + 6 content)
		session.Send(&common.Reply{Type: "message", Message: "test B"})

		// This message tests the maxPendingSize check
		session.Send(&common.Reply{Type: "message", Message: "test C"})
		session.wmu.Unlock()

		// Pop initial non-queued message
		msg, err := session.conn.Read()
		assert.Nil(t, err)
		assert.Equal(t, `{"type":"message","message":"test A"}`, string(msg))
	}

	t.Run("Disconnect when queue size at least maxPendingSize", func(t *testing.T) {
		node := NewMockNode()
		session := NewMockSession("123", node)
		session.maxPendingSize.Store(37)

		sendTestMessages(session)

		// Receive slow disconnect notice instead of queued messages
		msg, err := session.conn.Read()
		assert.Nil(t, err)
		assert.Equal(t, `{"type":"disconnect","reason":"too_slow","reconnect":true}`, string(msg))
	})

	t.Run("Allow when queue size less than maxPendingSize", func(t *testing.T) {
		node := NewMockNode()
		session := NewMockSession("123", node)
		session.maxPendingSize.Store(38)

		sendTestMessages(session)

		// Receive queued messages
		msg, err := session.conn.Read()
		assert.Nil(t, err)
		assert.Equal(t, `{"type":"message","message":"test B"}`, string(msg))
		msg, err = session.conn.Read()
		assert.Nil(t, err)
		assert.Equal(t, `{"type":"message","message":"test C"}`, string(msg))
	})

	t.Run("Allow when maxPendingSize is 0 (unlimited)", func(t *testing.T) {
		node := NewMockNode()
		session := NewMockSession("123", node)
		session.maxPendingSize.Store(0)

		sendTestMessages(session)

		// Receive queued messages
		msg, err := session.conn.Read()
		assert.Nil(t, err)
		assert.Equal(t, `{"type":"message","message":"test B"}`, string(msg))
		msg, err = session.conn.Read()
		assert.Nil(t, err)
		assert.Equal(t, `{"type":"message","message":"test C"}`, string(msg))
	})
}

func TestNewSessionPingIntervalOverflow(t *testing.T) {
	node := NewMockNode()

	intervals := []time.Duration{
		math.MaxInt64,
		time.Duration(3074457346) * time.Second,
		MaxPingInterval + time.Second,
	}

	for _, interval := range intervals {
		t.Run(interval.String(), func(t *testing.T) {
			var session *Session

			require.NotPanics(t, func() {
				session = NewSession(node, mocks.NewMockConnection(), "/cable", nil, "123", WithPingInterval(interval))
			})
			defer session.Disconnect("test", ws.CloseNormalClosure)

			assert.Equal(t, MaxPingInterval, session.pingInterval)

			deadline := time.Unix(0, session.timers.pingDeadline)
			assert.WithinRange(t, deadline, time.Now().Add(MaxPingInterval/2-time.Minute), time.Now().Add(MaxPingInterval*3/2))
		})
	}

	t.Run("server-wide ping interval", func(t *testing.T) {
		anode := NewMockNode()
		anode.config.PingInterval = 9223372036

		var session *Session

		require.NotPanics(t, func() {
			session = NewSession(anode, mocks.NewMockConnection(), "/cable", nil, "123")
		})
		defer session.Disconnect("test", ws.CloseNormalClosure)

		assert.Equal(t, MaxPingInterval, session.pingInterval)
	})

	t.Run("zero disables pings", func(t *testing.T) {
		session := NewSession(node, mocks.NewMockConnection(), "/cable", nil, "123", WithPingInterval(0))
		defer session.Disconnect("test", ws.CloseNormalClosure)

		assert.Equal(t, int64(0), session.timers.pingDeadline)
	})
}

func TestNewSessionID(t *testing.T) {
	node := NewMockNode()

	t.Run("generates id when not provided", func(t *testing.T) {
		session := NewSession(node, mocks.NewMockConnection(), "/cable", nil, "")
		defer session.Disconnect("test", ws.CloseNormalClosure)

		another := NewSession(node, mocks.NewMockConnection(), "/cable", nil, "")
		defer another.Disconnect("test", ws.CloseNormalClosure)

		assert.Regexp(t, `\A[0-9a-zA-Z]{21}\z`, session.GetID())
		assert.NotEqual(t, session.GetID(), another.GetID())
	})

	t.Run("uses provided id", func(t *testing.T) {
		session := NewSession(node, mocks.NewMockConnection(), "/cable", nil, "1700000000.424242")
		defer session.Disconnect("test", ws.CloseNormalClosure)

		assert.Equal(t, "1700000000.424242", session.GetID())
	})
}

func TestPingIntervalFromSeconds(t *testing.T) {
	assert.Equal(t, time.Duration(0), pingIntervalFromSeconds(0))
	assert.Equal(t, time.Duration(0), pingIntervalFromSeconds(-1))
	assert.Equal(t, time.Duration(0), pingIntervalFromSeconds(-9223372037))
	assert.Equal(t, time.Second, pingIntervalFromSeconds(1))
	assert.Equal(t, MaxPingInterval, pingIntervalFromSeconds(86400))
	assert.Equal(t, MaxPingInterval, pingIntervalFromSeconds(86401))
	assert.Equal(t, MaxPingInterval, pingIntervalFromSeconds(6148914691236517206))
}
