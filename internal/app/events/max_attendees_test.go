package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/metrics"
	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

const invalidLimit = `{"error":"the maximum number of people must be a whole number between 2 and 10,000, or empty for no limit"}`

// limited saves an event with a limit, whose organiser takes the first place.
func (a *adminTest) limited(sport string, limit int, organiser *models.User, options ...string) *models.Event {
	a.Helper()
	event := a.event(sport, "Loop", futureStart, organiser, options...)
	a.setLimit(event, limit)
	return event
}

func (a *adminTest) setLimit(event *models.Event, limit any) {
	a.Helper()
	if err := a.db.Model(&models.Event{}).Where("id = ?", event.ID).Update("max_attendees", limit).Error; err != nil {
		a.Fatal(err)
	}
}

func (a *adminTest) expectLimit(event *models.Event, attending int64, limit string) {
	a.Helper()
	var got struct {
		AttendeeCount int64           `json:"attendee_count"`
		MaxAttendees  json.RawMessage `json:"max_attendees"`
	}
	if err := json.Unmarshal([]byte(a.send(a.admin, http.MethodGet, path(event), "", http.StatusOK)), &got); err != nil {
		a.Fatal(err)
	}
	if got.AttendeeCount != attending || string(got.MaxAttendees) != limit {
		a.Errorf("%d attending with limit %s, want %d with %s", got.AttendeeCount, got.MaxAttendees, attending, limit)
	}
}

func (a *adminTest) expectFull(user *models.User, event *models.Event) {
	a.Helper()
	got := a.send(user, http.MethodPost, path(event)+"/attend", "{}", http.StatusConflict)
	if want := fmt.Sprintf(`{"error":"this %s is full"}`, models.EventNoun(event.Sport)); got != want {
		a.Errorf("got %s, want %s", got, want)
	}
	if (&models.AttendanceRepo{}).IsAttending(event.ID, user.ID) {
		a.Error("the attendance was saved")
	}
}

func everySport(t *testing.T, test func(a *adminTest, sport string)) {
	for _, sport := range models.Sports {
		t.Run(sport, func(t *testing.T) { test(newRatingsTest(t), sport) })
	}
}

func TestLimitIsSavedAndReturned(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana := a.user("Ana", "ana@example.com")
		draft := &models.Event{Sport: sport, Name: "Loop", Location: models.Location{Lat: 51.5, Long: -0.1}}
		create := func(changes map[string]any) *models.Event {
			a.Helper()
			var answer struct{ Event models.EventAPIDecorator }
			if err := json.Unmarshal([]byte(a.send(ana, http.MethodPost, "/"+sport, form(draft, futureClock, changes), http.StatusOK)), &answer); err != nil {
				a.Fatal(err)
			}
			return &models.Event{Model: gorm.Model{ID: answer.Event.ID}, Sport: sport}
		}
		a.expectLimit(create(nil), 1, "null")
		a.expectLimit(create(map[string]any{"max_attendees": nil}), 1, "null")
		a.expectLimit(create(map[string]any{"max_attendees": 2}), 1, "2")
		event := create(map[string]any{"max_attendees": 10000})
		a.expectLimit(event, 1, "10000")
		for _, list := range []string{"/events?sport=" + sport, "/events", "/user/events", path(event) + "/attendees"} {
			if got := a.send(ana, http.MethodGet, list, "", http.StatusOK); !strings.Contains(got, `"max_attendees":10000`) {
				a.Errorf("%s has no limit: %s", list, got)
			}
		}

		for _, invalid := range []any{1, 0, -5, 10001, 1e30, 2.5, "8", "", true, []int{8}, map[string]int{}} {
			body := form(draft, futureClock, map[string]any{"max_attendees": invalid})
			for method, target := range map[string]string{http.MethodPost: "/" + sport, http.MethodPut: path(event)} {
				if got := a.send(ana, method, target, body, http.StatusBadRequest); got != invalidLimit {
					a.Errorf("%s with %v: got %s", method, invalid, got)
				}
			}
			if got := a.send(a.admin, http.MethodPut, "/admin"+path(event), body, http.StatusBadRequest); got != invalidLimit {
				a.Errorf("admin with %v: got %s", invalid, got)
			}
		}
		a.expectLimit(event, 1, "10000")
	})
}

