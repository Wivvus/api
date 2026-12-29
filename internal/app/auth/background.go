package auth

import (
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

func sendVerification(address, link string) {
	err := email.SendWithRetries(func() error { return email.SendVerification(address, link) })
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
	err = email.SendWithRetries(func() error { return email.SendPasswordReset(user.Email, link) })
	if err != nil {
		log.Printf("failed to send reset email to user %d: %s", user.ID, email.FailureReason(err, user.Email))
	}
}
