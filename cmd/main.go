package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Somilg11/seat-booking/internal/adapters/redis"
	"github.com/Somilg11/seat-booking/internal/booking"
	"github.com/Somilg11/seat-booking/internal/utils"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := env("ADDR", ":8080")
	redisAddr := env("REDIS_ADDR", "localhost:6379")
	holdTTL, err := time.ParseDuration(env("HOLD_TTL", booking.DefaultHoldTTL.String()))
	if err != nil || holdTTL < time.Second {
		return fmt.Errorf("HOLD_TTL must be a duration of at least 1s, such as 2m")
	}

	rdb, err := redis.NewClient(ctx, redisAddr)
	if err != nil {
		return err
	}
	defer rdb.Close()
	log.Printf("connected to redis at %s", redisAddr)

	svc := booking.NewService(booking.NewRedisStore(rdb, holdTTL), booking.DefaultMovies)

	mux := http.NewServeMux()
	booking.NewHandler(svc).Register(mux)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := rdb.Ping(r.Context()).Err(); err != nil {
			utils.WriteError(w, http.StatusServiceUnavailable, "redis unavailable")
			return
		}
		utils.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("GET /", http.FileServer(http.Dir("static")))

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()
	log.Printf("listening on %s", addr)

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Print("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
