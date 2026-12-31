package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/email"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/Wivvus/api/internal/tokens"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// adminTest has an admin called Zoe, and storage and mail servers that keep what they get.
type adminTest struct {
	*testing.T
	db    *gorm.DB
	r     *gin.Engine
	admin *models.User
	logs  *bytes.Buffer

	mu       sync.Mutex
	files    map[string]bool   // stored GPX files
	emails   map[string]string // the messages by recipient
	refused  string            // the address that the mail server refuses
	attempts int
}

func newAdminTest(t *testing.T) *adminTest {
	t.Helper()
	a := &adminTest{T: t, logs: &bytes.Buffer{}, files: map[string]bool{}, emails: map[string]string{}}
	dsn := dbtest.PostgresDSN(t)
	restore := models.UseDB(nil)
	models.ConnectDB(dsn)
	var err error
	if a.db, err = gorm.Open(postgres.Open(dsn)); err != nil {
		t.Fatal(err)
	}
	output := log.Writer()
	log.SetOutput(a.logs)
	t.Cleanup(func() {
		email.WaitForBackground(context.Background())
		log.SetOutput(output)
		restore()
		if sqlDB, err := a.db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	t.Cleanup(email.UseSleep(func(time.Duration) {}))
	a.useStorage()
	a.useMailServer()

	tokens.Init("test-secret")
	t.Setenv("ADMIN_EMAILS", "zoe@example.com")
	a.admin = a.user("Zoe", "zoe@example.com")
	gin.SetMode(gin.TestMode)
	a.r = gin.New()
	ConfigureRouter(a.r)
	ConfigureAdminRouter(a.r.Group("/admin", middleware.AuthRequired(), middleware.AdminRequired()))
	return a
}

func (a *adminTest) useStorage() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if key := strings.TrimPrefix(r.URL.Path, "/bucket/"); r.Method == http.MethodPut {
			a.files[key] = true
		} else {
			a.files[key] = false
			maps.DeleteFunc(a.files, func(_ string, stored bool) bool { return !stored })
		}
	}))
	a.Cleanup(server.Close)
	for name, value := range map[string]string{
		"DO_SPACES_ENDPOINT": server.URL, "DO_SPACES_REGION": "test", "DO_SPACES_BUCKET": "bucket", "DO_SPACES_KEY": "key", "DO_SPACES_SECRET": "secret",
	} {
		a.Setenv(name, value)
	}
}

func (a *adminTest) useMailServer() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		a.Fatal(err)
	}
	a.Cleanup(func() { l.Close() })
	host, port, _ := net.SplitHostPort(l.Addr().String())
	for name, value := range map[string]string{
		"SMTP_HOST": host, "SMTP_PORT": port, "SMTP_USER": "", "SMTP_PASSWORD": "", "SMTP_FROM": "runs@example.com",
	} {
		a.Setenv(name, value)
	}
	handle := func(conn net.Conn) {
		defer conn.Close()
		c := textproto.NewConn(conn)
		c.PrintfLine("220 ready")
		to := ""
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			reply := "250 ok"
			if address, ok := strings.CutPrefix(line, "RCPT TO:"); ok {
				to = strings.Trim(address, "<>")
				a.mu.Lock()
				a.attempts++
				if to == a.refused {
					reply = "451 <" + to + "> try again later"
				}
				a.mu.Unlock()
			} else if line == "DATA" {
				c.PrintfLine("354 go ahead")
				message, _ := io.ReadAll(c.DotReader())
				a.mu.Lock()
				a.emails[to] += string(message)
				a.mu.Unlock()
			}
			c.PrintfLine("%s", reply)
		}
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go handle(conn)
		}
	}()
}

func (a *adminTest) user(name, address string) *models.User {
	a.Helper()
	user := &models.User{Name: name, Email: address, EmailVerified: true}
	if err := a.db.Create(user).Error; err != nil {
		a.Fatal(err)
	}
	return user
}

