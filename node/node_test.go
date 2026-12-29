package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/anycable/anycable-go/broker"
	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/encoders"
	"github.com/anycable/anycable-go/mocks"
	"github.com/anycable/anycable-go/pubsub"
	"github.com/anycable/anycable-go/ws"
	"github.com/joomcode/errorx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestAuthenticate(t *testing.T) {
	node := NewMockNode()
	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("Successful authentication", func(t *testing.T) {
		session := NewMockSessionWithEnv("1", node, "/cable", &map[string]string{"id": "test_id"})
		_, err := node.Authenticate(session)
		defer node.hub.RemoveSession(session)

		assert.Nil(t, err, "Error must be nil")
		assert.True(t, session.IsConnected(), "Session must be marked as connected")
		assert.Equalf(t, "test_id", session.GetIdentifiers(), "Identifiers must be equal to %s", "test_id")

		msg, err := session.conn.Read()
		assert.Nil(t, err)

		assert.Equalf(t, []byte("welcome"), msg, "Sent message is invalid: %s", msg)

		assert.Equal(t, 1, node.hub.Size())
	})

	t.Run("Failed authentication", func(t *testing.T) {
		session := NewMockSessionWithEnv("1", node, "/failure", &map[string]string{"id": "test_id"})

		_, err := node.Authenticate(session)

		assert.Nil(t, err, "Error must be nil")

		msg, err := session.conn.Read()
		assert.Nil(t, err)

		assert.Equalf(t, []byte("unauthorized"), msg, "Sent message is invalid: %s", msg)
		assert.Equal(t, 0, node.hub.Size())
	})

	t.Run("Error during authentication", func(t *testing.T) {
		session := NewMockSessionWithEnv("1", node, "/error", &map[string]string{"id": "test_id"})

		_, err := node.Authenticate(session)

		assert.NotNil(t, err, "Error must not be nil")
		assert.Equal(t, 0, node.hub.Size())
	})

	t.Run("With connection state", func(t *testing.T) {
		session := NewMockSessionWithEnv("1", node, "/cable", &map[string]string{"x-session-test": "my_session", "id": "session_id"})
		defer node.hub.RemoveSession(session)

		_, err := node.Authenticate(session)

		assert.Nil(t, err, "Error must be nil")
		assert.True(t, session.IsConnected(), "Session must be marked as connected")

		assert.Len(t, *session.env.ConnectionState, 1)
		assert.Equal(t, "my_session", (*session.env.ConnectionState)["_s_"])

		assert.Equal(t, 1, node.hub.Size())
	})
}

// Reproduces a hub leak: a session that closes while Authenticated runs
// can stay registered in the hub forever.
func TestAuthenticatedRacesWithDisconnect(t *testing.T) {
	node := NewMockNode()
	go node.hub.Run()
	defer node.hub.Shutdown()

	const n = 1000
	sessions := make([]*Session, n)

	var wg sync.WaitGroup
	for i := range sessions {
		s := NewMockSession(fmt.Sprintf("s%d", i), node)
		sessions[i] = s

		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			node.Authenticated(s, s.GetID())
		}()
		go func() {
			defer wg.Done()
			<-start
			// Like a failed ping write while the Connect call completes
			s.Disconnect("Ping failed", ws.CloseAbnormalClosure)
		}()
		close(start)
	}
	wg.Wait()

	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		leaked := 0
		for _, s := range sessions {
			if s.IsClosed() && node.hub.FindByIdentifier(s.GetID()) != nil {
				leaked++
			}
		}

		assert.Equal(c, 0, leaked, "closed sessions left in the hub")
		assert.Equal(c, 0, node.hub.Size())
	}, time.Second, 10*time.Millisecond)
}

type blockingDisconnector struct {
	NoopDisconnectQueue
	enqueued chan struct{}
	release  chan struct{}
}

func (d *blockingDisconnector) Enqueue(*Session) error {
	close(d.enqueued)
	<-d.release
	return nil
}

// A full disconnect queue blocks Enqueue; in-flight commands must see
// the session as closed meanwhile (otherwise they could re-add it to the hub).
func TestDisconnectNowClosesBeforeEnqueue(t *testing.T) {
	node := NewMockNode()
	go node.hub.Run()
	defer node.hub.Shutdown()

	disconnector := &blockingDisconnector{enqueued: make(chan struct{}), release: make(chan struct{})}
	node.SetDisconnector(disconnector)

	session := NewMockSession("1", node)
	session.MarkDisconnectable(true)
	node.Authenticated(session, "ids")

	go session.DisconnectNow("Read failed", ws.CloseAbnormalClosure)

	select {
	case <-disconnector.enqueued:
	case <-time.After(time.Second):
		t.Fatal("session was not enqueued for disconnect")
	}

	assert.True(t, session.IsClosed())
	assert.Error(t, session.closeCtx.Err())

	close(disconnector.release)
}

func TestSubscribe(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("14", node)

	node.hub.AddSession(session)
	defer node.hub.RemoveSession(session)

	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("Successful subscription", func(t *testing.T) {
		_, err := node.Subscribe(session, &common.Message{Identifier: "test_channel"})
		assert.Nil(t, err, "Error must be nil")

		// Adds subscription to session
		assert.Truef(t, session.subscriptions.HasChannel("test_channel"), "Session subscription must be set")

		msg, err := session.conn.Read()
		assert.Nil(t, err)

		assert.Equalf(t, []byte("14"), msg, "Sent message is invalid: %s", msg)
	})

	t.Run("Subscription with a stream", func(t *testing.T) {
		_, err := node.Subscribe(session, &common.Message{Identifier: "with_stream"})
		assert.Nil(t, err, "Error must be nil")

		// Adds subscription and stream to session
		assert.Truef(t, session.subscriptions.HasChannel("with_stream"), "Session subsription must be set")
		assert.Equal(t, []string{"stream"}, session.subscriptions.StreamsFor("with_stream"))

		msg, err := session.conn.Read()
		assert.Nil(t, err)

		assert.Equalf(t, "14", string(msg), "Sent message is invalid: %s", msg)

		// Make sure session is subscribed
		node.hub.BroadcastMessage(&common.StreamMessage{Stream: "stream", Data: "41"})

		msg, err = session.conn.Read()
		assert.Nil(t, err)

		assert.Equalf(t, "{\"identifier\":\"with_stream\",\"message\":41}", string(msg), "Broadcasted message is invalid: %s", msg)
	})

	t.Run("Error during subscription", func(t *testing.T) {
		_, err := node.Subscribe(session, &common.Message{Identifier: "error"})
		assert.Error(t, err)
	})

	t.Run("Rejected subscription", func(t *testing.T) {
		session := NewMockSession("15", node)

		node.hub.AddSession(session)
		defer node.hub.RemoveSession(session)

		res, err := node.Subscribe(session, &common.Message{Identifier: "failure"})

		assert.Equal(t, common.FAILURE, res.Status)
		assert.Equal(t, 0, len(session.subscriptions.Channels()))
		assert.NoError(t, err)
	})
}