func TestRepeatedCreateChangesTheLimit(t *testing.T) {
	a := newAdminTest(t)
	draft := &models.Event{Sport: models.SportRun, Name: "Loop", Location: models.Location{Lat: 51.5, Long: -0.1}}
	for _, limit := range []any{4, 6, nil} {
		a.send(a.admin, http.MethodPost, "/run", form(draft, futureClock, map[string]any{"creation_key": testKey, "max_attendees": limit}), http.StatusOK)
		want, _ := json.Marshal(limit)
		a.expectLimit(&models.Event{Model: gorm.Model{ID: 1}, Sport: models.SportRun}, 1, string(want))
	}
}

func TestFullEvent(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
		event := a.limited(sport, 2, ana)
		attend := path(event) + "/attend"
		a.send(bo, http.MethodPost, attend, "{}", http.StatusOK)
		a.expectFull(cy, event)
		a.expectLimit(event, 2, "2")

		// The organiser needs a free place too after leaving.
		a.send(ana, http.MethodDelete, attend, "", http.StatusOK)
		a.send(cy, http.MethodPost, attend, "{}", http.StatusOK)
		a.expectFull(ana, event)

		// Deleting an account frees its place.
		a.send(bo, http.MethodDelete, "/user", "", http.StatusOK)
		a.expectLimit(event, 1, "2")
		a.send(ana, http.MethodPost, attend, "{}", http.StatusOK)
	})
}

func TestChangingTheLimit(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo, cy, di := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com"), a.user("Di", "di@example.com")
		event := a.event(sport, "Loop", futureStart, ana)
		a.attend(event, bo, cy)
		edit := func(changes map[string]any) {
			a.Helper()
			a.send(ana, http.MethodPut, path(event), form(event, futureClock, changes), http.StatusOK)
		}
		edit(map[string]any{"max_attendees": 2})
		a.expectLimit(event, 3, "2")
		a.expectFull(di, event)
		a.send(cy, http.MethodPost, path(event)+"/attend", "{}", http.StatusOK)
		a.send(cy, http.MethodDelete, path(event)+"/attend", "", http.StatusOK)
		a.expectFull(di, event)

		// Pages from before there were limits don't send one.
		edit(map[string]any{"name": "Renamed"})
		a.expectLimit(event, 2, "2")
		edit(map[string]any{"max_attendees": 3})
		a.send(di, http.MethodPost, path(event)+"/attend", "{}", http.StatusOK)
		a.expectFull(cy, event)
		edit(map[string]any{"max_attendees": nil})
		a.expectLimit(event, 3, "null")
		a.send(cy, http.MethodPost, path(event)+"/attend", "{}", http.StatusOK)

		a.send(bo, http.MethodPut, path(event), form(event, futureClock, map[string]any{"max_attendees": 9}), http.StatusForbidden)
		a.expectLimit(event, 4, "null")
	})
}

func TestAdminChangesTheLimit(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		event := a.event(sport, "Loop", futureStart, a.user("Ana", "ana@example.com"))
		for _, changes := range []map[string]any{{"max_attendees": 8}, {"max_attendees": 8}, {}, {"max_attendees": 5}, {"name": "Lap"}, {"name": "Lap", "max_attendees": nil}} {
			a.send(a.admin, http.MethodPut, "/admin"+path(event), form(event, futureClock, changes), http.StatusOK)
		}
		a.expectLimit(event, 1, "null")
		prefix, price, only := fmt.Sprintf("edit %s %d ", sport, event.ID), "", ""
		if sport == models.SportPadel {
			price, only = `,"price_per_player":6.5`, `"price_per_player":6.5,`
		}
		a.expectActions(
			prefix+`Loop: {"options":{"new":[{"max_attendees":8`+price+`,"text":""}],"old":[{`+only+`"text":""}]}}`,
			prefix+`Loop: {"options":{"new":[{"max_attendees":5`+price+`,"text":""}],"old":[{"max_attendees":8`+price+`,"text":""}]}}`,
			prefix+`Loop: {"name":{"new":"Lap","old":"Loop"}}`,
			prefix+`Lap: {"options":{"new":[{`+only+`"text":""}],"old":[{"max_attendees":5`+price+`,"text":""}]}}`,
		)
	})
}

