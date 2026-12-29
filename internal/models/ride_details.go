package models

import (
	"errors"
	"fmt"
	"log"
	"net/url"

	"github.com/Wivvus/api/internal/gpx"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RideTypeRoad    = "road"
	RideTypeGravel  = "gravel"
	RideTypeMTB     = "mtb"
	RideTypeSocial  = "social"
	RideTypeCommute = "commute"
)

const (
	minAvgSpeedKmh = 5
	maxAvgSpeedKmh = 60

	maxElevationGainM = 10000 // a little more than climbing Everest from sea level
)

// ErrRouteRemoved means that a ride's GPX route was removed after an upload started.
var ErrRouteRemoved = errors.New("the route was removed while this file was being uploaded")

// RideDetails holds the ride-specific data for an event whose sport is "ride".
type RideDetails struct {
	EventID        uint    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	AvgSpeedKmh    float64 `json:"avg_speed_kmh"`
	AllSpeeds      bool    `json:"all_speeds"`
	RideType       string  `json:"ride_type"`
	ElevationGainM float64 `json:"elevation_gain_m"`
	RouteURL       string  `json:"route_url"`
	RouteGPXKey    string  `json:"-"` // internal storage key, never bound from or returned to clients
	// RoutePolyline is computed from the GPX file, so it isn't bound from clients.
	RoutePolyline gpx.Polyline `json:"-" gorm:"type:text;serializer:json"`
	// RouteRemovals counts the requests to remove the GPX file, whether or not there
	// was one, so that an upload in progress can't bring the route back.
	RouteRemovals int `json:"-" gorm:"not null;default:0"`
}

type RideDetailsAPI struct {
	AvgSpeedKmh    float64 `json:"avg_speed_kmh"`
	AllSpeeds      bool    `json:"all_speeds"`
	RideType       string  `json:"ride_type"`
	ElevationGainM float64 `json:"elevation_gain_m"`
	RouteURL       string  `json:"route_url"`
	// RoutePolyline is left out of event lists, to keep them small.
	RoutePolyline gpx.Polyline `json:"route_polyline,omitempty"`
}

func (r *RideDetails) ToAPI() *RideDetailsAPI {
	return &RideDetailsAPI{
		AvgSpeedKmh:    r.AvgSpeedKmh,
		AllSpeeds:      r.AllSpeeds,
		RideType:       r.RideType,
		ElevationGainM: r.ElevationGainM,
		RouteURL:       r.RouteURL,
		RoutePolyline:  r.RoutePolyline,
	}
}

type RideDetailsRepo struct{}

func (r *RideDetailsRepo) ForEvent(eventID uint) *RideDetails {
	ride := &RideDetails{}
	if err := db.Where("event_id = ?", eventID).First(ride).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("failed to load ride details for event %d: %v", eventID, err)
		}
		return nil
	}
	return ride
}

// ForEvents returns the ride details for several events, keyed by event ID. They
// don't include the route polylines, which are only needed for single events.
func (r *RideDetailsRepo) ForEvents(eventIDs []uint) map[uint]*RideDetails {
	byEvent := map[uint]*RideDetails{}
	if len(eventIDs) == 0 {
		return byEvent
	}
	var rides []*RideDetails
	if err := db.Omit("RoutePolyline").Where("event_id IN ?", eventIDs).Find(&rides).Error; err != nil {
		log.Printf("failed to load ride details for %d events: %v", len(eventIDs), err)
		return byEvent
	}
	for _, ride := range rides {
		byEvent[ride.EventID] = ride
	}
	return byEvent
}

// saveRideDetails creates or updates an event's ride details, including zero
// values. Any existing GPX route is left alone, as it is changed separately.
func saveRideDetails(tx *gorm.DB, eventID uint, ride *RideDetails) error {
	ride.EventID = eventID
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "event_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"avg_speed_kmh", "all_speeds", "ride_type", "elevation_gain_m", "route_url"}),
	}).Create(ride).Error
}

// RouteRemovals returns how often the ride's GPX route has been removed, for
// ReplaceRoute. It is 0 if the ride doesn't exist.
func (r *RideDetailsRepo) RouteRemovals(eventID uint) (int, error) {
	ride := &RideDetails{}
	err := db.Select("route_removals").Where("event_id = ?", eventID).Find(ride).Error
	return ride.RouteRemovals, err
}

// ReplaceRoute sets the ride's stored GPX file and its polyline, or removes them if
// the key is empty. For a new file, removals is what RouteRemovals returned before
// the upload; nothing is saved, and the error is ErrRouteRemoved, if it has changed.
// ReplaceRoute returns the key of the file that was replaced, if any, or
// gorm.ErrRecordNotFound if the ride no longer exists.
func (r *RideDetailsRepo) ReplaceRoute(eventID uint, key string, polyline gpx.Polyline, removals int) (string, error) {
	return r.changeRoute(nil, eventID, key, polyline, removals)
}

