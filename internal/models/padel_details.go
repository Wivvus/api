package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	minPadelMinutes = 30
	maxPadelMinutes = 480

	minPadelLevel = 1
	maxPadelLevel = 7

	maxPricePerPlayer  = 1000
	maxCourtNameLength = 50
)

var padelCurrencies = []string{"EUR", "GBP", "USD", "CHF", "SEK", "NOK", "DKK", "PLN", "MAD"}

// These are safe to send to the client.
var (
	errPadelRequired    = errors.New("padel details are required")
	errPadelAllLevels   = errors.New("say whether all levels are welcome")
	errPadelLevels      = errors.New("the lowest and highest level must be numbers from 1.0 to 7.0, with at most one decimal")
	errPadelLevelOrder  = errors.New("the lowest level can't be above the highest level")
	errPadelDuration    = fmt.Errorf("length must be a whole number of minutes between %d and %d", minPadelMinutes, maxPadelMinutes)
	errPadelCourtBooked = errors.New("say whether a court is booked")
	errPadelCourtVenue  = errors.New("court venue must be text")
	errPadelCourtName   = errors.New("court name must be text")
	ErrPadelNoPrice     = errors.New("say what the price per player is, or leave it empty")
	errPadelPrice       = errors.New("price per player must be a number above 0 and up to 1,000, with at most two decimals, or empty")
	errPadelCurrency    = fmt.Errorf("currency must be one of %s", strings.Join(padelCurrencies, ", "))
)

// PadelDetails holds the padel-specific data for an event whose sport is "padel".
type PadelDetails struct {
	EventID uint `gorm:"primaryKey;autoIncrement:false"`
	// AllLevels and CourtBooked are nil if a request doesn't answer them, which isn't the same as no.
	AllLevels       *bool    `gorm:"not null"`
	LevelMin        *float64 `gorm:"type:numeric(2,1)"` // nil if all levels are welcome, like LevelMax
	LevelMax        *float64 `gorm:"type:numeric(2,1)"`
	DurationMinutes int      `gorm:"not null"`
	CourtBooked     *bool    `gorm:"not null"`
	CourtVenue      string   `gorm:"not null"` // where, such as a club; empty if no court is booked
	CourtName       string   `gorm:"not null"` // which court, if that is known
	// PricePerPlayer is for the first option, and EventOption has the others, unless Event.PerOption
	// is false. Nil means nothing to pay if a court is booked, and otherwise that the price isn't known.
	PricePerPlayer *float64 `gorm:"type:numeric(6,2)"`
	Currency       string   `gorm:"not null"` // of all options; empty if none has a price
}

// UnmarshalJSON explains values of the wrong type in words that people understand. It
// ignores the values that don't apply, such as a level when all levels are welcome.
func (p *PadelDetails) UnmarshalJSON(data []byte) error {
	var sent struct {
		AllLevels       json.RawMessage `json:"all_levels"`
		LevelMin        json.RawMessage `json:"level_min"`
		LevelMax        json.RawMessage `json:"level_max"`
		DurationMinutes json.RawMessage `json:"duration_minutes"`
		CourtBooked     json.RawMessage `json:"court_booked"`
		CourtVenue      json.RawMessage `json:"court_venue"`
		CourtName       json.RawMessage `json:"court_name"`
		PricePerPlayer  json.RawMessage `json:"price_per_player"`
		Currency        json.RawMessage `json:"currency"`
	}
	if json.Unmarshal(data, &sent) != nil {
		return errPadelRequired
	}
	*p = PadelDetails{}
	var err error
	read := func(value json.RawMessage, field any, refusal error) {
		if err == nil && value != nil && json.Unmarshal(value, field) != nil {
			err = refusal
		}
	}
	read(sent.AllLevels, &p.AllLevels, errPadelAllLevels)
	if p.AllLevels != nil && !*p.AllLevels {
		read(sent.LevelMin, &p.LevelMin, errPadelLevels)
		read(sent.LevelMax, &p.LevelMax, errPadelLevels)
	}
	read(sent.DurationMinutes, &p.DurationMinutes, errPadelDuration)
	read(sent.CourtBooked, &p.CourtBooked, errPadelCourtBooked)
	if p.CourtBooked != nil && *p.CourtBooked {
		read(sent.CourtVenue, &p.CourtVenue, errPadelCourtVenue)
		read(sent.CourtName, &p.CourtName, errPadelCourtName)
	}
	read(sent.PricePerPlayer, &p.PricePerPlayer, errPadelPrice)
	if json.Unmarshal(sent.Currency, &p.Currency) != nil {
		p.Currency = "" // only refused if there is a price, which can also be in the options
	}
	return err
}

