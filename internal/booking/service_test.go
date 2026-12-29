package booking

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// newRedis returns a client for REDIS_ADDR (default localhost:6379). Without
// Redis the test is skipped, unless REDIS_ADDR was set explicitly.
func newRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr, explicit := os.LookupEnv("REDIS_ADDR")
	if !explicit {
		addr = "localhost:6379"
	}
	// Thousands of goroutines share the pool, so let them wait for a connection.
	rdb := redis.NewClient(&redis.Options{Addr: addr, PoolTimeout: time.Minute})
	t.Cleanup(func() { rdb.Close() })
	if err := rdb.Ping(t.Context()).Err(); err != nil {
		if explicit {
			t.Fatalf("redis at %s: %v", addr, err)
		}
		t.Skipf("redis not available at %s: %v", addr, err)
	}
	return rdb
}

// testMovie has a unique ID so runs never see each other's bookings. Its keys
// are removed when the test ends.
func testMovie(t *testing.T, rdb *redis.Client) Movie {
	m := Movie{ID: "test-" + uuid.NewString(), Rows: 1, SeatsPerRow: 3}
	if rdb != nil {
		t.Cleanup(func() {
			ctx := context.Background()
			for _, seat := range m.SeatIDs() {
				raw, err := rdb.Get(ctx, seatKey(m.ID, seat)).Bytes()
				if err != nil {
					continue
				}
				var b Booking
				if json.Unmarshal(raw, &b) == nil {
					rdb.Del(ctx, sessionKey(b.ID))
				}
				rdb.Del(ctx, seatKey(m.ID, seat))
			}
		})
	}
	return m
}

// forEachStore runs the same contract against every store implementation.
func forEachStore(t *testing.T, ttl time.Duration, fn func(t *testing.T, svc *Service, movieID string)) {
	t.Run("memory", func(t *testing.T) {
		m := testMovie(t, nil)
		fn(t, NewService(NewConcurrentStore(ttl), []Movie{m}), m.ID)
	})
	t.Run("redis", func(t *testing.T) {
		rdb := newRedis(t)
		m := testMovie(t, rdb)
		fn(t, NewService(NewRedisStore(rdb, ttl), []Movie{m}), m.ID)
	})
}

func mustBook(t *testing.T, svc *Service, movieID, seatID, userID string) Booking {
	t.Helper()
	b, err := svc.Book(t.Context(), Booking{MovieID: movieID, SeatID: seatID, UserID: userID})
	if err != nil {
		t.Fatalf("book %s for %s: %v", seatID, userID, err)
	}
	return b
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got error %v, want %v", got, want)
	}
}

func TestConcurrentBooking_ExactlyOneWins(t *testing.T) {
	forEachStore(t, time.Minute, func(t *testing.T, svc *Service, movieID string) {
		const attempts = 100_000

		var successes, rejected, other atomic.Int64
		var wg sync.WaitGroup
		start := time.Now()
		for range attempts {
			wg.Go(func() {
				_, err := svc.Book(t.Context(), Booking{MovieID: movieID, SeatID: "A1", UserID: uuid.NewString()})
				switch {
				case err == nil:
					successes.Add(1)
				case errors.Is(err, ErrSeatAlreadyBooked):
					rejected.Add(1)
				default:
					other.Add(1)
				}
			})
		}
		wg.Wait()
		t.Logf("%d attempts in %v", attempts, time.Since(start))

		// Infrastructure errors are counted apart so they cannot pass as rejections.
		if successes.Load() != 1 || rejected.Load() != attempts-1 || other.Load() != 0 {
			t.Errorf("successes=%d rejected=%d other=%d, want 1, %d, 0",
				successes.Load(), rejected.Load(), other.Load(), attempts-1)
		}
	})
}

