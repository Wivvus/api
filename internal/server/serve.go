// Package server answers requests, and shuts down without losing emails.
package server

import (
	"context"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/Wivvus/api/internal/email"
)

// ShutdownLimit is less than the 120 seconds that DigitalOcean waits before it kills the process.
const ShutdownLimit = 90 * time.Second

// Serve answers requests until ctx ends. Then it takes no new ones, and waits for the
// running ones, then for the emails being sent, and then for finish. All of that together
// takes no longer than limit. It returns an error only if serving fails.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler, limit time.Duration, finish func()) error {
	server := &http.Server{Handler: handler}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	log.Print("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("shutting down with requests still running: %v", err)
	}
	// Requests can add emails until they have finished.
	if left := email.WaitForBackground(ctx); left > 0 {
		log.Printf("shutting down with emails still being sent: %d", left)
	}

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		finish()
	}()
	select {
	case <-finished:
	case <-ctx.Done():
	}
	return nil
}
