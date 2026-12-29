package events

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
)

func testContext(method, target, body string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest(method, target, strings.NewReader(body))
	return ctx, w
}

func TestParseFilters(t *testing.T) {
	const all = "/?min_pace=5&max_pace=6&min_speed=20&max_speed=30&ride_type=road&min_length=10&max_length=50&level=beginner"
	cases := []struct {
		name    string
		target  string
		sport   string
		want    models.Filters
		wantErr bool
	}{
		{"runs ignore ride filters", all, models.SportRun, models.Filters{Sport: "run", MinPace: 5, MaxPace: 6, MinLength: 10, MaxLength: 50}, false},
		{"rides ignore run filters", all, models.SportRide, models.Filters{Sport: "ride", MinSpeed: 20, MaxSpeed: 30, RideType: "road", MinLength: 10, MaxLength: 50}, false},
		{"all sports", all, "", models.Filters{MinPace: 5, MaxPace: 6, MinSpeed: 20, MaxSpeed: 30, RideType: "road", MinLength: 10, MaxLength: 50, Level: "beginner"}, false},
		{"padel ignores run and ride filters", all, models.SportPadel, models.Filters{Sport: "padel", Level: "beginner"}, false},
		{"unknown level", "/?level=expert", "", models.Filters{}, true},
		{"all isn't a level to filter by", "/?level=all", models.SportPadel, models.Filters{}, true},
		{"unknown level for runs", "/?level=expert", models.SportRun, models.Filters{Sport: "run"}, false},
		{"unknown level for rides", "/?level=expert", models.SportRide, models.Filters{Sport: "ride"}, false},
		{"unknown ride type for padel", "/?ride_type=unicycle", models.SportPadel, models.Filters{Sport: "padel"}, false},
		{"unknown ride type", "/?ride_type=unicycle", models.SportRide, models.Filters{}, true},
		{"unknown ride type for runs", "/?ride_type=unicycle", models.SportRun, models.Filters{Sport: "run"}, false},
		{"invalid number", "/?min_speed=fast", models.SportRide, models.Filters{Sport: "ride"}, false},
	}
	for _, c := range cases {
		ctx, _ := testContext(http.MethodGet, c.target, "")
		got, err := parseFilters(ctx, c.sport)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
		if err == nil && got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestListAllRejectsUnknownSport(t *testing.T) {
	for _, sport := range []string{"swim", "RIDE", "run'--"} {
		ctx, w := testContext(http.MethodGet, "/events", "")
		ctx.Request.URL.RawQuery = "sport=" + sport
		listAll(ctx)
		if w.Code != http.StatusBadRequest {
			t.Errorf("sport %q: status = %d, want 400", sport, w.Code)
		}
	}
}

func TestBindEvent(t *testing.T) {
	const body = `{"ID":9,"CreatedAt":"2001-01-01T00:00:00Z","sport":"run","name":"Loop","start_time_local":"2999-01-01T09:00",
		"location":{"lat":51.5,"long":-0.12},"pace_min_km":5,"all_paces":true,
		"ride":{"ride_type":"road","event_id":9,"route_gpx_key":"k"}}`

	ctx, _ := testContext(http.MethodPost, "/ride", body)
	ride := bindEvent(ctx, models.SportRide)
	if ride == nil {
		t.Fatal("valid ride was rejected")
	}
	if ride.ID != 0 || !ride.CreatedAt.IsZero() || ride.Sport != models.SportRide {
		t.Errorf("server-controlled fields were bound: %+v", ride.Event)
	}
	if ride.PaceMinKm != 0 || ride.AllPaces {
		t.Error("a ride should not have a pace")
	}
	if ride.Ride.RideType != "road" || ride.Ride.EventID != 0 || ride.Ride.RouteGPXKey != "" {
		t.Errorf("unexpected ride details: %+v", ride.Ride)
	}

	ctx, _ = testContext(http.MethodPost, "/run", body)
	run := bindEvent(ctx, models.SportRun)
	if run == nil {
		t.Fatal("valid run was rejected")
	}
	if run.ID != 0 || run.Sport != models.SportRun || run.PaceMinKm != 5 || !run.AllPaces || run.Ride != nil {
		t.Errorf("unexpected run: %+v", run)
	}

	ctx, w := testContext(http.MethodPost, "/ride", strings.Replace(body, `"ride":`, `"other":`, 1))
	if bindEvent(ctx, models.SportRide) != nil || w.Code != http.StatusBadRequest {
		t.Errorf("ride without details: status = %d, want 400", w.Code)
	}
}

func TestRejectPast(t *testing.T) {
	for _, sport := range models.Sports {
		ctx, w := testContext(http.MethodPut, "/", "")
		if rejectPast(ctx, &models.Event{Sport: sport, StartTime: time.Now().Add(time.Hour)}) {
			t.Errorf("upcoming %s was rejected", sport)
		}
		if !rejectPast(ctx, &models.Event{Sport: sport, StartTime: time.Now().Add(-time.Hour)}) || w.Code != http.StatusForbidden {
			t.Errorf("past %s was not rejected", sport)
		}
		if want := "this " + models.EventNoun(sport) + " has already taken place"; !strings.Contains(w.Body.String(), want) {
			t.Errorf("body = %s, want %q", w.Body, want)
		}
	}
}
