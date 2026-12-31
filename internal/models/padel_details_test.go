package models

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](value T) *T { return &value }

func validPadel() *PadelDetails {
	return &PadelDetails{AllLevels: ptr(false), LevelMin: ptr(3.4), LevelMax: ptr(3.9), DurationMinutes: 90,
		CourtBooked: ptr(true), CourtVenue: "Club Norte", CourtName: "3", PricePerPlayer: ptr(6.5), Currency: "EUR"}
}

// readPadel does what a request does with padel details: valid ones, with some changed.
// An empty value leaves the field out.
func readPadel(t *testing.T, changes map[string]string) (*PadelDetails, error) {
	t.Helper()
	fields := map[string]json.RawMessage{}
	for _, values := range []map[string]string{{
		"all_levels": `false`, "level_min": `3.4`, "level_max": `3.9`, "duration_minutes": `90`,
		"court_booked": `true`, "court_venue": `"Club Norte"`, "court_name": `"3"`, "price_per_player": `6.5`, "currency": `"EUR"`,
	}, changes} {
		for field, value := range values {
			if fields[field] = json.RawMessage(value); value == "" {
				delete(fields, field)
			}
		}
	}
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	padel := &PadelDetails{}
	if err = json.Unmarshal(body, padel); err == nil {
		err = ValidateEvent(validEvent(SportPadel), SportDetails{Padel: padel}, SignUp{})
	}
	return padel, err
}

