package broker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/anycable/anycable-go/common"
)

var errMissingPresence = errors.New("presence event is missing")

// ErrSessionMoved is returned when trying to update a session that has been moved (restored by another session)
var ErrSessionMoved = errors.New("session moved")

// Broadcaster is responsible for fanning-out messages to the stream clients
// and other nodes
type Broadcaster interface {
	Broadcast(msg *common.StreamMessage)
	BroadcastCommand(msg *common.RemoteCommandMessage)
	Subscribe(stream string)
	Unsubscribe(stream string)
}

// Cacheable is an interface which a session object must implement
// to be stored in cache.
// We use interface and not require a string cache entry to be passed to avoid
// unnecessary dumping when broker doesn't support storing sessions.
type Cacheable interface {
	ToCacheEntry() ([]byte, error)
}

// Broker is responsible for:
// - Managing streams history.
// - Managing presence information.
// - Keeping client states for recovery.
// - Distributing broadcasts across nodes.
//
//go:generate mockery --name Broker --output "../mocks" --outpkg mocks
type Broker interface {
	Start(done chan (error)) error
	Shutdown(ctx context.Context) error

	Announce() string

	HandleBroadcast(msg *common.StreamMessage) error
	HandleCommand(msg *common.RemoteCommandMessage) error

	// Registers the stream and returns its (short) unique identifier
	Subscribe(stream string) string
	// (Maybe) unregisters the stream and return its unique identifier
	Unsubscribe(stream string) string
	// Retrieves stream messages from history from the specified offset within the specified epoch
	HistoryFrom(stream string, epoch string, offset uint64) ([]common.StreamMessage, error)
	// Retrieves stream messages from history from the specified timestamp
	HistorySince(stream string, ts int64) ([]common.StreamMessage, error)

	// Saves session's state in cache. Returns ErrSessionMoved if the session has been moved
	CommitSession(sid string, session Cacheable) error
	// Fetches session's state from cache (by session id); moved sessions are not returned
	RestoreSession(from string) ([]byte, error)
	// Marks session's state as moved: its data is dropped and further commits are rejected.
	// Returns true only if the session has been moved by this call
	MoveSession(sid string) (bool, error)
	// Prevent session cache from expiration. Returns ErrSessionMoved if the session has been moved
	TouchSession(sid string) error
	// Removes session's state from cache
	DeleteSession(sid string) error

	SupportsPresence() bool

	// Adds a new presence record for the stream. Returns the join event only for the first
	// session with this presence ID.
	PresenceAdd(stream string, sid string, event *common.PresenceEvent) (*common.PresenceEvent, error)

	// Removes a presence record for the stream. Returns true if that was the last
	// record for the presence ID (pid).
	PresenceRemove(stream string, sid string) (*common.PresenceEvent, error)

	// Retrieves presence information for the stream (counts, records, etc. depending on the options)
	PresenceInfo(stream string, opts ...PresenceInfoOption) (*common.PresenceInfo, error)

	// Marks presence record as still alive
	TouchPresence(sid string) error

	// Peak returns the current stream position or nil if no stream found
	Peak(stream string) (*common.StreamMessage, error)
}

// LocalBroker is a single-node broker that can used to store streams data locally
type LocalBroker interface {
	Start(done chan (error)) error
	Shutdown(ctx context.Context) error
	SetEpoch(epoch string)
	GetEpoch() string
	HistoryFrom(stream string, epoch string, offset uint64) ([]common.StreamMessage, error)
	HistorySince(stream string, ts int64) ([]common.StreamMessage, error)
	Store(stream string, msg []byte, seq uint64, ts time.Time) (uint64, error)
}

type StreamsTracker struct {
	store map[string]uint64

	mu sync.Mutex
}

func NewStreamsTracker() *StreamsTracker {
	return &StreamsTracker{store: make(map[string]uint64)}
}

func (s *StreamsTracker) Add(name string, onNew func()) (isNew bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.store[name]; ok {
		s.store[name]++
		return false
	}

	s.store[name] = 1
	onNew()

	return true
}

func (s *StreamsTracker) Has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, ok := s.store[name]

	return ok
}

func (s *StreamsTracker) Remove(name string, onLast func()) (isLast bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	count, ok := s.store[name]
	if !ok {
		return false
	}

	if count > 1 {
		s.store[name]--
		return false
	}

	delete(s.store, name)
	onLast()

	return true
}

// LegacyBroker preserves the v1 behaviour while implementing the Broker APIs.
// Thus, we can use it without breaking the older behaviour
type LegacyBroker struct {
	broadcaster Broadcaster
	tracker     *StreamsTracker
}

var _ Broker = (*LegacyBroker)(nil)

func NewLegacyBroker(broadcaster Broadcaster) *LegacyBroker {
	return &LegacyBroker{
		broadcaster: broadcaster,
		tracker:     NewStreamsTracker(),
	}
}

func (LegacyBroker) Start(done chan (error)) error {
	return nil
}

func (LegacyBroker) Shutdown(ctx context.Context) error {
	return nil
}

func (LegacyBroker) Announce() string {
	return "Using no-op (legacy) broker"
}

func (b *LegacyBroker) HandleBroadcast(msg *common.StreamMessage) error {
	b.broadcaster.Broadcast(msg)

	return nil
}

func (b *LegacyBroker) HandleCommand(msg *common.RemoteCommandMessage) error {
	b.broadcaster.BroadcastCommand(msg)
	return nil
}

// Registring streams (for granular pub/sub)
func (b *LegacyBroker) Subscribe(stream string) string {
	b.tracker.Add(stream, func() {
		b.broadcaster.Subscribe(stream)
	})

	return stream
}

func (b *LegacyBroker) Unsubscribe(stream string) string {
	b.tracker.Remove(stream, func() {
		b.broadcaster.Unsubscribe(stream)
	})

	return stream
}

func (LegacyBroker) HistoryFrom(stream string, epoch string, offset uint64) ([]common.StreamMessage, error) {
	return nil, errors.New("history not supported")
}

func (LegacyBroker) HistorySince(stream string, ts int64) ([]common.StreamMessage, error) {
	return nil, errors.New("history not supported")
}

func (LegacyBroker) Peak(stream string) (*common.StreamMessage, error) {
	return nil, errors.New("history not supported")
}

func (LegacyBroker) CommitSession(sid string, session Cacheable) error {
	return nil
}

func (LegacyBroker) RestoreSession(from string) ([]byte, error) {
	return nil, nil
}

func (LegacyBroker) MoveSession(sid string) (bool, error) {
	return false, nil
}

func (LegacyBroker) TouchSession(sid string) error {
	return nil
}

func (LegacyBroker) DeleteSession(sid string) error {
	return nil
}

func (LegacyBroker) SupportsPresence() bool {
	return false
}

func (LegacyBroker) PresenceAdd(stream string, sid string, event *common.PresenceEvent) (*common.PresenceEvent, error) {
	return nil, errors.New("presence not supported")
}

func (LegacyBroker) PresenceRemove(stream string, sid string) (*common.PresenceEvent, error) {
	return nil, errors.New("presence not supported")
}

func (LegacyBroker) PresenceInfo(stream string, opts ...PresenceInfoOption) (*common.PresenceInfo, error) {
	return nil, errors.New("presence not supported")
}

func (LegacyBroker) TouchPresence(sid string) error {
	return nil
}
