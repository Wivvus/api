package models

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/ringsaturn/tzf"
)

var (
	tzFinder     tzf.F
	tzFinderOnce sync.Once
)

func finder() tzf.F {
	tzFinderOnce.Do(func() {
		f, err := tzf.NewDefaultFinder()
		if err != nil {
			log.Printf("failed to initialise timezone finder: %v", err)
			return
		}
		tzFinder = f
	})
	return tzFinder
}

// TimezoneFor returns the IANA timezone name for a coordinate, or "UTC" if it
// cannot be determined.
func TimezoneFor(loc Location) string {
	if f := finder(); f != nil {
		if name := f.GetTimezoneName(loc.Long, loc.Lat); name != "" {
			if _, err := time.LoadLocation(name); err == nil {
				return name
			}
		}
	}
	return "UTC"
}

// TimeLocation returns the *time.Location for the event's timezone.
func (e *Event) TimeLocation() *time.Location {
	if e.Timezone != "" {
		if l, err := time.LoadLocation(e.Timezone); err == nil {
			return l
		}
	}
	return time.UTC
}

// LocalStartTime returns the start time expressed in the event's own timezone.
func (e *Event) LocalStartTime() time.Time {
	return e.StartTime.In(e.TimeLocation())
}

// ResolveTime sets the event's timezone from its location and, if a wall-clock
// start time ("2006-01-02T15:04") was supplied, interprets it in that timezone.
func (e *Event) ResolveTime(startTimeLocal string) error {
	e.Timezone = TimezoneFor(e.Location)
	if startTimeLocal == "" {
		return nil
	}
	t, err := time.ParseInLocation("2006-01-02T15:04", startTimeLocal, e.TimeLocation())
	if err != nil {
		return fmt.Errorf("invalid start_time_local: expected YYYY-MM-DDTHH:MM")
	}
	e.StartTime = t
	return nil
}

// BackfillEventTimezones sets the timezone on any event that doesn't have one.
func BackfillEventTimezones() {
	events := Events{}
	db.Unscoped().Where("timezone = '' OR timezone IS NULL").Find(&events)
	for _, e := range events {
		tz := TimezoneFor(e.Location)
		db.Unscoped().Model(&Event{}).Where("id = ?", e.ID).Update("timezone", tz)
	}
	if len(events) > 0 {
		log.Printf("backfilled timezone on %d events", len(events))
	}
}