func TestUnsubscribe(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("14", node)

	node.hub.AddSession(session)
	defer node.hub.RemoveSession(session)

	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("Successful unsubscribe", func(t *testing.T) {
		session.subscriptions.AddChannel("test_channel")
		node.hub.SubscribeSession(session, "streamo", "test_channel")

		node.hub.Broadcast("streamo", `"before"`)
		msg, err := session.conn.Read()
		require.NoError(t, err)

		assert.Equalf(t, `{"identifier":"test_channel","message":"before"}`, string(msg), "Broadcasted message is invalid: %s", msg)

		_, err = node.Unsubscribe(session, &common.Message{Identifier: "test_channel"})
		assert.Nil(t, err, "Error must be nil")

		// Removes subscription from session
		assert.Falsef(t, session.subscriptions.HasChannel("test_channel"), "Shouldn't contain test_channel")

		node.hub.BroadcastMessage(&common.StreamMessage{Stream: "streamo", Data: "41"})

		msg, err = session.conn.Read()
		assert.Nil(t, msg)
		assert.Error(t, err, "Session hasn't received any messages")
	})

	t.Run("Error during unsubscription", func(t *testing.T) {
		session.subscriptions.AddChannel("failure")

		_, err := node.Unsubscribe(session, &common.Message{Identifier: "failure"})
		assert.Error(t, err)
	})
}

func TestPerform(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("14", node)

	node.hub.AddSession(session)
	defer node.hub.RemoveSession(session)

	session.subscriptions.AddChannel("test_channel")

	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("Successful perform", func(t *testing.T) {
		_, err := node.Perform(session, &common.Message{Identifier: "test_channel", Data: "action"})
		assert.Nil(t, err)

		msg, err := session.conn.Read()
		assert.Nil(t, err)

		assert.Equalf(t, []byte("action"), msg, "Sent message is invalid: %s", msg)
	})

	t.Run("With connection state", func(t *testing.T) {
		_, err := node.Perform(session, &common.Message{Identifier: "test_channel", Data: "session"})
		assert.Nil(t, err)

		_, err = session.conn.Read()
		assert.Nil(t, err)

		assert.Len(t, *session.env.ConnectionState, 1)
		assert.Equal(t, "performed", (*session.env.ConnectionState)["_s_"])
	})

	t.Run("Error during perform", func(t *testing.T) {
		session.subscriptions.AddChannel("failure")

		_, err := node.Perform(session, &common.Message{Identifier: "failure", Data: "test"})
		assert.NotNil(t, err, "Error must not be nil")
	})

	t.Run("With stopped streams", func(t *testing.T) {
		session.subscriptions.AddChannelStream("test_channel", "stop_stream")
		node.hub.SubscribeSession(session, "stop_stream", "test_channel")

		node.hub.BroadcastMessage(&common.StreamMessage{Stream: "stop_stream", Data: "40"})

		msg, _ := session.conn.Read()
		assert.NotNil(t, msg)

		_, err := node.Perform(session, &common.Message{Identifier: "test_channel", Data: "stop_stream"})
		assert.Nil(t, err)

		assert.Empty(t, session.subscriptions.StreamsFor("test_channel"))

		_, err = node.Perform(session, &common.Message{Identifier: "test_channel", Data: "stop_stream"})
		assert.Nil(t, err)

		node.hub.BroadcastMessage(&common.StreamMessage{Stream: "stop_stream", Data: "41"})

		msg, err = session.conn.Read()
		assert.Nil(t, msg)
		assert.Error(t, err, "Session hasn't received any messages")
	})

	t.Run("With channel state", func(t *testing.T) {
		assert.Len(t, *session.env.ChannelStates, 0)

		_, err := node.Perform(session, &common.Message{Identifier: "test_channel", Data: "channel_state"})
		assert.Nil(t, err)

		_, err = session.conn.Read()
		assert.Nil(t, err)

		assert.Len(t, *session.env.ChannelStates, 1)
		assert.Len(t, (*session.env.ChannelStates)["test_channel"], 1)
		assert.Equal(t, "performed", (*session.env.ChannelStates)["test_channel"]["_c_"])
	})
}

func TestWhisper(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("14", node)
	session2 := NewMockSession("15", node)

	// Subscribe using different identifiers to make sure whisper is working
	// per stream name, not per identifier
	defer subscribeSessionToStream(session, node, "test_channel", "test_whisper")()
	defer subscribeSessionToStream(session2, node, "test_channel_2", "test_whisper")()

	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("When whispering stream is configured for sending subscription", func(t *testing.T) {
		session.env.MergeChannelState("test_channel", &map[string]string{common.WHISPER_STREAM_STATE: "test_whisper"})

		err := node.Whisper(session, &common.Message{Identifier: "test_channel", Data: "tshh... it's a secret"})
		assert.Nil(t, err)

		expected := `{"identifier":"test_channel_2","message":"tshh... it's a secret"}`

		msg, err := session2.conn.Read()
		assert.NoError(t, err)
		assert.Equal(t, expected, string(msg))

		// Sender do not receive the message
		msg, err = session.conn.Read()
		assert.Nil(t, msg)
		assert.Error(t, err, "Session hasn't received any messages")
	})

	t.Run("When whispering stream is not configured", func(t *testing.T) {
		session.env.RemoveChannelState("test_channel")

		err := node.Whisper(session, &common.Message{Identifier: "test_channel", Data: "tshh... it's a secret"})
		assert.Nil(t, err)

		msg, err := session2.conn.Read()
		assert.Error(t, err)
		assert.Nil(t, msg)

		// Sender do not receive the message
		msg, err = session.conn.Read()
		assert.Nil(t, msg)
		assert.Error(t, err, "Session hasn't received any messages")
	})

	t.Run("whispering data as object", func(t *testing.T) {
		session.env.MergeChannelState("test_channel", &map[string]string{common.WHISPER_STREAM_STATE: "test_whisper"})

		err := node.Whisper(session, &common.Message{Identifier: "test_channel", Data: map[string]interface{}{"msg": "test"}})
		assert.Nil(t, err)

		expected := `{"identifier":"test_channel_2","message":{"msg":"test"}}`

		msg, err := session2.conn.Read()
		assert.NoError(t, err)
		assert.Equal(t, expected, string(msg))

		// Sender do not receive the message
		msg, err = session.conn.Read()
		assert.Nil(t, msg)
		assert.Error(t, err, "Session hasn't received any messages")
	})
}

