package models

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrInvalidMaxAttendees is safe to send to the client.
var ErrInvalidMaxAttendees = errors.New("the maximum number of people must be a whole number between 2 and 10,000, or empty for no limit")

type Events []*Event

// ToAPI returns an error if the sign-up options or padel details can't be loaded, as edit forms
// send them back, which would save the wrong ones.
func (e Events) ToAPI() ([]*EventAPIDecorator, error) {
	ret := []*EventAPIDecorator{}

	ids := map[string][]uint{}
	for _, ev := range e {
		ids[ev.Sport] = append(ids[ev.Sport], ev.ID)
	}
	rdr := &RideDetailsRepo{}
	rides := rdr.ForEvents(ids[SportRide])
	padel, err := loadPadelDetails(db, ids[SportPadel]...)
	if err != nil {
		return nil, err
	}

	for _, ev := range e {
		joining, err := loadJoining(db, ev, padel[ev.ID])
		if err != nil {
			return nil, err
		}
		ret = append(ret, ev.toAPI(rides[ev.ID], joining))
	}
	return ret, nil
}

type Event struct {
	gorm.Model
	// Sport is decided by the server, not bound from requests. The column
	// default also backfills events that predate the column as runs.
	Sport         string    `json:"-" gorm:"not null;default:run"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	StartTime     time.Time `json:"start_time"`
	DistanceKm    float64   `json:"distance_km"`
	PaceMinKm     float64   `json:"pace_min_km"`
	AllPaces      bool      `json:"all_paces"`
	Location      Location  `json:"location" gorm:"embedded"`
	CreatorUserID uint      `json:"creator_id" gorm:"uniqueIndex:idx_events_creation_key,priority:1"`
	Timezone      string    `json:"timezone"`
	// MaxAttendees limits how many people can choose the first option, or join if there are no
	// options, including the organiser. Nil means no limit. EventOption has the other limits.
	MaxAttendees *int `json:"-"`
	// PerOption means that the options were saved with their own maximum and price. Otherwise the
	// price in PadelDetails is for all of them, as for all events from before that was possible.
	PerOption bool `json:"-" gorm:"not null;default:false"`
	// CreationKey identifies the form that the event was created from, so that a
	// repeated request doesn't create it again. Nil if the client sent no key.
	CreationKey *string `json:"-" gorm:"size:64;uniqueIndex:idx_events_creation_key,priority:2"`
}

type EventAPIDecorator struct {
	ID               uint              `json:"id"`
	Sport            string            `json:"sport"`
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	StartTime        time.Time         `json:"start_time"`
	Timezone         string            `json:"timezone"`
	DistanceKm       float64           `json:"distance_km"`
	PaceMinKm        *float64          `json:"pace_min_km,omitempty"` // runs only
	AllPaces         *bool             `json:"all_paces,omitempty"`   // runs only
	Ride             *RideDetailsAPI   `json:"ride,omitempty"`        // rides only
	Padel            *PadelDetailsAPI  `json:"padel,omitempty"`       // padel only
	Location         Location          `json:"location"`
	Address          *AddressAPI       `json:"address"`
	CreatorID        uint              `json:"creator_id"`
	CreatorName      string            `json:"creator_name"`
	CreatorAvatarURL string            `json:"creator_avatar_url"`
	AttendeeCount    int64             `json:"attendee_count"`
	MaxAttendees     *int              `json:"max_attendees"` // see legacyMax
	CreatorRating    *float64          `json:"creator_rating"`
	Options          []*EventOptionAPI `json:"options"` // only for older websites, like MaxAttendees
	// SignUpOptions always has at least one.
	SignUpOptions []*SignUpOptionAPI `json:"sign_up_options"`
}

// ToAPI returns an error in the same cases as Events.ToAPI.
func (e *Event) ToAPI() (*EventAPIDecorator, error) {
	joining, err := loadEventJoining(db, e)
	if err != nil {
		return nil, err
	}
	return e.answer(joining), nil
}

// answer does the rest of ToAPI, which can't fail. For a change, joining is loaded in the same
// transaction, so that a change that was saved is never answered with an error.
func (e *Event) answer(joining *eventJoining) *EventAPIDecorator {
	var ride *RideDetails
	if e.Sport == SportRide {
		rdr := &RideDetailsRepo{}
		ride = rdr.ForEvent(e.ID)
	}
	return e.toAPI(ride, joining)
}

func (e *Event) toAPI(ride *RideDetails, joining *eventJoining) *EventAPIDecorator {
	rr := &RatingRepo{}
	ur := &UserRepo{}
	pr := &PinAddressRepo{}
	creator := ur.FindByID(fmt.Sprintf("%d", e.CreatorUserID))
	creatorName := ""
	creatorAvatarURL := ""
	if creator != nil {
		creatorName = creator.Name
		creatorAvatarURL = creator.AvatarURL
	}
	ret := &EventAPIDecorator{
		ID:               e.ID,
		Name:             e.Name,
		Description:      e.Description,
		StartTime:        e.LocalStartTime(),
		Timezone:         e.TimeLocation().String(),
		DistanceKm:       e.DistanceKm,
		Location:         e.Location,
		Address:          pr.ForLocation(e.Location),
		CreatorID:        e.CreatorUserID,
		CreatorName:      creatorName,
		CreatorAvatarURL: creatorAvatarURL,
		MaxAttendees:     legacyMax(e, joining.options),
		CreatorRating:    rr.AverageForCreator(e.CreatorUserID),
		Options:          textsAPI(joining.options),
		SignUpOptions:    joining.optionsAPI(),
	}
	for _, count := range joining.counts {
		ret.AttendeeCount += count
	}
	ret.setSportFields(e, SportDetails{Ride: ride, Padel: joining.padel})
	return ret
}

// setSportFields sets the sport and the fields that only apply to that sport.
func (d *EventAPIDecorator) setSportFields(e *Event, details SportDetails) {
	d.Sport = e.Sport
	switch e.Sport {
	case SportRide:
		if details.Ride != nil {
			d.Ride = details.Ride.ToAPI()
		}
	case SportPadel:
		if details.Padel != nil {
			d.Padel = details.Padel.ToAPI()
		}
	default:
		d.PaceMinKm = &e.PaceMinKm
		d.AllPaces = &e.AllPaces
	}
}

type EventRepo struct {
}

// FindByID returns gorm.ErrRecordNotFound if the ID is invalid or the event
// doesn't exist. Any other error means that the lookup itself failed.
func (e *EventRepo) FindByID(id string) (*Event, error) {
	eventID, err := parseID(id)
	if err != nil {
		return nil, gorm.ErrRecordNotFound
	}
	event := &Event{}
	if err := db.First(event, "id = ?", eventID).Error; err != nil {
		return nil, err
	}
	return event, nil
}

// RepeatError means that an event was already created with the same creation key,
// but can no longer be changed by creating it again. It is safe to send to the client.
type RepeatError string

func (e RepeatError) Error() string { return string(e) }

const (
	ErrRepeatDeleted RepeatError = "this event was already created, and has since been deleted"
	ErrRepeatStarted RepeatError = "this event was already created, and has since started"
	ErrRepeatEdited  RepeatError = "this event was already created, and has since been edited"
	ErrRepeatSport   RepeatError = "this event was already created, for another sport"
)

// Create saves a new event with its options, and marks its creator as attending.
// If the creator already has an event with the same creation key, that one is
// updated instead and created is false, or a RepeatError is returned. If the
// creator's account no longer exists, the error is ErrUserDeleted. Either
// everything is saved or nothing is. The answer is the event for the client.
func (e *EventRepo) Create(event *Event, details SportDetails, signUp SignUp) (answer *EventAPIDecorator, created bool, err error) {
	var joining *eventJoining
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := keepUser(tx, event.CreatorUserID); err != nil {
			return err
		}
		options, err := signUp.resolve(&savedEvent{event: &Event{}}, event, details)
		if err != nil {
			return err
		}
		insert := tx
		if event.CreationKey != nil {
			// If the same key is being saved at the same time, this waits for that
			// transaction, and only inserts the event if it is rolled back.
			insert = tx.Clauses(clause.OnConflict{DoNothing: true})
		}
		result := insert.Create(event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			err := repeatCreate(tx, event, func(existing *Event) error { return updateEvent(tx, existing, event, details, signUp) })
			if err != nil {
				return err
			}
			joining, err = loadEventJoining(tx, event)
			return err
		}
		if err := saveSportDetails(tx, event, details); err != nil {
			return err
		}
		if err := saveOptions(tx, event.ID, options); err != nil {
			return err
		}
		created = true
		if err := attend(tx, event, event.CreatorUserID, nil); err != nil {
			return err
		}
		joining, err = loadEventJoining(tx, event)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return event.answer(joining), created, nil
}

// repeatCreate points event at the one already created with its key, and calls
// update to save its details there. Attendance is left alone, as the creator may
// have dropped out since.
func repeatCreate(tx *gorm.DB, event *Event, update func(existing *Event) error) error {
	existing := &Event{}
	err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
		First(existing, "creator_user_id = ? AND creation_key = ?", event.CreatorUserID, event.CreationKey).Error
	if err != nil {
		return err
	}
	switch {
	case existing.Sport != event.Sport:
		return ErrRepeatSport
	case existing.DeletedAt.Valid:
		return ErrRepeatDeleted
	case existing.StartTime.Before(time.Now()):
		return ErrRepeatStarted
	case !existing.UpdatedAt.Equal(existing.CreatedAt):
		// A browser can resend a request late, which must not undo the edit.
		return ErrRepeatEdited
	}
	event.Model = existing.Model
	if err := update(existing); err != nil {
		return err
	}
	// Repeats don't count as edits.
	return tx.Model(event).UpdateColumn("updated_at", existing.CreatedAt).Error
}

// Update saves changes to an existing event and its options, and refreshes
// event with the values as stored, which can differ slightly (e.g. in timestamp
// precision). Either everything is saved or nothing is. It returns
// gorm.ErrRecordNotFound if the event no longer exists, and ErrUnknownOption or
// ErrOptionsPerOption if the options can't be saved. The answer is the event for the client.
func (e *EventRepo) Update(event *Event, details SportDetails, signUp SignUp) (answer *EventAPIDecorator, err error) {
	var joining *eventJoining
	err = db.Transaction(func(tx *gorm.DB) error {
		// Nobody can join or change their option until this is done.
		existing, err := lockEvent(tx, event.ID)
		if err != nil {
			return err
		}
		if err := updateEvent(tx, existing, event, details, signUp); err != nil {
			return err
		}
		joining, err = loadEventJoining(tx, event)
		return err
	})
	if err != nil {
		return nil, err
	}
	return event.answer(joining), nil
}

// updateEvent does the work of Update, for an event that is locked.
func updateEvent(tx *gorm.DB, existing, event *Event, details SportDetails, signUp SignUp) error {
	saved, err := loadSaved(tx, existing)
	if err != nil {
		return err
	}
	options, err := signUp.resolve(saved, event, details)
	if err != nil {
		return err
	}
	return saveEvent(tx, event, details, saved.options, options)
}

func saveEvent(tx *gorm.DB, event *Event, details SportDetails, oldOptions, options []*EventOption) error {
	// Columns are listed because GORM otherwise skips zero values.
	result := tx.Model(event).
		Clauses(clause.Returning{}).
		Select("Name", "Description", "StartTime", "Timezone", "DistanceKm", "PaceMinKm", "AllPaces", "Lat", "Long", "MaxAttendees", "PerOption").
		Updates(event)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	if err := saveSportDetails(tx, event, details); err != nil {
		return err
	}
	// People without an option get the first one as it was, before that can be another one.
	if err := settleChoices(tx, event.ID, oldOptions); err != nil {
		return err
	}
	return saveOptions(tx, event.ID, options)
}

// Filters narrows an event listing. The pace filters only affect runs, the speed
// and ride type filters only affect rides, and the level only affects padel. The
// length filters affect every sport that has a distance, so not padel.
type Filters struct {
	Sport     string // empty for all sports
	MinLength float64
	MaxLength float64
	MinPace   float64
	MaxPace   float64
	MinSpeed  float64
	MaxSpeed  float64
	RideType  string
	Level     float64 // 0 for no filter; also matches events for all levels
	DateFrom  *time.Time
}

// applyFilters limits a listing to the upcoming events that match the filters,
// soonest first. Events that start at the same time are in order of ID.
func applyFilters(q *gorm.DB, f Filters) *gorm.DB {
	now := time.Now()
	start := now
	if f.DateFrom != nil && f.DateFrom.After(now) {
		start = *f.DateFrom
	}
	q = q.Where("start_time >= ?", start)
	if f.Sport != "" {
		q = q.Where("sport = ?", f.Sport)
	}
	if f.MinLength > 0 {
		q = q.Where("sport = ? OR distance_km >= ?", SportPadel, f.MinLength)
	}
	if f.MaxLength > 0 {
		q = q.Where("sport = ? OR distance_km <= ?", SportPadel, f.MaxLength)
	}
	if f.MinPace > 0 {
		q = q.Where("sport <> ? OR all_paces = true OR pace_min_km >= ?", SportRun, f.MinPace)
	}
	if f.MaxPace > 0 {
		q = q.Where("sport <> ? OR all_paces = true OR pace_min_km <= ?", SportRun, f.MaxPace)
	}
	if f.MinSpeed > 0 || f.MaxSpeed > 0 || f.RideType != "" {
		q = q.Joins("LEFT JOIN ride_details ON ride_details.event_id = events.id")
	}
	if f.MinSpeed > 0 {
		q = q.Where("sport <> ? OR all_speeds = true OR avg_speed_kmh >= ?", SportRide, f.MinSpeed)
	}
	if f.MaxSpeed > 0 {
		q = q.Where("sport <> ? OR all_speeds = true OR avg_speed_kmh <= ?", SportRide, f.MaxSpeed)
	}
	if f.RideType != "" {
		q = q.Where("sport <> ? OR ride_type = ?", SportRide, f.RideType)
	}
	if f.Level != 0 {
		q = q.Joins("LEFT JOIN padel_details ON padel_details.event_id = events.id").
			Where("sport <> ? OR all_levels = true OR ? BETWEEN level_min AND level_max", SportPadel, f.Level)
	}
	return q.Order("events.start_time, events.id")
}

func (e *EventRepo) All(f Filters) (Events, error) {
	events := Events{}
	err := applyFilters(db, f).Find(&events).Error
	return events, err
}

type BoundingBox struct {
	LatMin, LatMax, LngMin, LngMax float64
}

func (e *EventRepo) AllInBounds(b BoundingBox, f Filters) (Events, error) {
	events := Events{}
	q := applyFilters(db, f)
	err := q.Where("lat BETWEEN ? AND ? AND long BETWEEN ? AND ?",
		b.LatMin, b.LatMax, b.LngMin, b.LngMax,
	).Find(&events).Error
	return events, err
}

// ValidateEvent validates the fields shared by all sports plus those specific to
// the event's sport, trims the event's name, and tidies the details of a padel event.
func ValidateEvent(e *Event, details SportDetails, signUp SignUp) error {
	return validateEvent(e, details, signUp, false)
}

func validateEvent(e *Event, details SportDetails, signUp SignUp, allowPast bool) error {
	name, err := cleanName("event name", e.Name, maxNameLength)
	if err != nil {
		return err
	}
	e.Name = name
	if e.Location.Lat == 0 && e.Location.Long == 0 {
		return fmt.Errorf("location is required")
	}
	if e.StartTime.IsZero() {
		return fmt.Errorf("start time is required")
	}
	if !allowPast && e.StartTime.Before(time.Now()) {
		return fmt.Errorf("start time must be in the future")
	}
	if e.MaxAttendees != nil && (*e.MaxAttendees < minFirstMax || *e.MaxAttendees > maxOptionMax) {
		return ErrInvalidMaxAttendees
	}
	if err := signUp.validate(e.Sport); err != nil {
		return err
	}
	switch e.Sport {
	case SportRun:
		return nil
	case SportRide:
		return validateRideDetails(details.Ride)
	case SportPadel:
		return validatePadelDetails(details.Padel, signUp.Options)
	default:
		return fmt.Errorf("sport must be one of %s", SportNames)
	}
}

var creationKeyFormat = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// ValidateCreationKey checks a creation key sent by a client. Nil means that none was sent.
func ValidateCreationKey(key *string) error {
	if key != nil && !creationKeyFormat.MatchString(*key) {
		return errors.New("creation_key must be 16 to 64 letters, digits, hyphens or underscores")
	}
	return nil
}

func (e *EventRepo) EventsForRatingReminder() Events {
	events := Events{}
	now := time.Now()
	windowStart := now.Add(-(12*time.Hour + 30*time.Minute))
	windowEnd := now.Add(-(11*time.Hour + 30*time.Minute))
	db.Where("start_time BETWEEN ? AND ?", windowStart, windowEnd).Find(&events)
	return events
}

func (e *EventRepo) EventsInReminderWindow() Events {
	events := Events{}
	now := time.Now()
	windowStart := now.Add(11*time.Hour + 30*time.Minute)
	windowEnd := now.Add(12*time.Hour + 30*time.Minute)
	db.Where("start_time BETWEEN ? AND ?", windowStart, windowEnd).Find(&events)
	return events
}

func (e *EventRepo) AllByCreator(userID uint) (Events, error) {
	events := Events{}
	err := db.Where("creator_user_id = ?", userID).Order("start_time DESC").Find(&events).Error
	return events, err
}

// DeleteByID returns the keys of the event's stored GPX files, which are no longer
// used and should be deleted.
func (e *EventRepo) DeleteByID(id string) (gpxKeys []string, err error) {
	eventID, err := parseID(id)
	if err != nil {
		return nil, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		gpxKeys, err = deleteEvents(tx, "id = ?", eventID)
		return err
	})
	return gpxKeys, err
}

// deleteEvents deletes the matching events and returns the keys of their GPX files.
func deleteEvents(tx *gorm.DB, query string, args ...any) ([]string, error) {
	var deleted []*Event
	err := tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).
		Where(query, args...).Delete(&deleted).Error
	if err != nil {
		return nil, err
	}
	return clearRoutes(tx, deleted)
}