func TestValidatePadelDetails(t *testing.T) {
	const (
		allLevels  = "say whether all levels are welcome"
		levels     = "the lowest and highest level must be numbers from 1.0 to 7.0, with at most one decimal"
		levelOrder = "the lowest level can't be above the highest level"
		duration   = "length must be a whole number of minutes between 30 and 480"
		booked     = "say whether a court is booked"
		price      = "price per player must be a number above 0 and up to 1,000, with at most two decimals, or empty"
		currency   = "currency must be one of EUR, GBP, USD, CHF, SEK, NOK, DKK, PLN, MAD"
		required   = "padel details are required"
	)
	// Each changes one field of valid details; empty leaves it out.
	tests := []struct{ field, value, want string }{
		{"all_levels", `true`, ""},
		{"all_levels", `null`, allLevels},
		{"all_levels", `"no"`, allLevels},
		{"all_levels", `0`, allLevels},
		{"all_levels", ``, allLevels},
		{"level_min", `1`, ""},
		{"level_min", `1.0`, ""},
		{"level_min", `1e0`, ""},
		{"level_min", `3.40`, ""},
		{"level_min", `3.9`, ""}, // the same as the highest
		{"level_min", `4`, levelOrder},
		{"level_min", `7`, levelOrder},
		{"level_min", `0.9`, levels},
		{"level_min", `0`, levels},
		{"level_min", `-3.4`, levels},
		{"level_min", `3.45`, levels},
		{"level_min", `3.4000000000000004`, levels}, // the closest float64 above 3.4
		{"level_min", `1e-300`, levels},
		{"level_min", `1e-999`, levels},
		{"level_min", `"3.4"`, levels},
		{"level_min", `[3.4]`, levels},
		{"level_min", `null`, levels},
		{"level_min", ``, levels},
		{"level_max", `7`, ""},
		{"level_max", `7.0`, ""},
		{"level_max", `3.4`, ""}, // the same as the lowest
		{"level_max", `3.3`, levelOrder},
		{"level_max", `7.1`, levels},
		{"level_max", `7.01`, levels},
		{"level_max", `10`, levels},
		{"level_max", `1e1`, levels},
		{"level_max", `1e300`, levels},
		{"level_max", `1e999`, levels},
		{"level_max", `"3.9"`, levels},
		{"level_max", `true`, levels},
		{"level_max", `null`, levels},
		{"level_max", ``, levels},
		{"duration_minutes", `30`, ""},
		{"duration_minutes", `480`, ""},
		{"duration_minutes", `29`, duration},
		{"duration_minutes", `481`, duration},
		{"duration_minutes", `-90`, duration},
		{"duration_minutes", `90.5`, duration},
		{"duration_minutes", `1e30`, duration},
		{"duration_minutes", `"90"`, duration},
		{"duration_minutes", `null`, duration},
		{"duration_minutes", ``, duration},
		{"court_booked", `false`, ""},
		{"court_booked", `null`, booked},
		{"court_booked", `"yes"`, booked},
		{"court_booked", `0`, booked},
		{"court_booked", ``, booked},
		{"court_venue", `"` + strings.Repeat("é", 100) + `"`, ""},
		{"court_venue", `"` + strings.Repeat("é", 101) + `"`, "court venue must be 100 characters or fewer"},
		{"court_venue", `"Club\nNorte"`, "court venue can't contain line breaks or control characters"},
		{"court_venue", `"Club\u0000"`, "court venue can't contain line breaks or control characters"},
		{"court_venue", `" \n "`, "court venue is required"},
		{"court_venue", `null`, "court venue is required"},
		{"court_venue", ``, "court venue is required"},
		{"court_venue", `7`, "court venue must be text"},
		{"court_name", `" \n "`, ""},
		{"court_name", `null`, ""},
		{"court_name", ``, ""},
		{"court_name", `"` + strings.Repeat("é", 50) + `"`, ""},
		{"court_name", `"` + strings.Repeat("é", 51) + `"`, "court name must be 50 characters or fewer"},
		{"court_name", `"3\n4"`, "court name can't contain line breaks or control characters"},
		{"court_name", `3`, "court name must be text"},
		{"price_per_player", `null`, ""},
		{"price_per_player", `0.01`, ""},
		{"price_per_player", `6.55`, ""},
		{"price_per_player", `1e1`, ""},
		{"price_per_player", `1000`, ""},
		{"price_per_player", `1000.00`, ""},
		{"price_per_player", `1000.01`, price},
		{"price_per_player", `1e300`, price},
		{"price_per_player", `1e999`, price},
		{"price_per_player", `0`, price},
		{"price_per_player", `0.00`, price},
		{"price_per_player", `-0.0`, price},
		{"price_per_player", `-6.5`, price},
		{"price_per_player", `0.001`, price},
		{"price_per_player", `6.555`, price},
		{"price_per_player", `1e-300`, price},
		{"price_per_player", `"6.5"`, price},
		{"price_per_player", `""`, price},
		{"price_per_player", `false`, price},
		{"currency", `"eur"`, currency},
		{"currency", `"JPY"`, currency},
		{"currency", `"€"`, currency},
		{"currency", `""`, currency},
		{"currency", `null`, currency},
		{"currency", `978`, currency},
		{"currency", ``, currency},
	}
	for _, code := range []string{"EUR", "GBP", "USD", "CHF", "SEK", "NOK", "DKK", "PLN", "MAD"} {
		tests = append(tests, struct{ field, value, want string }{"currency", `"` + code + `"`, ""})
	}
	for _, tt := range tests {
		if _, err := readPadel(t, map[string]string{tt.field: tt.value}); errorText(err) != tt.want {
			t.Errorf("%s = %s: got %q, want %q", tt.field, tt.value, errorText(err), tt.want)
		}
	}
	if err := ValidateEvent(validEvent(SportPadel), SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}}, SignUp{}); errorText(err) != required {
		t.Errorf("without details: %v", err)
	}
	for _, body := range []string{`"all"`, `[]`, `7`} {
		if err := json.Unmarshal([]byte(body), &PadelDetails{}); errorText(err) != required {
			t.Errorf("%s: %v", body, err)
		}
	}
}