// testDetails returns what form sends for each sport.
func testDetails() models.SportDetails {
	allLevels, booked, levelMin, levelMax, price := false, true, 3.4, 3.9, 6.5
	return models.SportDetails{
		Ride: &models.RideDetails{RideType: models.RideTypeRoad, AvgSpeedKmh: 25},
		Padel: &models.PadelDetails{AllLevels: &allLevels, LevelMin: &levelMin, LevelMax: &levelMax, DurationMinutes: 90,
			CourtBooked: &booked, CourtVenue: "Club Norte", CourtName: "3", PricePerPlayer: &price, Currency: "EUR"},
	}
}

// event saves an event of the given organiser, who attends it.
func (a *adminTest) event(sport, name string, start time.Time, organiser *models.User, options ...string) *models.Event {
	a.Helper()
	event := &models.Event{
		Sport: sport, Name: name, StartTime: start, Timezone: "Europe/London", DistanceKm: 10,
		Location: models.Location{Lat: 51.5, Long: -0.1}, CreatorUserID: organiser.ID,
	}
	if sport == models.SportPadel {
		event.DistanceKm = 0
	}
	er := models.EventRepo{}
	if _, _, err := er.Create(event, testDetails(), models.SignUp{Legacy: models.LegacySignUp{Texts: options}}); err != nil {
		a.Fatal(err)
	}
	return event
}

func (a *adminTest) attend(event *models.Event, users ...*models.User) {
	a.Helper()
	for _, user := range users {
		if err := (&models.AttendanceRepo{}).Attend(event.ID, user.ID, nil); err != nil {
			a.Fatal(err)
		}
	}
}

func (a *adminTest) request(user *models.User, method, path, contentType, body string) *httptest.ResponseRecorder {
	a.Helper()
	token, err := tokens.Sign(user.ID, user.Email, user.Name)
	if err != nil {
		a.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Auth-Provider", "local")
	req.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	a.r.ServeHTTP(w, req)
	return w
}

func (a *adminTest) send(user *models.User, method, path, body string, want int) string {
	a.Helper()
	w := a.request(user, method, path, "application/json", body)
	if w.Code != want {
		a.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, want)
	}
	return w.Body.String()
}

// actions returns the recorded changes, oldest first, as "action kind ID name: changes".
func (a *adminTest) actions() []string {
	a.Helper()
	var saved []*models.AdminAction
	if err := a.db.Order("id").Find(&saved).Error; err != nil {
		a.Fatal(err)
	}
	actions := []string{}
	for _, action := range saved {
		if action.AdminUserID != a.admin.ID || action.AdminName != "Zoe" || action.AdminEmail != "zoe@example.com" || time.Since(action.CreatedAt).Abs() > time.Minute {
			a.Errorf("unexpected admin or time: %+v", action)
		}
		changes, _ := json.Marshal(action.Changes)
		actions = append(actions, fmt.Sprintf("%s %s %d %s: %s", action.Action, action.TargetKind, action.TargetID, action.TargetName, changes))
	}
	return actions
}

