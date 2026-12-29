package broker

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anycable/anycable-go/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMemory_Expire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := NewConfig()
		config.HistoryTTL = 1

		broker := NewMemoryBroker(nil, nil, &config)

		start := time.Now().Unix() - 10

		broker.add("test", "a")
		broker.add("test", "b")

		time.Sleep(2 * time.Second)

		broker.add("test", "c")
		broker.add("test", "d")

		broker.expire()

		history, err := broker.HistorySince("test", start)
		require.NoError(t, err)

		assert.Len(t, history, 2)
		assert.EqualValues(t, 3, history[0].Offset)
		assert.Equal(t, "c", history[0].Data)
		assert.EqualValues(t, 4, history[1].Offset)
		assert.Equal(t, "d", history[1].Data)

		time.Sleep(2 * time.Second)

		broker.expire()

		history, err = broker.HistorySince("test", start)
		require.NoError(t, err)
		assert.Empty(t, history)
	})
}

// A new memstream has no deadline until its first entry;
// expire must not delete it between Memory.add creating it and adding the entry.
func TestMemory_ExpireRacesWithAdd(t *testing.T) {
	config := NewConfig()

	broker := NewMemoryBroker(nil, nil, &config)

	done := make(chan struct{})
	expired := make(chan struct{})

	go func() {
		defer close(expired)

		for {
			select {
			case <-done:
				return
			default:
				broker.expire()
			}
		}
	}()

	for i := range 10000 {
		stream := fmt.Sprintf("stream_%d", i)

		offset := broker.add(stream, "a")
		require.EqualValues(t, 1, offset)

		peak, err := broker.Peak(stream)
		require.NoError(t, err)
		require.NotNil(t, peak, "entry is lost for %s", stream)
		require.EqualValues(t, 1, peak.Offset)
	}

	close(done)
	<-expired
}

func TestMemory_Limit(t *testing.T) {
	config := NewConfig()
	config.HistoryLimit = 2

	broker := NewMemoryBroker(nil, nil, &config)

	start := time.Now().Unix() - 10

	broker.add("test", "a")
	broker.add("test", "b")
	broker.add("test", "c")

	history, err := broker.HistorySince("test", start)
	require.NoError(t, err)

	assert.Len(t, history, 2)
	assert.EqualValues(t, 3, history[1].Offset)
	assert.Equal(t, "c", history[1].Data)
}

func TestMemory_FromOffset(t *testing.T) {
	config := NewConfig()

	broker := NewMemoryBroker(nil, nil, &config)

	broker.add("test", "a")
	broker.add("test", "b")
	broker.add("test", "c")
	broker.add("test", "d")
	broker.add("test", "e")

	t.Run("With current epoch", func(t *testing.T) {
		history, err := broker.HistoryFrom("test", broker.epoch, 2)
		require.NoError(t, err)

		assert.Len(t, history, 3)
		assert.EqualValues(t, 3, history[0].Offset)
		assert.Equal(t, "c", history[0].Data)
		assert.EqualValues(t, 4, history[1].Offset)
		assert.Equal(t, "d", history[1].Data)
		assert.EqualValues(t, 5, history[2].Offset)
		assert.Equal(t, "e", history[2].Data)
	})

	t.Run("With unknown epoch", func(t *testing.T) {
		history, err := broker.HistoryFrom("test", "unknown", 2)
		require.Error(t, err)
		require.Nil(t, history)
	})
}

func TestMemory_Store(t *testing.T) {
	config := NewConfig()

	broker := NewMemoryBroker(nil, nil, &config)
	broker.SetEpoch("2023")

	ts := time.Now()

	offset, err := broker.Store("test", []byte("a"), 10, ts)
	require.NoError(t, err)
	assert.EqualValues(t, 10, offset)

	_, err = broker.Store("test", []byte("b"), 11, ts)
	require.NoError(t, err)

	_, err = broker.Store("tes2", []byte("c"), 1, ts)
	require.NoError(t, err)

	history, err := broker.HistoryFrom("test", broker.epoch, 10)
	require.NoError(t, err)
	assert.Len(t, history, 1)
	assert.EqualValues(t, 11, history[0].Offset)

	_, err = broker.Store("test", []byte("c"), 3, ts)
	assert.Error(t, err)
}

func TestMemory_Peak(t *testing.T) {

}

func TestMemstream_filterByOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ms := &memstream{
			ttl:   1,
			limit: 5,
		}

		ms.add("test1")
		ms.add("test2")

		// Should return error if offset is out of range
		err := ms.filterByOffset(10, func(e *entry) {})
		require.Error(t, err)

		err = ms.filterByOffset(1, func(e *entry) {
			assert.Equal(t, "test2", e.data)
		})
		require.NoError(t, err)

		time.Sleep(2 * time.Second)

		ms.expire()

		err = ms.filterByOffset(1, func(e *entry) {
			assert.Failf(t, "entry should be expired", "entry: %v", e)
		})
		require.Error(t, err)
	})
}

