package events

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

func (a *adminTest) padelDetails(event *models.Event) map[string]any {
	a.Helper()
	var answer struct{ Padel map[string]any }
	if err := json.Unmarshal([]byte(a.send(a.admin, http.MethodGet, path(event), "", http.StatusOK)), &answer); err != nil {
		a.Fatal(err)
	}
	return answer.Padel
}

func TestPadelEvent(t *testing.T) {
	a := newRatingsTest(t)
	ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
	const (
		// Distance, pace and ride details don't apply.
		body = `{"name":"Doubles","start_time_local":"2099-07-01T09:30","location":{"lat":51.5,"long":-0.1},"distance_km":10,"pace_min_km":5,` +
			`"all_paces":true,"ride":{"ride_type":"unicycle"},"options":["Early","Late"],"max_attendees":8,` +
			`"padel":{"all_levels":false,"level_min":3.4,"level_max":4.0,"duration_minutes":90,"court_booked":true,"court_venue":" Club Norte ","court_name":"Centre court","price_per_player":6.50,"currency":"EUR"}}`
		saved = `{"id":1,"sport":"padel","name":"Doubles","description":"","start_time":"2099-07-01T09:30:00+01:00","timezone":"Europe/London","distance_km":0,` +
			`"padel":{"all_levels":false,"level_min":3.4,"level_max":4,"duration_minutes":90,"court_booked":true,"court_venue":"Club Norte","court_name":"Centre court","price_per_player":6.5,"currency":"EUR"},` +
			`"location":{"lat":51.5,"long":-0.1},"address":null,"creator_id":2,"creator_name":"Ana","creator_avatar_url":"",` +
			`"attendee_count":1,"max_attendees":8,"creator_rating":null,"options":[{"id":1,"text":"Early"},{"id":2,"text":"Late"}],` +
			`"sign_up_options":[{"id":1,"text":"Early","max_attendees":8,"price_per_player":6.5,"attendee_count":1},{"id":2,"text":"Late","max_attendees":null,"price_per_player":6.5,"attendee_count":0}]}`
	)
	if got, want := a.send(ana, http.MethodPost, "/padel", body, http.StatusOK), `{"event":`+saved+`,"message":"event received succesfully","success":true}`; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	var event models.Event
	a.db.First(&event, 1)
	// The column must hold the highest price, and cents exactly.
	for _, price := range []string{"1000", "6.55"} {
		a.send(ana, http.MethodPut, "/padel/1", strings.Replace(body, "6.50", price, 1), http.StatusOK)
		if got := fmt.Sprint(a.padelDetails(&event)["price_per_player"]); got != price {
			t.Errorf("a price of %s was saved as %s", price, got)
		}
	}
	if got := a.send(ana, http.MethodPut, "/padel/1", body, http.StatusOK); got != saved {
		t.Errorf("edited: got\n%s\nwant\n%s", got, saved)
	}
	for address, want := range map[string]string{"/padel/1": saved, "/events": "[" + saved + "]", "/events?sport=padel": "[" + saved + "]", "/user/events": saved, "/runs": "[]", "/rides": "[]"} {
		if got := a.send(ana, http.MethodGet, address, "", http.StatusOK); got != want && (address != "/user/events" || !strings.Contains(got, saved)) {
			t.Errorf("%s: got\n%s\nwant\n%s", address, got, want)
		}
	}
	if a.db.First(&event, 1); event.PaceMinKm != 0 || event.AllPaces || event.DistanceKm != 0 {
		t.Errorf("saved %+v", event)
	}

	for _, other := range []string{"run", "ride"} {
		if got := a.send(ana, http.MethodGet, "/"+other+"/1", "", http.StatusNotFound); got != `{"error":"event not found","sport":"padel"}` {
			t.Errorf("as a %s: %s", other, got)
		}
	}
	if w := a.upload(ana, "/padel/1/gpx"); w.Code != http.StatusNotFound {
		t.Errorf("uploading a route: got %d", w.Code)
	}
	if w := a.upload(ana, "/ride/1/gpx"); w.Code != http.StatusNotFound {
		t.Errorf("uploading a route as a ride: got %d", w.Code)
	}

	a.send(bo, http.MethodPut, "/padel/1", body, http.StatusForbidden)
	a.send(bo, http.MethodDelete, "/padel/1", "", http.StatusForbidden)
	a.send(bo, http.MethodPost, "/padel/1/attend", `{"option_id":2}`, http.StatusOK)
	if got := a.send(bo, http.MethodGet, "/padel/1/attendees", "", http.StatusOK); !strings.Contains(got, `"name":"Bo","avatar_url":"","option_text":"Late"`) {
		t.Errorf("attendees: %s", got)
	}
	a.send(bo, http.MethodDelete, "/padel/1/attend", "", http.StatusOK)
	a.send(bo, http.MethodPost, "/padel/1/attend", "{}", http.StatusOK)

	a.send(bo, http.MethodPost, "/padel/1/rate", `{"score":4,"comment":"Fun"}`, http.StatusBadRequest)
	a.db.Model(&event).Update("start_time", time.Now().Add(-time.Hour))
	a.send(bo, http.MethodPost, "/padel/1/rate", `{"score":4,"comment":"Fun"}`, http.StatusOK)
	a.expectRatings("/padel/1/ratings", 4, "Bo: Fun")
	a.expectOrganiserRating(&event, 4)
	for method, target := range map[string]string{http.MethodPut: "/padel/1", http.MethodDelete: "/padel/1", http.MethodPost: "/padel/1/attend"} {
		if got := a.send(ana, method, target, body, http.StatusForbidden); got != `{"error":"this padel event has already taken place"}` {
			t.Errorf("%s: %s", method, got)
		}
	}
	a.db.Model(&event).Update("start_time", futureStart)
	a.send(ana, http.MethodDelete, "/padel/1", "", http.StatusOK)
	a.send(ana, http.MethodGet, "/padel/1", "", http.StatusNotFound)
	if got := a.send(ana, http.MethodGet, "/events", "", http.StatusOK); got != "[]" {
		t.Errorf("listed after deletion: %s", got)
	}
}