type PadelDetailsAPI struct {
	AllLevels       *bool    `json:"all_levels"`
	LevelMin        *float64 `json:"level_min"` // null if all levels are welcome, like level_max
	LevelMax        *float64 `json:"level_max"`
	DurationMinutes int      `json:"duration_minutes"`
	CourtBooked     *bool    `json:"court_booked"`
	CourtVenue      string   `json:"court_venue"`
	CourtName       string   `json:"court_name"`
	PricePerPlayer  *float64 `json:"price_per_player"` // of the first option, only for older websites
	Currency        string   `json:"currency"`
}

func (p *PadelDetails) ToAPI() *PadelDetailsAPI {
	return &PadelDetailsAPI{
		AllLevels:       p.AllLevels,
		LevelMin:        p.LevelMin,
		LevelMax:        p.LevelMax,
		DurationMinutes: p.DurationMinutes,
		CourtBooked:     p.CourtBooked,
		CourtVenue:      p.CourtVenue,
		CourtName:       p.CourtName,
		PricePerPlayer:  p.PricePerPlayer,
		Currency:        p.Currency,
	}
}

// loadPadelDetails returns the padel details of events, keyed by event ID.
func loadPadelDetails(tx *gorm.DB, eventIDs ...uint) (map[uint]*PadelDetails, error) {
	byEvent := map[uint]*PadelDetails{}
	if len(eventIDs) == 0 {
		return byEvent, nil
	}
	var found []*PadelDetails
	if err := tx.Where("event_id IN ?", eventIDs).Find(&found).Error; err != nil {
		return nil, fmt.Errorf("failed to load padel details: %w", err)
	}
	for _, padel := range found {
		byEvent[padel.EventID] = padel
	}
	return byEvent, nil
}

// savePadelDetails creates or updates an event's padel details, including zero values.
func savePadelDetails(tx *gorm.DB, eventID uint, padel *PadelDetails) error {
	padel.EventID = eventID
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(padel).Error
}

// IsPadelLevel reports whether the number is a level that a player or an event can have.
func IsPadelLevel(level float64) bool {
	return level >= minPadelLevel && level <= maxPadelLevel && hasDecimals(level, 1)
}

// hasDecimals reports whether the number has at most that many decimals. It compares with
// the closest float64 to the rounded number, which is what reading 3.4 gives.
func hasDecimals(number float64, decimals int) bool {
	factor := math.Pow10(decimals)
	return math.Round(number*factor)/factor == number
}

// isPrice reports whether the number is a price that an option can have.
func isPrice(price float64) bool {
	return price > 0 && price <= maxPricePerPlayer && hasDecimals(price, 2)
}

// validatePadelDetails also trims the texts, and removes the values that don't apply. The prices
// are those of the options, if there are any, and they must be valid.
func validatePadelDetails(p *PadelDetails, options []*EventOption) error {
	if p == nil {
		return errPadelRequired
	}
	if p.AllLevels == nil {
		return errPadelAllLevels
	}
	if *p.AllLevels {
		p.LevelMin, p.LevelMax = nil, nil
	} else {
		if p.LevelMin == nil || p.LevelMax == nil || !IsPadelLevel(*p.LevelMin) || !IsPadelLevel(*p.LevelMax) {
			return errPadelLevels
		}
		if *p.LevelMin > *p.LevelMax {
			return errPadelLevelOrder
		}
	}
	if p.DurationMinutes < minPadelMinutes || p.DurationMinutes > maxPadelMinutes {
		return errPadelDuration
	}
	if p.CourtBooked == nil {
		return errPadelCourtBooked
	}
	if *p.CourtBooked {
		var err error
		if p.CourtVenue, err = cleanName("court venue", p.CourtVenue, maxNameLength); err != nil {
			return err
		}
		if p.CourtName = strings.TrimSpace(p.CourtName); p.CourtName != "" {
			if p.CourtName, err = cleanName("court name", p.CourtName, maxCourtNameLength); err != nil {
				return err
			}
		}
	} else {
		p.CourtVenue, p.CourtName = "", ""
	}
	if len(options) > 0 {
		p.PricePerPlayer = options[0].PricePerPlayer
	}
	priced := slices.ContainsFunc(options, func(o *EventOption) bool { return o.PricePerPlayer != nil })
	if p.PricePerPlayer == nil && !priced {
		p.Currency = ""
		return nil
	}
	if p.PricePerPlayer != nil && !isPrice(*p.PricePerPlayer) {
		return errPadelPrice
	}
	if !slices.Contains(padelCurrencies, p.Currency) {
		return errPadelCurrency
	}
	return nil
}
