// Package bus wires the two brokers into their distinct roles:
//
//	Redis Streams carry inspection JOBS: login pushes one row-pointer per
//	quarantined session, the quarantine worker wakes on arrival instead
//	of waiting for the next hourly sweep. Ephemeral and advisory: the
//	database stays the source of truth and the hourly poll remains the
//	backstop, so a down Redis only costs latency, never correctness.
//
//	RabbitMQ carries enforcement EVENTS: holds, releases, wave
//	executions, appeal verdicts flow through a topic exchange for
//	observability and future hooks (the appeal mailer will bind here).
//	Notify-only: enforcement_log stays the system of record.
//
// Both brokers are optional. Empty URLs leave the bus degraded and every
// method reports ErrDisabled; callers log and continue on the database
// path. Nothing here may fail a login, a claim, or a wave.
package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
)

// ErrDisabled reports a call against an unconfigured broker.
var ErrDisabled = errors.New("bus: broker not configured")

// Stream and exchange names. Single stream, single exchange: routing
// happens in keys, not topology.
const (
	InspectStream    = "quarantine:inspect"
	EnforcementXchg  = "platform.enforcement"
	EnforcementQueue = "platform.enforcement.audit"
)

// Event types: the routing keys on the topic exchange.
const (
	EventQuarantineHeld     = "quarantine.held"
	EventQuarantineReleased = "quarantine.released"
	EventWaveExecuted       = "wave.executed"
	EventAppealGranted      = "appeal.granted"
	EventAppealDenied       = "appeal.denied"
)

// Job is one inspection wake-up: a pointer at a session, never the row
// itself. The worker re-reads due rows from Postgres on arrival, so a
// stale or duplicate delivery converges instead of corrupting.
type Job struct {
	UserID           string    `json:"user_id"`
	SessionTokenHash string    `json:"session_token_hash"`
	EnqueuedAt       time.Time `json:"enqueued_at"`
}

// Event is one enforcement notification.
type Event struct {
	Type   string         `json:"type"`
	UserID string         `json:"user_id,omitempty"`
	WaveID string         `json:"wave_id,omitempty"`
	At     time.Time      `json:"at"`
	Detail map[string]any `json:"detail,omitempty"`
}

// Bus holds both broker connections. Either may be nil (degraded).
type Bus struct {
	rdb      *redis.Client
	amqpConn *amqp.Connection
	amqpCh   *amqp.Channel
	log      *slog.Logger

	mu        sync.Mutex
	streamPos string
}

// NewBus connects to both brokers fail-open: each failure is logged and
// leaves that half degraded. A bus with both halves down still answers
// every method with ErrDisabled instead of panicking.
func NewBus(redisURL, amqpURL string, log *slog.Logger) *Bus {
	b := &Bus{log: log}
	if redisURL != "" {
		rdb := redis.NewClient(&redis.Options{
			Addr:        redisAddr(redisURL),
			DB:          redisDB(redisURL),
			DialTimeout: 3 * time.Second,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := rdb.Ping(ctx).Err(); err != nil {
			log.Warn("bus: redis unreachable, job stream off", "error", err)
		} else {
			b.rdb = rdb
		}
		cancel()
	}
	if amqpURL != "" {
		conn, err := amqp.DialConfig(amqpURL, amqp.Config{
			Dial: customDialer(5 * time.Second),
		})
		if err != nil {
			log.Warn("bus: rabbitmq unreachable, events off", "error", err)
		} else if ch, err := conn.Channel(); err != nil {
			log.Warn("bus: rabbitmq channel failed, events off", "error", err)
			_ = conn.Close()
		} else if err := ch.ExchangeDeclare(EnforcementXchg, "topic", true, false, false, false, nil); err != nil {
			log.Warn("bus: rabbitmq exchange failed, events off", "error", err)
			_ = ch.Close()
			_ = conn.Close()
		} else {
			b.amqpConn = conn
			b.amqpCh = ch
		}
	}
	return b
}

// Close releases both connections.
func (b *Bus) Close() {
	if b == nil {
		return
	}
	if b.amqpCh != nil {
		_ = b.amqpCh.Close()
	}
	if b.amqpConn != nil {
		_ = b.amqpConn.Close()
	}
	if b.rdb != nil {
		_ = b.rdb.Close()
	}
}

// RedisUp / AMQPUp report which halves are live (health endpoints).
func (b *Bus) RedisUp() bool { return b != nil && b.rdb != nil }
func (b *Bus) AMQPUp() bool  { return b != nil && b.amqpCh != nil }

// EnqueueInspect pushes one wake-up onto the stream. The worker treats
// arrival as "sweep now", then resolves through Postgres exactly once,
// so duplicates and redeliveries are harmless.
func (b *Bus) EnqueueInspect(ctx context.Context, job Job) error {
	if b == nil || b.rdb == nil {
		return ErrDisabled
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("bus: encode job: %w", err)
	}
	return b.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: InspectStream,
		MaxLen: 10000,
		Approx: true,
		Values: map[string]any{"job": string(raw)},
	}).Err()
}