func (a *adminTest) expectActions(want ...string) {
	a.Helper()
	if got := a.actions(); !slices.Equal(got, want) {
		a.Errorf("recorded:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func (a *adminTest) sentTo() []string {
	email.WaitForBackground(context.Background())
	return slices.Sorted(maps.Keys(a.emails))
}

func path(event *models.Event) string { return fmt.Sprintf("/%s/%d", event.Sport, event.ID) }

// form returns what the web app sends for an event, with some fields changed.
func form(event *models.Event, start string, changes map[string]any) string {
	fields := map[string]any{
		"name": event.Name, "description": event.Description, "start_time_local": start, "distance_km": event.DistanceKm,
		"location": event.Location, "options": []string{},
	}
	if event.Sport == models.SportRide {
		fields["ride"] = map[string]any{"ride_type": "road", "avg_speed_kmh": 25}
	}
	if event.Sport == models.SportPadel {
		fields["padel"] = padelForm(nil)
	}
	maps.Copy(fields, changes)
	body, _ := json.Marshal(fields)
	return string(body)
}

// padelForm returns the padel details that the web app sends, with some changed.
func padelForm(changes map[string]any) map[string]any {
	padel := map[string]any{"all_levels": false, "level_min": 3.4, "level_max": 3.9, "duration_minutes": 90.0,
		"court_booked": true, "court_venue": "Club Norte", "court_name": "3", "price_per_player": 6.5, "currency": "EUR"}
	maps.Copy(padel, changes)
	return padel
}

var (
	pastStart   = time.Date(2020, 7, 1, 8, 30, 15, 0, time.UTC) // 09:30 in London, and some seconds
	futureStart = time.Date(2099, 7, 1, 8, 30, 0, 0, time.UTC)
)

const (
	pastClock   = "2020-07-01T09:30"
	futureClock = "2099-07-01T09:30"
)

func TestOrdinaryRoutesRefuseAdmins(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	for _, sport := range models.Sports {
		event := a.event(sport, "Loop", futureStart, ana)
		body := form(event, futureClock, map[string]any{"name": "Changed"})
		a.send(a.admin, http.MethodPut, path(event), body, http.StatusForbidden)
		a.send(a.admin, http.MethodDelete, path(event), "", http.StatusForbidden)
		if sport == models.SportRide {
			a.send(a.admin, http.MethodPut, path(event)+"/gpx", "", http.StatusForbidden)
			a.send(a.admin, http.MethodDelete, path(event)+"/gpx", "", http.StatusForbidden)
		}
		a.send(ana, http.MethodPut, path(event), body, http.StatusOK)

		past := a.event(sport, "Past", pastStart, ana)
		a.send(ana, http.MethodPut, path(past), form(past, pastClock, nil), http.StatusForbidden)
		a.send(ana, http.MethodDelete, path(past), "", http.StatusForbidden)
		a.send(ana, http.MethodDelete, path(event), "", http.StatusOK)
	}
	a.expectActions()
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}
}

func TestAdminEditsRun(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	run := a.event(models.SportRun, "Hills", futureStart, ana, "5 km", "10 km")

	var before, saved models.Event
	a.db.First(&before, run.ID)
	options := map[string]any{"options": []string{"5 km", "", "10 km"}}
	a.send(a.admin, http.MethodPut, "/admin"+path(run), form(run, futureClock, options), http.StatusOK)
	a.expectActions()
	if a.db.First(&saved, run.ID); !saved.UpdatedAt.Equal(before.UpdatedAt) {
		t.Error("saving without changes touched the run")
	}

	body := a.send(a.admin, http.MethodPut, "/admin"+path(run), form(run, "2099-07-02T10:00", map[string]any{
		"name": " Flat ", "all_paces": true, "options": []string{"10 km"}, "location": map[string]any{"lat": 40.4, "long": -3.7},
		"id": 99, "ID": 99, "sport": "ride", "creator_id": a.admin.ID, "ride": map[string]any{"ride_type": "road"},
	}), http.StatusOK)
	var answer models.EventAPIDecorator
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.ID != run.ID || answer.Sport != "run" || answer.CreatorName != "Ana" || answer.Name != "Flat" || answer.Timezone != "Europe/Madrid" {
		t.Errorf("answered %s", body)
	}
	a.db.First(&saved, run.ID)
	if saved.CreatorUserID != ana.ID || saved.Sport != "run" || saved.Name != "Flat" || !saved.StartTime.Equal(time.Date(2099, 7, 2, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("saved %+v", saved)
	}
	a.expectActions(fmt.Sprintf("edit run %d Hills: ", run.ID) + `{"all_paces":{"new":true,"old":false},` +
		`"location":{"new":{"lat":40.4,"long":-3.7},"old":{"lat":51.5,"long":-0.1}},"name":{"new":"Flat","old":"Hills"},` +
		`"options":{"new":[{"id":2,"text":"10 km"}],"old":[{"id":1,"text":"5 km"},{"id":2,"text":"10 km"}]},"start_time":{"new":"2099-07-02T10:00:00+02:00","old":"2099-07-01T09:30:00+01:00"},` +
		`"timezone":{"new":"Europe/Madrid","old":"Europe/London"}}`)
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}

	for want, body := range map[string]string{
		"event name is required":       form(run, futureClock, map[string]any{"name": " "}),
		"start time is required":       form(run, "", nil),
		"start time must be in the":    form(run, "2020-01-01T09:00", nil),
		"invalid start_time_local":     form(run, "tomorrow", nil),
		"location is required":         form(run, futureClock, map[string]any{"location": nil}),
		"cannot unmarshal string into": form(run, futureClock, map[string]any{"distance_km": "far"}),
	} {
		if got := a.send(a.admin, http.MethodPut, "/admin"+path(run), body, http.StatusBadRequest); !strings.Contains(got, want) {
			t.Errorf("got %s, want %q", got, want)
		}
	}
	a.send(a.admin, http.MethodPut, fmt.Sprintf("/admin/ride/%d", run.ID), "", http.StatusNotFound)
	if n := len(a.actions()); n != 1 {
		t.Errorf("%d changes recorded, want 1", n)
	}
}

func TestAdminEditsPastRide(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	ride := a.event(models.SportRide, "Loop", pastStart, ana)
	edit := func(start string, changes map[string]any, want int) string {
		t.Helper()
		return a.send(a.admin, http.MethodPut, "/admin"+path(ride), form(ride, start, changes), want)
	}
	start := func() time.Time {
		t.Helper()
		var saved models.Event
		if err := a.db.First(&saved, ride.ID).Error; err != nil {
			t.Fatal(err)
		}
		return saved.StartTime
	}

	edit(pastClock, nil, http.StatusOK)
	a.expectActions()
	edit(pastClock, map[string]any{"ride": map[string]any{"ride_type": "gravel", "elevation_gain_m": 300}}, http.StatusOK)
	a.expectActions(fmt.Sprintf(`edit ride %d Loop: {"avg_speed_kmh":{"new":0,"old":25},"elevation_gain_m":{"new":300,"old":0},"ride_type":{"new":"gravel","old":"road"}}`, ride.ID))
	if !start().Equal(pastStart) {
		t.Errorf("the start time changed to %v", start())
	}

	for _, moved := range []string{"2020-07-01T09:31", "2020-07-02T09:30"} {
		if got := edit(moved, nil, http.StatusBadRequest); !strings.Contains(got, "start time must be in the future") {
			t.Errorf("%s: %s", moved, got)
		}
	}
	if got := edit(pastClock, map[string]any{"ride": map[string]any{"ride_type": "unicycle"}}, http.StatusBadRequest); !strings.Contains(got, "ride type") {
		t.Errorf("unknown ride type: %s", got)
	}

	// The clock time stays when only the pin moves to another timezone.
	edit(pastClock, map[string]any{"location": map[string]any{"lat": 40.4, "long": -3.7}}, http.StatusOK)
	if want := time.Date(2020, 7, 1, 7, 30, 0, 0, time.UTC); !start().Equal(want) {
		t.Errorf("start = %v, want %v", start(), want)
	}
	edit(futureClock, nil, http.StatusOK)
	if !start().Equal(futureStart) {
		t.Errorf("start = %v, want %v", start(), futureStart)
	}
}

// An hour repeats when the clocks go back, and the form can't tell which one is meant.
func TestAdminEditKeepsRepeatedHour(t *testing.T) {
	a := newAdminTest(t)
	for _, hour := range []int{0, 1} {
		start := time.Date(2020, 10, 25, hour, 30, 0, 0, time.UTC) // both are 01:30 in London
		run := a.event(models.SportRun, "Night run", start, a.admin)
		a.send(a.admin, http.MethodPut, "/admin"+path(run), form(run, "2020-10-25T01:30", nil), http.StatusOK)
	}
	a.expectActions()
}

func (a *adminTest) upload(user *models.User, path string) *httptest.ResponseRecorder {
	a.Helper()
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	part, _ := form.CreateFormFile("gpx", "loop.gpx")
	part.Write([]byte(testGPX))
	form.Close()
	return a.request(user, http.MethodPut, path, form.FormDataContentType(), body.String())
}

func (a *adminTest) routeKey(ride *models.Event) string {
	return (&models.RideDetailsRepo{}).ForEvent(ride.ID).RouteGPXKey
}

// expectFiles waits for files to be deleted, which happens in the background.
func (a *adminTest) expectFiles(want ...string) {
	a.Helper()
	var got []string
	for range 100 {
		a.mu.Lock()
		got = slices.Sorted(maps.Keys(a.files))
		a.mu.Unlock()
		if slices.Equal(got, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	a.Errorf("stored files %v, want %v", got, want)
}

func TestAdminChangesRoute(t *testing.T) {
	a := newAdminTest(t)
	ride := a.event(models.SportRide, "Loop", pastStart, a.user("Ana", "ana@example.com"))
	gpxPath := "/admin" + path(ride) + "/gpx"

	a.send(a.admin, http.MethodDelete, gpxPath, "", http.StatusOK)
	a.expectActions()
	for range 2 {
		if w := a.upload(a.admin, gpxPath); w.Code != http.StatusOK {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
		a.expectFiles(a.routeKey(ride))
	}
	a.send(a.admin, http.MethodPut, "/admin"+path(ride), form(ride, pastClock, nil), http.StatusOK)
	if a.routeKey(ride) == "" {
		t.Error("saving the form removed the route")
	}
	a.send(a.admin, http.MethodDelete, gpxPath, "", http.StatusOK)
	a.expectFiles()
	record := fmt.Sprintf(`edit ride %d Loop: {"gpx_route":"%%s"}`, ride.ID)
	a.expectActions(fmt.Sprintf(record, "added"), fmt.Sprintf(record, "replaced"), fmt.Sprintf(record, "removed"))
}

func TestChangesThatCannotBeRecordedAreNotMade(t *testing.T) {
	a := newAdminTest(t)
	ride := a.event(models.SportRide, "Loop", futureStart, a.user("Ana", "ana@example.com"), "Long")
	if w := a.upload(a.admin, "/admin"+path(ride)+"/gpx"); w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	key := a.routeKey(ride)
	if err := a.db.Exec("ALTER TABLE admin_actions RENAME TO gone").Error; err != nil {
		t.Fatal(err)
	}

	a.send(a.admin, http.MethodPut, "/admin"+path(ride), form(ride, futureClock, map[string]any{"name": "Changed", "ride": map[string]any{"ride_type": "mtb"}}), http.StatusInternalServerError)
	a.send(a.admin, http.MethodDelete, "/admin"+path(ride), "", http.StatusInternalServerError)
	a.send(a.admin, http.MethodDelete, "/admin"+path(ride)+"/gpx", "", http.StatusInternalServerError)
	if w := a.upload(a.admin, "/admin"+path(ride)+"/gpx"); w.Code != http.StatusInternalServerError {
		t.Errorf("upload: got %d %s", w.Code, w.Body)
	}

	er := models.EventRepo{}
	saved, err := er.FindByID(fmt.Sprint(ride.ID))
	if err != nil || saved.Name != "Loop" || len(a.options(ride)) != 1 {
		t.Errorf("the ride changed: %+v, %v", saved, err)
	}
	if details := (&models.RideDetailsRepo{}).ForEvent(ride.ID); details.RideType != "road" || details.RouteGPXKey != key || details.RoutePolyline == nil {
		t.Errorf("the details changed: %+v", details)
	}
	a.expectFiles(key)
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}
}

func TestAdminDeletesUpcomingEvent(t *testing.T) {
	for _, sport := range models.Sports {
		t.Run(sport, func(t *testing.T) {
			a := newAdminTest(t)
			ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
			event := a.event(sport, "Café\r\nBcc: x@example.com", futureStart, ana)
			gone, attendingElsewhere := a.user("Gone", "gone@example.com"), a.user("Di", "di@example.com")
			a.attend(event, bo, a.user("Ana too", "Ana@Example.com"), gone, a.user("Nobody", ""), a.user("Cy", "cy@example.com"), a.admin)
			a.attend(a.event(sport, "Other", futureStart, attendingElsewhere), attendingElsewhere)
			if err := a.db.Delete(gone).Error; err != nil {
				t.Fatal(err)
			}
			a.refused = "bo@example.com"

			if got := a.send(a.admin, http.MethodDelete, "/admin"+path(event), "", http.StatusOK); got != `{"emails":4,"success":true}` {
				t.Errorf("answered %s", got)
			}
			if got, want := a.sentTo(), []string{"ana@example.com", "cy@example.com", "zoe@example.com"}; !slices.Equal(got, want) {
				t.Errorf("emailed %v, want %v", got, want)
			}
			if want := 3 + 3; a.attempts != want { // the refused one is tried again twice
				t.Errorf("%d attempts, want %d", a.attempts, want)
			}
			message := a.emails["ana@example.com"]
			place := "the start"
			if sport == models.SportPadel {
				place = "the court"
			}
			for _, want := range []string{
				"To: ana@example.com\n", "\n\nHi Ana,\n\nThe " + models.EventNoun(sport) + " \"Café", "on Wednesday 1 July 2099 at 09:30 BST has been cancelled",
				"Wivvus has removed it", "Please don't go to " + place + ". The organiser and everyone who had joined are being sent this email.",
			} {
				if !strings.Contains(message, want) {
					t.Errorf("no %q in %s", want, message)
				}
			}
			for _, other := range []string{"\nBcc:", "cy@", "zoe@", "bo@"} {
				headers, _, _ := strings.Cut(message, "\n\n")
				if strings.Contains(headers, other) || (other != "\nBcc:" && strings.Contains(message, other)) {
					t.Errorf("the email to Ana has %q: %s", other, message)
				}
			}
			if want := fmt.Sprintf("failed to email user %d that %s %d was cancelled: 451 <[recipient]> try again later", bo.ID, sport, event.ID); !strings.Contains(a.logs.String(), want) || strings.Contains(a.logs.String(), "@") {
				t.Errorf("logged %q, want %q", a.logs, want)
			}

			a.send(a.admin, http.MethodGet, path(event), "", http.StatusNotFound)
			if got := a.send(a.admin, http.MethodDelete, "/admin"+path(event), "", http.StatusNotFound); got != `{"error":"event not found"}` {
				t.Errorf("deleting again: %s", got)
			}
			actions := a.actions()
			if len(actions) != 1 || !strings.HasPrefix(actions[0], fmt.Sprintf("delete %s %d Café", sport, event.ID)) || !strings.HasSuffix(actions[0], ": {}") {
				t.Errorf("recorded %q", actions)
			}
		})
	}
}

func TestAdminDeletesPastRide(t *testing.T) {
	a := newAdminTest(t)
	ride := a.event(models.SportRide, "Loop", time.Now().Add(-time.Minute), a.user("Ana", "ana@example.com"))
	if w := a.upload(a.admin, "/admin"+path(ride)+"/gpx"); w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	a.expectFiles(a.routeKey(ride))
	if got := a.send(a.admin, http.MethodDelete, "/admin"+path(ride), "", http.StatusOK); got != `{"emails":0,"success":true}` {
		t.Errorf("answered %s", got)
	}
	a.expectFiles()
	if sent := a.sentTo(); len(sent) > 0 || a.attempts > 0 {
		t.Errorf("emailed %v", sent)
	}
	if actions := a.actions(); len(actions) != 2 || actions[1] != fmt.Sprintf(`delete ride %d Loop: {"gpx_route":"removed"}`, ride.ID) {
		t.Errorf("recorded %q", actions)
	}
}

func TestSimultaneousDeletions(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	run := a.event(models.SportRun, "Hills", futureStart, ana)
	runners := []*models.User{}
	for i := range 10 {
		runners = append(runners, a.user("Runner", fmt.Sprintf("runner%d@example.com", i)))
	}

	var wg sync.WaitGroup
	statuses, joined := make(chan int, 10), make(chan string, len(runners))
	for range cap(statuses) {
		wg.Go(func() { statuses <- a.request(a.admin, http.MethodDelete, "/admin"+path(run), "", "").Code })
	}
	for _, runner := range runners {
		wg.Go(func() {
			err := (&models.AttendanceRepo{}).Attend(run.ID, runner.ID, nil)
			if err == nil {
				joined <- runner.Email
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("joining failed: %v", err)
			}
		})
	}
	wg.Wait()
	close(statuses)
	close(joined)

	deleted := 0
	for status := range statuses {
		if status == http.StatusOK {
			deleted++
		} else if status != http.StatusNotFound {
			t.Errorf("status = %d, want 200 or 404", status)
		}
	}
	want := []string{"ana@example.com"}
	for address := range joined {
		want = append(want, address)
	}
	slices.Sort(want)
	if sent := a.sentTo(); deleted != 1 || !slices.Equal(sent, want) || a.attempts != len(want) {
		t.Errorf("deleted %d times and emailed %v in %d attempts, want 1 and %v", deleted, sent, a.attempts, want)
	}
	if n := len(a.actions()); n != 1 {
		t.Errorf("%d deletions recorded, want 1", n)
	}
}

type adminPage struct {
	Events []struct {
		Name          string
		Start         string `json:"start_time"`
		CreatorName   string `json:"creator_name"`
		AttendeeCount int    `json:"attendee_count"`
		RatingCount   int    `json:"rating_count"`
		HasRoute      bool   `json:"has_route"`
	}
	Total   int
	Page    int
	PerPage int `json:"per_page"`
}

func (a *adminTest) list(query string) (names []string, page adminPage) {
	a.Helper()
	body := a.send(a.admin, http.MethodGet, "/admin/events?"+query, "", http.StatusOK)
	if strings.Contains(body, "@") {
		a.Errorf("the list has an email address: %s", body)
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil || page.Events == nil {
		a.Fatalf("%v in %s", err, body)
	}
	names = []string{}
	for _, event := range page.Events {
		names = append(names, event.Name)
	}
	return names, page
}

func TestAdminList(t *testing.T) {
	a := newAdminTest(t)
	ana, bo := a.user("Ana O'Neil", "ana@example.com"), a.user("Bo_Ångström 100%", "bo@example.com")
	a.event(models.SportRun, `50% off\now`, futureStart, ana)
	a.event(models.SportRun, "Café_run", pastStart, ana)
	ride := a.event(models.SportRide, "Caf\u00c9 ride", futureStart.AddDate(0, 0, 1), bo)
	a.event(models.SportRun, "Deleted", futureStart, ana)
	a.db.Delete(&models.Event{}, "name = 'Deleted'")
	orphan := a.user("Hidden", "hidden@example.com")
	a.event(models.SportRun, "Orphan", pastStart.AddDate(-1, 0, 0), orphan)
	a.db.Delete(orphan)
	a.attend(ride, ana)
	a.db.Create(&models.Rating{EventID: ride.ID, UserID: ana.ID, Score: 5})
	if w := a.upload(a.admin, "/admin"+path(ride)+"/gpx"); w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}

	all := []string{"CafÉ ride", `50% off\now`, "Café_run", "Orphan"}
	for query, want := range map[string][]string{
		"":                     all,
		"q=+&sport=all":        all,
		"sport=run":            all[1:],
		"sport=ride":           all[:1],
		"q=caf%C3%A9":          {"CafÉ ride", "Café_run"},
		"q=ANA+o'neil":         {`50% off\now`, "Café_run"},
		"q=%C3%A5NGSTR%C3%96M": {"CafÉ ride"},
		"q=ana&sport=ride":     {},
		"q=%25":                {"CafÉ ride", `50% off\now`},
		"q=0%25":               {"CafÉ ride", `50% off\now`},
		"q=_":                  {"CafÉ ride", "Café_run"},
		"q=c_f":                {},
		"q=%5C":                {`50% off\now`},
		"q=%5Cn":               {`50% off\now`},
		"q=%5C%25":             {},
		"q=hidden":             {},
		"q=example.com":        {},
		"q='+OR+1=1--":         {},
		"date_from=2099-07-02": {"CafÉ ride"},
		"date_to=2019-07-01":   {"Orphan"},
		"date_to=0000-01-01":   {},
		"date_to=9999-12-31":   all,
		"date_from=2020-07-01&date_to=2020-07-01&q=caf%C3%A9": {"Café_run"},
	} {
		if got, page := a.list(query); !slices.Equal(got, want) || page.Total != len(want) {
			t.Errorf("%s: got %q of %d, want %q", query, got, page.Total, want)
		}
	}

	_, page := a.list("sport=ride")
	event := page.Events[0]
	if event.Start != "2099-07-02T09:30:00+01:00" || event.CreatorName != "Bo_Ångström 100%" || event.AttendeeCount != 2 || event.RatingCount != 1 || !event.HasRoute {
		t.Errorf("unexpected event: %+v", event)
	}
	if _, page := a.list("q=orphan"); page.Events[0].CreatorName != "" || page.Events[0].HasRoute {
		t.Errorf("unexpected event: %+v", page.Events[0])
	}

	for _, query := range []string{
		"sport=swim", "date_from=today", "date_to=2026-02-30", "page=0", "page=-1", "page=x", "page=99999999999", "per_page=0", "per_page=101",
		"q=%00", "q=%FF", "q=a;b", "q=%zz", "q=" + strings.Repeat("a", 101),
	} {
		a.send(a.admin, http.MethodGet, "/admin/events?"+query, "", http.StatusBadRequest)
	}
}

func TestAdminListUsesLocalDates(t *testing.T) {
	a := newAdminTest(t)
	add := func(name, zone, start string) {
		t.Helper()
		parsed, err := time.Parse(time.RFC3339, start)
		if err != nil {
			t.Fatal(err)
		}
		event := a.event(models.SportRun, name, parsed, a.admin)
		if err := a.db.Model(event).Update("timezone", zone).Error; err != nil {
			t.Fatal(err)
		}
	}
	add("Auckland, late", "Pacific/Auckland", "2026-05-03T11:59:59Z")
	add("Auckland, next day", "Pacific/Auckland", "2026-05-03T12:00:00Z")
	add("Los Angeles, day before", "America/Los_Angeles", "2026-05-03T06:59:59Z")
	add("Los Angeles, midnight", "America/Los_Angeles", "2026-05-03T07:00:00Z")
	add("unknown timezone", "Not/Known", "2026-05-03T23:59:59Z")
	add("no timezone", "", "2026-05-03T00:00:00Z")
	// The clocks go from 23:59 to 01:00 here.
	add("Santiago, before the change", "America/Santiago", "2026-09-06T03:59:59Z")
	add("Santiago, after the change", "America/Santiago", "2026-09-06T04:00:00Z")

	for date, want := range map[string][]string{
		"2026-05-02": {"Los Angeles, day before"},
		"2026-05-03": {"unknown timezone", "Auckland, late", "Los Angeles, midnight", "no timezone"},
		"2026-05-04": {"Auckland, next day"},
		"2026-09-05": {"Santiago, before the change"},
		"2026-09-06": {"Santiago, after the change"},
	} {
		if got, _ := a.list(url.Values{"date_from": {date}, "date_to": {date}}.Encode()); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", date, got, want)
		}
	}
}

func TestAdminListPagesAreStable(t *testing.T) {
	a := newAdminTest(t)
	want := []string{}
	for i := range 30 {
		name := fmt.Sprintf("run %d", i)
		a.event(models.SportRun, name, futureStart, a.admin)
		want = append(want, name)
	}
	// Updated rows move to another place in the table.
	a.db.Exec("UPDATE events SET description = 'x' WHERE id % 3 = 0")

	got := []string{}
	for number := 1; number <= 5; number++ {
		names, page := a.list(fmt.Sprintf("page=%d&per_page=7", number))
		if page.Total != 30 || page.Page != number || page.PerPage != 7 {
			t.Errorf("page %d: %+v", number, page)
		}
		got = append(got, names...)
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if names, page := a.list(""); len(names) != 25 || page.PerPage != 25 {
		t.Errorf("%d events on a page of %d", len(names), page.PerPage)
	}
	if names, page := a.list("page=3"); len(names) != 0 || page.Total != 30 {
		t.Errorf("after the last page: %q of %d", names, page.Total)
	}
}