func TestStreamSubscriptionRaceConditions(t *testing.T) {
	node := NewMockNode()
	session := NewMockSession("14", node)

	node.hub.AddSession(session)
	session.subscriptions.AddChannel("test_channel")

	// We need a real hub here to catch a race condition
	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("stop and start streams race conditions", func(t *testing.T) {
		_, err := node.Perform(session, &common.Message{Identifier: "test_channel", Data: "stop_and_start_streams"})
		assert.Nil(t, err)

		// Make sure session is subscribed to the stream
		node.hub.Broadcast("all", "2022")

		msg, err := session.conn.Read()
		require.NoError(t, err)

		assert.Equalf(t, "{\"identifier\":\"test_channel\",\"message\":2022}", string(msg), "Broadcasted message is invalid: %s", msg)
	})
}

func TestDisconnect(t *testing.T) {
	node := NewMockNode()
	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("Disconnectable session", func(t *testing.T) {
		session := NewMockSessionWithEnv("1", node, "/cable", &map[string]string{"id": "test_id"})
		// Authenticate via controller marks session as disconnectable automatically
		_, err := node.Authenticate(session)
		require.NoError(t, err)

		assert.True(t, session.IsDisconnectable())

		assert.Nil(t, node.Disconnect(session))

		assert.Equal(t, 1, node.disconnector.Size(), "Expected disconnect to have 1 task in a queue")

		item, ok := node.disconnector.(*DisconnectQueue).disconnect.Remove()
		require.True(t, ok)
		task := item.Data
		assert.Equal(t, session, task, "Expected to disconnect session")
	})

	t.Run("Non-disconnectable session", func(t *testing.T) {
		session := NewMockSessionWithEnv("1", node, "/cable", &map[string]string{"id": "test_id"})
		// Authenticate via controller marks session as disconnectable automatically
		_, err := node.Authenticate(session)
		require.NoError(t, err)

		session.disconnectInterest = false

		assert.Nil(t, node.Disconnect(session))

		assert.Equal(t, 0, node.disconnector.Size(), "Expected disconnect to have 0 tasks in a queue")
	})

	t.Run("Non-resumeable session unsubscribes from broker streams", func(t *testing.T) {
		mockBroker := &mocks.Broker{}
		node.SetBroker(mockBroker)

		session := NewMockSession("2", node)
		node.hub.AddSession(session)

		session.subscriptions.AddChannel("test_channel_1")
		session.subscriptions.AddChannelStream("test_channel_1", "stream1")
		session.subscriptions.AddChannelStream("test_channel_1", "stream2")

		session.subscriptions.AddChannel("test_channel_2")
		session.subscriptions.AddChannelStream("test_channel_2", "stream3")

		session.resumeInterval = 0

		mockBroker.On("TouchPresence", mock.Anything).Return(nil)
		mockBroker.On("Unsubscribe", "stream1").Return("stream1")
		mockBroker.On("Unsubscribe", "stream2").Return("stream2")
		mockBroker.On("Unsubscribe", "stream3").Return("stream3")

		err := node.Disconnect(session)
		require.NoError(t, err)

		mockBroker.AssertCalled(t, "Unsubscribe", "stream1")
		mockBroker.AssertCalled(t, "Unsubscribe", "stream2")
		mockBroker.AssertCalled(t, "Unsubscribe", "stream3")
		mockBroker.AssertNumberOfCalls(t, "Unsubscribe", 3)
	})
}

