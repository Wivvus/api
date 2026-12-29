package events

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestListsSoonestFirst(t *testing.T) {
	dsn := dbtest.PostgresDSN(t)
	defer models.UseDB(nil)()
	models.ConnectDB(dsn)
	ur := models.UserRepo{}
	if err := ur.Create(&models.User{OauthID: "google-id"}); err != nil {
		t.Fatal(err)
	}

	er := models.EventRepo{}
	// IDs count down, so that tied events aren't in order of ID just because they
	// were saved in that order.
	id := uint(100)
	add := func(sport, name string, day int, lat float64) {
		t.Helper()
		id--
		event := &models.Event{
			Model: gorm.Model{ID: id}, Sport: sport, Name: name, StartTime: time.Date(2099, 6, day, 9, 0, 0, 0, time.UTC), Timezone: "UTC",
			DistanceKm: 10, PaceMinKm: 5, Location: models.Location{Lat: lat, Long: -0.1}, CreatorUserID: 1,
		}
		var ride *models.RideDetails
		if sport == models.SportRide {
			ride = &models.RideDetails{RideType: models.RideTypeRoad, AvgSpeedKmh: 25}
		}
		if _, err := er.Create(event, ride, nil); err != nil {
			t.Fatal(err)
		}
	}
	add(models.SportRun, "last run", 28, 51.5)
	add(models.SportRide, "last ride", 27, 51.5)
	add(models.SportRide, "tied ride 2", 10, 51.5)
	add(models.SportRun, "tied run 2", 10, 51.5)
	add(models.SportRide, "tied ride 1", 10, 51.5)
	add(models.SportRun, "tied run 1", 10, 51.5)
	add(models.SportRide, "first ride", 2, 51.5)
	add(models.SportRun, "first run", 1, 51.5)
	add(models.SportRide, "far ride", 5, 40)
	add(models.SportRun, "far run", 4, 40)

	runs := []string{"first run", "far run", "tied run 1", "tied run 2", "last run"}
	rides := []string{"first ride", "far ride", "tied ride 1", "tied ride 2", "last ride"}
	all := []string{"first run", "first ride", "far run", "far ride", "tied run 1", "tied ride 1", "tied run 2", "tied ride 2", "last ride", "last run"}
	// These join the ride details.
	const speed, rideType = "&min_speed=20&max_speed=30", "&ride_type=road"
	tests := []struct {
		path    string
		filters []string
		want    []string
	}{
		{"/events", []string{"", speed, rideType, speed + rideType, "&min_pace=4&max_pace=6&min_length=5&max_length=15&date_from=2099-01-01" + speed + rideType}, all},
		{"/runs", []string{"", "&min_pace=4&max_pace=6"}, runs},
		{"/rides", []string{"", "&min_speed=20", "&max_speed=30", rideType, speed + rideType}, rides},
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	ConfigureRouter(router)
	list := func(target string) []string {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		var events []struct{ Name string }
		if err := json.Unmarshal(w.Body.Bytes(), &events); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", target, w.Code, w.Body)
		}
		names := []string{}
		for _, event := range events {
			names = append(names, event.Name)
		}
		return names
	}
	for _, tt := range tests {
		nearby := slices.DeleteFunc(slices.Clone(tt.want), func(name string) bool {
			return name == "far run" || name == "far ride"
		})
		for _, filters := range tt.filters {
			for area, want := range map[string][]string{
				"": tt.want,
				"lat_min=51&lat_max=52&lng_min=-1&lng_max=1": nearby,
			} {
				target := tt.path + "?" + area + filters
				if got := list(target); !slices.Equal(got, want) {
					t.Errorf("%s:\n got %q\nwant %q", target, got, want)
				}
			}
		}
	}
}
