package models

import (
	"time"

	"gorm.io/gorm/clause"
)

// PinAddress is the approximate address of a map pin. It is stored by
// coordinates rather than by event, so an event whose pin moves can never show
// the address of its old pin.
type PinAddress struct {
	Lat         float64 `gorm:"primaryKey"`
	Long        float64 `gorm:"primaryKey"`
	Street      string
	Postcode    string
	City        string
	Region      string
	CountryCode string
	// RetryAt is when to try again if the lookup hasn't been answered. It is
	// null once there is an answer, including that the pin has no address.
	RetryAt *time.Time
}

type AddressAPI struct {
	Street      string `json:"street"`
	Postcode    string `json:"postcode"`
	City        string `json:"city"`
	Region      string `json:"region"`
	CountryCode string `json:"country_code"`
}

// ToAPI returns nil if no part of the address is known.
func (a *PinAddress) ToAPI() *AddressAPI {
	address := AddressAPI{
		Street:      a.Street,
		Postcode:    a.Postcode,
		City:        a.City,
		Region:      a.Region,
		CountryCode: a.CountryCode,
	}
	if address == (AddressAPI{}) {
		return nil
	}
	return &address
}

type PinAddressRepo struct{}

// ForLocation returns nil if the location has no known address.
func (r *PinAddressRepo) ForLocation(loc Location) *AddressAPI {
	address := &PinAddress{}
	if db.Where("lat = ? AND long = ?", loc.Lat, loc.Long).Take(address).Error != nil {
		return nil
	}
	return address.ToAPI()
}

// NextEvent returns the soonest upcoming event whose pin needs a lookup, or
// gorm.ErrRecordNotFound if there isn't one. Pins that haven't been tried go
// before retries.
func (r *PinAddressRepo) NextEvent() (*Event, error) {
	event := &Event{}
	now := time.Now()
	err := db.
		Joins("LEFT JOIN pin_addresses ON pin_addresses.lat = events.lat AND pin_addresses.long = events.long").
		Where("events.start_time > ?", now).
		Where("pin_addresses.lat IS NULL OR pin_addresses.retry_at <= ?", now).
		Order("pin_addresses.retry_at NULLS FIRST, events.start_time").
		Take(event).Error
	if err != nil {
		return nil, err
	}
	return event, nil
}

// Save stores the address, replacing any existing one for the same pin.
func (r *PinAddressRepo) Save(address *PinAddress) error {
	return db.Clauses(clause.OnConflict{UpdateAll: true}).Create(address).Error
}
