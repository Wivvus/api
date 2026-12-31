package models

import (
	"errors"
	"slices"
)

// This file is for websites from before Wivvus/web#82, which only know options as texts, with one
// maximum and one price for the whole event. It can go once nobody has such a page open any more,
// along with what calls it, the fields max_attendees, options and padel.price_per_player in
// requests and responses, and Event.PerOption. Before that, the price of events without PerOption
// must be copied to all their options.

// ErrOptionsPerOption means that such a website tried to change options that were saved with their
// own maximum and price. It is safe to send to the client.
var ErrOptionsPerOption = errors.New("each option of this event can now have its own maximum and price. Please reload the page to change them")

// LegacySignUp has the options in a request from such a website. The maximum and the price are in
// Event.MaxAttendees and PadelDetails.PricePerPlayer.
type LegacySignUp struct {
	Texts []string
	// KeepMax means that the request didn't say what the maximum is.
	KeepMax bool
}

// options returns what the request means: the maximum is for the first option, and the price for
// all of them. If the options were saved with their own maximum and price, the website can't show
// them, so the request can only leave everything as it was.
func (l LegacySignUp) options(saved *savedEvent, event *Event, padel *PadelDetails) ([]*EventOption, error) {
	if l.KeepMax {
		event.MaxAttendees = legacyMax(saved.event, saved.options)
	}
	texts := slices.DeleteFunc(slices.Clone(l.Texts), func(text string) bool { return text == "" })
	if saved.event.PerOption {
		if !l.unchanged(texts, saved, event, padel) {
			return nil, ErrOptionsPerOption
		}
		if event.Sport == SportPadel {
			padel.Currency = saved.details.Padel.Currency // the first option may be the only one without a price
		}
		return saved.options, nil
	}
	if len(texts) == 0 {
		texts = []string{""}
	}
	options := []*EventOption{}
	for _, text := range texts {
		option := &EventOption{Text: text}
		if event.Sport == SportPadel && padel != nil {
			option.PricePerPlayer = padel.PricePerPlayer
		}
		options = append(options, option)
	}
	options[0].MaxAttendees = event.MaxAttendees
	return options, nil
}

func (l LegacySignUp) unchanged(texts []string, saved *savedEvent, event *Event, padel *PadelDetails) bool {
	shown := textsAPI(saved.options)
	if !slices.EqualFunc(texts, shown, func(text string, option *EventOptionAPI) bool { return text == option.Text }) ||
		!equalOrNil(event.MaxAttendees, legacyMax(saved.event, saved.options)) {
		return false
	}
	if event.Sport != SportPadel {
		return true
	}
	price := saved.details.Padel.PricePerPlayer
	return equalOrNil(padel.PricePerPlayer, price) && (price == nil || padel.Currency == saved.details.Padel.Currency)
}

// legacyMax returns the one maximum that these websites show, and send back in an edit. It is the
// one they set, or else that of all options together.
func legacyMax(event *Event, options []*EventOption) *int {
	if !event.PerOption {
		return event.MaxAttendees
	}
	total := 0
	for _, option := range options {
		if option.MaxAttendees == nil {
			return nil
		}
		total += *option.MaxAttendees
	}
	if total > maxOptionMax {
		return nil // they would refuse to save it
	}
	return &total
}

// legacyMaxOnPage returns the same for the event's page, where these websites disable all options
// once that many people joined. It is nil if that would be wrong, as an option still has a place.
func legacyMaxOnPage(event *Event, options []*EventOption, counts []int64) *int {
	limit, people, open := legacyMax(event, options), int64(0), false
	for i, option := range options {
		people += counts[i]
		open = open || option.MaxAttendees == nil || counts[i] < int64(*option.MaxAttendees)
	}
	if limit != nil && open && people >= int64(*limit) {
		return nil
	}
	return limit
}