func TestInvalidPadelDetails(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	event := a.event(models.SportPadel, "Doubles", futureStart, ana)
	without := func(field string) map[string]any {
		padel := padelForm(nil)
		maps.DeleteFunc(padel, func(name string, _ any) bool { return name == field })
		return map[string]any{"padel": padel}
	}
	changed := func(field string, value any) map[string]any {
		return map[string]any{"padel": padelForm(map[string]any{field: value})}
	}
	missing := form(&models.Event{Sport: models.SportRun, Name: "Doubles", Location: event.Location}, futureClock, nil)
	check := func(body, want string) {
		t.Helper()
		for method, target := range map[string]string{http.MethodPost: "/padel", http.MethodPut: path(event)} {
			if got := a.send(ana, method, target, body, http.StatusBadRequest); got != `{"error":"`+want+`"}` {
				t.Errorf("%s %s: got %s, want %q", method, body, got, want)
			}
		}
		if got := a.send(a.admin, http.MethodPut, "/admin"+path(event), body, http.StatusBadRequest); got != `{"error":"`+want+`"}` {
			t.Errorf("admin %s: got %s, want %q", body, got, want)
		}
	}
	check(missing, "padel details are required")
	for _, tt := range []struct {
		changes map[string]any
		want    string
	}{
		{map[string]any{"padel": nil}, "padel details are required"},
		{map[string]any{"padel": "all"}, "padel details are required"},
		{without("all_levels"), "say whether all levels are welcome"},
		{changed("level_min", "3.4"), "the lowest and highest level must be numbers from 1.0 to 7.0, with at most one decimal"},
		{changed("level_max", 7.1), "the lowest and highest level must be numbers from 1.0 to 7.0, with at most one decimal"},
		{changed("level_min", 4), "the lowest level can't be above the highest level"},
		{changed("duration_minutes", 90.5), "length must be a whole number of minutes between 30 and 480"},
		{without("court_booked"), "say whether a court is booked"},
		{changed("court_booked", nil), "say whether a court is booked"},
		{without("court_venue"), "court venue is required"},
		{changed("court_name", strings.Repeat("é", 51)), "court name must be 50 characters or fewer"},
		{without("price_per_player"), "say what the price per player is, or leave it empty"},
		{changed("price_per_player", 0), "price per player must be a number above 0 and up to 1,000, with at most two decimals, or empty"},
		{without("currency"), "currency must be one of EUR, GBP, USD, CHF, SEK, NOK, DKK, PLN, MAD"},
	} {
		check(form(event, futureClock, tt.changes), tt.want)
	}
	if got := a.padelDetails(event); !reflect.DeepEqual(got, padelForm(nil)) {
		t.Errorf("the details changed: %v", got)
	}
	if got := a.send(ana, http.MethodGet, "/events", "", http.StatusOK); strings.Count(got, `"sport"`) != 1 {
		t.Errorf("an invalid event was saved: %s", got)
	}
	a.expectActions()
}