func TestHistory(t *testing.T) {
	node := NewMockNode()

	broker := &mocks.Broker{}
	node.SetBroker(broker)

	broker.
		On("CommitSession", mock.Anything, mock.Anything).
		Return(nil)

	go node.hub.Run()
	defer node.hub.Shutdown()

	session := NewMockSession("14", node)

	session.subscriptions.AddChannel("test_channel")
	session.subscriptions.AddChannelStream("test_channel", "streamo")
	session.subscriptions.AddChannelStream("test_channel", "emptissimo")

	stream := []common.StreamMessage{
		{
			Stream: "streamo",
			Data:   "ciao",
			Offset: 22,
			Epoch:  "test",
		},
		{
			Stream: "streamo",
			Data:   `{"z":2675291807195071852,"a":[1,2]}`,
			Offset: 23,
			Epoch:  "test",
		},
	}

	var ts int64

	t.Run("Successful history with only Since", func(t *testing.T) {
		ts = 100200

		broker.
			On("HistorySince", "streamo", ts).
			Return(stream, nil)
		broker.
			On("HistorySince", "emptissimo", ts).
			Return(nil, nil)

		err := node.History(
			session,
			&common.Message{
				Identifier: "test_channel",
				History: common.HistoryRequest{
					Since: ts,
				},
			},
		)
		require.NoError(t, err)

		history := []string{
			"{\"identifier\":\"test_channel\",\"message\":\"ciao\",\"stream_id\":\"streamo\",\"epoch\":\"test\",\"offset\":22}",
			`{"identifier":"test_channel","message":{"z":2675291807195071852,"a":[1,2]},"stream_id":"streamo","epoch":"test","offset":23}`,
		}

		for _, msg := range history {
			received, herr := session.conn.Read()
			require.NoError(t, herr)

			require.Equalf(
				t,
				msg,
				string(received),
				"Sent message is invalid: %s", received,
			)
		}

		ack, err := session.conn.Read()
		require.NoError(t, err)

		assert.Equal(t, `{"type":"confirm_history","identifier":"test_channel"}`, string(ack))

		_, err = session.conn.Read()
		require.Error(t, err)
	})

	t.Run("Successful history with Since and Offset", func(t *testing.T) {
		ts = 100300

		broker.
			On("HistoryFrom", "streamo", "test", uint64(20)).
			Return(stream, nil)
		broker.
			On("HistorySince", "emptissimo", ts).
			Return([]common.StreamMessage{{
				Stream: "emptissimo",
				Data:   "zer0",
				Offset: 2,
				Epoch:  "test_zero",
			}}, nil)

		err := node.History(
			session,
			&common.Message{
				Identifier: "test_channel",
				History: common.HistoryRequest{
					Since: ts,
					Streams: map[string]common.HistoryPosition{
						"streamo": {Epoch: "test", Offset: 20},
					},
				},
			},
		)
		require.NoError(t, err)

		history := []string{
			"{\"identifier\":\"test_channel\",\"message\":\"ciao\",\"stream_id\":\"streamo\",\"epoch\":\"test\",\"offset\":22}",
			`{"identifier":"test_channel","message":{"z":2675291807195071852,"a":[1,2]},"stream_id":"streamo","epoch":"test","offset":23}`,
			"{\"identifier\":\"test_channel\",\"message\":\"zer0\",\"stream_id\":\"emptissimo\",\"epoch\":\"test_zero\",\"offset\":2}",
		}

		// The order of streams is non-deterministic, so
		// we're collecting messages first and checking for inclusion later
		received := []string{}

		for range history {
			data, herr := session.conn.Read()
			require.NoError(t, herr)

			received = append(received, string(data))
		}

		for _, msg := range history {
			require.Contains(
				t,
				received,
				msg,
			)
		}

		ack, err := session.conn.Read()
		require.NoError(t, err)

		assert.Equal(t, `{"type":"confirm_history","identifier":"test_channel"}`, string(ack))

		_, err = session.conn.Read()
		require.Error(t, err)
	})

	t.Run("Fetching history with Subscribe", func(t *testing.T) {
		ts = 100400

		broker.
			On("HistoryFrom", "streamo", "test", uint64(21)).
			Return(stream, nil)
		broker.
			On("HistorySince", "s1", ts).
			Return([]common.StreamMessage{{
				Stream: "s1",
				Data:   "{\"foo\":\"bar\"}",
				Offset: 10,
				Epoch:  "test",
			}}, nil)
		broker.
			On("Subscribe", "stream").
			Return("s1")

		_, err := node.Subscribe(
			session,
			&common.Message{
				Identifier: "with_stream",
				History: common.HistoryRequest{
					Since: ts,
					Streams: map[string]common.HistoryPosition{
						"streamo": {Epoch: "test", Offset: 21},
					},
				},
			},
		)
		require.NoError(t, err)

		msg, err := session.conn.Read()
		require.NoError(t, err)

		require.Equalf(t, "14", string(msg), "Sent message is invalid: %s", msg)

		history := []string{
			"{\"identifier\":\"with_stream\",\"message\":{\"foo\":\"bar\"},\"stream_id\":\"s1\",\"epoch\":\"test\",\"offset\":10}",
		}

		for _, msg := range history {
			received, herr := session.conn.Read()
			require.NoError(t, herr)

			require.Equalf(
				t,
				msg,
				string(received),
				"Sent message is invalid: %s", received,
			)
		}

		ack, err := session.conn.Read()
		require.NoError(t, err)

		assert.Equal(t, `{"type":"confirm_history","identifier":"with_stream"}`, string(ack))

		_, err = session.conn.Read()
		require.Error(t, err)
	})

	t.Run("Error retrieving history", func(t *testing.T) {
		ts = 200100

		broker.
			On("HistorySince", "streamo", ts).
			Return(nil, errors.New("Couldn't restore history"))
		broker.
			On("HistorySince", "emptissimo", ts).
			Return(stream, nil)

		err := node.History(
			session,
			&common.Message{
				Identifier: "test_channel",
				History: common.HistoryRequest{
					Since: ts,
				},
			},
		)

		assert.Error(t, err, "Couldn't restore history")

		ack, err := session.conn.Read()
		require.NoError(t, err)

		assert.Equal(t, `{"type":"reject_history","identifier":"test_channel"}`, string(ack))
	})
}

