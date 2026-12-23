package models

import (
	"errors"
	"fmt"
	"log"
	"net/url"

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

// RideDetails holds the ride-specific data for an event whose sport is "ride".
type RideDetails struct {
	EventID        uint    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	AvgSpeedKmh    float64 `json:"avg_speed_kmh"`
	AllSpeeds      bool    `json:"all_speeds"`
	RideType       string  `json:"ride_type"`
	ElevationGainM float64 `json:"elevation_gain_m"`
	RouteURL       string  `json:"route_url"`
	RouteGPXKey    string  `json:"-"` // internal storage key, never bound from or returned to clients
}

type RideDetailsAPI struct {
	AvgSpeedKmh    float64 `json:"avg_speed_kmh"`
	AllSpeeds      bool    `json:"all_speeds"`
	RideType       string  `json:"ride_type"`
	ElevationGainM float64 `json:"elevation_gain_m"`
	RouteURL       string  `json:"route_url"`
}

func (r *RideDetails) ToAPI() *RideDetailsAPI {
	return &RideDetailsAPI{
		AvgSpeedKmh:    r.AvgSpeedKmh,
		AllSpeeds:      r.AllSpeeds,
		RideType:       r.RideType,
		ElevationGainM: r.ElevationGainM,
		RouteURL:       r.RouteURL,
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

// ForEvents returns the ride details for several events, keyed by event ID.
func (r *RideDetailsRepo) ForEvents(eventIDs []uint) map[uint]*RideDetails {
	byEvent := map[uint]*RideDetails{}
	if len(eventIDs) == 0 {
		return byEvent
	}
	var rides []*RideDetails
	if err := db.Where("event_id IN ?", eventIDs).Find(&rides).Error; err != nil {
		log.Printf("failed to load ride details for %d events: %v", len(eventIDs), err)
		return byEvent
	}
	for _, ride := range rides {
		byEvent[ride.EventID] = ride
	}
	return byEvent
}

// saveRideDetails creates or updates an event's ride details, including zero
// values. An existing route_gpx_key is left alone, as clients can't supply it.
func saveRideDetails(tx *gorm.DB, eventID uint, ride *RideDetails) error {
	ride.EventID = eventID
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "event_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"avg_speed_kmh", "all_speeds", "ride_type", "elevation_gain_m", "route_url"}),
	}).Create(ride).Error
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
