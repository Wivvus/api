package models

import (
	"strings"

	"gorm.io/gorm"
)

const (
	SportRun   = "run"
	SportRide  = "ride"
	SportPadel = "padel"
)

// Sports are all the sports that an event can have.
var Sports = []string{SportRun, SportRide, SportPadel}

// SportNames lists the sports for error texts.
var SportNames = strings.Join(Sports, ", ")

// EventNoun returns what to call an event of the sport in a sentence. An s makes it plural.
func EventNoun(sport string) string {
	if sport == SportPadel {
		return "padel event"
	}
	return sport
}

// SportDetails holds what only applies to one sport. Only the details of the event's own
// sport are used; the others can be nil.
type SportDetails struct {
	Ride  *RideDetails
	Padel *PadelDetails
}

func saveSportDetails(tx *gorm.DB, event *Event, details SportDetails) error {
	switch event.Sport {
	case SportRide:
		return saveRideDetails(tx, event.ID, details.Ride)
	case SportPadel:
		return savePadelDetails(tx, event.ID, details.Padel)
	}
	return nil
}