// Floating point must not refuse any number that is allowed.
func TestEveryLevelAndPriceIsAccepted(t *testing.T) {
	check := func(text string, accepted func(float64) bool) {
		t.Helper()
		var number float64
		if err := json.Unmarshal([]byte(text), &number); err != nil || !accepted(number) {
			t.Errorf("%s was refused: %v", text, err)
		}
	}
	for tenths := 10; tenths <= 70; tenths++ {
		check(fmt.Sprintf("%d.%d", tenths/10, tenths%10), IsPadelLevel)
	}
	for cents := 1; cents <= 100000; cents++ {
		check(fmt.Sprintf("%d.%02d", cents/100, cents%100), func(n float64) bool { return hasDecimals(n, 2) })
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestPadelDetailsAreTidied(t *testing.T) {
	tests := []struct {
		name    string
		changes map[string]string
		want    func(*PadelDetails)
	}{
		{"trimmed", map[string]string{"court_venue": `"  Club Norte\n"`, "court_name": `" 3 "`}, func(*PadelDetails) {}},
		{"all levels", map[string]string{"all_levels": `true`}, func(p *PadelDetails) {
			p.AllLevels, p.LevelMin, p.LevelMax = ptr(true), nil, nil
		}},
		{"all levels with invalid ones", map[string]string{"all_levels": `true`, "level_min": `"x"`, "level_max": `99`}, func(p *PadelDetails) {
			p.AllLevels, p.LevelMin, p.LevelMax = ptr(true), nil, nil
		}},
		{"no court", map[string]string{"court_booked": `false`}, func(p *PadelDetails) {
			p.CourtBooked, p.CourtVenue, p.CourtName = ptr(false), "", ""
		}},
		{"no court with invalid ones", map[string]string{"court_booked": `false`, "court_venue": `7`, "court_name": `"3\n4"`}, func(p *PadelDetails) {
			p.CourtBooked, p.CourtVenue, p.CourtName = ptr(false), "", ""
		}},
		{"nothing to pay", map[string]string{"price_per_player": `null`}, func(p *PadelDetails) {
			p.PricePerPlayer, p.Currency = nil, ""
		}},
		{"nothing to pay in an invalid currency", map[string]string{"price_per_player": `null`, "currency": `7`}, func(p *PadelDetails) {
			p.PricePerPlayer, p.Currency = nil, ""
		}},
	}
	for _, tt := range tests {
		want := validPadel()
		tt.want(want)
		if got, err := readPadel(t, tt.changes); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, %v, want %+v", tt.name, got, err, want)
		}
	}

	// The same for details that didn't come from a request.
	padel := validPadel()
	padel.AllLevels, padel.CourtBooked, padel.PricePerPlayer = ptr(true), ptr(false), nil
	want := &PadelDetails{AllLevels: ptr(true), DurationMinutes: 90, CourtBooked: ptr(false)}
	if err := ValidateEvent(validEvent(SportPadel), SportDetails{Padel: padel}, SignUp{}); err != nil || !reflect.DeepEqual(padel, want) {
		t.Errorf("got %+v, %v, want %+v", padel, err, want)
	}
}

func TestPadelAPIOutput(t *testing.T) {
	d := &EventAPIDecorator{}
	padel := validPadel()
	padel.EventID, padel.CourtBooked, padel.PricePerPlayer = 9, ptr(false), nil
	d.setSportFields(&Event{Sport: SportPadel, PaceMinKm: 5, AllPaces: true}, SportDetails{Ride: &RideDetails{}, Padel: padel})
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"pace_min_km", "all_paces", "ride"} {
		if _, ok := out[field]; ok {
			t.Errorf("padel output should not include %s", field)
		}
	}
	want := map[string]any{"all_levels": false, "level_min": 3.4, "level_max": 3.9, "duration_minutes": 90.0, "court_booked": false,
		"court_venue": "Club Norte", "court_name": "3", "price_per_player": nil, "currency": "EUR"}
	if out["sport"] != "padel" || !reflect.DeepEqual(out["padel"], want) {
		t.Errorf("got %s, want padel %v", body, want)
	}
}

func padelOf(t *testing.T, eventID uint) *PadelDetails {
	t.Helper()
	padel, err := loadPadelDetails(db, eventID)
	if err != nil {
		t.Fatal(err)
	}
	return padel[eventID]
}

func TestRepeatedCreatePadel(t *testing.T) {
	connectPostgres(t)
	er := EventRepo{}
	newPadel := func(name string) *Event {
		event := newRun(1, testKey, name)
		event.Sport = SportPadel
		return event
	}
	first := newPadel("Monday game")
	if _, _, err := er.Create(first, SportDetails{Padel: validPadel()}, SignUp{}); err != nil {
		t.Fatal(err)
	}
	again := newPadel("Friday game")
	changed := &PadelDetails{AllLevels: ptr(true), DurationMinutes: 60, CourtBooked: ptr(false)}
	if _, created, err := er.Create(again, SportDetails{Padel: changed}, SignUp{}); created || err != nil || again.ID != first.ID {
		t.Fatalf("Create = %v, %v with ID %d, want false, nil with ID %d", created, err, again.ID, first.ID)
	}
	if got := padelOf(t, first.ID); !reflect.DeepEqual(got, changed) {
		t.Errorf("changed details weren't saved: %+v", got)
	}

	if _, err := er.Update(again, SportDetails{Padel: validPadel()}, SignUp{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := er.Create(newPadel("Monday game"), SportDetails{Padel: changed}, SignUp{}); err != ErrRepeatEdited {
		t.Errorf("repeat after an edit: %v", err)
	}
	if got, want := padelOf(t, first.ID), validPadel(); got.EventID != first.ID || !reflect.DeepEqual(got.ToAPI(), want.ToAPI()) {
		t.Errorf("the repeat undid the edit: %+v", got)
	}
}