// PollInspect counts stream wake-ups arrived since the last poll,
// without ever blocking: XRANGE/XREVRANGE have no BLOCK semantics, so a
// quiet broker cannot stall the worker (XREADGROUP's BLOCK 0 hangs
// forever, which is why this uses ranges instead of groups).
//
// Position is process-local, seeded at the stream tip on first call:
// history before boot belongs to the database sweep, which covers every
// pending row regardless. Duplicates across restarts are harmless --
// resolutions are single-shot in Postgres.
func (b *Bus) PollInspect(ctx context.Context) (int, error) {
	if b == nil || b.rdb == nil {
		return 0, ErrDisabled
	}
	b.mu.Lock()
	last := b.streamPos
	b.mu.Unlock()
	if last == "" {
		tip, err := b.rdb.XRevRangeN(ctx, InspectStream, "+", "-", 1).Result()
		if err != nil && err != redis.Nil {
			return 0, fmt.Errorf("bus: stream tip: %w", err)
		}
		if len(tip) > 0 {
			last = tip[0].ID
		} else {
			last = "0-0"
		}
		b.mu.Lock()
		b.streamPos = last
		b.mu.Unlock()
		return 0, nil
	}
	msgs, err := b.rdb.XRange(ctx, InspectStream, "("+last, "+").Result()
	if err != nil && err != redis.Nil {
		return 0, fmt.Errorf("bus: stream range: %w", err)
	}
	if len(msgs) > 0 {
		b.mu.Lock()
		b.streamPos = msgs[len(msgs)-1].ID
		b.mu.Unlock()
	}
	return len(msgs), nil
}

// PublishEvent routes one notification onto the topic exchange,
// persistent so a broker restart between publish and consume loses
// nothing. Notify-only: the database receipt is written by the caller
// first, and this call failing never rolls that back.
func (b *Bus) PublishEvent(ctx context.Context, ev Event) error {
	if b == nil || b.amqpCh == nil {
		return ErrDisabled
	}
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("bus: encode event: %w", err)
	}
	return b.amqpCh.PublishWithContext(ctx, EnforcementXchg, ev.Type, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		Timestamp:    ev.At,
		Body:         raw,
	})
}

// ConsumeAudit binds the durable audit queue and streams every event to
// the log: the operator's live tail of holds, releases, waves, and
// verdicts. Runs until ctx is cancelled; connection loss returns (the
// supervisor restarts it) rather than spinning.
func (b *Bus) ConsumeAudit(ctx context.Context, log *slog.Logger) error {
	if b == nil || b.amqpCh == nil {
		return ErrDisabled
	}
	q, err := b.amqpCh.QueueDeclare(EnforcementQueue, true, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("bus: declare audit queue: %w", err)
	}
	if err := b.amqpCh.QueueBind(q.Name, "#", EnforcementXchg, false, nil); err != nil {
		return fmt.Errorf("bus: bind audit queue: %w", err)
	}
	msgs, err := b.amqpCh.Consume(q.Name, "audit-tail", true, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("bus: consume audit queue: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-msgs:
			if !ok {
				return fmt.Errorf("bus: audit delivery closed")
			}
			var ev Event
			if err := json.Unmarshal(d.Body, &ev); err != nil {
				log.Warn("bus: bad audit event", "key", d.RoutingKey)
				continue
			}
			log.Info("enforcement event", "type", ev.Type, "user", ev.UserID, "wave", ev.WaveID)
		}
	}
}
