package reminders

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/models"
)

func Start() {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
}

// run treats an unconfirmed email as sent, because it would otherwise go out again on
// every run while the event is in the window. Other failures are retried on the next run.
func run() {
	er := models.EventRepo{}
	ar := models.AttendanceRepo{}
	appURL := os.Getenv("APP_URL")

	// Pre-event reminders (12 hours before)
	for _, event := range er.EventsInReminderWindow() {
		eventURL := eventPage(appURL, event)
		for _, user := range ar.AttendeesNeedingReminderForEvent(event.ID) {
			if err := email.SendEventReminder(user.Email, user.Name, event.Sport, event.Name, event.LocalStartTime(), eventURL); err != nil {
				log.Printf("failed to send reminder to user %d for event %d: %s", user.ID, event.ID, failureReason(err, user.Email))
				if !errors.Is(err, email.ErrUnconfirmed) {
					continue
				}
			}
			ar.MarkReminderSent(event.ID, user.ID)
		}
	}

	// Post-event rating reminders (12 hours after)
	ur := models.UserRepo{}
	for _, event := range er.EventsForRatingReminder() {
		eventURL := eventPage(appURL, event) + "/review"
		creatorName := ""
		if creator := ur.FindByID(fmt.Sprintf("%d", event.CreatorUserID)); creator != nil {
			creatorName = creator.Name
		}
		for _, user := range ar.AttendeesNeedingRatingReminderForEvent(event.ID, event.CreatorUserID) {
			if err := email.SendRatingReminder(user.Email, user.Name, event.Sport, event.Name, creatorName, eventURL); err != nil {
				log.Printf("failed to send rating reminder to user %d for event %d: %s", user.ID, event.ID, failureReason(err, user.Email))
				if !errors.Is(err, email.ErrUnconfirmed) {
					continue
				}
			}
			ar.MarkRatingReminderSent(event.ID, user.ID)
		}
	}
}

// eventPage returns the address of the event's page, e.g. https://example.com/ride/7.
func eventPage(appURL string, event *models.Event) string {
	return fmt.Sprintf("%s/%s/%d", appURL, event.Sport, event.ID)
}

// failureReason returns the error text without the recipient's address, which mail servers often quote.
func failureReason(err error, address string) string {
	return email.FailureReason(err, address)
}
