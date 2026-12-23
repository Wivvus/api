package models

import (
	"fmt"
	"net/url"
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
	if db.Where("event_id = ?", eventID).First(ride).Error != nil {
		return nil
	}
	return ride
}

func validateRideDetails(r *RideDetails) error {
	if r == nil {
		return fmt.Errorf("ride details are required")
	}
	switch r.RideType {
	case RideTypeRoad, RideTypeGravel, RideTypeMTB, RideTypeSocial, RideTypeCommute:
	default:
		return fmt.Errorf("ride type must be one of road, gravel, mtb, social, commute")
	}
	// As with a run's pace, 0 means no speed was given.
	if r.AvgSpeedKmh != 0 && (r.AvgSpeedKmh < minAvgSpeedKmh || r.AvgSpeedKmh > maxAvgSpeedKmh) {
		return fmt.Errorf("average speed must be between %d and %d km/h", minAvgSpeedKmh, maxAvgSpeedKmh)
	}
	if r.ElevationGainM < 0 {
		return fmt.Errorf("elevation gain cannot be negative")
	}
	if r.RouteURL != "" {
		u, err := url.Parse(r.RouteURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("route URL must be a valid http(s) URL")
		}
	}
	return nil
}
