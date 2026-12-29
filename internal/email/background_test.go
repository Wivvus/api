package email

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSendWithRetries(t *testing.T) {
	temporary := errors.New("connection refused")
	permanent := &textproto.Error{Code: 550, Msg: "unknown user"}
	busy := &textproto.Error{Code: 451, Msg: "try again later"}
	unconfirmed := fmt.Errorf("%w: timeout", ErrUnconfirmed)
	for _, tt := range []struct {
		name         string
		results      []error
		wantAttempts int
		want         error
	}{
		{"sent", []error{nil}, 1, nil},
		{"sent on the second attempt", []error{temporary, nil}, 2, nil},
		{"sent on the last attempt", []error{temporary, temporary, nil}, 3, nil},
		{"never sent", []error{temporary, temporary, temporary}, 3, temporary},
		{"refused", []error{permanent}, 1, permanent},
		{"refused for now", []error{busy, nil}, 2, nil},
		{"unconfirmed", []error{unconfirmed}, 1, unconfirmed},
		{"unconfirmed on the second attempt", []error{temporary, unconfirmed}, 2, unconfirmed},
		{"refused on the second attempt", []error{temporary, permanent}, 2, permanent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var slept []time.Duration
			defer UseSleep(func(d time.Duration) { slept = append(slept, d) })()
			attempts := 0
			err := SendWithRetries(func() error {
				attempts++
				return tt.results[attempts-1]
			})
			if attempts != tt.wantAttempts || err != tt.want {
				t.Errorf("%d attempts and error %v, want %d and %v", attempts, err, tt.wantAttempts, tt.want)
			}
			if !slices.Equal(slept, retryDelays[:tt.wantAttempts-1]) {
				t.Errorf("waited %v, want %v", slept, retryDelays[:tt.wantAttempts-1])
			}
		})
	}
}

func TestPanicInBackgroundIsLogged(t *testing.T) {
	logs := &bytes.Buffer{}
	original := log.Writer()
	log.SetOutput(logs)
	defer log.SetOutput(original)
	InBackground("testing", func() { panic("unexpected") })
	WaitForBackground(context.Background())
	if !strings.Contains(logs.String(), "panic while testing: unexpected") {
		t.Errorf("logged %q", logs)
	}
}

func TestWaitForBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if left := WaitForBackground(t.Context()); left != 0 {
			t.Errorf("%d left without any work", left)
		}
		start := time.Now()
		for range 2 {
			InBackground("testing", func() {
				time.Sleep(time.Minute)
				InBackground("adding work", func() { time.Sleep(time.Minute) })
			})
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if left := WaitForBackground(ctx); left != 2 || time.Since(start) != 30*time.Second {
			t.Errorf("%d left after %v, want 2 after 30s", left, time.Since(start))
		}
		if left := WaitForBackground(t.Context()); left != 0 || time.Since(start) != 2*time.Minute {
			t.Errorf("%d left after %v, want 0 after 2m", left, time.Since(start))
		}
	})
}

// The race detector would notice work that is added unsafely during a wait.
func TestAddingWorkWhileWaiting(t *testing.T) {
	var adding sync.WaitGroup
	var done atomic.Int32
	for range 50 {
		adding.Go(func() { InBackground("testing", func() { done.Add(1) }) })
		adding.Go(func() { WaitForBackground(t.Context()) })
	}
	adding.Wait()
	if left := WaitForBackground(t.Context()); left != 0 || done.Load() != 50 {
		t.Errorf("%d left and %d done, want 0 and 50", left, done.Load())
	}
}
