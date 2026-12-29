package booking

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
)

type seatRef struct {
	movieID, seatID string
}

// ConcurrentStore is an in-memory store guarded by a mutex. It is correct for a
// single process only: two app instances would not share the lock or the data.
type ConcurrentStore struct {
	mu       sync.RWMutex
	ttl      time.Duration
	seats    map[seatRef]Booking
	sessions map[string]seatRef
}

var _ BookingStore = (*ConcurrentStore)(nil)

func NewConcurrentStore(holdTTL time.Duration) *ConcurrentStore {
	return &ConcurrentStore{
		ttl:      holdTTL,
		seats:    map[seatRef]Booking{},
		sessions: map[string]seatRef{},
	}
}

func active(b Booking) bool {
	return b.Status == StatusConfirmed || time.Now().Before(b.ExpiresAt)
}

func (s *ConcurrentStore) Book(_ context.Context, b Booking) (Booking, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ref := seatRef{b.MovieID, b.SeatID}
	if old, exists := s.seats[ref]; exists {
		if active(old) {
			return Booking{}, ErrSeatAlreadyBooked
		}
		delete(s.sessions, old.ID) // expired hold: clean up lazily
	}

	b.ID = uuid.NewString()
	b.Status = StatusHeld
	b.ExpiresAt = time.Now().Add(s.ttl)
	s.seats[ref] = b
	s.sessions[b.ID] = ref
	return b, nil
}

func (s *ConcurrentStore) ListBookings(_ context.Context, movieID string, seatIDs []string) ([]Booking, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []Booking
	for _, id := range seatIDs {
		if b, ok := s.seats[seatRef{movieID, id}]; ok && active(b) {
			result = append(result, b)
		}
	}
	return result, nil
}

func (s *ConcurrentStore) Confirm(_ context.Context, sessionID, userID string) (Booking, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ref, err := s.owned(sessionID, userID)
	if err != nil {
		return Booking{}, err
	}
	b.Status = StatusConfirmed
	b.ExpiresAt = time.Time{}
	s.seats[ref] = b
	return b, nil
}

func (s *ConcurrentStore) Release(_ context.Context, sessionID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ref, err := s.owned(sessionID, userID)
	if err != nil {
		return err
	}
	if b.Status == StatusConfirmed {
		return ErrAlreadyConfirmed
	}
	delete(s.seats, ref)
	delete(s.sessions, sessionID)
	return nil
}

// owned looks up a live session and checks its owner. Callers must hold mu.
func (s *ConcurrentStore) owned(sessionID, userID string) (Booking, seatRef, error) {
	ref, ok := s.sessions[sessionID]
	if !ok {
		return Booking{}, seatRef{}, ErrSessionNotFound
	}
	b := s.seats[ref]
	if !active(b) {
		return Booking{}, seatRef{}, ErrSessionNotFound
	}
	if b.UserID != userID {
		return Booking{}, seatRef{}, ErrNotSessionOwner
	}
	return b, ref, nil
}