func TestMemory_RestoreSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := NewConfig()
		config.SessionsTTL = 1

		broker := NewMemoryBroker(nil, nil, &config)

		require.NoError(t, broker.CommitSession("123", &TestCacheable{"cache-me"}))

		data, err := broker.RestoreSession("123")
		require.NoError(t, err)
		assert.Equal(t, []byte("cache-me"), data)

		time.Sleep(500 * time.Millisecond)
		broker.expire()

		require.NoError(t, broker.TouchSession("123"))
		time.Sleep(500 * time.Millisecond)
		broker.expire()

		data, err = broker.RestoreSession("123")
		require.NoError(t, err)
		assert.Equal(t, []byte("cache-me"), data)

		time.Sleep(1 * time.Second)
		broker.expire()

		data, err = broker.RestoreSession("123")
		require.NoError(t, err)
		assert.Nil(t, data)
	})
}

func TestMemory_MoveSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := NewConfig()
		config.SessionsTTL = 1

		broker := NewMemoryBroker(nil, nil, &config)

		require.NoError(t, broker.CommitSession("123", &TestCacheable{"cache-me"}))

		moved, err := broker.MoveSession("123")
		require.NoError(t, err)
		assert.True(t, moved)

		moved, err = broker.MoveSession("123")
		require.NoError(t, err)
		assert.False(t, moved, "only moved once")

		moved, err = broker.MoveSession("unknown")
		require.NoError(t, err)
		assert.False(t, moved)

		data, err := broker.RestoreSession("123")
		require.NoError(t, err)
		assert.Nil(t, data)

		assert.ErrorIs(t, broker.CommitSession("123", &TestCacheable{"resurrect-me"}), ErrSessionMoved)

		data, err = broker.RestoreSession("123")
		require.NoError(t, err)
		assert.Nil(t, data)

		// Touch keeps the moved entry alive
		time.Sleep(500 * time.Millisecond)
		broker.expire()

		assert.ErrorIs(t, broker.TouchSession("123"), ErrSessionMoved)

		time.Sleep(700 * time.Millisecond)
		broker.expire()

		assert.ErrorIs(t, broker.CommitSession("123", &TestCacheable{"resurrect-me"}), ErrSessionMoved)

		// Expiration
		time.Sleep(1100 * time.Millisecond)
		broker.expire()

		require.NoError(t, broker.CommitSession("123", &TestCacheable{"new-me"}))

		data, err = broker.RestoreSession("123")
		require.NoError(t, err)
		assert.Equal(t, []byte("new-me"), data)
	})
}

func TestMemory_DeleteSession(t *testing.T) {
	config := NewConfig()
	broker := NewMemoryBroker(nil, nil, &config)

	require.NoError(t, broker.CommitSession("123", &TestCacheable{"cache-me"}))
	require.NoError(t, broker.CommitSession("456", &TestCacheable{"keep-me"}))

	require.NoError(t, broker.DeleteSession("123"))
	require.NoError(t, broker.DeleteSession("unknown"))

	data, err := broker.RestoreSession("123")
	require.NoError(t, err)
	assert.Nil(t, data)

	data, err = broker.RestoreSession("456")
	require.NoError(t, err)
	assert.Equal(t, []byte("keep-me"), data)

	assert.Equal(t, 1, broker.expireSessions.Len())
}