func TestRefusedPeopleAreNotCounted(t *testing.T) {
	a := newAdminTest(t)
	var mu sync.Mutex
	received := ""
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		received += string(body)
	}))
	defer server.Close()
	t.Setenv("POSTHOG_KEY", "test")
	t.Setenv("POSTHOG_HOST", server.URL)
	metrics.Init()
	event := a.limited(models.SportRun, 2, a.admin)
	a.send(a.user("Bo", "bo@example.com"), http.MethodPost, path(event)+"/attend", "{}", http.StatusOK)
	a.expectFull(a.user("Cy", "cy@example.com"), event)
	metrics.Close()
	if n := strings.Count(received, "event_attended"); n != 1 {
		t.Errorf("counted %d people joining, want 1: %s", n, received)
	}
}

func TestLastPlace(t *testing.T) {
	a := newAdminTest(t)
	users := []*models.User{}
	for i := range 20 {
		users = append(users, a.user("Runner", fmt.Sprintf("runner%d@example.com", i)))
	}
	for i := range 20 {
		event := a.limited(models.Sports[i%len(models.Sports)], 3, a.admin)
		a.attend(event, users[0])
		var wg sync.WaitGroup
		var mu sync.Mutex
		joined := 0
		for _, user := range users[1:] {
			wg.Go(func() {
				w := a.request(user, http.MethodPost, path(event)+"/attend", "application/json", "{}")
				mu.Lock()
				defer mu.Unlock()
				if w.Code == http.StatusOK {
					joined++
				} else if w.Code != http.StatusConflict {
					t.Errorf("joining: got %d %s", w.Code, w.Body)
				}
			})
		}
		wg.Wait()
		if joined != 1 {
			t.Errorf("%d people took the last place", joined)
		}
		a.expectLimit(event, 3, "3")
	}
}

// waitForBlocked returns when something waits for the transaction.
func (a *adminTest) waitForBlocked(tx *gorm.DB) {
	a.Helper()
	a.waitForAllBlocked(tx, 1)
}

// waitForAllBlocked returns when that many requests wait for the transaction, or for each other.
func (a *adminTest) waitForAllBlocked(tx *gorm.DB, requests int) {
	a.Helper()
	var pid int
	if err := tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
		a.Fatal(err)
	}
	for waiting, start := 0, time.Now(); waiting < requests; time.Sleep(5 * time.Millisecond) {
		if err := a.db.Raw(`WITH RECURSIVE blocked AS (SELECT ?::int AS pid
			UNION SELECT a.pid FROM pg_stat_activity a JOIN blocked b ON b.pid = ANY(pg_blocking_pids(a.pid)))
			SELECT COUNT(*) - 1 FROM blocked`, pid).Scan(&waiting).Error; err != nil {
			a.Fatal(err)
		}
		if time.Since(start) > 10*time.Second {
			a.Fatal("nothing waits for the transaction")
		}
	}
}

// Someone who joins during an edit gets the limit as it is after the edit.
func TestJoiningWaitsForAnEdit(t *testing.T) {
	for name, test := range map[string]struct{ before, after, want int }{
		"lowered": {before: 5, after: 2, want: http.StatusConflict},
		"raised":  {before: 2, after: 5, want: http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAdminTest(t)
			bo, cy := a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
			event := a.limited(models.SportRun, test.before, a.admin)
			a.attend(event, bo)
			edit := a.db.Begin()
			defer edit.Rollback()
			if err := edit.Model(&models.Event{}).Where("id = ?", event.ID).Update("max_attendees", test.after).Error; err != nil {
				t.Fatal(err)
			}
			code := make(chan int, 1)
			go func() {
				code <- a.request(cy, http.MethodPost, path(event)+"/attend", "application/json", "{}").Code
			}()
			a.waitForBlocked(edit)
			if err := edit.Commit().Error; err != nil {
				t.Fatal(err)
			}
			if got := <-code; got != test.want {
				t.Errorf("got %d, want %d", got, test.want)
			}
		})
	}
}

