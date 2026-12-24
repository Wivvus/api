package models

import (
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SportRun  = "run"
	SportRide = "ride"
)

type Events []*Event

func (e Events) ToAPI() []*EventAPIDecorator {
	ret := []*EventAPIDecorator{}

	rideIDs := []uint{}
	for _, ev := range e {
		if ev.Sport == SportRide {
			rideIDs = append(rideIDs, ev.ID)
		}
	}
	rdr := &RideDetailsRepo{}
	rides := rdr.ForEvents(rideIDs)

	for _, ev := range e {
		ret = append(ret, ev.toAPI(rides[ev.ID]))
	}
	return ret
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
	CreatorUserID uint      `json:"creator_id"`
	Timezone      string    `json:"timezone"`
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
	Location         Location          `json:"location"`
	Address          *AddressAPI       `json:"address"`
	CreatorID        uint              `json:"creator_id"`
	CreatorName      string            `json:"creator_name"`
	CreatorAvatarURL string            `json:"creator_avatar_url"`
	AttendeeCount    int64             `json:"attendee_count"`
	CreatorRating    *float64          `json:"creator_rating"`
	Options          []*EventOptionAPI `json:"options"`
}

func (e *Event) ToAPI() *EventAPIDecorator {
	var ride *RideDetails
	if e.Sport == SportRide {
		rdr := &RideDetailsRepo{}
		ride = rdr.ForEvent(e.ID)
	}
	return e.toAPI(ride)
}

func (e *Event) toAPI(ride *RideDetails) *EventAPIDecorator {
	ar := &AttendanceRepo{}
	rr := &RatingRepo{}
	ur := &UserRepo{}
	or := &EventOptionRepo{}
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
		AttendeeCount:    ar.CountForEvent(e.ID),
		CreatorRating:    rr.AverageForCreator(e.CreatorUserID),
		Options:          or.ForEvent(e.ID),
	}
	ret.setSportFields(e, ride)
	return ret
}

// setSportFields sets the sport and the fields that only apply to that sport.
func (d *EventAPIDecorator) setSportFields(e *Event, ride *RideDetails) {
	d.Sport = e.Sport
	if e.Sport == SportRide {
		if ride != nil {
			d.Ride = ride.ToAPI()
		}
		return
	}
	d.PaceMinKm = &e.PaceMinKm
	d.AllPaces = &e.AllPaces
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

// Create saves a new event with its options, and marks its creator as
// attending. ride is only used for rides; pass nil for runs. Either everything
// is saved or nothing is.
func (e *EventRepo) Create(event *Event, ride *RideDetails, options []string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(event).Error; err != nil {
			return err
		}
		if event.Sport == SportRide {
			if err := saveRideDetails(tx, event.ID, ride); err != nil {
				return err
			}
		}
		if err := replaceOptions(tx, event.ID, options); err != nil {
			return err
		}
		return attend(tx, event.ID, event.CreatorUserID, nil)
	})
}

// Update saves changes to an existing event and its options, and refreshes
// event with the values as stored, which can differ slightly (e.g. in timestamp
// precision). ride is only used for rides; pass nil for runs. Either everything
// is saved or nothing is. It returns gorm.ErrRecordNotFound if the event no
// longer exists.
func (e *EventRepo) Update(event *Event, ride *RideDetails, options []string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// Columns are listed because GORM otherwise skips zero values.
		result := tx.Model(event).
			Clauses(clause.Returning{}).
			Select("Name", "Description", "StartTime", "Timezone", "DistanceKm", "PaceMinKm", "AllPaces", "Lat", "Long").
			Updates(event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if event.Sport == SportRide {
			if err := saveRideDetails(tx, event.ID, ride); err != nil {
				return err
			}
		}
		return replaceOptions(tx, event.ID, options)
	})
}

// Filters narrows an event listing. The pace filters only affect runs, and the
// speed and ride type filters only affect rides.
type Filters struct {
	Sport     string // empty for all sports
	MinLength float64
	MaxLength float64
	MinPace   float64
	MaxPace   float64
	MinSpeed  float64
	MaxSpeed  float64
	RideType  string
	DateFrom  *time.Time
}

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
		q = q.Where("distance_km >= ?", f.MinLength)
	}
	if f.MaxLength > 0 {
		q = q.Where("distance_km <= ?", f.MaxLength)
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
	return q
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
// the event's sport, and trims the event's name. ride is only used for rides;
// pass nil for runs.
func ValidateEvent(e *Event, ride *RideDetails) error {
	name, err := cleanName("event name", e.Name)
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
	if e.StartTime.Before(time.Now()) {
		return fmt.Errorf("start time must be in the future")
	}
	switch e.Sport {
	case SportRun:
		return nil
	case SportRide:
		return validateRideDetails(ride)
	default:
		return fmt.Errorf("sport must be one of run, ride")
	}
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
