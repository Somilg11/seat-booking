package booking

import (
	"context"
	"errors"
	"time"
)

var (
	ErrSeatAlreadyBooked = errors.New("seat is already taken")
	ErrSessionNotFound   = errors.New("session not found or expired")
	ErrNotSessionOwner   = errors.New("session belongs to another user")
	ErrAlreadyConfirmed  = errors.New("booking is already confirmed")
	ErrMovieNotFound     = errors.New("movie not found")
	ErrSeatNotFound      = errors.New("seat not found")
	ErrInvalidUser       = errors.New("user_id is required and must be at most 64 characters")
)

const (
	StatusHeld      = "held"
	StatusConfirmed = "confirmed"
)

// DefaultHoldTTL is how long a seat stays held before it is freed automatically.
const DefaultHoldTTL = 2 * time.Minute

// Booking is a seat claimed by a user: either a temporary hold or a confirmed
// reservation. ID doubles as the session ID. ExpiresAt is zero once confirmed.
type Booking struct {
	ID        string
	MovieID   string
	SeatID    string
	UserID    string
	Status    string
	ExpiresAt time.Time
}

// BookingStore persists bookings. Every implementation must make Book, Confirm
// and Release atomic: that is what prevents double booking.
type BookingStore interface {
	// Book holds a free seat, or returns ErrSeatAlreadyBooked.
	Book(ctx context.Context, b Booking) (Booking, error)
	// ListBookings returns the active bookings among the given seats.
	ListBookings(ctx context.Context, movieID string, seatIDs []string) ([]Booking, error)
	// Confirm makes a hold permanent. Confirming twice is a no-op.
	Confirm(ctx context.Context, sessionID, userID string) (Booking, error)
	// Release frees a held seat. Confirmed bookings cannot be released.
	Release(ctx context.Context, sessionID, userID string) error
}
