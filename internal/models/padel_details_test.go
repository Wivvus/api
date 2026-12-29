package models

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](value T) *T { return &value }

func validPadel() *PadelDetails {
	return &PadelDetails{Level: PadelLevelAll, DurationMinutes: 90, CourtBooked: ptr(true), CourtPayment: ptr(true), CourtCost: "€6 each"}
}

func TestValidatePadelDetails(t *testing.T) {
	const (
		level    = "level must be one of beginner, intermediate, advanced, all"
		duration = "length must be a whole number of minutes between 30 and 480"
		booked   = "say whether a court is booked"
		payment  = "say whether there is anything to pay towards the court"
		tooLong  = "court cost must be 100 characters or fewer"
		control  = "court cost can't contain line breaks or control characters"
		notText  = "court cost must be text"
		required = "padel details are required"
	)
	// Each changes one field of valid details; empty leaves it out.
	tests := []struct{ field, value, want string }{
		{"level", `"beginner"`, ""},
		{"level", `"intermediate"`, ""},
		{"level", `"advanced"`, ""},
		{"level", `"all"`, ""},
		{"level", `"expert"`, level},
		{"level", `"All"`, level},
		{"level", `""`, level},
		{"level", `null`, level},
		{"level", `3`, level},
		{"level", ``, level},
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
		{"court_payment", `false`, ""},
		{"court_payment", `null`, payment},
		{"court_payment", `""`, payment},
		{"court_payment", ``, payment},
		{"court_cost", ``, ""},
		{"court_cost", `null`, ""},
		{"court_cost", `" \n "`, ""},
		{"court_cost", `"` + strings.Repeat("€", 100) + `"`, ""},
		{"court_cost", `"` + strings.Repeat("€", 101) + `"`, tooLong},
		{"court_cost", `"6\n7"`, control},
		{"court_cost", `"6\u0000"`, control},
		{"court_cost", `6`, notText},
	}
	for _, tt := range tests {
		fields := map[string]json.RawMessage{
			"level": json.RawMessage(`"all"`), "duration_minutes": json.RawMessage(`90`), "court_booked": json.RawMessage(`true`),
			"court_payment": json.RawMessage(`true`), "court_cost": json.RawMessage(`"€6 each"`),
		}
		if tt.value == "" {
			delete(fields, tt.field)
		} else {
			fields[tt.field] = json.RawMessage(tt.value)
		}
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		padel := &PadelDetails{}
		if err = json.Unmarshal(body, padel); err == nil {
			err = ValidateEvent(validEvent(SportPadel), SportDetails{Padel: padel})
		}
		if got := errorText(err); got != tt.want {
			t.Errorf("%s = %s: got %q, want %q", tt.field, tt.value, got, tt.want)
		}
	}
	if err := ValidateEvent(validEvent(SportPadel), SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}}); errorText(err) != required {
		t.Errorf("without details: %v", err)
	}
	for _, body := range []string{`"all"`, `[]`, `7`} {
		if err := json.Unmarshal([]byte(body), &PadelDetails{}); errorText(err) != required {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestCourtCostIsTidied(t *testing.T) {
	for _, tt := range []struct {
		cost    string
		payment bool
		want    string
	}{
		{"  €6 each\n", true, "€6 each"},
		{"€6 each", false, ""},
		{"two\nlines", false, ""},
	} {
		padel := validPadel()
		padel.CourtCost, padel.CourtPayment = tt.cost, &tt.payment
		if err := ValidateEvent(validEvent(SportPadel), SportDetails{Padel: padel}); err != nil || padel.CourtCost != tt.want {
			t.Errorf("%q with payment %v: got %q, %v", tt.cost, tt.payment, padel.CourtCost, err)
		}
	}
}

func TestPadelAPIOutput(t *testing.T) {
	d := &EventAPIDecorator{}
	padel := validPadel()
	padel.EventID, padel.CourtBooked, padel.CourtCost = 9, ptr(false), ""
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
	want := map[string]any{"level": "all", "duration_minutes": 90.0, "court_booked": false, "court_payment": true, "court_cost": ""}
	if out["sport"] != "padel" || !reflect.DeepEqual(out["padel"], want) {
		t.Errorf("got %s, want padel %v", body, want)
	}
}

func TestRepeatedCreatePadel(t *testing.T) {
	connectPostgres(t)
	er, pr := EventRepo{}, PadelDetailsRepo{}
	newPadel := func(name string) *Event {
		event := newRun(1, testKey, name)
		event.Sport = SportPadel
		return event
	}
	first := newPadel("Monday game")
	if _, err := er.Create(first, SportDetails{Padel: validPadel()}, nil); err != nil {
		t.Fatal(err)
	}
	again := newPadel("Friday game")
	changed := &PadelDetails{Level: PadelLevelAdvanced, DurationMinutes: 60, CourtBooked: ptr(false), CourtPayment: ptr(false)}
	if created, err := er.Create(again, SportDetails{Padel: changed}, nil); created || err != nil || again.ID != first.ID {
		t.Fatalf("Create = %v, %v with ID %d, want false, nil with ID %d", created, err, again.ID, first.ID)
	}
	if got := pr.ForEvent(first.ID); !reflect.DeepEqual(got, changed) {
		t.Errorf("changed details weren't saved: %+v", got)
	}

	if err := er.Update(again, SportDetails{Padel: validPadel()}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := er.Create(newPadel("Monday game"), SportDetails{Padel: changed}, nil); err != ErrRepeatEdited {
		t.Errorf("repeat after an edit: %v", err)
	}
	if got := pr.ForEvent(first.ID); got.Level != PadelLevelAll || !*got.CourtBooked || got.CourtCost != "€6 each" {
		t.Errorf("the repeat undid the edit: %+v", got)
	}
}