func TestAdminEditsPadel(t *testing.T) {
	a := newAdminTest(t)
	event := a.event(models.SportPadel, "Doubles", pastStart, a.user("Ana", "ana@example.com"))
	edit := func(padel map[string]any) {
		t.Helper()
		a.send(a.admin, http.MethodPut, "/admin"+path(event), form(event, pastClock, map[string]any{"distance_km": 12, "pace_min_km": 5, "all_paces": true, "padel": padelForm(padel)}), http.StatusOK)
	}
	edit(nil)
	edit(map[string]any{"court_venue": " Club Norte "})
	a.expectActions()
	edit(map[string]any{"level_max": 4.5, "price_per_player": 7.25})
	edit(map[string]any{"all_levels": true, "duration_minutes": 60, "court_booked": false, "price_per_player": nil})
	prefix := fmt.Sprintf("edit padel %d Doubles: ", event.ID)
	want := []string{
		prefix + `{"level_max":{"new":4.5,"old":3.9},"options":{"new":[{"price_per_player":7.25,"text":""}],"old":[{"price_per_player":6.5,"text":""}]}}`,
		prefix + `{"all_levels":{"new":true,"old":false},"court_booked":{"new":false,"old":true},"court_name":{"new":"","old":"3"},"court_venue":{"new":"","old":"Club Norte"},` +
			`"currency":{"new":"","old":"EUR"},"duration_minutes":{"new":60,"old":90},"level_max":{"new":null,"old":4.5},"level_min":{"new":null,"old":3.4},"options":{"new":[{"text":""}],"old":[{"price_per_player":7.25,"text":""}]}}`,
	}
	a.expectActions(want...)
	saved := map[string]any{"all_levels": true, "level_min": nil, "level_max": nil, "duration_minutes": 60.0,
		"court_booked": false, "court_venue": "", "court_name": "", "price_per_player": nil, "currency": ""}
	if got := a.padelDetails(event); !reflect.DeepEqual(got, saved) {
		t.Errorf("got %v, want %v", got, saved)
	}

	a.event(models.SportRun, "Hills", futureStart, a.admin)
	if names, _ := a.list("sport=padel"); !slices.Equal(names, []string{"Doubles"}) {
		t.Errorf("listed %q", names)
	}
	if got := a.send(a.admin, http.MethodGet, "/admin/events?sport=tennis", "", http.StatusBadRequest); got != `{"error":"sport must be one of all, run, ride, padel"}` {
		t.Errorf("got %s", got)
	}

	// A change that can't be recorded isn't made.
	if err := a.db.Exec("ALTER TABLE admin_actions RENAME TO gone").Error; err != nil {
		t.Fatal(err)
	}
	body := form(event, pastClock, nil)
	if got := a.send(a.admin, http.MethodPut, "/admin"+path(event), body, http.StatusInternalServerError); got != `{"error":"failed to save padel event"}` {
		t.Errorf("got %s", got)
	}
	if got := a.send(a.admin, http.MethodDelete, "/admin"+path(event), "", http.StatusInternalServerError); got != `{"error":"failed to delete padel event"}` {
		t.Errorf("got %s", got)
	}
	if got := a.padelDetails(event); !reflect.DeepEqual(got, saved) {
		t.Errorf("the details changed: %v", got)
	}
}