func TestPresence(t *testing.T) {
	node := NewMockNode()

	controller := &mocks.Controller{}
	node.controller = controller

	broker := &mocks.Broker{}
	node.SetBroker(broker)

	broker.
		On("CommitSession", mock.Anything, mock.Anything).
		Return(nil)

	broker.
		On("Subscribe", mock.Anything).
		Return(func(name string) string { return name })

	broker.
		On("HandleBroadcast", mock.Anything).
		Return(nil).
		Run(func(args mock.Arguments) {
			msg := args.Get(0).(*common.StreamMessage)
			node.Broadcast(msg)
		})

	go node.hub.Run()
	defer node.hub.Shutdown()

	t.Run("join on subscribe", func(t *testing.T) {
		session := NewMockSession("24", node)

		node.hub.AddSession(session)
		defer node.hub.RemoveSession(session)

		controller.
			On("Subscribe", mock.Anything, "24", mock.Anything, "24", "test_channel").
			Return(&common.CommandResult{
				Status:        common.SUCCESS,
				Transmissions: []string{`{"type":"confirm","identifier":"test_channel"}`},
				Streams:       []string{"test_presence"},
				IState:        map[string]string{common.PRESENCE_STREAM_STATE: "test_presence"},
				Presence: &common.PresenceEvent{
					Type: common.PresenceJoinType,
					ID:   "user_24",
					Info: "J. Bond",
				},
			}, nil)

		broker.On(
			"PresenceAdd", "test_presence", "24", &common.PresenceEvent{Type: common.PresenceJoinType, ID: "user_24", Info: "J. Bond"},
		).Run(func(args mock.Arguments) {
			node.HandleJoin("test_presence", &common.PresenceEvent{
				Type: "join",
				ID:   "user_24",
				Info: "J. Bond",
			})
		}).Return(&common.PresenceEvent{
			Type: "join",
			ID:   "user_24",
			Info: "J. Bond",
		}, nil)

		_, err := node.Subscribe(session, &common.Message{Identifier: "test_channel"})
		require.NoError(t, err)

		assert.Equal(t, "test_presence", session.GetEnv().GetChannelStateField("test_channel", common.PRESENCE_STREAM_STATE))

		assertReceive(t, session, `{"type":"confirm","identifier":"test_channel"}`)

		assertReceive(t, session, `{"type":"presence","identifier":"test_channel","message":{"type":"join","id":"user_24","info":"J. Bond"}}`)
	})

	t.Run("join on perform", func(t *testing.T) {
		session := NewMockSession("24", node)

		node.hub.AddSession(session)
		defer node.hub.RemoveSession(session)

		session.subscriptions.AddChannel("subscribed_channel")

		controller.
			On("Perform", mock.Anything, "24", mock.Anything, "24", "subscribed_channel", `{"action":"follow"}`).
			Return(&common.CommandResult{
				Status:  common.SUCCESS,
				Streams: []string{"test_presence"},
				IState:  map[string]string{common.PRESENCE_STREAM_STATE: "test_presence"},
				Presence: &common.PresenceEvent{
					Type: common.PresenceJoinType,
					ID:   "user_24",
					Info: "J. Bond",
				},
			}, nil)

		broker.On(
			"PresenceAdd", "test_presence", "24", &common.PresenceEvent{Type: common.PresenceJoinType, ID: "user_24", Info: "J. Bond"},
		).Run(func(args mock.Arguments) {
			node.HandleJoin("test_presence", &common.PresenceEvent{
				Type: "join",
				ID:   "user_24",
				Info: "J. Bond",
			})
		}).Return(&common.PresenceEvent{
			Type: "join",
			ID:   "user_24",
			Info: "J. Bond",
		}, nil)

		_, err := node.Perform(session, &common.Message{Identifier: "subscribed_channel", Data: `{"action":"follow"}`})
		require.NoError(t, err)

		assert.Equal(t, "test_presence", session.GetEnv().GetChannelStateField("subscribed_channel", common.PRESENCE_STREAM_STATE))

		assertReceive(t, session, `{"type":"presence","identifier":"subscribed_channel","message":{"type":"join","id":"user_24","info":"J. Bond"}}`)
	})

	t.Run("no presence stream configured", func(t *testing.T) {
		session := NewMockSession("25", node)

		node.hub.AddSession(session)
		defer node.hub.RemoveSession(session)

		session.subscriptions.AddChannel("subscribed_channel")

		controller.
			On("Perform", mock.Anything, "25", mock.Anything, "25", "subscribed_channel", `{"action":"follow"}`).
			Return(&common.CommandResult{
				Status:  common.SUCCESS,
				Streams: []string{"test_presence"},
				Presence: &common.PresenceEvent{
					Type: common.PresenceJoinType,
					ID:   "user_25",
					Info: "Fantomas",
				},
			}, nil)

		broker.On(
			"PresenceAdd", mock.Anything, mock.Anything, mock.Anything,
		).Run(func(args mock.Arguments) {
			t.Error("PresenceAdd should not be called")
		})

		_, err := node.Perform(session, &common.Message{Identifier: "subscribed_channel", Data: `{"action":"follow"}`})
		require.NoError(t, err)

		assert.Equal(t, "", session.GetEnv().GetChannelStateField("subscribed_channel", common.PRESENCE_STREAM_STATE))

		_, err = session.conn.Read()
		assert.Error(t, err)
	})

	t.Run("leave on unsubscribe", func(t *testing.T) {
		session := NewMockSession("25", node)
		session2 := NewMockSession("251", node)

		node.hub.AddSession(session)
		defer node.hub.RemoveSession(session)

		node.hub.AddSession(session2)
		defer node.hub.RemoveSession(session2)

		// Register subscription and stream
		session.subscriptions.AddChannel("test_channel")
		node.hub.SubscribeSession(session, "test_presence", "test_channel")
		node.hub.SubscribeSession(session2, "test_presence", "test_channel")

		// Make sure presence stream is defined for the session
		state := map[string]string{common.PRESENCE_STREAM_STATE: "test_presence"}
		session.GetEnv().MergeChannelState("test_channel", &state)

		controller.
			On("Unsubscribe", mock.Anything, "25", mock.Anything, "25", "test_channel").
			Return(&common.CommandResult{
				Status: common.SUCCESS,
			}, nil)

		broker.On(
			"PresenceRemove", "test_presence", "25",
		).Run(func(args mock.Arguments) {
			node.HandleLeave("test_presence", &common.PresenceEvent{
				Type: "leave",
				ID:   "user_25",
			})
		}).Return(&common.PresenceEvent{
			Type: "leave",
			ID:   "user_25",
		}, nil)

		_, err := node.Unsubscribe(session, &common.Message{Identifier: "test_channel"})
		require.NoError(t, err)

		assert.Equal(t, "", session.GetEnv().GetChannelStateField("test_channel", common.PRESENCE_STREAM_STATE))

		assertReceive(t, session2, `{"type":"presence","identifier":"test_channel","message":{"type":"leave","id":"user_25"}}`)
	})
}