// People join, change their option and leave while the event is edited by its organiser and an
// admin, accounts are deleted, and finally the event or its organiser is.
func TestJoiningDuringOtherChanges(t *testing.T) {
	a := newRatingsTest(t)
	const limit = 4
	slots := make(chan struct{}, 20) // Postgres has a limited number of connections
	for round := range 12 {
		ana := a.user("Ana", fmt.Sprintf("ana%d@example.com", round))
		events := []*models.Event{a.event(models.SportRun, "Loop", futureStart, ana), a.event(models.SportRide, "Loop", futureStart, ana)}
		for _, event := range events {
			a.signUp(ana, event, option{"text": "Short", "max_attendees": limit}, option{"text": "Long", "max_attendees": limit})
		}
		users := []*models.User{}
		for i := range 8 {
			users = append(users, a.user("Bo", fmt.Sprintf("bo%d-%d@example.com", round, i)))
		}
		var wg sync.WaitGroup
		request := func(user *models.User, method, path, body string, allowed ...int) {
			wg.Go(func() {
				slots <- struct{}{}
				w := a.request(user, method, path, "application/json", body)
				<-slots
				for _, code := range append(allowed, http.StatusOK) {
					if w.Code == code {
						return
					}
				}
				t.Errorf("%s %s: got %d %s", method, path, w.Code, w.Body)
			})
		}
		for i, user := range users {
			for j, event := range events {
				option := *a.options(event)[(i+j)%2].ID
				request(user, http.MethodPost, path(event)+"/attend", fmt.Sprintf(`{"option_id":%d}`, option), http.StatusConflict, http.StatusUnauthorized)
				request(user, http.MethodPost, path(event)+"/attend", "{}", http.StatusConflict, http.StatusUnauthorized)
				if i%2 == 0 {
					request(user, http.MethodDelete, path(event)+"/attend", "", http.StatusUnauthorized)
				}
			}
			if i < 2 {
				request(user, http.MethodDelete, "/user", "", http.StatusUnauthorized)
			}
		}
		for i := range 3 {
			for _, event := range events {
				short, long := a.options(event)[0], a.options(event)[1]
				body := signUpForm(event, option{"id": short.ID, "text": fmt.Sprint(i), "max_attendees": limit - i}, option{"id": long.ID, "text": "Long", "max_attendees": limit - i})
				request(ana, http.MethodPut, path(event), body)
				request(a.admin, http.MethodPut, "/admin"+path(event), body)
			}
		}
		wg.Wait()
		for _, event := range events {
			for _, o := range a.options(event) {
				if o.AttendeeCount > limit {
					t.Errorf("%d people have %q, and the limit was at most %d", o.AttendeeCount, o.Text, limit)
				}
			}
		}

		// The places are free again, for joining while the events are deleted.
		for _, event := range events {
			a.setLimit(event, 1000)
		}
		var mu sync.Mutex
		joined := map[string]int{}
		for _, user := range users[2:] {
			for _, event := range events {
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					err := (&models.AttendanceRepo{}).Attend(event.ID, user.ID, nil)
					mu.Lock()
					defer mu.Unlock()
					if err == nil {
						joined[user.Email]++
					} else if !errors.Is(err, gorm.ErrRecordNotFound) {
						t.Errorf("joining: %v", err)
					}
				})
			}
		}
		if round%2 == 0 {
			request(a.admin, http.MethodDelete, userPath(ana), "")
		} else {
			for _, event := range events {
				request(a.admin, http.MethodDelete, "/admin"+path(event), "")
			}
		}
		wg.Wait()
		a.sentTo()
		for address, events := range joined {
			if n := strings.Count(a.emails[address], "Subject:"); n < events {
				t.Errorf("%d emails to %s, who joined %d deleted events", n, address, events)
			}
		}
	}
}
