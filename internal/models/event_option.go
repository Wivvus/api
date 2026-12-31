package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const (
	minFirstMax  = 2 // the organiser, who takes the first option, and someone else
	minOtherMax  = 1
	maxOptionMax = 10000
)

// These are safe to send to the client.
var (
	errNoOptions  = errors.New("there must be at least one sign-up option")
	errOptionText = errors.New("every sign-up option must have a text, which can only be empty if there is no other option")

	errOptionNoMax   = errors.New("say what the maximum number of people is, or leave it empty")
	errOptionNoPrice = errors.New("only padel events can have a price")

	// ErrUnknownOption means that an edit refers to an option that the event doesn't have.
	ErrUnknownOption = errors.New("one of the sign-up options no longer exists, please reload the page and try again")
	// ErrOptionGone means that someone chose an option that the event doesn't have.
	ErrOptionGone = errors.New("this option is no longer available, please choose again")
)

// EventOption is a way to join an event. An event always has at least one. If there is only one,
// it can go without a text, and then it has no row in the database: its ID is 0 here.
//
// The maximum and price of an event's first option are the ones in Event.MaxAttendees and
// PadelDetails.PricePerPlayer, whatever its row says. So always load options with loadOptions.
type EventOption struct {
	ID        uint   `json:"id,omitempty" gorm:"primaryKey;autoIncrement"`
	EventID   uint   `json:"-" gorm:"index"`
	Text      string `json:"text"`
	SortOrder int    `json:"-"`
	// MaxAttendees limits how many people can choose this option. Nil means no limit.
	MaxAttendees *int `json:"max_attendees,omitempty"`
	// PricePerPlayer is only for padel, and means the same as in PadelDetails.
	PricePerPlayer *float64 `json:"price_per_player,omitempty" gorm:"type:numeric(6,2)"`
}

// storedID returns what an attendance with this option has: nil if the option has no row.
func (o *EventOption) storedID() *uint {
	if o.ID == 0 {
		return nil
	}
	return &o.ID
}

type EventOptionAPI struct {
	ID   uint   `json:"id"`
	Text string `json:"text"`
}

// SignUpOptionAPI can be sent back as it is in an edit.
type SignUpOptionAPI struct {
	ID             *uint    `json:"id"`               // null for a single option without a text
	Text           string   `json:"text"`             // empty for a single option without a text
	MaxAttendees   *int     `json:"max_attendees"`    // null for no limit
	PricePerPlayer *float64 `json:"price_per_player"` // always null if it isn't padel
	AttendeeCount  int64    `json:"attendee_count"`
}

func textsAPI(options []*EventOption) []*EventOptionAPI {
	result := []*EventOptionAPI{}
	for _, o := range options {
		if o.ID != 0 {
			result = append(result, &EventOptionAPI{ID: o.ID, Text: o.Text})
		}
	}
	return result
}

// loadOptions returns the options of an event, of which there is always at least one. padel is
// nil for other sports, and where prices don't matter.
func loadOptions(tx *gorm.DB, event *Event, padel *PadelDetails) ([]*EventOption, error) {
	var rows []*EventOption
	if err := tx.Where("event_id = ?", event.ID).Order("sort_order, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to load sign-up options: %w", err)
	}
	return completeOptions(event, padel, rows), nil
}

func completeOptions(event *Event, padel *PadelDetails, rows []*EventOption) []*EventOption {
	if len(rows) == 0 {
		rows = []*EventOption{{EventID: event.ID}}
	}
	rows[0].MaxAttendees = event.MaxAttendees
	if padel != nil {
		for i, option := range rows {
			if i == 0 || !event.PerOption {
				option.PricePerPlayer = padel.PricePerPlayer
			}
		}
	}
	return rows
}

// chosenOption returns the position of the option that an attendance counts towards. That is the
// first one if none is stored: because it has no row, or because the attendance is from before the
// first option was stored for people who don't choose. Attendances from before the choice was
// checked can have an option that isn't the event's, and then found is false.
func chosenOption(options []*EventOption, id *uint) (position int, found bool) {
	if id == nil {
		return 0, true
	}
	position = slices.IndexFunc(options, func(o *EventOption) bool { return o.ID != 0 && o.ID == *id })
	return max(position, 0), position >= 0
}

// countPerOption returns the number of people for each of an event's options. Together they are
// everyone attending.
func countPerOption(tx *gorm.DB, eventID uint, options []*EventOption) ([]int64, error) {
	var rows []struct {
		EventOptionID *uint
		People        int64
	}
	err := tx.Model(&Attendance{}).Select("event_option_id, COUNT(*) AS people").
		Where("event_id = ?", eventID).Group("event_option_id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to count attendances: %w", err)
	}
	counts := make([]int64, len(options))
	for _, row := range rows {
		position, _ := chosenOption(options, row.EventOptionID)
		counts[position] += row.People
	}
	return counts, nil
}

