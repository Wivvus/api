package events

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/app/auth"
	"github.com/Wivvus/api/internal/app/ratings"
	"github.com/Wivvus/api/internal/models"
)

func newRatingsTest(t *testing.T) *adminTest {
	a := newAdminTest(t)
	auth.ConfigureRouter(a.r)
	ratings.ConfigureRouter(a.r)
	return a
}

// expectRatings checks the average and the ratings, as "name: comment", at an address.
func (a *adminTest) expectRatings(address string, average float64, want ...string) {
	a.Helper()
	var answer struct {
		Average *float64
		Ratings []*models.RatingInfo
	}
	body := a.send(a.admin, http.MethodGet, address, "", http.StatusOK)
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		a.Fatal(err)
	}
	got := []string{}
	for _, rating := range answer.Ratings {
		got = append(got, rating.UserName+": "+rating.Comment)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) || (answer.Average == nil) != (len(want) == 0) || (answer.Average != nil && *answer.Average != average) {
		a.Errorf("%s: got %s, want %q with an average of %v", address, body, want, average)
	}
}

func (a *adminTest) expectOrganiserRating(event *models.Event, want float64) {
	a.Helper()
	var answer models.EventAPIDecorator
	body := a.send(a.admin, http.MethodGet, path(event), "", http.StatusOK)
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		a.Fatal(err)
	}
	if answer.CreatorRating == nil || *answer.CreatorRating != want {
		a.Errorf("the organiser's rating in %s isn't %v", body, want)
	}
}

func (a *adminTest) countRatings(user *models.User) (count int64) {
	a.Helper()
	if err := a.db.Model(&models.Rating{}).Where("user_id = ?", user.ID).Count(&count).Error; err != nil {
		a.Fatal(err)
	}
	return count
}

func TestDeletingAnAccountRemovesItsRatings(t *testing.T) {
	for name, remove := range map[string]func(a *adminTest, user *models.User){
		"own account": func(a *adminTest, user *models.User) { a.send(user, http.MethodDelete, "/user", "", http.StatusOK) },
		"by an admin": func(a *adminTest, user *models.User) {
			a.send(a.admin, http.MethodDelete, userPath(user), "", http.StatusOK)
			a.expectActions(fmt.Sprintf(`delete user %d Ana: {"events":[{"id":3,"name":"Hers","sport":"run"}]}`, user.ID))
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newRatingsTest(t)
			ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
			run, ride := a.event(models.SportRun, "Hills", pastStart, bo), a.event(models.SportRide, "Loop", pastStart, bo)
			hers := a.event(models.SportRun, "Hers", pastStart, ana)
			a.attend(run, ana, cy)
			a.attend(ride, ana)
			a.attend(hers, cy)
			a.send(ana, http.MethodPost, path(run)+"/rate", `{"score":1,"comment":"Bad"}`, http.StatusOK)
			a.send(ana, http.MethodPost, path(run)+"/rate", `{"score":2,"comment":"Steep"}`, http.StatusOK)
			a.send(ana, http.MethodPost, path(ride)+"/rate", `{"score":3,"comment":"Far"}`, http.StatusOK)
			a.send(cy, http.MethodPost, path(run)+"/rate", `{"score":4,"comment":"Nice"}`, http.StatusOK)
			a.send(cy, http.MethodPost, path(hers)+"/rate", `{"score":5,"comment":"Great"}`, http.StatusOK)
			organiser := fmt.Sprintf("/user/%d/ratings", bo.ID)
			a.expectRatings(path(run)+"/ratings", 3, "Ana: Steep", "Cy: Nice")
			a.expectRatings(path(ride)+"/ratings", 3, "Ana: Far")
			a.expectRatings(organiser, 3, "Ana: Far", "Ana: Steep", "Cy: Nice")
			a.expectOrganiserRating(ride, 3)

			remove(a, ana)

			a.expectRatings(path(run)+"/ratings", 4, "Cy: Nice")
			a.expectRatings(path(ride)+"/ratings", 0)
			a.expectRatings(organiser, 4, "Cy: Nice")
			a.expectOrganiserRating(ride, 4)
			if n := a.countRatings(ana); n != 0 {
				t.Errorf("%d ratings are left", n)
			}
			// What others gave to the user's own events stays in the database.
			if n := a.countRatings(cy); n != 2 {
				t.Errorf("someone else has %d ratings, want 2", n)
			}
		})
	}
}

// The account is deleted after the request was let in, but before the rating is saved.
func TestRatingWaitsForTheDeletionOfTheAccount(t *testing.T) {
	a := newRatingsTest(t)
	ana := a.user("Ana", "ana@example.com")
	event := a.event(models.SportRun, "Hills", pastStart, a.admin)
	a.attend(event, ana)

	deletion := a.db.Begin()
	defer deletion.Rollback()
	var pid int
	if err := deletion.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
		t.Fatal(err)
	}
	if err := deletion.Delete(ana).Error; err != nil {
		t.Fatal(err)
	}
	type answer struct {
		code int
		body string
	}
	answers := make(chan answer, 1)
	go func() {
		w := a.request(ana, http.MethodPost, path(event)+"/rate", "application/json", `{"score":1}`)
		answers <- answer{w.Code, w.Body.String()}
	}()
	for waiting, start := 0, time.Now(); waiting == 0; time.Sleep(5 * time.Millisecond) {
		if err := a.db.Raw("SELECT COUNT(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", pid).Scan(&waiting).Error; err != nil {
			t.Fatal(err)
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("the rating doesn't wait for the deletion")
		}
	}
	if err := deletion.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if got, want := <-answers, (answer{http.StatusUnauthorized, `{"error":"User not found"}`}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if n := a.countRatings(ana); n != 0 {
		t.Errorf("the deleted user has %d ratings", n)
	}
}

func TestRatingWhileTheAccountIsDeleted(t *testing.T) {
	a := newRatingsTest(t)
	events := []*models.Event{}
	for i := range 5 {
		events = append(events, a.event([]string{models.SportRun, models.SportRide}[i%2], "Loop", pastStart, a.admin))
	}
	for i := range 20 {
		ana := a.user("Ana", fmt.Sprintf("ana%d@example.com", i))
		var wg sync.WaitGroup
		for _, event := range events {
			a.attend(event, ana)
		}
		for _, event := range events {
			wg.Go(func() {
				w := a.request(ana, http.MethodPost, path(event)+"/rate", "application/json", `{"score":3}`)
				// 403 is for someone who doesn't attend, which the deletion also ends.
				if !slices.Contains([]int{http.StatusOK, http.StatusUnauthorized, http.StatusForbidden}, w.Code) {
					t.Errorf("rating: got %d %s", w.Code, w.Body)
				}
			})
		}
		wg.Go(func() {
			user, target := a.admin, userPath(ana)
			if i%2 == 0 {
				user, target = ana, "/user"
			}
			if w := a.request(user, http.MethodDelete, target, "", ""); w.Code != http.StatusOK {
				t.Errorf("deleting: got %d %s", w.Code, w.Body)
			}
		})
		wg.Wait()
		if n := a.countRatings(ana); n != 0 {
			t.Errorf("the deleted user has %d ratings", n)
		}
	}
}
