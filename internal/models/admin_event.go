package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// InvalidEditError means that an edit was refused because of its values. It is safe to
// send to the client.
type InvalidEditError struct{ error }

// AdminEvent is an event in the admin panel's list.
type AdminEvent struct {
	Event
	CreatorName   string
	AttendeeCount int64
	RatingCount   int64
	HasRoute      bool
}

type AdminEventAPI struct {
	ID            uint      `json:"id"`
	Sport         string    `json:"sport"`
	Name          string    `json:"name"`
	StartTime     time.Time `json:"start_time"`
	Timezone      string    `json:"timezone"`
	CreatorID     uint      `json:"creator_id"`
	CreatorName   string    `json:"creator_name"`
	AttendeeCount int64     `json:"attendee_count"`
	RatingCount   int64     `json:"rating_count"`
	HasRoute      bool      `json:"has_route"` // an uploaded GPX file
}

func (e *AdminEvent) ToAPI() *AdminEventAPI {
	return &AdminEventAPI{
		ID:            e.ID,
		Sport:         e.Sport,
		Name:          e.Name,
		StartTime:     e.LocalStartTime(),
		Timezone:      e.TimeLocation().String(),
		CreatorID:     e.CreatorUserID,
		CreatorName:   e.CreatorName,
		AttendeeCount: e.AttendeeCount,
		RatingCount:   e.RatingCount,
		HasRoute:      e.HasRoute,
	}
}

type AdminEventFilters struct {
	Search string // in the name of the event or its organiser
	Sport  string // empty for all sports
	// The first and last day, on the event's own calendar. Only the date is used.
	DateFrom, DateTo *time.Time
	OrganiserID      uint // 0 for all
	AttendeeID       uint // someone attending an event of someone else, or 0
}

// ForAdmin returns a page of all events, including past ones, with the latest start first,
// and how many there are on all pages. Events that start at the same time are in order of ID.
func (e *EventRepo) ForAdmin(f AdminEventFilters, limit, offset int) (events []*AdminEvent, total int64, err error) {
	q := db.Model(&Event{}).
		Joins("LEFT JOIN users ON users.id = events.creator_user_id AND users.deleted_at IS NULL")
	if f.Search != "" {
		pattern := containing(f.Search)
		q = q.Where(`(events.name ILIKE ? ESCAPE '\' OR users.name ILIKE ? ESCAPE '\')`, pattern, pattern)
	}
	if f.Sport != "" {
		q = q.Where("events.sport = ?", f.Sport)
	}
	if f.OrganiserID != 0 {
		q = q.Where("events.creator_user_id = ?", f.OrganiserID)
	}
	if f.AttendeeID != 0 {
		q = q.Where("events.creator_user_id <> ? AND events.id IN (?)", f.AttendeeID,
			db.Model(&Attendance{}).Select("event_id").Where("user_id = ?", f.AttendeeID))
	}
	if f.DateFrom != nil || f.DateTo != nil {
		dates, err := localDates(f.DateFrom, f.DateTo)
		if err != nil {
			return nil, 0, err
		}
		q = q.Where(dates)
	}
	q = q.Session(&gorm.Session{})
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = q.Select(`events.*, users.name AS creator_name,
		(SELECT COUNT(*) FROM attendances WHERE attendances.event_id = events.id) AS attendee_count,
		(SELECT COUNT(*) FROM ratings WHERE ratings.event_id = events.id) AS rating_count,
		EXISTS (SELECT 1 FROM ride_details WHERE ride_details.event_id = events.id AND route_gpx_key <> '') AS has_route`).
		Order("events.start_time DESC, events.id").Limit(limit).Offset(offset).Scan(&events).Error
	return events, total, err
}

// likeEscaper makes a text match only itself in a LIKE pattern with a backslash as the
// escape character.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// containing returns the LIKE pattern, with a backslash as the escape character, for
// everything that has the text in it.
func containing(text string) string { return "%" + likeEscaper.Replace(text) + "%" }

// localDates matches the events that start on or between two days of their own calendar;
// nil means no limit. The days are worked out here for each timezone, because Postgres
// doesn't always know the same timezones, and fails if it doesn't know one.
func localDates(from, to *time.Time) (*gorm.DB, error) {
	var zones []string
	if err := db.Model(&Event{}).Distinct().Pluck("COALESCE(timezone, '')", &zones).Error; err != nil {
		return nil, err
	}
	dates := db.Where("FALSE")
	for _, zone := range zones {
		loc := (&Event{Timezone: zone}).TimeLocation()
		q := db.Where("COALESCE(events.timezone, '') = ?", zone)
		if from != nil {
			q = q.Where("events.start_time >= ?", startOfDay(*from, 0, loc))
		}
		if to != nil {
			q = q.Where("events.start_time < ?", startOfDay(*to, 1, loc))
		}
		dates = dates.Or(q)
	}
	return dates, nil
}

// startOfDay returns when the day that is a number of days after date starts in loc.
func startOfDay(date time.Time, days int, loc *time.Location) time.Time {
	year, month, day := date.AddDate(0, 0, days).Date()
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	if start.Day() != day {
		// The clocks skip midnight, so the day starts when they change.
		_, start = start.ZoneBounds()
	}
	return start
}