// eventJoining has how people can join an event and how many did, for the API.
type eventJoining struct {
	padel   *PadelDetails // nil for other sports
	options []*EventOption
	counts  []int64 // for each option
}

func loadEventJoining(tx *gorm.DB, event *Event) (*eventJoining, error) {
	var padel map[uint]*PadelDetails
	if event.Sport == SportPadel {
		var err error
		if padel, err = loadPadelDetails(tx, event.ID); err != nil {
			return nil, err
		}
	}
	return loadJoining(tx, event, padel[event.ID])
}

// loadJoining does the same as loadEventJoining, for an event whose padel details are loaded.
func loadJoining(tx *gorm.DB, event *Event, padel *PadelDetails) (*eventJoining, error) {
	options, err := loadOptions(tx, event, padel)
	if err != nil {
		return nil, err
	}
	counts, err := countPerOption(tx, event.ID, options)
	if err != nil {
		return nil, err
	}
	return &eventJoining{padel: padel, options: options, counts: counts}, nil
}

func (j *eventJoining) optionsAPI() []*SignUpOptionAPI {
	result := make([]*SignUpOptionAPI, len(j.options))
	for i, o := range j.options {
		result[i] = &SignUpOptionAPI{ID: o.storedID(), Text: o.Text, MaxAttendees: o.MaxAttendees, PricePerPlayer: o.PricePerPlayer, AttendeeCount: j.counts[i]}
	}
	return result
}

// SignUp says how people can join an event that is created or edited.
type SignUp struct {
	// Options are all the options that the event gets, in order. Those with an ID are the ones it
	// already has. Nil means that the request comes from a website that only knows LegacySignUp.
	Options []*EventOption
	Legacy  LegacySignUp
}

// ReadSignUpOptions reads the options in a request. Like for padel details, a value that was left
// out is refused, never taken as null.
func ReadSignUpOptions(data []byte, sport string) ([]*EventOption, error) {
	var sent []struct {
		ID             json.RawMessage `json:"id"`
		Text           json.RawMessage `json:"text"`
		MaxAttendees   json.RawMessage `json:"max_attendees"`
		PricePerPlayer json.RawMessage `json:"price_per_player"`
	}
	if json.Unmarshal(data, &sent) != nil || len(sent) == 0 {
		return nil, errNoOptions
	}
	options := []*EventOption{}
	for i, s := range sent {
		option := &EventOption{}
		var id *uint
		if s.ID != nil && json.Unmarshal(s.ID, &id) != nil || id != nil && *id == 0 {
			return nil, ErrUnknownOption
		}
		if id != nil {
			option.ID = *id
		}
		if json.Unmarshal(s.Text, &option.Text) != nil {
			return nil, errOptionText
		}
		option.Text = strings.TrimSpace(option.Text)
		if s.MaxAttendees == nil {
			return nil, errOptionNoMax
		}
		if json.Unmarshal(s.MaxAttendees, &option.MaxAttendees) != nil {
			return nil, maxError(option, i, len(sent))
		}
		if s.PricePerPlayer == nil && sport == SportPadel {
			return nil, ErrPadelNoPrice
		}
		if s.PricePerPlayer != nil && json.Unmarshal(s.PricePerPlayer, &option.PricePerPlayer) != nil {
			if sport != SportPadel {
				return nil, errOptionNoPrice
			}
			return nil, priceError(option)
		}
		options = append(options, option)
	}
	return options, nil
}

// validate checks everything except whether the IDs exist and the currency. The first option can't
// have a maximum of 1, because the organiser takes it and nobody else could join. For others it is
// fine, such as "Bring the balls".
func (s SignUp) validate(sport string) error {
	for i, option := range s.Options {
		if option.Text == "" && len(s.Options) > 1 {
			return errOptionText
		}
		if strings.ContainsRune(option.Text, 0) {
			return errOptionText
		}
		lowest := minOtherMax
		if i == 0 {
			lowest = minFirstMax
		}
		if people := option.MaxAttendees; people != nil && (*people < lowest || *people > maxOptionMax) {
			return maxError(option, i, len(s.Options))
		}
		if option.PricePerPlayer == nil {
			continue
		}
		if sport != SportPadel {
			return errOptionNoPrice
		}
		if !isPrice(*option.PricePerPlayer) {
			return priceError(option)
		}
	}
	return nil
}

func maxError(option *EventOption, position, options int) error {
	if options == 1 {
		return ErrInvalidMaxAttendees
	}
	if position == 0 {
		return fmt.Errorf("the maximum number of people for \"%s\" must be a whole number between 2 and 10,000, or empty for no limit, as the organiser takes the first option", option.Text)
	}
	return fmt.Errorf("the maximum number of people for \"%s\" must be a whole number between 1 and 10,000, or empty for no limit", option.Text)
}

