package server

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/email"
)

// startServer returns the server's address, a function that tells it to stop, and what
// Serve returns. Every request calls page.
func startServer(t *testing.T, limit time.Duration, page func(), finish func()) (address string, stop func(), stopped <-chan error, logs *bytes.Buffer) {
	t.Helper()
	logs = &bytes.Buffer{}
	output := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(output) })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	result := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		page()
		io.WriteString(w, "done")
	})
	go func() { result <- Serve(ctx, listener, handler, limit, finish) }()
	return listener.Addr().String(), stop, result, logs
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting until %s", what)
}

func refused(address string) func() bool {
	return func() bool {
		conn, err := net.Dial("tcp", address)
		if err == nil {
			conn.Close()
		}
		return err != nil
	}
}

func TestShutdownFinishesRequestsAndEmails(t *testing.T) {
	started, release, sending := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finished := false
	address, stop, stopped, logs := startServer(t, time.Minute, func() {
		close(started)
		<-release
		email.InBackground("testing", func() { <-sending })
	}, func() { finished = true })

	answer := make(chan string, 1)
	go func() {
		response, err := http.Get("http://" + address)
		if err != nil {
			answer <- err.Error()
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		answer <- string(body)
	}()
	<-started
	stop()
	waitFor(t, "new requests are refused", refused(address))
	stillRunning := func(what string) {
		t.Helper()
		select {
		case <-stopped:
			t.Fatalf("stopped before %s", what)
		case <-time.After(50 * time.Millisecond):
		}
	}
	stillRunning("the request had finished")
	close(release)
	if got := <-answer; got != "done" {
		t.Errorf("the running request got %q", got)
	}
	stillRunning("the email was sent")
	close(sending)
	if err := <-stopped; err != nil || !finished {
		t.Errorf("Serve = %v and finished = %v, want nil and true", err, finished)
	}
	if strings.Contains(logs.String(), "still") {
		t.Errorf("logged %q", logs)
	}
}

func TestShutdownLimit(t *testing.T) {
	const limit = 300 * time.Millisecond
	release := make(chan struct{})
	for _, tt := range []struct {
		name, want         string
		request, inEmail   bool
		finishTakesForever bool
	}{
		{name: "request", want: "with requests still running", request: true},
		{name: "email", want: "with emails still being sent: 1", inEmail: true},
		{name: "finish", finishTakesForever: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			started := make(chan struct{})
			address, stop, stopped, logs := startServer(t, limit, func() { close(started); <-release }, func() {
				if tt.finishTakesForever {
					<-release
				}
			})
			if tt.request {
				go http.Get("http://" + address)
				<-started
			}
			emailDone := make(chan struct{})
			if tt.inEmail {
				email.InBackground("testing", func() { <-emailDone })
			}
			start := time.Now()
			stop()
			err := <-stopped
			if took := time.Since(start); err != nil || took < limit || took > limit+2*time.Second {
				t.Errorf("Serve = %v after %v, want nil after %v", err, took, limit)
			}
			if !strings.Contains(logs.String(), tt.want) {
				t.Errorf("logged %q, want %q", logs, tt.want)
			}
			close(emailDone)
			email.WaitForBackground(context.Background())
		})
	}
	close(release)
}

func TestServeReportsFailures(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	if err := Serve(context.Background(), listener, http.NotFoundHandler(), time.Minute, func() {}); err == nil {
		t.Error("no error")
	}
}