// UpdateAsAdmin does the same as Update for an admin's edit, which can also be of a past
// event, and records what changed. If nothing did, nothing is saved. Only the ID, the
// editable fields and the timezone of event are used. The error is an InvalidEditError if
// the edit isn't valid.
func (e *EventRepo) UpdateAsAdmin(admin *User, event *Event, details SportDetails, options []string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		existing, err := lockEvent(tx, event.ID)
		if err != nil {
			return err
		}
		event.Model = existing.Model
		event.Sport = existing.Sport
		event.CreatorUserID = existing.CreatorUserID
		if err := validateEdit(existing, event, details); err != nil {
			return InvalidEditError{err}
		}

		old := SportDetails{Ride: &RideDetails{}, Padel: &PadelDetails{}}
		switch existing.Sport {
		case SportRide:
			err = tx.Omit("RoutePolyline").First(old.Ride, "event_id = ?", event.ID).Error
		case SportPadel:
			err = tx.First(old.Padel, "event_id = ?", event.ID).Error
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		oldOptions := []string{}
		err = tx.Model(&EventOption{}).Where("event_id = ?", event.ID).Order("sort_order, id").Pluck("text", &oldOptions).Error
		if err != nil {
			return err
		}
		changes := eventChanges(existing, event, old, details, oldOptions, options)
		if len(changes) == 0 {
			*event = *existing
			return nil
		}
		if err := updateEvent(tx, event, details, options); err != nil {
			return err
		}
		return recordAdminAction(tx, admin, AdminEdited, existing.Sport, existing.ID, existing.Name, changes)
	})
}

// validateEdit does the same as ValidateEvent, but the start time can stay as it is.
func validateEdit(existing, event *Event, details SportDetails) error {
	const clock = "2006-01-02T15:04"
	sameClock := event.LocalStartTime().Format(clock) == existing.LocalStartTime().Format(clock)
	if sameClock && event.Timezone == existing.Timezone {
		// Forms leave out the seconds, and can't tell which one of the hours is meant that
		// repeat when the clocks go back.
		event.StartTime = existing.StartTime
	}
	// Moving the pin of a past event to another timezone leaves the time on the clock alone.
	unchanged := event.StartTime.Equal(existing.StartTime) || (sameClock && existing.StartTime.Before(time.Now()))
	return validateEvent(event, details, unchanged)
}

// Recipient is someone to email.
type Recipient struct {
	UserID      uint
	Name, Email string
}

// Deletion is what is left to do after an admin has deleted an event.
type Deletion struct {
	Event *Event
	// Recipients are the organiser and everyone attending, with each address only once. It
	// is empty if the event had already started.
	Recipients []Recipient
	// GPXKeys are of the event's stored GPX files, which are no longer used and should be deleted.
	GPXKeys []string
}

// DeleteAsAdmin deletes an event, which can also be a past one, and records it. It returns
// gorm.ErrRecordNotFound if the event no longer exists, also when it is being deleted
// at the same time.
func (e *EventRepo) DeleteAsAdmin(admin *User, eventID uint) (*Deletion, error) {
	deletion := &Deletion{}
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		// Anyone who is joining has either finished by now, or finds that the event is gone.
		if deletion.Event, err = lockEvent(tx, eventID); err != nil {
			return err
		}
		if deletion.Event.StartTime.After(time.Now()) {
			if deletion.Recipients, err = recipients(tx, deletion.Event); err != nil {
				return err
			}
		}
		if deletion.GPXKeys, err = deleteEvents(tx, "id = ?", eventID); err != nil {
			return err
		}
		changes := AdminChanges{}
		if len(deletion.GPXKeys) > 0 {
			changes["gpx_route"] = routeRemoved
		}
		return recordAdminAction(tx, admin, AdminDeleted, deletion.Event.Sport, eventID, deletion.Event.Name, changes)
	})
	if err != nil {
		return nil, err
	}
	return deletion, nil
}

// lockEvent loads an event for a change. Other changes to it wait until the transaction ends.
func lockEvent(tx *gorm.DB, eventID uint) (*Event, error) {
	event := &Event{}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(event, "id = ?", eventID).Error
	return event, err
}

// recipients returns the organiser and everyone attending, with each address only once.
func recipients(tx *gorm.DB, event *Event) ([]Recipient, error) {
	var users []*User
	err := tx.Where("id = ? OR id IN (?)", event.CreatorUserID,
		tx.Model(&Attendance{}).Select("user_id").Where("event_id = ?", event.ID)).
		Where("email <> ''").Order("id").Find(&users).Error
	if err != nil {
		return nil, fmt.Errorf("failed to load whom to email: %w", err)
	}
	found, seen := []Recipient{}, map[string]bool{}
	for _, user := range users {
		// Someone can have an account with a password and another one with Google.
		address := lowerASCII(strings.TrimSpace(user.Email))
		if address == "" || seen[address] {
			continue
		}
		seen[address] = true
		found = append(found, Recipient{UserID: user.ID, Name: user.Name, Email: user.Email})
	}
	return found, nil
}