func TestListFiltersWithPadel(t *testing.T) {
	a := newAdminTest(t)
	add := func(sport, name string, change func(*models.Event, models.SportDetails)) {
		t.Helper()
		event := &models.Event{Sport: sport, Name: name, StartTime: futureStart, Timezone: "UTC", DistanceKm: 10, PaceMinKm: 5,
			Location: models.Location{Lat: 51.5, Long: -0.1}, CreatorUserID: a.admin.ID}
		if sport == models.SportPadel {
			event.DistanceKm, event.PaceMinKm = 0, 0
		}
		details := testDetails()
		if change != nil {
			change(event, details)
		}
		if _, _, err := (&models.EventRepo{}).Create(event, details, models.SignUp{}); err != nil {
			t.Fatal(err)
		}
	}
	add(models.SportRun, "run", nil)
	add(models.SportRun, "long slow run", func(e *models.Event, _ models.SportDetails) { e.DistanceKm, e.PaceMinKm = 30, 8 })
	add(models.SportRide, "ride", nil)
	add(models.SportRide, "long fast ride", func(e *models.Event, d models.SportDetails) {
		e.DistanceKm, d.Ride.AvgSpeedKmh, d.Ride.RideType = 90, 35, models.RideTypeGravel
	})
	add(models.SportPadel, "padel for all", func(_ *models.Event, d models.SportDetails) {
		*d.Padel.AllLevels, d.Padel.LevelMin, d.Padel.LevelMax = true, nil, nil
	})
	for _, levels := range [][2]float64{{1, 3.4}, {3.4, 3.9}, {4, 7}} {
		add(models.SportPadel, fmt.Sprintf("padel %.1f-%.1f", levels[0], levels[1]), func(_ *models.Event, d models.SportDetails) {
			*d.Padel.LevelMin, *d.Padel.LevelMax = levels[0], levels[1]
		})
	}
	// Someone's deleted event, and one far away.
	add(models.SportPadel, "deleted", nil)
	a.db.Delete(&models.Event{}, "name = 'deleted'")
	add(models.SportPadel, "far padel", func(e *models.Event, _ models.SportDetails) { e.Location.Lat = 40 })

	runs, rides := []string{"run", "long slow run"}, []string{"ride", "long fast ride"}
	padel := []string{"padel for all", "padel 1.0-3.4", "padel 3.4-3.9", "padel 4.0-7.0"}
	join := func(lists ...[]string) []string { return slices.Concat(lists...) }
	const box = "&lat_min=51&lat_max=52&lng_min=-1&lng_max=1"
	for target, want := range map[string][]string{
		"/events?":                     join(runs, rides, padel),
		"/events?sport=all":            join(runs, rides, padel),
		"/events?sport=padel":          padel,
		"/events?sport=run":            runs,
		"/events?level=":               join(runs, rides, padel),
		"/events?level=1":              join(runs, rides, padel[:2]),
		"/events?level=3.3":            join(runs, rides, padel[:2]),
		"/events?level=3.4":            join(runs, rides, padel[:3]),
		"/events?level=3.5":            join(runs, rides, padel[:1], padel[2:3]),
		"/events?level=3.9":            join(runs, rides, padel[:1], padel[2:3]),
		"/events?level=4.0":            join(runs, rides, padel[:1], padel[3:]),
		"/events?level=7.0":            join(runs, rides, padel[:1], padel[3:]),
		"/events?min_length=20":        join(runs[1:], rides[1:], padel),
		"/events?max_length=20":        join(runs[:1], rides[:1], padel),
		"/events?max_pace=6":           join(runs[:1], rides, padel),
		"/events?min_speed=30":         join(runs, rides[1:], padel),
		"/events?ride_type=road":       join(runs, rides[:1], padel),
		"/events?date_from=2099-07-02": {},
		"/events?level=6.5&max_length=20&max_pace=6&max_speed=30&ride_type=road&min_length=5&min_pace=4&min_speed=20&date_from=2099-01-01": {
			"run", "ride", "padel for all", "padel 4.0-7.0",
		},
		"/events?sport=padel&level=1.0&min_length=20&max_length=30&min_pace=9&max_pace=9&min_speed=50&max_speed=50&ride_type=unicycle": padel[:2],
		"/events?sport=run&level=9":             runs,
		"/events?sport=ride&level=9":            rides,
		"/runs?level=6.5":                       runs,
		"/rides?level=6.5":                      rides,
		"/rides?max_length=20&level=expert":     rides[:1],
		"/runs?min_length=20&ride_type=unicyle": runs[1:],
	} {
		var events []struct{ Name string }
		if err := json.Unmarshal([]byte(a.send(a.admin, http.MethodGet, target+box, "", http.StatusOK)), &events); err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, event := range events {
			got = append(got, event.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", target, got, want)
		}
	}
	if got := a.send(a.admin, http.MethodGet, "/events?sport=padel", "", http.StatusOK); strings.Count(got, `"currency":"EUR"`) != 5 {
		t.Errorf("without an area: %s", got)
	}
	for _, level := range []string{"all", "0.9", "7.1", "10", "3.45", "3,5", "3-4", "-3.5", "0", "NaN", "Inf", "1e999", "3.5'--"} {
		for _, sport := range []string{"", "&sport=padel"} {
			got := a.send(a.admin, http.MethodGet, "/events?level="+url.QueryEscape(level)+sport, "", http.StatusBadRequest)
			if got != `{"error":"level must be a number from 1.0 to 7.0, with at most one decimal"}` {
				t.Errorf("level %s: %s", level, got)
			}
		}
	}
}

func TestListLoadsPadelDetailsOnce(t *testing.T) {
	a := newAdminTest(t)
	for range 5 {
		a.event(models.SportPadel, "Doubles", futureStart, a.admin)
	}
	queries := 0
	err := a.db.Callback().Query().After("gorm:query").Register("test:count", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), `FROM "padel_details"`) {
			queries++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer models.UseDB(a.db)()
	if got := a.send(a.admin, http.MethodGet, "/events", "", http.StatusOK); strings.Count(got, `"padel":{`) != 5 || queries != 1 {
		t.Errorf("%d queries for %s", queries, got)
	}
}
