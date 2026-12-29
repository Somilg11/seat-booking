package booking

import (
	"context"
	"slices"
)

// Service validates requests against the movie catalog and delegates to a store.
type Service struct {
	store  BookingStore
	movies []Movie
}

func NewService(store BookingStore, movies []Movie) *Service {
	return &Service{store: store, movies: movies}
}

func (s *Service) Movies() []Movie {
	return s.movies
}

func (s *Service) movie(id string) (Movie, error) {
	for _, m := range s.movies {
		if m.ID == id {
			return m, nil
		}
	}
	return Movie{}, ErrMovieNotFound
}

func validateUser(userID string) error {
	if userID == "" || len(userID) > 64 {
		return ErrInvalidUser
	}
	return nil
}

func (s *Service) Book(ctx context.Context, b Booking) (Booking, error) {
	if err := validateUser(b.UserID); err != nil {
		return Booking{}, err
	}
	m, err := s.movie(b.MovieID)
	if err != nil {
		return Booking{}, err
	}
	if !slices.Contains(m.SeatIDs(), b.SeatID) {
		return Booking{}, ErrSeatNotFound
	}
	return s.store.Book(ctx, b)
}

func (s *Service) ListBookings(ctx context.Context, movieID string) ([]Booking, error) {
	m, err := s.movie(movieID)
	if err != nil {
		return nil, err
	}
	return s.store.ListBookings(ctx, movieID, m.SeatIDs())
}

func (s *Service) ConfirmSeat(ctx context.Context, sessionID, userID string) (Booking, error) {
	if err := validateUser(userID); err != nil {
		return Booking{}, err
	}
	return s.store.Confirm(ctx, sessionID, userID)
}

func (s *Service) ReleaseSeat(ctx context.Context, sessionID, userID string) error {
	if err := validateUser(userID); err != nil {
		return err
	}
	return s.store.Release(ctx, sessionID, userID)
}
