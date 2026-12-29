package redis

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anycable/anycable-go/utils"

	nanoid "github.com/matoous/go-nanoid"
	"github.com/redis/rueidis"
)

type StreamHandler = func(map[string]string) error

// Streamer represents a generic Redis stream consumer
// with auto-reconnect and ack logic
type Streamer struct {
	handler StreamHandler
	config  *RedisConfig

	stream   string
	group    string
	block_ms int64

	// Unique consumer identifier
	consumerName string

	client        rueidis.Client
	clientOptions *rueidis.ClientOption
	clientMu      sync.RWMutex

	reconnectAttempt int

	cancel       context.CancelFunc
	shutdownOnce sync.Once
	finishedCh   chan struct{}
	readyCh      chan struct{}
	readyOnce    sync.Once

	log *slog.Logger
}

type StreamerOption func(*Streamer)

func StreamerWithBlockMS(ms int64) StreamerOption {
	return func(s *Streamer) {
		s.block_ms = ms
	}
}

func StreamerWithConsumerName(name string) StreamerOption {
	return func(s *Streamer) {
		s.consumerName = name
	}
}

func StreamerWithHandler(h StreamHandler) StreamerOption {
	return func(s *Streamer) {
		s.handler = h
	}
}

// NewStreamer builds a new Streamer
func NewStreamer(stream string, group string, config *RedisConfig, l *slog.Logger, opts ...StreamerOption) *Streamer {
	name, _ := nanoid.Nanoid(6)

	s := &Streamer{
		config:       config,
		consumerName: name,
		stream:       stream,
		group:        group,
		log:          l,
		block_ms:     2000,
		finishedCh:   make(chan struct{}),
		readyCh:      make(chan struct{}),
		handler:      func(map[string]string) (err error) { return },
	}

	for _, opt := range opts {
		opt(s)
	}

	return s
}

type errorChannelKey struct{}

// WithErrorChannel returns a context that routes terminal streamer errors to done.
func WithErrorChannel(ctx context.Context, done chan<- error) context.Context {
	return context.WithValue(ctx, errorChannelKey{}, done)
}

// Start consumes the stream until ctx is canceled, Shutdown is called, or retries run out.
func (s *Streamer) Start(ctx context.Context) error {
	options, err := s.config.ToRueidisOptions()

	if err != nil {
		return err
	}

	s.clientOptions = options
	ctx, s.cancel = context.WithCancel(ctx)

	go s.runReader(ctx)

	return nil
}

func (s *Streamer) Shutdown(ctx context.Context) error {
	if s.cancel == nil {
		return nil
	}

	s.shutdownOnce.Do(func() {
		s.log.Debug("shutting down Redis streamer")
		s.cancel()
		<-s.finishedCh

		s.clientMu.RLock()
		defer s.clientMu.RUnlock()
		if s.client == nil {
			return
		}

		res := s.client.Do(
			ctx,
			s.client.B().XgroupDelconsumer().Key(s.stream).Group(s.group).Consumername(s.consumerName).Build(),
		)

		err := res.Error()

		if err != nil {
			s.log.Error("failed to remove Redis stream consumer", "error", err)
		}

		s.client.Close()
	})

	return nil
}

func (s *Streamer) initClient() error {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()

	if s.client != nil {
		return nil
	}

	c, err := rueidis.NewClient(*s.clientOptions)

	if err != nil {
		return err
	}

	s.client = c

	return nil
}

func (s *Streamer) Client() rueidis.Client {
	s.initClient() // nolint:errcheck

	s.clientMu.Lock()
	defer s.clientMu.Unlock()

	return s.client
}

// Ready returns a channel that is closed when the reader goroutine
// is ready to consume messages.
func (s *Streamer) Ready() <-chan struct{} {
	return s.readyCh
}

func (s *Streamer) runReader(ctx context.Context) {
	defer close(s.finishedCh)
	defer s.cancel()

	for ctx.Err() == nil {
		err := s.consume(ctx)
		if ctx.Err() != nil {
			return
		}
		s.log.Error(err.Error())
		if !s.maybeReconnect(ctx) {
			return
		}
	}
}