func TestRestoreSession(t *testing.T) {
	node := NewMockNode()

	broker := &mocks.Broker{}
	node.SetBroker(broker)

	go node.hub.Run()
	defer node.hub.Shutdown()

	prev_session := NewMockSession("114", node, WithKeepaliveIntervals(500*time.Millisecond, 500*time.Millisecond))
	prev_session.subscriptions.AddChannel("fruits_channel")
	prev_session.subscriptions.AddChannelStream("fruits_channel", "arancia")
	prev_session.subscriptions.AddChannelStream("fruits_channel", "limoni")
	prev_session.env.MergeConnectionState(&(map[string]string{"tenant_id": "71"}))
	prev_session.env.MergeChannelState("fruits_channel", &(map[string]string{"gardini": "ischia"}))

	cached, err := prev_session.ToCacheEntry()
	require.NoError(t, err)

	broker.
		On("RestoreSession", "114").
		Return(cached, nil)
	broker.
		On("CommitSession", mock.Anything, mock.Anything).
		Return(nil)
	broker.
		On("Subscribe", mock.Anything).
		Return(func(name string) string { return name })

	broker.
		On("MoveSession", "114").
		Return(true, nil)

	session := NewMockSession("214", node, WithKeepaliveIntervals(500*time.Millisecond, 500*time.Millisecond), WithPrevSID("114"+"--"+prev_session.restoreToken))

	t.Run("Successful restore via header", func(t *testing.T) {
		res, err := node.Authenticate(session)
		require.NoError(t, err)
		assert.Equal(t, common.SUCCESS, res.Status)

		broker.AssertCalled(t, "MoveSession", "114")

		assert.Contains(t, session.subscriptions.StreamsFor("fruits_channel"), "arancia")
		assert.Contains(t, session.subscriptions.StreamsFor("fruits_channel"), "limoni")

		assert.Equal(t, "71", session.env.GetConnectionStateField("tenant_id"))
		assert.Equal(t, "ischia", session.env.GetChannelStateField("fruits_channel", "gardini"))

		welcome, err := session.conn.Read()
		require.NoError(t, err)

		require.Equalf(
			t,
			`{"type":"welcome","sid":"214--`+session.restoreToken+`","restored":true,"restored_ids":["fruits_channel"]}`,
			string(welcome),
			"Sent message is invalid: %s", welcome,
		)

		node.hub.Broadcast("arancia", "delissimo")

		msg, err := session.conn.Read()
		require.NoError(t, err)

		require.Equalf(
			t,
			`{"identifier":"fruits_channel","message":"delissimo"}`,
			string(msg),
			"Sent message is invalid: %s", msg,
		)

		node.hub.Broadcast("limoni", "acido")

		msg, err = session.conn.Read()
		require.NoError(t, err)

		require.Equalf(
			t,
			`{"identifier":"fruits_channel","message":"acido"}`,
			string(msg),
			"Sent message is invalid: %s", msg,
		)
	})

	t.Run("Failed to restore", func(t *testing.T) {
		broker.
			On("RestoreSession", "114").
			Return(nil, nil)

		session = NewMockSession("154", node)

		res, err := node.Authenticate(session)
		require.NoError(t, err)
		assert.Equal(t, common.SUCCESS, res.Status)

		welcome, err := session.conn.Read()
		require.NoError(t, err)

		require.Equalf(
			t,
			"welcome",
			string(welcome),
			"Sent message is invalid: %s", welcome,
		)
	})
}

func TestRestoreSessionWithToken(t *testing.T) {
	node := NewMockNode()

	bconf := broker.NewConfig()
	br := broker.NewMemoryBroker(pubsub.NewLegacySubscriber(node), node, &bconf)
	node.SetBroker(br)
	require.NoError(t, br.Start(nil))
	defer br.Shutdown(context.Background()) // nolint:errcheck

	go node.hub.Run()
	defer node.hub.Shutdown()

	authenticate := func(sid string, opts ...SessionOption) (*Session, string) {
		opts = append(opts, WithKeepaliveIntervals(time.Minute, time.Minute))
		session := NewMockSessionWithEnv(sid, node, "/cable", &map[string]string{"id": "user-114"}, opts...)
		session.broker = br

		res, err := node.Authenticate(session)
		require.NoError(t, err)
		require.Equal(t, common.SUCCESS, res.Status)

		welcome, err := session.conn.Read()
		require.NoError(t, err)

		return session, string(welcome)
	}

	prev, _ := authenticate("114")

	for _, prevSid := range []string{"114", "114--wrong", "114--"} {
		_, welcome := authenticate("214", WithPrevSID(prevSid))
		assert.Equalf(t, "welcome", welcome, "Session must not be restored from %s: %s", prevSid, welcome)
	}

	// Failed attempts must not drop the cache
	restored, welcome := authenticate("314", WithPrevSID("114--"+prev.restoreToken))
	assert.Contains(t, welcome, `"restored":true`)

	_, welcome = authenticate("414", WithPrevSID("114--"+prev.restoreToken))
	assert.Equalf(t, "welcome", welcome, "Session must be restored only once: %s", welcome)

	// Restored session is cached with its own token
	_, welcome = authenticate("514", WithPrevSID("314--"+restored.restoreToken))
	assert.Contains(t, welcome, `"restored":true`)
}

func TestRestoreSessionDisconnectsMoved(t *testing.T) {
	node := NewMockNode()

	bconf := broker.NewConfig()
	br := broker.NewMemoryBroker(pubsub.NewLegacySubscriber(node), node, &bconf)
	node.SetBroker(br)
	require.NoError(t, br.Start(nil))
	defer br.Shutdown(context.Background()) // nolint:errcheck

	go node.hub.Run()
	defer node.hub.Shutdown()

	authenticate := func(sid string, opts ...SessionOption) (*Session, string) {
		opts = append(opts, WithKeepaliveIntervals(time.Minute, time.Minute))
		session := NewMockSessionWithEnv(sid, node, "/cable", &map[string]string{"id": "user-114"}, opts...)
		session.broker = br

		res, err := node.Authenticate(session)
		require.NoError(t, err)
		require.Equal(t, common.SUCCESS, res.Status)

		welcome, err := session.conn.Read()
		require.NoError(t, err)

		return session, string(welcome)
	}

	// skip is the number of messages sent to the session before the disconnect one
	assertMovedDisconnect := func(t *testing.T, s *Session, skip int) {
		msgs, err := readMessages(s.conn, skip+1)
		require.NoError(t, err)

		assert.Equal(t, `{"type":"disconnect","reason":"session_moved","reconnect":true}`, msgs[skip])
		assert.True(t, s.IsClosed())
		assert.True(t, s.moved.Load())
	}

	t.Run("Disconnected on commit", func(t *testing.T) {
		prev, _ := authenticate("114")
		restored, welcome := authenticate("214", WithPrevSID("114--"+prev.restoreToken))
		require.Contains(t, welcome, `"restored":true`)

		_, err := node.Subscribe(prev, &common.Message{Identifier: "test_channel"})
		require.NoError(t, err)

		assertMovedDisconnect(t, prev, 1)

		// The previous session must not make its token usable again
		_, welcome = authenticate("314", WithPrevSID("114--"+prev.restoreToken))
		assert.Equalf(t, "welcome", welcome, "Session must be restored only once: %s", welcome)

		_, welcome = authenticate("414", WithPrevSID("214--"+restored.restoreToken))
		assert.Contains(t, welcome, `"restored":true`)
	})

	t.Run("Disconnected on touch", func(t *testing.T) {
		prev, _ := authenticate("115")
		_, welcome := authenticate("215", WithPrevSID("115--"+prev.restoreToken))
		require.Contains(t, welcome, `"restored":true`)

		prev.handleTimerEvent(timerEventExpire)

		assertMovedDisconnect(t, prev, 0)
	})
}

