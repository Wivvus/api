package email

import (
	"context"
	"errors"
	"log"
	"runtime/debug"
	"sync"
	"time"
)

// retryDelays are the waits before trying again to send an email.
var retryDelays = []time.Duration{5 * time.Second, 30 * time.Second}

var sleep = time.Sleep

// background counts the work in progress. A sync.WaitGroup doesn't allow new work to start
// while something is waiting for it.
var background struct {
	sync.Mutex
	running int
	idle    chan struct{} // closed when running gets to 0
}

// InBackground runs work without making the request wait for it. Gin only recovers from
// panics in the request's own goroutine, so this does it for the work.
func InBackground(description string, work func()) {
	background.Lock()
	defer background.Unlock()
	if background.running == 0 {
		background.idle = make(chan struct{})
	}
	background.running++
	go func() {
		defer workDone()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("panic while %s: %v\n%s", description, r, debug.Stack())
			}
		}()
		work()
	}()
}

func workDone() {
	background.Lock()
	defer background.Unlock()
	background.running--
	if background.running == 0 {
		close(background.idle)
	}
}

// WaitForBackground waits until all work given to InBackground is done, including any that
// is added in the meantime. If ctx ends first, it returns how much is left.
func WaitForBackground(ctx context.Context) (left int) {
	for {
		background.Lock()
		running, idle := background.running, background.idle
		background.Unlock()
		if running == 0 || ctx.Err() != nil {
			return running
		}
		select {
		case <-idle:
		case <-ctx.Done():
		}
	}
}

// UseSleep replaces the waits between attempts until restore is called. It is for tests in
// any package.
func UseSleep(replacement func(time.Duration)) (restore func()) {
	original := sleep
	sleep = replacement
	return func() { sleep = original }
}

// SendWithRetries returns the last error if no attempt succeeds. It only tries again if
// the email definitely wasn't sent and the server may accept it later.
func SendWithRetries(send func() error) error {
	err := send()
	for _, delay := range retryDelays {
		if err == nil || IsPermanent(err) || errors.Is(err, ErrUnconfirmed) {
			break
		}
		sleep(delay)
		err = send()
	}
	return err
}
