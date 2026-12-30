package models

import (
	"slices"
	"time"

	"gorm.io/gorm"
)

const (
	AdminEdited  = "edit"
	AdminDeleted = "delete"
)

const (
	routeAdded    = "added"
	routeReplaced = "replaced"
	routeRemoved  = "removed"
)

// AdminAction records a change that an admin made to something that isn't necessarily
// theirs. It is saved in the same transaction as the change.
type AdminAction struct {
	ID        uint      `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"not null"`
	// The name and address the admin had at the time, as their account may be deleted.
	AdminUserID uint   `gorm:"not null"`
	AdminName   string `gorm:"not null"`
	AdminEmail  string `gorm:"not null"`
	Action      string `gorm:"not null"` // one of the constants above
	TargetKind  string `gorm:"not null"` // "user", or for events their sport
	TargetID    uint   `gorm:"not null"`
	TargetName  string `gorm:"not null"` // before the change
	// Changes holds only what changed, and the events that were deleted along with a user. It
	// must not say who attends an event, or hold a user's email address, or a GPX route or its key.
	Changes AdminChanges `gorm:"type:jsonb;serializer:json"`
}

// AdminChanges holds an AdminChange for each changed field, or a word if the values
// themselves can't be stored.
type AdminChanges map[string]any

type AdminChange struct {
	Old any `json:"old"`
	New any `json:"new"`
}

func recordAdminAction(tx *gorm.DB, admin *User, action, kind string, id uint, name string, changes AdminChanges) error {
	return tx.Create(&AdminAction{
		AdminUserID: admin.ID,
		AdminName:   admin.Name,
		AdminEmail:  admin.Email,
		Action:      action,
		TargetKind:  kind,
		TargetID:    id,
		TargetName:  name,
		Changes:     changes,
	}).Error
}

// eventChanges compares an event as it is stored with an edit. Both have the details
// of the event's sport.
func eventChanges(old, edited *Event, oldDetails, editedDetails SportDetails, oldOptions, editedOptions []string) AdminChanges {
	changes := AdminChanges{}
	add := func(field string, changed bool, oldValue, newValue any) {
		if changed {
			changes[field] = AdminChange{Old: oldValue, New: newValue}
		}
	}
	add("name", old.Name != edited.Name, old.Name, edited.Name)
	add("description", old.Description != edited.Description, old.Description, edited.Description)
	add("start_time", !old.StartTime.Equal(edited.StartTime), old.LocalStartTime(), edited.LocalStartTime())
	add("timezone", old.Timezone != edited.Timezone, old.Timezone, edited.Timezone)
	add("distance_km", old.DistanceKm != edited.DistanceKm, old.DistanceKm, edited.DistanceKm)
	add("pace_min_km", old.PaceMinKm != edited.PaceMinKm, old.PaceMinKm, edited.PaceMinKm)
	add("all_paces", old.AllPaces != edited.AllPaces, old.AllPaces, edited.AllPaces)
	add("location", old.Location != edited.Location, old.Location, edited.Location)
	add("max_attendees", !equalOrNil(old.MaxAttendees, edited.MaxAttendees), old.MaxAttendees, edited.MaxAttendees)
	// Empty options aren't saved.
	editedOptions = slices.DeleteFunc(slices.Clone(editedOptions), func(text string) bool { return text == "" })
	add("options", !slices.Equal(oldOptions, editedOptions), oldOptions, editedOptions)
	switch old.Sport {
	case SportRide:
		oldRide, editedRide := oldDetails.Ride, editedDetails.Ride
		add("ride_type", oldRide.RideType != editedRide.RideType, oldRide.RideType, editedRide.RideType)
		add("avg_speed_kmh", oldRide.AvgSpeedKmh != editedRide.AvgSpeedKmh, oldRide.AvgSpeedKmh, editedRide.AvgSpeedKmh)
		add("all_speeds", oldRide.AllSpeeds != editedRide.AllSpeeds, oldRide.AllSpeeds, editedRide.AllSpeeds)
		add("elevation_gain_m", oldRide.ElevationGainM != editedRide.ElevationGainM, oldRide.ElevationGainM, editedRide.ElevationGainM)
		add("route_url", oldRide.RouteURL != editedRide.RouteURL, oldRide.RouteURL, editedRide.RouteURL)
	case SportPadel:
		oldPadel, editedPadel := oldDetails.Padel, editedDetails.Padel
		add("all_levels", !equalOrNil(oldPadel.AllLevels, editedPadel.AllLevels), oldPadel.AllLevels, editedPadel.AllLevels)
		add("level_min", !equalOrNil(oldPadel.LevelMin, editedPadel.LevelMin), oldPadel.LevelMin, editedPadel.LevelMin)
		add("level_max", !equalOrNil(oldPadel.LevelMax, editedPadel.LevelMax), oldPadel.LevelMax, editedPadel.LevelMax)
		add("duration_minutes", oldPadel.DurationMinutes != editedPadel.DurationMinutes, oldPadel.DurationMinutes, editedPadel.DurationMinutes)
		add("court_booked", !equalOrNil(oldPadel.CourtBooked, editedPadel.CourtBooked), oldPadel.CourtBooked, editedPadel.CourtBooked)
		add("court_venue", oldPadel.CourtVenue != editedPadel.CourtVenue, oldPadel.CourtVenue, editedPadel.CourtVenue)
		add("court_name", oldPadel.CourtName != editedPadel.CourtName, oldPadel.CourtName, editedPadel.CourtName)
		add("price_per_player", !equalOrNil(oldPadel.PricePerPlayer, editedPadel.PricePerPlayer), oldPadel.PricePerPlayer, editedPadel.PricePerPlayer)
		add("currency", oldPadel.Currency != editedPadel.Currency, oldPadel.Currency, editedPadel.Currency)
	}
	return changes
}

func equalOrNil[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
