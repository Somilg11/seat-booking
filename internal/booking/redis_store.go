package booking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// RedisStore implements session-based seat booking backed by Redis.
//
// Key design:
//
//	seat:{movieID}:{seatID}   -> booking JSON (TTL = held, no TTL = confirmed)
//	session:{sessionID}       -> seat key     (reverse lookup)
//
// Every write is a Lua script. Redis runs a script without interleaving other
// commands, so each check-then-write below is atomic across all app instances.
type RedisStore struct {
	rdb *redis.Client
	ttl time.Duration
}

var _ BookingStore = (*RedisStore)(nil)

func NewRedisStore(rdb *redis.Client, holdTTL time.Duration) *RedisStore {
	return &RedisStore{rdb: rdb, ttl: holdTTL}
}

// Result codes returned by the scripts.
const (
	codeOK        = 1
	codeNotFound  = -1
	codeNotOwner  = -2
	codeConfirmed = -3
)

// KEYS: seat, session. ARGV: booking JSON, TTL in ms.
var holdScript = redis.NewScript(`
if not redis.call('SET', KEYS[1], ARGV[1], 'NX', 'PX', ARGV[2]) then
  return 0
end
redis.call('SET', KEYS[2], KEYS[1], 'PX', ARGV[2])
return 1
`)

// The ID comparison matters: the hold may have expired and the seat been taken
// by someone else since the caller looked up the session.
//
// KEYS: seat, session. ARGV: session ID, user ID, confirmed booking JSON.
var confirmScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return -1 end
local b = cjson.decode(raw)
if b.ID ~= ARGV[1] then return -1 end
if b.UserID ~= ARGV[2] then return -2 end
redis.call('SET', KEYS[1], ARGV[3])
redis.call('SET', KEYS[2], KEYS[1])
return 1
`)

// KEYS: seat, session. ARGV: session ID, user ID.
var releaseScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return -1 end
local b = cjson.decode(raw)
if b.ID ~= ARGV[1] then return -1 end
if b.UserID ~= ARGV[2] then return -2 end
if b.Status == 'confirmed' then return -3 end
redis.call('DEL', KEYS[1], KEYS[2])
return 1
`)

func sessionKey(id string) string {
	return "session:" + id
}

func seatKey(movieID, seatID string) string {
	return fmt.Sprintf("seat:%s:%s", movieID, seatID)
}

func (s *RedisStore) Book(ctx context.Context, b Booking) (Booking, error) {
	b.ID = uuid.NewString()
	b.Status = StatusHeld
	b.ExpiresAt = time.Now().Add(s.ttl)

	val, err := json.Marshal(b)
	if err != nil {
		return Booking{}, fmt.Errorf("encode booking: %w", err)
	}

	keys := []string{seatKey(b.MovieID, b.SeatID), sessionKey(b.ID)}
	won, err := holdScript.Run(ctx, s.rdb, keys, val, s.ttl.Milliseconds()).Int()
	if err != nil {
		return Booking{}, fmt.Errorf("hold seat: %w", err)
	}
	if won == 0 {
		return Booking{}, ErrSeatAlreadyBooked
	}
	return b, nil
}

// ListBookings reads all seats with a single MGET instead of scanning the
// keyspace, so its cost depends on the size of the room, not of the database.
func (s *RedisStore) ListBookings(ctx context.Context, movieID string, seatIDs []string) ([]Booking, error) {
	if len(seatIDs) == 0 {
		return nil, nil
	}
	keys := make([]string, len(seatIDs))
	for i, id := range seatIDs {
		keys[i] = seatKey(movieID, id)
	}

	vals, err := s.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, fmt.Errorf("list seats: %w", err)
	}

	var result []Booking
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok {
			continue // no key: seat is free
		}
		var b Booking
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return nil, fmt.Errorf("decode %s: %w", keys[i], err)
		}
		result = append(result, b)
	}
	return result, nil
}

func (s *RedisStore) Confirm(ctx context.Context, sessionID, userID string) (Booking, error) {
	b, key, err := s.getSession(ctx, sessionID)
	if err != nil {
		return Booking{}, err
	}
	b.Status = StatusConfirmed
	b.ExpiresAt = time.Time{}

	val, err := json.Marshal(b)
	if err != nil {
		return Booking{}, fmt.Errorf("encode booking: %w", err)
	}

	keys := []string{key, sessionKey(sessionID)}
	code, err := confirmScript.Run(ctx, s.rdb, keys, sessionID, userID, val).Int()
	if err != nil {
		return Booking{}, fmt.Errorf("confirm seat: %w", err)
	}
	if err := codeToError(code); err != nil {
		return Booking{}, err
	}
	return b, nil
}

func (s *RedisStore) Release(ctx context.Context, sessionID, userID string) error {
	_, key, err := s.getSession(ctx, sessionID)
	if err != nil {
		return err
	}
	keys := []string{key, sessionKey(sessionID)}
	code, err := releaseScript.Run(ctx, s.rdb, keys, sessionID, userID).Int()
	if err != nil {
		return fmt.Errorf("release seat: %w", err)
	}
	return codeToError(code)
}

// getSession resolves a session to its booking and seat key. The result is only
// a snapshot: the scripts re-check it before writing.
func (s *RedisStore) getSession(ctx context.Context, sessionID string) (Booking, string, error) {
	key, err := s.rdb.Get(ctx, sessionKey(sessionID)).Result()
	if errors.Is(err, redis.Nil) {
		return Booking{}, "", ErrSessionNotFound
	}
	if err != nil {
		return Booking{}, "", fmt.Errorf("get session: %w", err)
	}

	raw, err := s.rdb.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return Booking{}, "", ErrSessionNotFound
	}
	if err != nil {
		return Booking{}, "", fmt.Errorf("get seat: %w", err)
	}

	var b Booking
	if err := json.Unmarshal(raw, &b); err != nil {
		return Booking{}, "", fmt.Errorf("decode %s: %w", key, err)
	}
	return b, key, nil
}

func codeToError(code int) error {
	switch code {
	case codeOK:
		return nil
	case codeNotFound:
		return ErrSessionNotFound
	case codeNotOwner:
		return ErrNotSessionOwner
	case codeConfirmed:
		return ErrAlreadyConfirmed
	default:
		return fmt.Errorf("unexpected script result %d", code)
	}
}