func (s *Streamer) consume(ctx context.Context) error {
	err := s.initClient()

	if err != nil {
		return fmt.Errorf("failed to connect to Redis: %w", err)
	}

	if s.reconnectAttempt > 0 {
		s.log.Info("reconnected to Redis")
	}

	s.reconnectAttempt = 0

	// First, create a consumer group for the stream
	err = s.client.Do(ctx,
		s.client.B().XgroupCreate().Key(s.stream).Group(s.group).Id("$").Mkstream().Build(),
	).Error()

	if err != nil {
		if redisErr, ok := rueidis.IsRedisErr(err); ok {
			if strings.HasPrefix(redisErr.Error(), "BUSYGROUP") {
				s.log.Debug("Redis consumer group already exists")
			} else {
				return fmt.Errorf("failed to create consumer group: %w", err)
			}
		}
	}

	readBlockMilliseconds := s.block_ms
	var lastClaimedAt int64

	s.readyOnce.Do(func() { close(s.readyCh) })

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			if lastClaimedAt+readBlockMilliseconds < time.Now().UnixMilli() {
				reclaimed, err := s.autoclaimMessages(ctx, readBlockMilliseconds)

				if err != nil {
					return fmt.Errorf("failed to claim from Redis stream: %w", err)
				}

				lastClaimedAt = time.Now().UnixMilli()

				if len(reclaimed) > 0 {
					s.log.Debug("reclaimed messages", "size", len(reclaimed))

					s.handleRange(reclaimed)
				}
			}

			messages, err := s.readFromStream(ctx, readBlockMilliseconds)

			if err != nil {
				return fmt.Errorf("failed to read from Redis stream: %w", err)
			}

			if messages != nil {
				s.handleRange(messages)
			}
		}
	}
}

func (s *Streamer) readFromStream(ctx context.Context, blockTime int64) ([]rueidis.XRangeEntry, error) {
	streamRes := s.client.Do(ctx,
		s.client.B().Xreadgroup().Group(s.group, s.consumerName).Block(blockTime).Streams().Key(s.stream).Id(">").Build(),
	)

	res, _ := streamRes.AsXRead()
	err := streamRes.Error()

	if err != nil && !rueidis.IsRedisNil(err) {
		return nil, err
	}

	if res == nil {
		return nil, nil
	}

	if messages, ok := res[s.stream]; ok {
		return messages, nil
	}

	return nil, nil
}

func (s *Streamer) autoclaimMessages(ctx context.Context, blockTime int64) ([]rueidis.XRangeEntry, error) {
	claimRes := s.client.Do(ctx,
		s.client.B().Xautoclaim().Key(s.stream).Group(s.group).Consumer(s.consumerName).MinIdleTime(fmt.Sprintf("%d", blockTime)).Start("0-0").Build(),
	)

	arr, err := claimRes.ToArray()

	if err != nil && !rueidis.IsRedisNil(err) {
		return nil, err
	}

	if arr == nil {
		return nil, nil
	}

	if len(arr) < 2 {
		return nil, fmt.Errorf("autoclaim failed: got %d elements, wanted 2", len(arr))
	}

	ranges, err := arr[1].AsXRange()

	if err != nil {
		return nil, err
	}

	return ranges, nil
}

func (s *Streamer) handleRange(messages []rueidis.XRangeEntry) {
	for _, message := range messages {
		s.log.Debug("received message")

		if err := s.handler(message.FieldValues); err == nil {
			ackRes := s.client.DoMulti(context.Background(),
				s.client.B().Xack().Key(s.stream).Group(s.group).Id(message.ID).Build(),
				s.client.B().Xdel().Key(s.stream).Id(message.ID).Build(),
			)

			ackErr := ackRes[0].Error()

			if ackErr != nil {
				s.log.Error("failed to ack message", "error", ackErr)
			}
		} else {
			s.log.Error("Redis stream handler failed", "error", err)
		}
	}
}

func (s *Streamer) maybeReconnect(ctx context.Context) bool {
	if s.reconnectAttempt >= s.config.MaxReconnectAttempts {
		done, _ := ctx.Value(errorChannelKey{}).(chan<- error)
		err := errors.New("failed to reconnect to Redis: attempts exceeded")
		if done == nil {
			s.log.Error(err.Error())
			return false
		}

		select {
		case done <- err:
		case <-ctx.Done():
		}
		return false
	}

	s.reconnectAttempt++

	delay := utils.NextRetry(s.reconnectAttempt - 1)

	s.log.Info(fmt.Sprintf("next Redis reconnect attempt in %s", delay))
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
	}

	s.log.Info("reconnecting to Redis...")

	s.clientMu.Lock()

	if s.client != nil {
		s.client.Close()
		s.client = nil
	}

	s.clientMu.Unlock()

	return true
}