func TestMemory_Presence(t *testing.T) {
	config := NewConfig()

	presenter := &MockPresenter{}

	presenter.On("HandleJoin", mock.Anything, mock.Anything)
	presenter.On("HandleLeave", mock.Anything, mock.Anything)

	broker := NewMemoryBroker(nil, presenter, &config)

	meta := &common.StreamMessageMetadata{ExcludeSocket: "s1"}
	ev, err := broker.PresenceAdd("a", "s1", &common.PresenceEvent{ID: "user_1", Info: map[string]interface{}{"name": "John"}, Meta: meta})
	require.NoError(t, err)

	presenter.AssertCalled(t, "HandleJoin", "a", &common.PresenceEvent{
		Meta: meta,
		Type: common.PresenceJoinType,
		ID:   "user_1",
		Info: map[string]interface{}{"name": "John"},
	})

	assert.Equal(t, meta, ev.Meta)
	stored, err := broker.PresenceInfo("a")
	require.NoError(t, err)
	require.Len(t, stored.Records, 1)
	assert.Nil(t, stored.Records[0].Meta)

	assert.Equal(t, "user_1", ev.ID)
	assert.Equal(t, "join", ev.Type)
	assert.Equal(t, map[string]interface{}{"name": "John"}, ev.Info)

	// Adding presence for the same session with different ID is illegal
	ev, err = broker.PresenceAdd("a", "s1", &common.PresenceEvent{ID: "user_2", Info: map[string]interface{}{"name": "Boo"}})
	require.Error(t, err)
	assert.Nil(t, ev)

	ev, err = broker.PresenceAdd("a", "s2", &common.PresenceEvent{ID: "user_1", Info: map[string]interface{}{"name": "Jack"}})
	require.NoError(t, err)
	assert.Nil(t, ev)

	// No new presence event has been triggered
	presenter.AssertNumberOfCalls(t, "HandleJoin", 1)

	ev, err = broker.PresenceAdd("a", "s3", &common.PresenceEvent{ID: "user_2", Info: map[string]interface{}{"name": "Alice"}})
	require.NoError(t, err)
	assert.Equal(t, "user_2", ev.ID)

	presenter.AssertNumberOfCalls(t, "HandleJoin", 2)

	ev, err = broker.PresenceAdd("b", "s3", &common.PresenceEvent{ID: "user_2", Info: map[string]interface{}{"name": "Alice"}})
	require.NoError(t, err)
	assert.Equal(t, "user_2", ev.ID)

	// Different stream -> new event
	presenter.AssertNumberOfCalls(t, "HandleJoin", 3)

	presenter.AssertCalled(t, "HandleJoin", "b", &common.PresenceEvent{
		Type: common.PresenceJoinType,
		ID:   "user_2",
		Info: map[string]interface{}{"name": "Alice"},
	})

	info, err := broker.PresenceInfo("a")
	require.NoError(t, err)

	assert.Equal(t, 2, info.Total)
	assert.Equal(t, 2, len(info.Records))

	// Make sure the latest info is returned
	assert.Truef(t, slices.ContainsFunc(info.Records, func(r *common.PresenceEvent) bool {
		return r.ID == "user_1" && (r.Info.(map[string]interface{})["name"] == "Jack")
	}), "presence user with user_id and name:Jack not found: %s", info.Records)

	// Now let's check that leave works
	ev, err = broker.PresenceRemove("a", "s1")
	require.NoError(t, err)
	assert.Nil(t, ev)

	presenter.AssertNumberOfCalls(t, "HandleLeave", 0)

	info, err = broker.PresenceInfo("a")
	require.NoError(t, err)

	assert.Equal(t, 2, info.Total)

	ev, err = broker.PresenceRemove("a", "s2")
	require.NoError(t, err)
	assert.Equal(t, "user_1", ev.ID)

	presenter.AssertNumberOfCalls(t, "HandleLeave", 1)
	presenter.AssertCalled(t, "HandleLeave", "a", &common.PresenceEvent{
		Type: common.PresenceLeaveType,
		ID:   "user_1",
	})

	info, err = broker.PresenceInfo("a")
	require.NoError(t, err)

	assert.Equal(t, 1, info.Total)
}

func TestMemory_expirePresence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := NewConfig()
		config.PresenceTTL = 1

		broker := NewMemoryBroker(nil, nil, &config)

		broker.PresenceAdd("a", "s1", &common.PresenceEvent{ID: "user_1", Info: "john"}) // nolint: errcheck
		broker.PresenceAdd("a", "s2", &common.PresenceEvent{ID: "user_2", Info: "kate"}) // nolint: errcheck

		info, err := broker.PresenceInfo("a")
		require.NoError(t, err)

		assert.Equal(t, 2, info.Total)

		time.Sleep(500 * time.Millisecond)
		broker.TouchPresence("s1") // nolint: errcheck

		time.Sleep(500 * time.Millisecond)
		broker.TouchPresence("s1") // nolint: errcheck

		time.Sleep(500 * time.Millisecond)
		broker.TouchPresence("s1") // nolint: errcheck

		time.Sleep(500 * time.Millisecond)
		broker.expire()

		info, err = broker.PresenceInfo("a")
		require.NoError(t, err)

		assert.Equal(t, 1, info.Total)
		assert.Equal(t, "user_1", info.Records[0].ID)

		time.Sleep(1000 * time.Millisecond)

		broker.PresenceAdd("a", "s3", &common.PresenceEvent{ID: "user_1", Info: "jack"}) // nolint: errcheck

		broker.expire()

		info, err = broker.PresenceInfo("a")
		require.NoError(t, err)

		assert.Equal(t, 1, info.Total)
		assert.Equal(t, "user_1", info.Records[0].ID)
		assert.Equal(t, "jack", info.Records[0].Info)
	})
}
