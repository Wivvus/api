package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	PadelLevelBeginner     = "beginner"
	PadelLevelIntermediate = "intermediate"
	PadelLevelAdvanced     = "advanced"
	PadelLevelAll          = "all"
)

const (
	minPadelMinutes = 30
	maxPadelMinutes = 480
)

// These are safe to send to the client.
var (
	errPadelRequired     = errors.New("padel details are required")
	errPadelLevel        = errors.New("level must be one of beginner, intermediate, advanced, all")
	errPadelDuration     = fmt.Errorf("length must be a whole number of minutes between %d and %d", minPadelMinutes, maxPadelMinutes)
	errPadelCourtBooked  = errors.New("say whether a court is booked")
	errPadelCourtPayment = errors.New("say whether there is anything to pay towards the court")
	errPadelCourtCost    = errors.New("court cost must be text")
)

// PadelDetails holds the padel-specific data for an event whose sport is "padel".
type PadelDetails struct {
	EventID         uint   `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Level           string `json:"level" gorm:"not null"`
	DurationMinutes int    `json:"duration_minutes" gorm:"not null"`
	// These are nil if a request doesn't answer them, which isn't the same as no.
	CourtBooked  *bool  `json:"court_booked" gorm:"not null"`
	CourtPayment *bool  `json:"court_payment" gorm:"not null"` // whether there is anything to pay towards the court
	CourtCost    string `json:"court_cost" gorm:"not null"`    // how much, in the organiser's words
}

// UnmarshalJSON explains values of the wrong type in words that people understand.
func (p *PadelDetails) UnmarshalJSON(data []byte) error {
	type plain PadelDetails
	err := json.Unmarshal(data, (*plain)(p))
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		return err
	}
	switch typeErr.Field {
	case "level":
		return errPadelLevel
	case "duration_minutes":
		return errPadelDuration
	case "court_booked":
		return errPadelCourtBooked
	case "court_payment":
		return errPadelCourtPayment
	case "court_cost":
		return errPadelCourtCost
	}
	return errPadelRequired
}

type PadelDetailsAPI struct {
	Level           string `json:"level"`
	DurationMinutes int    `json:"duration_minutes"`
	CourtBooked     *bool  `json:"court_booked"`
	CourtPayment    *bool  `json:"court_payment"`
	CourtCost       string `json:"court_cost"`
}

func (p *PadelDetails) ToAPI() *PadelDetailsAPI {
	return &PadelDetailsAPI{
		Level:           p.Level,
		DurationMinutes: p.DurationMinutes,
		CourtBooked:     p.CourtBooked,
		CourtPayment:    p.CourtPayment,
		CourtCost:       p.CourtCost,
	}
}

type PadelDetailsRepo struct{}

func (r *PadelDetailsRepo) ForEvent(eventID uint) *PadelDetails {
	return r.ForEvents([]uint{eventID})[eventID]
}

// ForEvents returns the padel details for several events, keyed by event ID.
func (r *PadelDetailsRepo) ForEvents(eventIDs []uint) map[uint]*PadelDetails {
	byEvent := map[uint]*PadelDetails{}
	if len(eventIDs) == 0 {
		return byEvent
	}
	var found []*PadelDetails
	if err := db.Where("event_id IN ?", eventIDs).Find(&found).Error; err != nil {
		log.Printf("failed to load padel details for %d events: %v", len(eventIDs), err)
		return byEvent
	}
	for _, padel := range found {
		byEvent[padel.EventID] = padel
	}
	return byEvent
}

// savePadelDetails creates or updates an event's padel details, including zero values.
func savePadelDetails(tx *gorm.DB, eventID uint, padel *PadelDetails) error {
	padel.EventID = eventID
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(padel).Error
}

// IsPadelLevelFilter reports whether events can be filtered by the level. Those for all
// levels match every one of them.
func IsPadelLevelFilter(s string) bool {
	switch s {
	case PadelLevelBeginner, PadelLevelIntermediate, PadelLevelAdvanced:
		return true
	}
	return false
}

// validatePadelDetails also trims the cost, or removes it if there is nothing to pay.
func validatePadelDetails(p *PadelDetails) error {
	if p == nil {
		return errPadelRequired
	}
	if p.Level != PadelLevelAll && !IsPadelLevelFilter(p.Level) {
		return errPadelLevel
	}
	if p.DurationMinutes < minPadelMinutes || p.DurationMinutes > maxPadelMinutes {
		return errPadelDuration
	}
	if p.CourtBooked == nil {
		return errPadelCourtBooked
	}
	if p.CourtPayment == nil {
		return errPadelCourtPayment
	}
	if !*p.CourtPayment || strings.TrimSpace(p.CourtCost) == "" {
		p.CourtCost = ""
		return nil
	}
	cost, err := cleanName("court cost", p.CourtCost)
	if err != nil {
		return err
	}
	p.CourtCost = cost
	return nil
}
