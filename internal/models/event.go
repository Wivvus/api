package models

import (
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Events []*Event

func (e Events) ToAPI() []*EventAPIDecorator {
	ret := []*EventAPIDecorator{}

	for _, ev := range e {
		ret = append(ret, ev.ToAPI())
	}
	return ret
}

type Event struct {
	gorm.Model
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
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	StartTime        time.Time         `json:"start_time"`
	Timezone         string            `json:"timezone"`
	DistanceKm       float64           `json:"distance_km"`
	PaceMinKm        float64           `json:"pace_min_km"`
	AllPaces         bool              `json:"all_paces"`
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
	return &EventAPIDecorator{
		ID:               e.ID,
		Name:             e.Name,
		Description:      e.Description,
		StartTime:        e.LocalStartTime(),
		Timezone:         e.TimeLocation().String(),
		DistanceKm:       e.DistanceKm,
		PaceMinKm:        e.PaceMinKm,
		AllPaces:         e.AllPaces,
		Location:         e.Location,
		Address:          pr.ForLocation(e.Location),
		CreatorID:        e.CreatorUserID,
		CreatorName:      creatorName,
		CreatorAvatarURL: creatorAvatarURL,
		AttendeeCount:    ar.CountForEvent(e.ID),
		CreatorRating:    rr.AverageForCreator(e.CreatorUserID),
		Options:          or.ForEvent(e.ID),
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

// CreateRun saves a new run with its options, and marks its creator as
// attending. Either everything is saved or nothing is.
func (e *EventRepo) CreateRun(event *Event, options []string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(event).Error; err != nil {
			return err
		}
		if err := replaceOptions(tx, event.ID, options); err != nil {
			return err
		}
		return attend(tx, event.ID, event.CreatorUserID, nil)
	})
}

// UpdateRun saves changes to an existing run and its options, and refreshes
// event with the values as stored, which can differ slightly (e.g. in timestamp
// precision). Either everything is saved or nothing is. It returns
// gorm.ErrRecordNotFound if the run no longer exists.
func (e *EventRepo) UpdateRun(event *Event, options []string) error {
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
		return replaceOptions(tx, event.ID, options)
	})
}

type Filters struct {
	MinLength float64
	MaxLength float64
	MinPace   float64
	MaxPace   float64
	DateFrom  *time.Time
}

func applyFilters(q *gorm.DB, f Filters) *gorm.DB {
	now := time.Now()
	start := now
	if f.DateFrom != nil && f.DateFrom.After(now) {
		start = *f.DateFrom
	}
	q = q.Where("start_time >= ?", start)
	if f.MinLength > 0 {
		q = q.Where("distance_km >= ?", f.MinLength)
	}
	if f.MaxLength > 0 {
		q = q.Where("distance_km <= ?", f.MaxLength)
	}
	if f.MinPace > 0 {
		q = q.Where("all_paces = true OR pace_min_km >= ?", f.MinPace)
	}
	if f.MaxPace > 0 {
		q = q.Where("all_paces = true OR pace_min_km <= ?", f.MaxPace)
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

// ValidateEvent checks the event's details and trims its name.
func ValidateEvent(e *Event) error {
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

func (e *EventRepo) DeleteByID(id string) error {
	eventID, err := parseID(id)
	if err != nil {
		return err
	}
	return db.Delete(&Event{}, "id = ?", eventID).Error
}
