package events

import (
	"net/http"
	"strings"
	"testing"
)

// Clients depend on these exact responses for runs and rides.
func TestRunAndRideResponses(t *testing.T) {
	a := newRatingsTest(t)
	ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
	const (
		common = `"name":"Loop","description":"Easy","start_time_local":"2099-07-01T09:30","location":{"lat":51.5,"long":-0.1},"distance_km":10,` +
			`"pace_min_km":5.5,"all_paces":true,"ride":{"ride_type":"road","avg_speed_kmh":25},"options":["Short"],"max_attendees":2,`
		// Not padel events, so whatever they say about padel is ignored.
		body  = `{` + common + `"padel":"junk","level":7}`
		start = `"name":"Loop","description":"Easy","start_time":"2099-07-01T09:30:00+01:00","timezone":"Europe/London","distance_km":10,`
		end   = `"location":{"lat":51.5,"long":-0.1},"address":null,"creator_id":2,"creator_name":"Ana","creator_avatar_url":"",` +
			`"attendee_count":1,"max_attendees":2,"creator_rating":null,"options":[{"id":`
		signUp = `"text":"Short","max_attendees":2,"price_per_player":null,"attendee_count":1}]}`
		run    = `{"id":1,"sport":"run",` + start + `"pace_min_km":5.5,"all_paces":true,` + end + `1,"text":"Short"}],"sign_up_options":[{"id":1,` + signUp
		ride   = `{"id":2,"sport":"ride",` + start +
			`"ride":{"avg_speed_kmh":25,"all_speeds":false,"ride_type":"road","elevation_gain_m":0,"route_url":""},` + end + `2,"text":"Short"}],"sign_up_options":[{"id":2,` + signUp
		created = `,"message":"event received succesfully","success":true}`
	)
	expect := func(want, got string) {
		t.Helper()
		if got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
	expect(`{"event":`+run+created, a.send(ana, http.MethodPost, "/run", body, http.StatusOK))
	expect(`{"event":`+ride+created, a.send(ana, http.MethodPost, "/ride", body, http.StatusOK))
	for path, want := range map[string]string{
		"/run/1": run, "/ride/2": ride, "/runs": "[" + run + "]", "/rides": "[" + ride + "]",
		"/events": "[" + run + "," + ride + "]", "/events?sport=run": "[" + run + "]", "/events?sport=ride": "[" + ride + "]",
		"/runs?level=x&ride_type=x":         "[" + run + "]",
		"/rides?level=x&min_pace=9":         "[" + ride + "]",
		"/runs?min_length=10&max_length=10": "[" + run + "]",
		"/rides?min_length=10.1":            "[]",
		"/runs?max_length=9.9":              "[]",
		"/run/1/ratings":                    `{"average":null,"ratings":[]}`,
	} {
		expect(want, a.send(bo, http.MethodGet, path, "", http.StatusOK))
	}
	expect(`{"error":"event not found","sport":"ride"}`, a.send(bo, http.MethodGet, "/run/2", "", http.StatusNotFound))

	for path, event := range map[string]string{"/run/1": run, "/ride/2": ride} {
		sport, _, _ := strings.Cut(path[1:], "/")
		expect(event, a.send(ana, http.MethodPut, path, body, http.StatusOK))
		expect(event, a.send(a.admin, http.MethodPut, "/admin"+path, body, http.StatusOK))
		a.send(bo, http.MethodPost, path+"/attend", "{}", http.StatusOK)
		expect(`{"error":"this `+sport+` is full"}`, a.send(a.admin, http.MethodPost, path+"/attend", "{}", http.StatusConflict))
		wrong := strings.Replace(body, `"avg_speed_kmh":25`, `"avg_speed_kmh":"fast"`, 1)
		expect(`{"error":"json: cannot unmarshal string into Go struct field RideDetails.ride.avg_speed_kmh of type float64"}`,
			a.send(ana, http.MethodPut, path, wrong, http.StatusBadRequest))
		a.db.Exec("UPDATE events SET start_time = now()")
		expect(`{"error":"this `+sport+` has already taken place"}`, a.send(ana, http.MethodDelete, path, "", http.StatusForbidden))
		a.db.Exec("UPDATE events SET start_time = ?", futureStart)
	}
	a.expectActions()
}