func TestConfirm(t *testing.T) {
	const ttl = 300 * time.Millisecond
	forEachStore(t, ttl, func(t *testing.T, svc *Service, movieID string) {
		b := mustBook(t, svc, movieID, "A1", "alice")

		_, err := svc.ConfirmSeat(t.Context(), b.ID, "bob")
		wantErr(t, err, ErrNotSessionOwner)

		for range 2 { // the second confirm must be a harmless retry
			got, err := svc.ConfirmSeat(t.Context(), b.ID, "alice")
			if err != nil || got.Status != StatusConfirmed {
				t.Fatalf("confirm: %+v, %v", got, err)
			}
		}

		wantErr(t, svc.ReleaseSeat(t.Context(), b.ID, "alice"), ErrAlreadyConfirmed)

		time.Sleep(2 * ttl)
		seats, err := svc.ListBookings(t.Context(), movieID)
		if err != nil || len(seats) != 1 || seats[0].Status != StatusConfirmed {
			t.Fatalf("confirmed seat should outlive the hold TTL: %+v, %v", seats, err)
		}
	})
}

func TestRelease(t *testing.T) {
	forEachStore(t, time.Minute, func(t *testing.T, svc *Service, movieID string) {
		b := mustBook(t, svc, movieID, "A1", "alice")

		wantErr(t, svc.ReleaseSeat(t.Context(), b.ID, "bob"), ErrNotSessionOwner)
		if err := svc.ReleaseSeat(t.Context(), b.ID, "alice"); err != nil {
			t.Fatal(err)
		}
		wantErr(t, svc.ReleaseSeat(t.Context(), b.ID, "alice"), ErrSessionNotFound)
		mustBook(t, svc, movieID, "A1", "bob")
	})
}

func TestHoldExpires(t *testing.T) {
	const ttl = 200 * time.Millisecond
	forEachStore(t, ttl, func(t *testing.T, svc *Service, movieID string) {
		old := mustBook(t, svc, movieID, "A1", "alice")
		time.Sleep(2 * ttl)

		seats, err := svc.ListBookings(t.Context(), movieID)
		if err != nil || len(seats) != 0 {
			t.Fatalf("expired hold still listed: %+v, %v", seats, err)
		}
		mustBook(t, svc, movieID, "A1", "bob")
		_, err = svc.ConfirmSeat(t.Context(), old.ID, "alice")
		wantErr(t, err, ErrSessionNotFound)
	})
}

// A session can outlive its seat between the lookup and the script. Recreate
// that state directly: the old session must not touch the new holder's seat.
func TestRedisStaleSessionCannotTouchNewHold(t *testing.T) {
	rdb := newRedis(t)
	m := testMovie(t, rdb)
	svc := NewService(NewRedisStore(rdb, time.Minute), []Movie{m})

	current := mustBook(t, svc, m.ID, "A1", "bob")
	stale := uuid.NewString()
	if err := rdb.Set(t.Context(), sessionKey(stale), seatKey(m.ID, "A1"), time.Minute).Err(); err != nil {
		t.Fatal(err)
	}

	_, err := svc.ConfirmSeat(t.Context(), stale, "bob")
	wantErr(t, err, ErrSessionNotFound)
	wantErr(t, svc.ReleaseSeat(t.Context(), stale, "bob"), ErrSessionNotFound)

	if _, err := svc.ConfirmSeat(t.Context(), current.ID, "bob"); err != nil {
		t.Fatalf("current hold was damaged: %v", err)
	}
}

func TestBookValidation(t *testing.T) {
	svc := NewService(NewConcurrentStore(time.Minute), DefaultMovies)
	for _, tc := range []struct {
		name string
		in   Booking
		want error
	}{
		{"unknown movie", Booking{MovieID: "nope", SeatID: "A1", UserID: "u"}, ErrMovieNotFound},
		{"unknown seat", Booking{MovieID: "dune", SeatID: "Z99", UserID: "u"}, ErrSeatNotFound},
		{"missing user", Booking{MovieID: "dune", SeatID: "A1"}, ErrInvalidUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Book(t.Context(), tc.in)
			wantErr(t, err, tc.want)
		})
	}

	// The same seat number in two movies is two different seats.
	mustBook(t, svc, "dune", "A1", "alice")
	mustBook(t, svc, "inception", "A1", "bob")
}