func TestAuthenticateSignsWelcome(t *testing.T) {
	node := NewMockNode()

	controller := &mocks.Controller{}
	node.controller = controller

	bconf := broker.NewConfig()
	br := broker.NewMemoryBroker(pubsub.NewLegacySubscriber(node), node, &bconf)
	node.SetBroker(br)
	require.NoError(t, br.Start(nil))
	defer br.Shutdown(context.Background()) // nolint:errcheck

	go node.hub.Run()
	defer node.hub.Shutdown()

	authenticate := func(sid string, reads int, opts ...SessionOption) (*Session, *common.ConnectResult, []string) {
		res := &common.ConnectResult{
			Identifier:    "user-114",
			Status:        common.SUCCESS,
			Transmissions: []string{`{"type":"welcome","sid":"` + sid + `"}`, `{"message":"` + sid + `"}`},
		}

		controller.On("Authenticate", mock.Anything, sid, mock.Anything).Return(res, nil)

		session := NewMockSession(sid, node, opts...)
		session.broker = br

		_, err := node.Authenticate(session)
		require.NoError(t, err)

		received := []string{}

		for range reads {
			msg, err := session.conn.Read()
			require.NoError(t, err)
			received = append(received, string(msg))
		}

		return session, res, received
	}

	t.Run("resumable session", func(t *testing.T) {
		session, res, received := authenticate("114", 2, WithKeepaliveIntervals(time.Minute, 0))
		signed := "114--" + session.restoreToken

		assert.Equal(t, []string{`{"type":"welcome","sid":"` + signed + `"}`, `{"message":"114"}`}, received)
		assert.Equal(t, `{"type":"welcome","sid":"114"}`, res.Transmissions[0], "Controller result must not be modified")

		// The client restores using the session ID from the welcome message
		_, _, received = authenticate("214", 1, WithKeepaliveIntervals(time.Minute, 0), WithPrevSID(signed))
		assert.Contains(t, received[0], `"restored":true`)
	})

	t.Run("non-resumable session", func(t *testing.T) {
		_, _, received := authenticate("314", 2)

		assert.Equal(t, []string{`{"type":"welcome","sid":"314"}`, `{"message":"314"}`}, received)
	})
}

func TestRestoreSessionAfterRemoteDisconnect(t *testing.T) {
	t.Run("active", func(t *testing.T) { testRemoteDisconnectRestore(t, false) })
	t.Run("already disconnected", func(t *testing.T) { testRemoteDisconnectRestore(t, true) })
}

func testRemoteDisconnectRestore(t *testing.T, disconnected bool) {
	node := NewMockNode()

	bconf := broker.NewConfig()
	br := broker.NewMemoryBroker(pubsub.NewLegacySubscriber(node), node, &bconf)
	node.SetBroker(br)
	require.NoError(t, br.Start(nil))
	defer br.Shutdown(context.Background()) // nolint:errcheck

	go node.hub.Run()
	defer node.hub.Shutdown()

	prev := NewMockSessionWithEnv("114", node, "/cable", &map[string]string{"id": "user-114"}, WithKeepaliveIntervals(time.Minute, time.Minute))
	prev.broker = br

	res, err := node.Authenticate(prev)
	require.NoError(t, err)
	require.Equal(t, common.SUCCESS, res.Status)

	if disconnected {
		prev.Disconnect("network lost", ws.CloseGoingAway)
		require.Zero(t, node.hub.Size())
		require.Zero(t, node.hub.UniqSize())
	}

	cached, err := br.RestoreSession("114")
	require.NoError(t, err)
	require.NotNil(t, cached)

	node.RemoteDisconnect(&common.RemoteDisconnectMessage{Identifier: "user-114", Reconnect: true})

	require.Eventually(t, func() bool {
		entry, restoreErr := br.RestoreSession("114")
		return prev.IsClosed() && restoreErr == nil && entry == nil
	}, 2*time.Second, 10*time.Millisecond)

	if disconnected {
		require.ErrorIs(t, br.CommitSession("114", prev), broker.ErrSessionMoved)
	}

	session := NewMockSessionWithEnv("214", node, "/cable", &map[string]string{"id": "user-114"}, WithKeepaliveIntervals(time.Minute, time.Minute), WithPrevSID("114--"+prev.restoreToken))
	session.broker = br

	res, err = node.Authenticate(session)
	require.NoError(t, err)
	assert.Equal(t, common.SUCCESS, res.Status)

	welcome, err := session.conn.Read()
	require.NoError(t, err)

	assert.Equalf(t, "welcome", string(welcome), "Session must not be restored after remote disconnect: %s", welcome)
}