func priceError(option *EventOption) error {
	if option.Text == "" {
		return errPadelPrice
	}
	return fmt.Errorf("the price per player for \"%s\" must be a number above 0 and up to 1,000, with at most two decimals, or empty", option.Text)
}

// savedEvent is an event as it is before an edit.
type savedEvent struct {
	event   *Event
	details SportDetails
	options []*EventOption
}

// loadSaved loads the rest of an event that is locked.
func loadSaved(tx *gorm.DB, event *Event) (*savedEvent, error) {
	saved := &savedEvent{event: event, details: SportDetails{Ride: &RideDetails{}, Padel: &PadelDetails{}}}
	var err error
	switch event.Sport {
	case SportRide:
		err = tx.Omit("RoutePolyline").First(saved.details.Ride, "event_id = ?", event.ID).Error
	case SportPadel:
		err = tx.First(saved.details.Padel, "event_id = ?", event.ID).Error
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	saved.options, err = loadOptions(tx, event, saved.details.Padel)
	return saved, err
}

// resolve returns the options that the event gets, for saveOptions. It also sets what the event
// and its details hold of them. saved is an empty event when creating one.
func (s SignUp) resolve(saved *savedEvent, event *Event, details SportDetails) ([]*EventOption, error) {
	wanted := s.Options
	event.PerOption = true
	if wanted == nil {
		var err error
		if wanted, err = s.Legacy.options(saved, event, details.Padel); err != nil {
			return nil, err
		}
		event.PerOption = saved.event.PerOption
	}
	options, err := matchOptions(saved.options, wanted)
	if err != nil {
		return nil, err
	}
	event.MaxAttendees = options[0].MaxAttendees
	if event.Sport == SportPadel && details.Padel != nil {
		details.Padel.PricePerPlayer = options[0].PricePerPlayer
	}
	return options, nil
}

// matchOptions returns copies of the wanted options, with the IDs of the existing ones that they
// replace. Without an ID, that is one with exactly the same text, so that repeating a request
// doesn't replace the options; repeated texts are matched one for one. New options have ID 0.
func matchOptions(existing, wanted []*EventOption) ([]*EventOption, error) {
	unused := map[uint]string{}
	for _, option := range existing {
		if option.ID != 0 {
			unused[option.ID] = option.Text
		}
	}
	options := []*EventOption{}
	for i, option := range wanted {
		matched := *option
		matched.SortOrder = i
		options = append(options, &matched)
		if matched.ID == 0 {
			continue
		}
		if _, ok := unused[matched.ID]; !ok {
			return nil, ErrUnknownOption
		}
		delete(unused, matched.ID)
	}
	for _, option := range options {
		if option.Text == "" {
			option.ID = 0 // it has no row
			continue
		}
		for _, candidate := range existing {
			if text, ok := unused[candidate.ID]; option.ID == 0 && ok && text == option.Text {
				option.ID = candidate.ID
				delete(unused, candidate.ID)
			}
		}
	}
	return options, nil
}

func sameOptions(a, b []*EventOption) bool {
	return slices.EqualFunc(a, b, func(a, b *EventOption) bool {
		return a.ID == b.ID && a.Text == b.Text && equalOrNil(a.MaxAttendees, b.MaxAttendees) && equalOrNil(a.PricePerPlayer, b.PricePerPlayer)
	})
}

// saveOptions replaces the options of an event, which must be locked or new, and sets the IDs of
// the new ones.
func saveOptions(tx *gorm.DB, eventID uint, options []*EventOption) error {
	kept := []uint{0} // never empty, as NOT IN () isn't valid
	for _, option := range options {
		kept = append(kept, option.ID)
	}
	if err := tx.Where("event_id = ? AND id NOT IN ?", eventID, kept).Delete(&EventOption{}).Error; err != nil {
		return err
	}
	for _, option := range options {
		if option.Text == "" {
			continue
		}
		option.EventID = eventID
		if err := tx.Save(option).Error; err != nil {
			return err
		}
	}
	return settleChoices(tx, eventID, options)
}

// settleChoices stores the first of the options, which are the ones that the event has now, for
// everyone attending without one of them. So they keep it when the order changes later. If that
// one has no row, nobody has an option.
func settleChoices(tx *gorm.DB, eventID uint, options []*EventOption) error {
	return tx.Model(&Attendance{}).
		Where("event_id = ?", eventID).
		Where("event_option_id IS NULL OR event_option_id NOT IN (?)", tx.Model(&EventOption{}).Select("id").Where("event_id = ?", eventID)).
		Update("event_option_id", options[0].storedID()).Error
}
