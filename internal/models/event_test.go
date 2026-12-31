package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/gpx"
)

func validEvent(sport string) *Event {
	return &Event{
		Sport:     sport,
		Name:      "Sunday social",
		Location:  Location{Lat: 51.5074, Long: -0.1278},
		StartTime: time.Now().Add(24 * time.Hour),
	}
}

func TestValidateEvent(t *testing.T) {
	road := &RideDetails{RideType: RideTypeRoad}
	cases := []struct {
		name    string
		sport   string
		ride    *RideDetails
		mutate  func(*Event)
		wantErr bool
	}{
		{"run", SportRun, nil, nil, false},
		{"run without name", SportRun, nil, func(e *Event) { e.Name = "" }, true},
		{"run without location", SportRun, nil, func(e *Event) { e.Location = Location{} }, true},
		{"run without start time", SportRun, nil, func(e *Event) { e.StartTime = time.Time{} }, true},
		{"run in the past", SportRun, nil, func(e *Event) { e.StartTime = time.Now().Add(-time.Hour) }, true},
		{"run ignores ride details", SportRun, &RideDetails{RideType: "unicycle"}, nil, false},
		{"no sport", "", nil, nil, true},
		{"unknown sport", "swim", nil, nil, true},
		{"ride", SportRide, road, nil, false},
		{"ride without name", SportRide, road, func(e *Event) { e.Name = "" }, true},
		{"ride without details", SportRide, nil, nil, true},
	}
	for _, c := range cases {
		e := validEvent(c.sport)
		if c.mutate != nil {
			c.mutate(e)
		}
		if err := ValidateEvent(e, SportDetails{Ride: c.ride}, SignUp{}); (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
}

func TestValidateRideDetails(t *testing.T) {
	cases := []struct {
		name    string
		ride    RideDetails
		wantErr bool
	}{
		{"road", RideDetails{RideType: "road"}, false},
		{"gravel", RideDetails{RideType: "gravel"}, false},
		{"mtb", RideDetails{RideType: "mtb"}, false},
		{"social", RideDetails{RideType: "social"}, false},
		{"commute", RideDetails{RideType: "commute"}, false},
		{"missing type", RideDetails{}, true},
		{"unknown type", RideDetails{RideType: "unicycle"}, true},
		{"all speeds", RideDetails{RideType: "road", AllSpeeds: true}, false},
		{"slowest speed", RideDetails{RideType: "road", AvgSpeedKmh: 5}, false},
		{"fastest speed", RideDetails{RideType: "road", AvgSpeedKmh: 60}, false},
		{"too slow", RideDetails{RideType: "road", AvgSpeedKmh: 4.9}, true},
		{"too fast", RideDetails{RideType: "road", AvgSpeedKmh: 60.1}, true},
		{"negative speed", RideDetails{RideType: "road", AvgSpeedKmh: -20}, true},
		{"climb", RideDetails{RideType: "road", ElevationGainM: 1200}, false},
		{"biggest climb", RideDetails{RideType: "road", ElevationGainM: 10000}, false},
		{"climb too big", RideDetails{RideType: "road", ElevationGainM: 10001}, true},
		{"negative climb", RideDetails{RideType: "road", ElevationGainM: -1}, true},
		{"https route", RideDetails{RideType: "road", RouteURL: "https://www.strava.com/routes/123"}, false},
		{"http route", RideDetails{RideType: "road", RouteURL: "http://ridewithgps.com/routes/123"}, false},
		{"javascript route", RideDetails{RideType: "road", RouteURL: "javascript:alert(1)"}, true},
		{"ftp route", RideDetails{RideType: "road", RouteURL: "ftp://example.com/route"}, true},
		{"route without scheme", RideDetails{RideType: "road", RouteURL: "www.strava.com/routes/123"}, true},
		{"route without host", RideDetails{RideType: "road", RouteURL: "https:///routes/123"}, true},
	}
	for _, c := range cases {
		if err := ValidateEvent(validEvent(SportRide), SportDetails{Ride: &c.ride}, SignUp{}); (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
}

// apiJSON returns the event's API output as a client would see it.
func apiJSON(t *testing.T, e *Event, ride *RideDetails) map[string]any {
	t.Helper()
	d := &EventAPIDecorator{}
	d.setSportFields(e, SportDetails{Ride: ride})
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRunAPIOutput(t *testing.T) {
	out := apiJSON(t, &Event{Sport: SportRun, PaceMinKm: 5.5, AllPaces: true}, nil)
	if out["sport"] != "run" || out["pace_min_km"] != 5.5 || out["all_paces"] != true {
		t.Errorf("unexpected run output: %v", out)
	}
	if _, ok := out["ride"]; ok {
		t.Error("run output should not include ride")
	}

	// Zero values must still be present for existing clients.
	out = apiJSON(t, &Event{Sport: SportRun}, nil)
	if out["pace_min_km"] != 0.0 || out["all_paces"] != false {
		t.Errorf("run output should keep zero-valued pace fields: %v", out)
	}
}

func TestRideAPIOutput(t *testing.T) {
	out := apiJSON(t, &Event{Sport: SportRide, PaceMinKm: 5.5, AllPaces: true}, &RideDetails{
		EventID:        1,
		AvgSpeedKmh:    25,
		RideType:       RideTypeGravel,
		ElevationGainM: 600,
		RouteURL:       "https://www.komoot.com/tour/1",
		RouteGPXKey:    "gpx/secret.gpx",
	})
	if out["sport"] != "ride" {
		t.Errorf("sport = %v, want ride", out["sport"])
	}
	for _, k := range []string{"pace_min_km", "all_paces"} {
		if _, ok := out[k]; ok {
			t.Errorf("ride output should not include %s", k)
		}
	}
	ride, ok := out["ride"].(map[string]any)
	if !ok {
		t.Fatalf("ride output should include a ride object: %v", out)
	}
	want := map[string]any{
		"avg_speed_kmh":    25.0,
		"all_speeds":       false,
		"ride_type":        "gravel",
		"elevation_gain_m": 600.0,
		"route_url":        "https://www.komoot.com/tour/1",
	}
	if len(ride) != len(want) {
		t.Errorf("ride = %v, want %v", ride, want)
	}
	for k, v := range want {
		if ride[k] != v {
			t.Errorf("ride[%s] = %v, want %v", k, ride[k], v)
		}
	}
}

func TestRideRoutePolyline(t *testing.T) {
	event := &Event{Sport: SportRide}
	out := apiJSON(t, event, &RideDetails{RouteGPXKey: "gpx/secret.gpx", RoutePolyline: gpx.Polyline{{{41.5, 2}, {41.6, 2.1}}}})
	ride := out["ride"].(map[string]any)
	if got := fmt.Sprint(ride["route_polyline"]); got != "[[[41.5 2] [41.6 2.1]]]" {
		t.Errorf("route_polyline = %v", got)
	}
	if strings.Contains(fmt.Sprint(out), "secret") {
		t.Errorf("the GPX key should not be returned: %v", out)
	}
	if ride := apiJSON(t, event, &RideDetails{})["ride"].(map[string]any); ride["route_polyline"] != nil {
		t.Errorf("a ride without a GPX file has a polyline: %v", ride)
	}
}

func TestServerControlledFieldsAreNotBound(t *testing.T) {
	e := &Event{}
	if err := json.Unmarshal([]byte(`{"name":"x","sport":"ride"}`), e); err != nil {
		t.Fatal(err)
	}
	if e.Name != "x" || e.Sport != "" {
		t.Errorf("sport should not be settable by clients, got %q", e.Sport)
	}

	r := &RideDetails{}
	body := `{"ride_type":"road","event_id":9,"EventID":9,"route_gpx_key":"k","RouteGPXKey":"k","route_polyline":[[[1,2]]],"RoutePolyline":[[[1,2]]],"route_removals":3,"RouteRemovals":3}`
	if err := json.Unmarshal([]byte(body), r); err != nil {
		t.Fatal(err)
	}
	if r.RideType != "road" || r.EventID != 0 || r.RouteGPXKey != "" || r.RoutePolyline != nil || r.RouteRemovals != 0 {
		t.Errorf("internal ride fields should not be settable by clients: %+v", r)
	}
}