func TestBroadcasting(t *testing.T) {
	node := NewMockNode()

	go node.hub.Run()
	defer node.hub.Shutdown()

	session := NewMockSession("14", node)
	session2 := NewMockSession("15", node)

	node.hub.AddSession(session)
	node.hub.SubscribeSession(session, "test", "test_channel")
	node.hub.SubscribeSession(session, "staind_2023", "music_channel")

	node.hub.AddSession(session2)
	node.hub.SubscribeSession(session2, "test", "test_channel")
	node.hub.SubscribeSession(session2, "staind_2023", "music_channel")

	node.broker.Subscribe("test")
	node.broker.Subscribe("staind_2023")

	t.Run("HandlePubSub", func(t *testing.T) {
		node.HandlePubSub([]byte(`{"stream":"test","data":"\"abc123\""}`))

		expected := `{"identifier":"test_channel","message":"abc123"}`

		msg, err := session.conn.Read()
		assert.Nil(t, err)
		assert.Equalf(t, expected, string(msg), "Expected to receive %s but got %s", expected, string(msg))

		msg2, err := session2.conn.Read()
		assert.Nil(t, err)
		assert.Equalf(t, expected, string(msg2), "Expected to receive %s but got %s", expected, string(msg2))
	})

	t.Run("HandlePubSub_Batch", func(t *testing.T) {
		node.HandlePubSub([]byte(`[{"stream":"test","data":"\"follow me\""},{"stream":"untest","data":"\"missing\""},{"stream":"staind_2023","data":"{\"num\":7,\"title\":\"The Fray\"}"}]`))

		first := `{"identifier":"test_channel","message":"follow me"}`
		second := `{"identifier":"music_channel","message":{"num":7,"title":"The Fray"}}`

		msgs, err := readMessages(session.conn, 2)
		assert.Nil(t, err)
		assert.Contains(t, msgs, first)
		assert.Contains(t, msgs, second)

		msgs2, err := readMessages(session2.conn, 2)
		assert.Nil(t, err)
		assert.Contains(t, msgs2, first)
		assert.Contains(t, msgs2, second)
	})

	t.Run("HandleBroadcast", func(t *testing.T) {
		node.HandleBroadcast([]byte(`{"stream":"staind_2023","data":"{\"num\":5,\"title\":\"Out of time\"}"}`)) // nolint:errcheck

		expected := `{"identifier":"music_channel","message":{"num":5,"title":"Out of time"}}`

		msg, err := session.conn.Read()
		assert.Nil(t, err)
		assert.Equalf(t, expected, string(msg), "Expected to receive %s but got %s", expected, string(msg))

		msg2, err := session2.conn.Read()
		assert.Nil(t, err)
		assert.Equalf(t, expected, string(msg2), "Expected to receive %s but got %s", expected, string(msg2))
	})

	t.Run("HandleBroadcast_Batch", func(t *testing.T) {
		node.HandleBroadcast([]byte(`[{"stream":"staind_2023","data":"{\"num\":9,\"title\":\"Hate me too\"}"},{"stream":"untest","data":"\"missing\""},{"stream":"staind_2023","data":"{\"num\":10,\"title\":\"Confessions of Fallen\"}"}]`)) // nolint:errcheck

		first := `{"identifier":"music_channel","message":{"num":9,"title":"Hate me too"}}`
		second := `{"identifier":"music_channel","message":{"num":10,"title":"Confessions of Fallen"}}`

		msgs, err := readMessages(session.conn, 2)
		assert.Nil(t, err)
		assert.Contains(t, msgs, first)
		assert.Contains(t, msgs, second)

		msgs2, err := readMessages(session2.conn, 2)
		assert.Nil(t, err)
		assert.Contains(t, msgs2, first)
		assert.Contains(t, msgs2, second)
	})
}

func TestHandlePubSubWithCommand(t *testing.T) {
	node := NewMockNode()

	go node.hub.Run()
	defer node.hub.Shutdown()

	session := NewMockSession("14", node)
	node.hub.AddSession(session)

	node.HandlePubSub([]byte("{\"command\":\"disconnect\",\"payload\":{\"identifier\":\"14\",\"reconnect\":false}}"))

	expected := string(toJSON(common.NewDisconnectMessage("remote", false)))

	msg, err := session.conn.Read()
	assert.Nil(t, err)
	assert.Equalf(t, expected, string(msg), "Expected to receive %s but got %s", expected, string(msg))
	assert.True(t, session.IsClosed())
}

func TestLookupSession(t *testing.T) {
	node := NewMockNode()

	go node.hub.Run()
	defer node.hub.Shutdown()

	assert.Nil(t, node.LookupSession("{\"foo\":\"bar\"}"))

	session := NewMockSession("14", node)
	session.SetIdentifiers("{\"foo\":\"bar\"}")
	node.hub.AddSession(session)

	assert.Equal(t, session, node.LookupSession("{\"foo\":\"bar\"}"))
}

func toJSON(msg encoders.EncodedMessage) []byte {
	b, err := json.Marshal(&msg)
	if err != nil {
		panic("Failed to build JSON 😲")
	}

	return b
}

func subscribeSessionToStream(s *Session, n *Node, identifier string, stream string) func() {
	n.hub.AddSession(s)

	s.subscriptions.AddChannel(identifier)
	s.subscriptions.AddChannelStream(identifier, stream)
	n.hub.SubscribeSession(s, stream, identifier)
	n.broker.Subscribe(stream)

	return func() {
		n.hub.RemoveSession(s)
	}
}

func readMessages(conn Connection, count int) ([]string, error) {
	var messages []string

	for i := 0; i < count; i++ {
		msg, err := conn.Read()
		if err != nil {
			if len(messages) > 0 {
				return messages, errorx.Decorate(err, "received only %d messsages", len(messages))
			}
			return nil, err
		}

		messages = append(messages, string(msg))
	}

	return messages, nil
}

func TestUnsubscribeReleasesBrokerStreams(t *testing.T) {
	node := NewMockNode()
	broker := &mocks.Broker{}
	node.SetBroker(broker)
	session := NewMockSession("14", node)

	node.hub.AddSession(session)
	defer node.hub.RemoveSession(session)

	go node.hub.Run()
	defer node.hub.Shutdown()

	session.subscriptions.AddChannel("test_channel")
	session.subscriptions.AddChannelStream("test_channel", "streamo")
	node.hub.SubscribeSession(session, "streamo", "test_channel")

	broker.On("Unsubscribe", "streamo").Return("streamo")

	_, err := node.Unsubscribe(session, &common.Message{Identifier: "test_channel"})
	require.NoError(t, err)

	broker.AssertCalled(t, "Unsubscribe", "streamo")
	assert.False(t, session.subscriptions.HasChannel("test_channel"))
}
