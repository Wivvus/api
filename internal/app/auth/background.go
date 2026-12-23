package auth

import (
	"errors"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

// sendRetryDelays are the waits before trying again to send an email.
var sendRetryDelays = []time.Duration{5 * time.Second, 30 * time.Second}

var (
	sleep      = time.Sleep   // replaced in tests
	background sync.WaitGroup // lets tests wait for the work to finish
)

// inBackground runs work without making the request wait for it. Gin only recovers from
// panics in the request's own goroutine, so this does it for the work.
func inBackground(description string, work func()) {
	background.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("panic while %s: %v\n%s", description, r, debug.Stack())
			}
		}()
		work()
	})
}

// sendWithRetries returns the last error if no attempt succeeds. It only tries again if
// the email definitely wasn't sent and the server may accept it later.
func sendWithRetries(send func() error) error {
	err := send()
	for _, delay := range sendRetryDelays {
		if err == nil || email.IsPermanent(err) || errors.Is(err, email.ErrUnconfirmed) {
			break
		}
		sleep(delay)
		err = send()
	}
	return err
}

func sendVerification(address, link string) {
	err := sendWithRetries(func() error { return email.SendVerification(address, link) })
	if err != nil {
		log.Printf("failed to send sign-up email: %s", email.FailureReason(err, address))
	}
}

// sendPasswordReset emails a reset link if address has an account with a password.
func sendPasswordReset(address string) {
	ur := &models.UserRepo{}
	user, err := ur.FindByEmailWithPassword(address)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return
	}
	if err != nil {
		log.Printf("failed to load the account for a password reset: %v", err)
		return
	}

	vr := &models.VerificationRepo{}
	token, err := vr.Create(user.Email, user.Name)
	if err != nil {
		log.Printf("failed to create reset token for user %d: %v", user.ID, err)
		return
	}

	link := fmt.Sprintf("%s/set-password?token=%s&reset=true", os.Getenv("APP_URL"), token.Token)
	err = sendWithRetries(func() error { return email.SendPasswordReset(user.Email, link) })
	if err != nil {
		log.Printf("failed to send reset email to user %d: %s", user.ID, email.FailureReason(err, user.Email))
	}
}
