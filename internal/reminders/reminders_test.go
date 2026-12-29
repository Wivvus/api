package reminders

import (
	"errors"
	"testing"

	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

func TestEventPage(t *testing.T) {
	for sport, want := range map[string]string{
		models.SportRun:   "https://example.com/run/7",
		models.SportRide:  "https://example.com/ride/7",
		models.SportPadel: "https://example.com/padel/7",
	} {
		if got := eventPage("https://example.com", &models.Event{Model: gorm.Model{ID: 7}, Sport: sport}); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestFailureReason(t *testing.T) {
	tests := []struct {
		name, err, address, want string
	}{
		{"address quoted", "550 5.1.1 <zoe+run@example.com> unknown user", "zoe+run@example.com", "550 5.1.1 <[recipient]> unknown user"},
		{"different case", "550 zoe@example.com unknown user", "Zoe@Example.com", "550 [recipient] unknown user"},
		{"more than once", "550 zoe@example.com\nzoe@example.com unknown", "zoe@example.com", "550 [recipient]\n[recipient] unknown"},
		{"no address quoted", "dial tcp 127.0.0.1:25: connect: connection refused", "zoe@example.com", "dial tcp 127.0.0.1:25: connect: connection refused"},
		{"user without an address", "501 syntax error", "", "501 syntax error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := failureReason(errors.New(tt.err), tt.address); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
