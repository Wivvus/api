package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/app/auth"
	"github.com/Wivvus/api/internal/middleware"
	"github.com/Wivvus/api/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func userPath(user *models.User) string { return fmt.Sprintf("/admin/user/%d", user.ID) }

type usersPage struct {
	Users []struct {
		ID     uint
		Name   string
		Email  string
		Logins []string
		Joined time.Time `json:"joined_at"`
	}
	Total   int
	Page    int
	PerPage int `json:"per_page"`
}

func (a *adminTest) searchUsers(query, search string) (names []string, page usersPage) {
	a.Helper()
	body, _ := json.Marshal(map[string]string{"q": search})
	answer := a.send(a.admin, http.MethodPost, "/admin/users/search"+query, string(body), http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &page); err != nil || page.Users == nil {
		a.Fatalf("%v in %s", err, answer)
	}
	names = []string{}
	for _, user := range page.Users {
		names = append(names, user.Name)
	}
	return names, page
}

func TestAdminSearchesUsers(t *testing.T) {
	a := newAdminTest(t)
	joined := time.Date(2026, 5, 3, 9, 0, 0, 0, time.UTC)
	for i, user := range []*models.User{
		{Name: "Ana O'Neil", Email: "ana_1@example.com", Provider: "local", PasswordHash: "secret-hash"},
		{Name: "Bo Ångström 100%", Email: "bo@example.org", Provider: "google", OauthID: "secret-google-id"},
		{Name: `Cy\`, Email: "cy+runs@example.com", Provider: "google", OauthID: "secret-google-id-2", PasswordHash: "secret-hash"},
		{Name: "Di", Email: "di@example.com", Provider: "local"},
		{Name: "Gone", Email: "gone@example.com"},
	} {
		user.CreatedAt = joined.AddDate(0, 0, i)
		if err := a.db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	a.db.Delete(&models.User{}, "name = 'Gone'")

	all := []string{"Zoe", "Di", `Cy\`, "Bo Ångström 100%", "Ana O'Neil"}
	for search, want := range map[string][]string{
		"":                  all,
		"  ":                all,
		"ana o'NEIL":        {"Ana O'Neil"},
		"åNGSTRÖM":          {"Bo Ångström 100%"},
		"CY+runs@Example":   {`Cy\`},
		" bo@example.org ":  {"Bo Ångström 100%"},
		"example.org":       {"Bo Ångström 100%"},
		"%":                 {"Bo Ångström 100%"},
		"_":                 {"Ana O'Neil"},
		"a_a":               {},
		`\`:                 {`Cy\`},
		`\%`:                {},
		"gone":              {},
		"secret":            {},
		"' OR 1=1--":        {},
		"ana_1@example.com": {"Ana O'Neil"},
	} {
		if got, page := a.searchUsers("", search); !slices.Equal(got, want) || page.Total != len(want) {
			t.Errorf("%q: got %q of %d, want %q", search, got, page.Total, want)
		}
	}

	_, page := a.searchUsers("", "")
	for i, want := range [][]string{{}, {}, {"password", "google"}, {"google"}, {"password"}} {
		if user := page.Users[i]; user.Logins == nil || !slices.Equal(user.Logins, want) {
			t.Errorf("%s logs in with %q, want %q", user.Name, user.Logins, want)
		}
	}
	if ana := page.Users[4]; ana.Email != "ana_1@example.com" || !ana.Joined.Equal(joined) {
		t.Errorf("unexpected user: %+v", ana)
	}

	for _, answer := range []string{
		a.send(a.admin, http.MethodPost, "/admin/users/search", "{}", http.StatusOK),
		a.send(a.admin, http.MethodGet, fmt.Sprintf("/admin/user/%d", page.Users[2].ID), "", http.StatusOK),
		a.send(a.admin, http.MethodPut, fmt.Sprintf("/admin/user/%d", page.Users[2].ID), `{"name":"Cyd"}`, http.StatusOK),
	} {
		if lower := strings.ToLower(answer); strings.Contains(lower, "secret") || strings.Contains(lower, "hash") || strings.Contains(lower, "oauth") {
			t.Errorf("too much in %s", answer)
		}
	}

	for _, body := range []string{"", "[]", `{"q":7}`, `{"q":"a\u0000"}`, `{"q":"` + strings.Repeat("a", 101) + `"}`} {
		a.send(a.admin, http.MethodPost, "/admin/users/search", body, http.StatusBadRequest)
	}
	for _, query := range []string{"page=0", "page=x", "per_page=0", "per_page=101", "page=%zz"} {
		a.send(a.admin, http.MethodPost, "/admin/users/search?"+query, "{}", http.StatusBadRequest)
	}
}

func TestAdminUserPagesAreStable(t *testing.T) {
	a := newAdminTest(t)
	want := []string{}
	joined := time.Date(2020, 5, 3, 9, 0, 0, 0, time.UTC)
	for i := range 30 {
		user := &models.User{Model: gorm.Model{CreatedAt: joined}, Name: fmt.Sprintf("user %d", i)}
		if err := a.db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
		want = append(want, user.Name)
	}
	// Updated rows move to another place in the table.
	a.db.Exec("UPDATE users SET avatar_url = 'x' WHERE id % 3 = 0")

	got := []string{}
	for number := 1; number <= 5; number++ {
		names, page := a.searchUsers(fmt.Sprintf("?page=%d&per_page=7", number), "user ")
		if page.Total != 30 || page.Page != number || page.PerPage != 7 {
			t.Errorf("page %d: %+v", number, page)
		}
		got = append(got, names...)
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if names, page := a.searchUsers("", ""); len(names) != 25 || names[0] != "Zoe" || page.Total != 31 {
		t.Errorf("%d users of %d, with %q first", len(names), page.Total, names[0])
	}
}

// The API logs the address of each request.
func TestEmailAddressesAreNotLogged(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	bo := a.user("Bo", "bo@example.com")
	a.attend(a.event(models.SportRun, "Hills", futureStart, ana), bo)
	a.refused = "bo@example.com"
	access := &bytes.Buffer{}
	a.r = gin.New()
	a.r.Use(gin.LoggerWithWriter(access))
	ConfigureAdminRouter(a.r.Group("/admin", middleware.AuthRequired(), middleware.AdminRequired()))

	if names, _ := a.searchUsers("?page=1", "ana@example.com"); !slices.Equal(names, []string{"Ana"}) {
		t.Errorf("found %q", names)
	}
	a.send(a.admin, http.MethodGet, userPath(ana), "", http.StatusOK)
	a.send(a.admin, http.MethodPut, userPath(ana), `{"name":"Anna"}`, http.StatusOK)
	a.send(a.admin, http.MethodDelete, userPath(ana), "", http.StatusOK)
	a.sentTo()
	if !strings.Contains(access.String(), `"/admin/users/search?page=1"`) || strings.Contains(access.String(), "example.com") {
		t.Errorf("access log: %s", access)
	}
	if want := fmt.Sprintf("failed to email user %d", bo.ID); !strings.Contains(a.logs.String(), want) || strings.Contains(a.logs.String(), "example.com") {
		t.Errorf("log: %s", a.logs)
	}
}

func TestAdminOpensUser(t *testing.T) {
	a := newAdminTest(t)
	ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
	hills := a.event(models.SportRun, "Hills", futureStart, ana)
	loop := a.event(models.SportRide, "Loop", pastStart, ana)
	theirs := a.event(models.SportRun, "Theirs", pastStart, bo)
	a.attend(hills, bo, cy)
	a.attend(loop, bo)
	a.attend(theirs, ana)
	a.attend(a.event(models.SportRide, "Upcoming", futureStart, bo), ana, cy)
	for _, organiser := range []*models.User{ana, bo} {
		deleted := a.event(models.SportRun, "Deleted", futureStart, organiser)
		a.attend(deleted, ana, bo)
		a.db.Delete(deleted)
	}
	a.db.Create(&models.Rating{EventID: theirs.ID, UserID: ana.ID, Score: 5})
	a.db.Create(&models.Rating{EventID: loop.ID, UserID: bo.ID, Score: 5})

	var details struct {
		models.AdminUserAPI
		models.AdminUserCounts
		OwnAccount bool `json:"own_account"`
	}
	answer := a.send(a.admin, http.MethodGet, userPath(ana), "", http.StatusOK)
	if err := json.Unmarshal([]byte(answer), &details); err != nil {
		t.Fatal(err)
	}
	want := models.AdminUserCounts{Organising: 2, OrganisingUpcoming: 1, OrganisingAttendees: 3, Attending: 2, RatingsGiven: 1}
	if details.AdminUserCounts != want || details.ID != ana.ID || details.Name != "Ana" || details.Email != "ana@example.com" || details.OwnAccount {
		t.Errorf("answered %s", answer)
	}
	if answer := a.send(a.admin, http.MethodGet, userPath(a.admin), "", http.StatusOK); !strings.Contains(answer, `"own_account":true`) {
		t.Errorf("own account: %s", answer)
	}

	for query, want := range map[string][]string{
		fmt.Sprintf("organiser=%d", ana.ID):                    {"Hills", "Loop"},
		fmt.Sprintf("attendee=%d", ana.ID):                     {"Upcoming", "Theirs"},
		fmt.Sprintf("attendee=%d&page=2&per_page=1", ana.ID):   {"Theirs"},
		fmt.Sprintf("organiser=%d&attendee=%d", ana.ID, cy.ID): {"Hills"},
		"organiser=9999": {},
	} {
		if got, _ := a.list(query); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"organiser=0", "attendee=ana", "organiser=-1", "attendee=99999999999999999999"} {
		a.send(a.admin, http.MethodGet, "/admin/events?"+query, "", http.StatusBadRequest)
	}

	for _, id := range []string{"9999", "abc", "0", "1%20OR%201=1", "99999999999999999999"} {
		for method, body := range map[string]string{http.MethodGet: "", http.MethodPut: `{"name":"Ana"}`, http.MethodDelete: ""} {
			if got := a.send(a.admin, method, "/admin/user/"+id, body, http.StatusNotFound); got != `{"error":"user not found"}` {
				t.Errorf("%s %s: %s", method, id, got)
			}
		}
	}
	a.expectActions()
}

func TestAdminRenamesUser(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	rename := func(name string, want int) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"name": name, "id": a.admin.ID, "email": "x@example.com"})
		return a.send(a.admin, http.MethodPut, userPath(ana), string(body), want)
	}
	saved := func() (user models.User) {
		t.Helper()
		if err := a.db.First(&user, ana.ID).Error; err != nil {
			t.Fatal(err)
		}
		return user
	}

	before := saved()
	rename(" Ana ", http.StatusOK)
	a.expectActions()
	if !saved().UpdatedAt.Equal(before.UpdatedAt) {
		t.Error("saving without changes touched the user")
	}
	for name, want := range map[string]string{
		" ": "name is required", "123": "at least one letter", "<Ana>": "name can't contain", "www.example.com": "web address",
		"A\nna": "line breaks", strings.Repeat("a", 101): "100 characters",
	} {
		if got := rename(name, http.StatusBadRequest); !strings.Contains(got, want) {
			t.Errorf("%q: got %s, want %q", name, got, want)
		}
	}
	a.send(a.admin, http.MethodPut, userPath(ana), "", http.StatusBadRequest)
	if saved().Name != "Ana" {
		t.Errorf("the name is %q", saved().Name)
	}

	if got := rename(" Anna ", http.StatusOK); !strings.Contains(got, `"name":"Anna"`) {
		t.Errorf("answered %s", got)
	}
	if user := saved(); user.Name != "Anna" || user.Email != "ana@example.com" || !user.EmailVerified {
		t.Errorf("saved %+v", user)
	}
	a.expectActions(fmt.Sprintf(`edit user %d Ana: {"name":{"new":"Anna","old":"Ana"}}`, ana.ID))
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}
}

func TestAdminDeletesUser(t *testing.T) {
	a := newAdminTest(t)
	// Shares an address with the user, and is found first.
	shared := a.user("Ana's other account", "ANA@example.com")
	ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
	hills := a.event(models.SportRun, "Hills", futureStart, ana)
	loop := a.event(models.SportRide, "Loop", futureStart, ana)
	past := a.event(models.SportRide, "Past", time.Now().Add(-time.Minute), ana)
	alone := a.event(models.SportRun, "Alone", futureStart, ana) // without anyone attending
	if err := (&models.AttendanceRepo{}).Drop(alone.ID, ana.ID); err != nil {
		t.Fatal(err)
	}
	theirs := a.event(models.SportRun, "Theirs", pastStart, bo)
	a.attend(hills, bo, cy, a.user("Bo too", "BO@example.com"), a.user("Nobody", ""))
	a.attend(loop, bo, shared)
	a.attend(past, a.user("Di", "di@example.com"))
	a.attend(theirs, ana, cy)
	a.db.Create(&models.Rating{EventID: theirs.ID, UserID: ana.ID, Score: 4, Comment: "Nice"})
	for _, ride := range []*models.Event{loop, past} {
		if w := a.upload(a.admin, "/admin"+path(ride)+"/gpx"); w.Code != http.StatusOK {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	recorded := a.actions()

	if got := a.send(a.admin, http.MethodDelete, userPath(ana), "", http.StatusOK); got != `{"emails":6,"success":true}` {
		t.Errorf("answered %s", got)
	}
	if got, want := a.sentTo(), []string{"ANA@example.com", "ana@example.com", "bo@example.com", "cy@example.com"}; !slices.Equal(got, want) || a.attempts != 6 {
		t.Errorf("emailed %v in %d attempts, want %v in 6", got, a.attempts, want)
	}
	for address, names := range map[string][]string{
		"ana@example.com": {"Hills", "Alone"}, "ANA@example.com": {"Loop"}, "bo@example.com": {"Hills", "Loop"}, "cy@example.com": {"Hills"},
	} {
		if n := strings.Count(a.emails[address], "Subject:"); n != len(names) {
			t.Errorf("%d emails to %s, want %d", n, address, len(names))
		}
		for _, name := range names {
			if !strings.Contains(a.emails[address], "Subject: Cancelled: "+name) {
				t.Errorf("no email to %s about %s", address, name)
			}
		}
	}
	if message := a.emails["cy@example.com"]; !strings.Contains(message, "The organiser and everyone who had joined are being sent this email.") ||
		strings.Contains(message, "Ana") || strings.Contains(message, "bo@") {
		t.Errorf("unexpected email: %s", message)
	}
	a.expectFiles()

	a.expectActions(append(recorded, fmt.Sprintf(`delete user %d Ana: {"events":[{"id":%d,"name":"Hills","sport":"run"},{"id":%d,"name":"Loop","sport":"ride"},`+
		`{"id":%d,"name":"Past","sport":"ride"},{"id":%d,"name":"Alone","sport":"run"}]}`, ana.ID, hills.ID, loop.ID, past.ID, alone.ID))...)
	for _, event := range []*models.Event{hills, loop, past, alone} {
		a.send(bo, http.MethodGet, path(event), "", http.StatusNotFound)
	}
	if ar := (&models.AttendanceRepo{}); ar.CountForEvent(theirs.ID) != 2 || ar.IsAttending(theirs.ID, ana.ID) {
		t.Error("the user still attends an event")
	}
	// The panel says that these stay.
	if ratings := (&models.RatingRepo{}).ForEvent(theirs.ID); len(ratings) != 1 || ratings[0].UserName != "Ana" || ratings[0].Comment != "Nice" {
		t.Errorf("ratings: %+v", ratings)
	}

	a.send(ana, http.MethodPost, path(theirs)+"/attend", "", http.StatusUnauthorized)
	a.send(a.admin, http.MethodGet, userPath(ana), "", http.StatusNotFound)
	a.send(a.admin, http.MethodDelete, userPath(ana), "", http.StatusNotFound)
	if _, page := a.searchUsers("", "ana@example.com"); page.Total != 1 || page.Users[0].ID != shared.ID {
		t.Errorf("found %+v", page)
	}
}

func TestAdminDeletesUserWithoutEvents(t *testing.T) {
	a := newAdminTest(t)
	otherAdmin := a.user("Yan", "yan@example.com")
	t.Setenv("ADMIN_EMAILS", "zoe@example.com, yan@example.com")
	if got := a.send(a.admin, http.MethodDelete, userPath(otherAdmin), "", http.StatusOK); got != `{"emails":0,"success":true}` {
		t.Errorf("answered %s", got)
	}
	a.expectActions(fmt.Sprintf("delete user %d Yan: {}", otherAdmin.ID))
}

func TestAdminDeletesUserWithoutEmailAddress(t *testing.T) {
	a := newAdminTest(t)
	user := a.user("Nobody", "")
	a.event(models.SportRun, "Hills", futureStart, user)
	if got := a.send(a.admin, http.MethodDelete, userPath(user), "", http.StatusOK); got != `{"emails":0,"success":true}` {
		t.Errorf("answered %s", got)
	}
	if a.sentTo(); a.attempts != 0 {
		t.Errorf("%d emails", a.attempts)
	}
}

func TestDeletingYourOwnAccountEmailsNobody(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	a.attend(a.event(models.SportRun, "Hills", futureStart, ana), a.user("Bo", "bo@example.com"))
	auth.ConfigureRouter(a.r)
	a.send(ana, http.MethodDelete, "/user", "", http.StatusOK)
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}
	a.expectActions()
}

func TestAdminCannotDeleteOwnAccount(t *testing.T) {
	a := newAdminTest(t)
	event := a.event(models.SportRun, "Hills", futureStart, a.admin)
	a.attend(event, a.user("Bo", "bo@example.com"))
	for _, id := range []string{"%d", "0%d", "000%d"} {
		got := a.send(a.admin, http.MethodDelete, "/admin/user/"+fmt.Sprintf(id, a.admin.ID), "", http.StatusConflict)
		if want := `{"error":"you can't delete your own account here"}`; got != want {
			t.Errorf("answered %s, want %s", got, want)
		}
	}
	a.send(a.admin, http.MethodGet, path(event), "", http.StatusOK)
	a.expectActions()
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}
}

func TestUserChangesThatCannotBeRecordedAreNotMade(t *testing.T) {
	a := newAdminTest(t)
	ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
	ride, theirs := a.event(models.SportRide, "Loop", futureStart, ana), a.event(models.SportRun, "Theirs", futureStart, bo)
	a.attend(ride, bo)
	a.attend(theirs, ana)
	if w := a.upload(ana, path(ride)+"/gpx"); w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	key := a.routeKey(ride)
	if err := a.db.Exec("ALTER TABLE admin_actions RENAME TO gone").Error; err != nil {
		t.Fatal(err)
	}

	a.send(a.admin, http.MethodPut, userPath(ana), `{"name":"Anna"}`, http.StatusInternalServerError)
	a.send(a.admin, http.MethodDelete, userPath(ana), "", http.StatusInternalServerError)

	if user, err := (&models.UserRepo{}).Lookup(fmt.Sprint(ana.ID)); err != nil || user.Name != "Ana" {
		t.Errorf("the user changed: %+v, %v", user, err)
	}
	a.send(ana, http.MethodGet, path(ride), "", http.StatusOK)
	if !(&models.AttendanceRepo{}).IsAttending(theirs.ID, ana.ID) || a.routeKey(ride) != key {
		t.Error("the attendance or route changed")
	}
	a.expectFiles(key)
	if sent := a.sentTo(); len(sent) > 0 {
		t.Errorf("emailed %v", sent)
	}
}

func TestSimultaneousUserDeletions(t *testing.T) {
	for range 5 {
		t.Run("", testSimultaneousUserDeletions)
	}
}

func testSimultaneousUserDeletions(t *testing.T) {
	a := newAdminTest(t)
	ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
	hills := a.event(models.SportRun, "Hills", futureStart, ana, "5 km", "10 km")
	loop := a.event(models.SportRide, "Loop", futureStart, ana)
	theirs := a.event(models.SportRun, "Theirs", futureStart, bo, "5 km", "10 km")
	a.attend(theirs, ana)

	var wg sync.WaitGroup
	var mu sync.Mutex
	statuses, want, created := map[int]int{}, map[string]int{}, []*models.Event{}
	for range 6 {
		wg.Go(func() {
			code := a.request(a.admin, http.MethodDelete, userPath(ana), "", "").Code
			mu.Lock()
			defer mu.Unlock()
			statuses[code]++
		})
	}
	// Others join the user's events.
	for i := range 10 {
		runner := a.user("Runner", fmt.Sprintf("runner%d@example.com", i))
		for _, event := range []*models.Event{hills, loop} {
			wg.Go(func() {
				err := (&models.AttendanceRepo{}).Attend(event.ID, runner.ID, nil)
				if err == nil {
					mu.Lock()
					defer mu.Unlock()
					want[runner.Email]++
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Errorf("joining failed: %v", err)
				}
			})
		}
	}
	// The user creates and joins events, and both organisers change their options.
	for i := range 10 {
		wg.Go(func() {
			event := &models.Event{Sport: models.SportRun, Name: fmt.Sprintf("New %d", i), StartTime: futureStart, CreatorUserID: ana.ID}
			_, err := (&models.EventRepo{}).Create(event, nil, nil)
			if err == nil {
				mu.Lock()
				defer mu.Unlock()
				created = append(created, event)
			} else if !errors.Is(err, models.ErrUserDeleted) {
				t.Errorf("creating failed: %v", err)
			}
		})
		wg.Go(func() {
			err := (&models.AttendanceRepo{}).Attend(theirs.ID, ana.ID, nil)
			if err != nil && !errors.Is(err, models.ErrUserDeleted) {
				t.Errorf("the user joining failed: %v", err)
			}
		})
		for organiser, event := range map[*models.User]*models.Event{ana: hills, bo: theirs} {
			wg.Go(func() {
				options := map[string]any{"options": []string{fmt.Sprintf("%d km", i)}}
				w := a.request(organiser, http.MethodPut, path(event), "application/json", form(event, futureClock, options))
				if w.Code != http.StatusOK && (organiser == bo || (w.Code != http.StatusNotFound && w.Code != http.StatusUnauthorized)) {
					t.Errorf("editing %s: got %d %s", event.Name, w.Code, w.Body)
				}
			})
		}
	}
	wg.Wait()

	if !maps.Equal(statuses, map[int]int{http.StatusOK: 1, http.StatusNotFound: 5}) {
		t.Errorf("statuses %v, want 200 once and 404 otherwise", statuses)
	}
	want[ana.Email] = 2 + len(created)
	a.sentTo()
	got := map[string]int{}
	for address, messages := range a.emails {
		got[address] = strings.Count(messages, "Subject:")
	}
	if !maps.Equal(got, want) {
		t.Errorf("emailed %v, want %v", got, want)
	}
	var left int64
	a.db.Model(&models.Event{}).Where("creator_user_id = ?", ana.ID).Count(&left)
	if left != 0 {
		t.Errorf("%d events of the deleted user are left", left)
	}
	if (&models.AttendanceRepo{}).IsAttending(theirs.ID, ana.ID) {
		t.Error("the deleted user attends an event")
	}
	actions := a.actions()
	if len(actions) != 1 {
		t.Fatalf("recorded %q, want one deletion", actions)
	}
	for _, event := range created {
		if !strings.Contains(actions[0], fmt.Sprintf(`"id":%d,`, event.ID)) {
			t.Errorf("event %d isn't in the record", event.ID)
		}
	}
}

// Deleting a user, their event and their own account at once doesn't email anyone twice.
func TestUserAndEventDeletedAtOnce(t *testing.T) {
	a := newAdminTest(t)
	for i := range 20 {
		ana := a.user("Ana", fmt.Sprintf("ana%d@example.com", i))
		bo := a.user("Bo", fmt.Sprintf("bo%d@example.com", i))
		hills, loop := a.event(models.SportRun, "Hills", futureStart, ana), a.event(models.SportRide, "Loop", futureStart, ana)
		a.attend(hills, bo)
		a.attend(loop, bo)
		requests := []string{userPath(ana), "/admin" + path(hills), "/admin" + path(loop)}
		if i%2 == 0 {
			requests = append(requests, "own account")
		}
		var wg sync.WaitGroup
		for _, target := range requests {
			wg.Go(func() {
				if target == "own account" {
					if _, err := (&models.UserRepo{}).Delete(ana.ID); err != nil {
						t.Errorf("own account: %v", err)
					}
				} else if w := a.request(a.admin, http.MethodDelete, target, "", ""); w.Code != http.StatusOK && w.Code != http.StatusNotFound {
					t.Errorf("%s: got %d %s", target, w.Code, w.Body)
				}
			})
		}
		wg.Wait()
		a.sentTo()
		for _, address := range []string{ana.Email, bo.Email} {
			if n := strings.Count(a.emails[address], "Subject:"); n > 2 || (i%2 != 0 && n != 2) {
				t.Errorf("%d emails to %s about two events", n, address)
			}
		}
	}
}

func TestDeletedUserIsLoggedOutWhileCreatingOrJoining(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	theirs := a.event(models.SportRun, "Theirs", futureStart, a.admin)
	a.db.Delete(ana)
	for name, handler := range map[string]gin.HandlerFunc{"create": createRun, "attend": attend} {
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form(theirs, futureClock, nil)))
		ctx.Set("user", ana) // loaded before the account was deleted
		ctx.Set("event", theirs)
		handler(ctx)
		if w.Code != http.StatusUnauthorized || w.Body.String() != `{"error":"User not found"}` {
			t.Errorf("%s: got %d %s", name, w.Code, w.Body)
		}
	}
}