// ReplaceRouteAsAdmin does the same as ReplaceRoute, and records the change if there is one.
func (r *RideDetailsRepo) ReplaceRouteAsAdmin(admin *User, eventID uint, key string, polyline gpx.Polyline, removals int) (string, error) {
	return r.changeRoute(admin, eventID, key, polyline, removals)
}

// changeRoute records the change if admin isn't nil.
func (r *RideDetailsRepo) changeRoute(admin *User, eventID uint, key string, polyline gpx.Polyline, removals int) (string, error) {
	oldKey := ""
	err := db.Transaction(func(tx *gorm.DB) error {
		// Locking the event makes simultaneous replacements and deletions wait
		// their turn, so that each file is replaced exactly once.
		event, err := lockEvent(tx, eventID)
		if err != nil {
			return err
		}
		ride := &RideDetails{}
		if err := tx.Select("route_gpx_key", "route_removals").First(ride, "event_id = ?", eventID).Error; err != nil {
			return err
		}
		oldKey = ride.RouteGPXKey
		if err := ride.replaceRoute(key, polyline, removals); err != nil {
			return err
		}
		err = tx.Model(&RideDetails{}).Where("event_id = ?", eventID).
			Select("RouteGPXKey", "RoutePolyline", "RouteRemovals").
			Updates(ride).Error
		if err != nil || admin == nil || (oldKey == "" && key == "") {
			return err
		}
		change := routeReplaced
		if oldKey == "" {
			change = routeAdded
		} else if key == "" {
			change = routeRemoved
		}
		return recordAdminAction(tx, admin, AdminEdited, event.Sport, event.ID, event.Name, AdminChanges{"gpx_route": change})
	})
	return oldKey, err
}

func (r *RideDetails) replaceRoute(key string, polyline gpx.Polyline, removals int) error {
	if key == "" {
		r.RouteRemovals++
	} else if r.RouteRemovals != removals {
		return ErrRouteRemoved
	}
	r.RouteGPXKey, r.RoutePolyline = key, polyline
	return nil
}

// HasRoute reports whether the ride uses the GPX file with the given key.
func (r *RideDetailsRepo) HasRoute(eventID uint, key string) (bool, error) {
	var count int64
	err := db.Model(&RideDetails{}).Where("event_id = ? AND route_gpx_key = ?", eventID, key).Count(&count).Error
	return count > 0, err
}

// clearRoutes removes the GPX routes of events that are being deleted, and
// returns the keys of the files, to be deleted once the transaction is saved.
func clearRoutes(tx *gorm.DB, events []*Event) ([]string, error) {
	ids := []uint{}
	for _, event := range events {
		ids = append(ids, event.ID)
	}
	var keys []string
	routes := tx.Model(&RideDetails{}).Where("event_id IN ? AND route_gpx_key <> ''", ids).Session(&gorm.Session{})
	if err := routes.Pluck("route_gpx_key", &keys).Error; err != nil || len(keys) == 0 {
		return nil, err
	}
	return keys, routes.Select("RouteGPXKey", "RoutePolyline").Updates(&RideDetails{}).Error
}

func IsRideType(s string) bool {
	switch s {
	case RideTypeRoad, RideTypeGravel, RideTypeMTB, RideTypeSocial, RideTypeCommute:
		return true
	}
	return false
}

func validateRideDetails(r *RideDetails) error {
	if r == nil {
		return fmt.Errorf("ride details are required")
	}
	if !IsRideType(r.RideType) {
		return fmt.Errorf("ride type must be one of road, gravel, mtb, social, commute")
	}
	// As with a run's pace, 0 means no speed was given.
	if r.AvgSpeedKmh != 0 && (r.AvgSpeedKmh < minAvgSpeedKmh || r.AvgSpeedKmh > maxAvgSpeedKmh) {
		return fmt.Errorf("average speed must be between %d and %d km/h", minAvgSpeedKmh, maxAvgSpeedKmh)
	}
	if r.ElevationGainM < 0 {
		return fmt.Errorf("elevation gain cannot be negative")
	}
	if r.ElevationGainM > maxElevationGainM {
		return fmt.Errorf("elevation gain cannot be more than %d m", maxElevationGainM)
	}
	if r.RouteURL != "" {
		u, err := url.Parse(r.RouteURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("route URL must be a valid http(s) URL")
		}
	}
	return nil
}
