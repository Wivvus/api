package events

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Wivvus/api/internal/models"
	"gorm.io/gorm"
)

// option is a sign-up option in a request. signUpForm adds the values that must be sent.
type option map[string]any

// signUpForm returns what a website sends that knows about the maximum and price per option.
func signUpForm(event *models.Event, options ...option) string {
	return signUpFormWith(event, nil, options...)
}

func signUpFormWith(event *models.Event, changes map[string]any, options ...option) string {
	complete := []option{}
	for _, o := range options {
		all := option{"id": nil, "text": "", "max_attendees": nil, "price_per_player": nil}
		maps.Copy(all, o)
		complete = append(complete, all)
	}
	fields := map[string]any{}
	json.Unmarshal([]byte(form(event, futureClock, nil)), &fields)
	remove(fields, "options")
	if padel, ok := fields["padel"].(map[string]any); ok {
		remove(padel, "price_per_player")
	}
	fields["sign_up_options"] = complete
	maps.Copy(fields, changes)
	body, _ := json.Marshal(fields)
	return string(body)
}

// remove is the built-in delete, which this package's delete hides.
func remove(fields map[string]any, name string) {
	maps.DeleteFunc(fields, func(field string, _ any) bool { return field == name })
}

func (a *adminTest) signUp(organiser *models.User, event *models.Event, options ...option) {
	a.Helper()
	a.send(organiser, http.MethodPut, path(event), signUpForm(event, options...), http.StatusOK)
}

func (a *adminTest) answer(event *models.Event) *models.EventAPIDecorator {
	a.Helper()
	answer := &models.EventAPIDecorator{}
	if err := json.Unmarshal([]byte(a.send(a.admin, http.MethodGet, path(event), "", http.StatusOK)), answer); err != nil {
		a.Fatal(err)
	}
	return answer
}

func (a *adminTest) options(event *models.Event) []*models.SignUpOptionAPI {
	a.Helper()
	return a.answer(event).SignUpOptions
}

// expectOptions compares with options such as "Join: 2 of 4 for 5"; a hyphen means null.
func (a *adminTest) expectOptions(event *models.Event, want ...string) {
	a.Helper()
	got := []string{}
	for _, o := range a.options(event) {
		limit, _ := json.Marshal(o.MaxAttendees)
		price, _ := json.Marshal(o.PricePerPlayer)
		got = append(got, strings.ReplaceAll(fmt.Sprintf("%s: %d of %s for %s", o.Text, o.AttendeeCount, limit, price), "null", "-"))
	}
	if !slices.Equal(got, want) {
		a.Errorf("options are %q, want %q", got, want)
	}
}

func (a *adminTest) choose(user *models.User, event *models.Event, id any, want int) string {
	a.Helper()
	body, _ := json.Marshal(map[string]any{"option_id": id})
	return a.send(user, http.MethodPost, path(event)+"/attend", string(body), want)
}

func (a *adminTest) expectChoice(user *models.User, event *models.Event, want *uint) {
	a.Helper()
	var saved models.Attendance
	if err := a.db.First(&saved, "event_id = ? AND user_id = ?", event.ID, user.ID).Error; err != nil {
		a.Fatal(err)
	}
	got := saved.EventOptionID
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		a.Errorf("%s chose %v, want %v", user.Name, got, want)
	}
}

// priceFor returns a price for padel, and nil for the other sports.
func priceFor(sport string, price float64) any {
	if sport == models.SportPadel {
		return price
	}
	return nil
}

func TestSignUpOptionsAreSavedAndReturned(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana := a.user("Ana", "ana@example.com")
		draft := &models.Event{Sport: sport, Name: "Loop", Location: models.Location{Lat: 51.5, Long: -0.1}}
		create := func(options ...option) *models.Event {
			a.Helper()
			var answer struct{ Event models.EventAPIDecorator }
			if err := json.Unmarshal([]byte(a.send(ana, http.MethodPost, "/"+sport, signUpForm(draft, options...), http.StatusOK)), &answer); err != nil {
				t.Fatal(err)
			}
			return &models.Event{Model: gorm.Model{ID: answer.Event.ID}, Sport: sport, Name: "Loop", Location: draft.Location}
		}
		five, shown := priceFor(sport, 5), "-"
		if five != nil {
			shown = "5"
		}

		event := create(option{"text": " Join ", "max_attendees": 4, "price_per_player": five}, option{"text": "Watch"})
		a.expectOptions(event, "Join: 1 of 4 for "+shown, "Watch: 0 of - for -")
		saved, _ := json.Marshal(a.options(event))
		for _, target := range []string{"/events", "/events?sport=" + sport, "/user/events", path(event) + "/attendees"} {
			if got := a.send(ana, http.MethodGet, target, "", http.StatusOK); !strings.Contains(got, `"sign_up_options":`+string(saved)) {
				t.Errorf("%s: got %s, want %s", target, got, saved)
			}
		}
		// Only the second one has a price.
		a.signUp(ana, event, option{"text": "Join", "max_attendees": 4}, option{"text": "Watch", "price_per_player": five})
		a.expectOptions(event, "Join: 1 of 4 for -", "Watch: 0 of - for "+shown)
		if sport == models.SportPadel && a.padelDetails(event)["currency"] != "EUR" {
			t.Error("the currency was lost")
		}

		// A single way to join, without a text. What is returned can be sent back.
		simple := create(option{"max_attendees": 3, "price_per_player": five})
		for range 2 {
			a.expectOptions(simple, ": 1 of 3 for "+shown)
			answer := a.options(simple)
			if answer[0].ID != nil || len(a.answer(simple).Options) != 0 {
				t.Error("an option without a text has an ID")
			}
			body := signUpFormWith(simple, map[string]any{"sign_up_options": answer})
			a.send(ana, http.MethodPut, path(simple), body, http.StatusOK)
		}
	})
}

func TestSignUpOptionsAreRefused(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana := a.user("Ana", "ana@example.com")
		event, other := a.event(sport, "Loop", futureStart, ana), a.event(sport, "Other", futureStart, ana, "Theirs")
		a.signUp(ana, event, option{"text": "Join", "max_attendees": 4}, option{"text": "Watch"})
		join, theirs := *a.options(event)[0].ID, *a.options(other)[0].ID
		const unknown = "one of the sign-up options no longer exists, please reload the page and try again"
		for _, tt := range []struct {
			options []option
			want    string
		}{
			{[]option{}, "there must be at least one sign-up option"},
			{[]option{{"id": theirs, "text": "Theirs"}}, unknown},
			{[]option{{"id": join, "text": "Join"}, {"id": theirs, "text": "Mine"}}, unknown},
			{[]option{{"id": 999, "text": "Join"}}, unknown},
			{[]option{{"id": uint64(1) << 63, "text": "Join"}}, unknown},
			{[]option{{"id": join, "text": "Join"}, {"id": join, "text": "Join"}}, unknown},
			{[]option{{"id": join, "text": "Join", "max_attendees": 1}}, "the maximum number of people must be a whole number between 2 and 10,000, or empty for no limit"},
		} {
			for target, user := range map[string]*models.User{path(event): ana, "/admin" + path(event): a.admin} {
				if got := a.send(user, http.MethodPut, target, signUpForm(event, tt.options...), http.StatusBadRequest); got != `{"error":"`+tt.want+`"}` {
					t.Errorf("%s with %v: got %s", target, tt.options, got)
				}
			}
			a.send(ana, http.MethodPost, "/"+sport, signUpForm(event, tt.options...), http.StatusBadRequest)
		}
		if sport != models.SportPadel {
			body := signUpForm(event, option{"text": "Join", "price_per_player": 5})
			for method, target := range map[string]string{http.MethodPost: "/" + sport, http.MethodPut: path(event)} {
				if got := a.send(ana, method, target, body, http.StatusBadRequest); got != `{"error":"only padel events can have a price"}` {
					t.Errorf("a price: got %s", got)
				}
			}
		}
		a.expectOptions(event, "Join: 1 of 4 for -", "Watch: 0 of - for -")
		if got := a.answer(other); got.SignUpOptions[0].Text != "Theirs" || *got.SignUpOptions[0].ID != theirs {
			t.Errorf("the other event changed: %+v", got)
		}
		var events int64
		if a.db.Model(&models.Event{}).Count(&events); events != 2 {
			t.Errorf("there are %d events", events)
		}
		a.expectActions()
	})
}

func TestFullOption(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
		event := a.event(sport, "Loop", futureStart, ana)
		a.signUp(ana, event, option{"text": "Join", "max_attendees": 2}, option{"text": "Watch"}, option{"text": "Balls", "max_attendees": 1})
		options := a.options(event)
		join, watch, balls := options[0].ID, options[1].ID, options[2].ID
		full := func(user *models.User, id any, text string) {
			a.Helper()
			if got := a.choose(user, event, id, http.StatusConflict); got != `{"error":"\"`+text+`\" is full"}` {
				t.Errorf("got %s", got)
			}
		}

		a.choose(bo, event, nil, http.StatusOK) // counts towards the first, like the organiser
		a.expectOptions(event, "Join: 2 of 2 for -", "Watch: 0 of - for -", "Balls: 0 of 1 for -")
		full(cy, nil, "Join")
		full(cy, join, "Join")
		if (&models.AttendanceRepo{}).IsAttending(event.ID, cy.ID) {
			t.Error("the attendance was saved")
		}
		// Choosing the option that someone already counts towards is no change.
		a.choose(bo, event, join, http.StatusOK)
		a.choose(bo, event, join, http.StatusOK)
		a.choose(bo, event, nil, http.StatusOK)

		a.choose(cy, event, watch, http.StatusOK)
		full(cy, join, "Join")
		full(cy, nil, "Join")
		a.expectChoice(cy, event, watch)

		// The organiser switches, which frees a place, and so does leaving.
		a.choose(ana, event, balls, http.StatusOK)
		a.expectOptions(event, "Join: 1 of 2 for -", "Watch: 1 of - for -", "Balls: 1 of 1 for -")
		full(cy, balls, "Balls")
		a.choose(cy, event, join, http.StatusOK)
		full(ana, join, "Join")
		a.expectChoice(ana, event, balls)
		a.send(cy, http.MethodDelete, path(event)+"/attend", "", http.StatusOK)
		a.choose(ana, event, join, http.StatusOK)
		a.choose(cy, event, balls, http.StatusOK)

		// Deleting an account frees the place too.
		full(cy, join, "Join")
		a.send(bo, http.MethodDelete, "/user", "", http.StatusOK)
		a.choose(cy, event, join, http.StatusOK)
		a.expectOptions(event, "Join: 2 of 2 for -", "Watch: 0 of - for -", "Balls: 0 of 1 for -")
	})
}

func TestJoiningWithAnUnknownOption(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
		event, simple := a.event(sport, "Loop", futureStart, ana, "Short", "Long"), a.event(sport, "Simple", futureStart, ana)
		other := a.event(sport, "Other", futureStart, ana, "Theirs")
		long, theirs := a.options(event)[1].ID, *a.options(other)[0].ID
		a.choose(bo, event, long, http.StatusOK)
		check := func(target *models.Event, body, want string) {
			a.Helper()
			for _, user := range []*models.User{bo, cy} {
				if got := a.send(user, http.MethodPost, path(target)+"/attend", body, http.StatusBadRequest); got != `{"error":"`+want+`"}` {
					t.Errorf("%s: got %s", body, got)
				}
			}
		}
		for _, id := range []any{theirs, 999, 0, uint64(1) << 63} {
			check(event, fmt.Sprintf(`{"option_id":%v}`, id), "this option is no longer available, please choose again")
		}
		check(simple, fmt.Sprintf(`{"option_id":%d}`, theirs), "this option is no longer available, please choose again")
		for _, body := range []string{`{"option_id":"1"}`, `{"option_id":-1}`, `{"option_id":1.5}`, `{"option_id":`, `{`, `[]`, `x`} {
			check(event, body, "the option must be the ID of one of the options, or empty")
		}
		a.expectChoice(bo, event, long)
		a.expectOptions(event, "Short: 1 of - for "+priceText(sport), "Long: 1 of - for "+priceText(sport))
		a.expectOptions(simple, ": 1 of - for "+priceText(sport))

		// No body at all is fine.
		a.send(cy, http.MethodPost, path(event)+"/attend", "", http.StatusOK)
		a.expectChoice(cy, event, a.options(event)[0].ID)
		a.choose(cy, event, long, http.StatusOK)
		a.send(cy, http.MethodPost, path(event)+"/attend", "", http.StatusOK)

		// An attendance from before this was checked counts towards the first option.
		a.db.Model(&models.Attendance{}).Where("event_id = ? AND user_id = ?", event.ID, bo.ID).Update("event_option_id", theirs)
		a.expectOptions(event, "Short: 3 of - for "+priceText(sport), "Long: 0 of - for "+priceText(sport))
		if got := a.send(ana, http.MethodGet, path(event)+"/attendees", "", http.StatusOK); strings.Contains(got, "Theirs") {
			t.Errorf("someone has another event's option: %s", got)
		}
	})
}

// priceText is what expectOptions has for the price in form.
func priceText(sport string) string {
	if sport == models.SportPadel {
		return "6.5"
	}
	return "-"
}

func TestEditingOptionsKeepsPeople(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo, cy, di := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com"), a.user("Di", "di@example.com")
		event := a.event(sport, "Loop", futureStart, ana)
		a.attend(event, di)
		// People who joined before there were options count towards the first.
		a.signUp(ana, event, option{"text": "Join", "max_attendees": 4}, option{"text": "Watch"})
		join, watch := a.options(event)[0].ID, a.options(event)[1].ID
		a.choose(bo, event, watch, http.StatusOK)
		a.choose(cy, event, join, http.StatusOK)
		a.expectOptions(event, "Join: 3 of 4 for -", "Watch: 1 of - for -")

		// Reworded, also when the texts swap.
		a.signUp(ana, event, option{"id": join, "text": "Watch", "max_attendees": 4}, option{"id": watch, "text": "Join", "max_attendees": 1})
		a.expectOptions(event, "Watch: 3 of 4 for -", "Join: 1 of 1 for -")
		a.expectChoice(bo, event, watch)
		a.expectChoice(cy, event, join)

		// Lowering a maximum removes nobody.
		a.signUp(ana, event, option{"id": join, "text": "Play", "max_attendees": 2}, option{"id": watch, "text": "Look"})
		a.expectOptions(event, "Play: 3 of 2 for -", "Look: 1 of - for -")
		a.choose(cy, event, join, http.StatusOK)
		a.choose(bo, event, join, http.StatusConflict)

		// The people of a removed option move to the first, even if it is full.
		a.signUp(ana, event, option{"id": join, "text": "Play", "max_attendees": 2}, option{"text": "New"})
		a.expectOptions(event, "Play: 4 of 2 for -", "New: 0 of - for -")
		a.expectChoice(bo, event, join)

		// Without a text, everyone has the same option.
		a.signUp(ana, event, option{"id": join, "max_attendees": 5})
		a.expectOptions(event, ": 4 of 5 for -")
		a.expectChoice(bo, event, nil)
	})
}

// Everyone keeps their option when the order changes, also those who didn't choose one: the
// organiser, who joins automatically, and people who joined before there were options to choose.
func TestReorderingOptionsKeepsPeople(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo, cy := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com"), a.user("Cy", "cy@example.com")
		myOption := func(user *models.User, event *models.Event, want *uint) {
			a.Helper()
			var answer models.AttendeesResponse
			if err := json.Unmarshal([]byte(a.send(user, http.MethodGet, path(event)+"/attendees", "", http.StatusOK)), &answer); err != nil {
				t.Fatal(err)
			}
			if !answer.IsAttending || (answer.MyOptionID == nil) != (want == nil) || (want != nil && *answer.MyOptionID != *want) {
				a.Errorf("%s has option %v, want %v", user.Name, answer.MyOptionID, want)
			}
		}
		for name, edit := range map[string]func(event *models.Event, options ...option){
			"organiser": func(event *models.Event, options ...option) { a.signUp(ana, event, options...) },
			"admin": func(event *models.Event, options ...option) {
				a.send(a.admin, http.MethodPut, "/admin"+path(event), signUpForm(event, options...), http.StatusOK)
			},
			"older website": func(event *models.Event, options ...option) {
				texts := []string{}
				for _, o := range options {
					texts = append(texts, o["text"].(string))
				}
				a.send(ana, http.MethodPut, path(event), a.olderForm(event, map[string]any{"options": texts}, nil), http.StatusOK)
			},
		} {
			counts := func(event *models.Event, want ...int64) {
				a.Helper()
				got := []int64{}
				for _, o := range a.options(event) {
					got = append(got, o.AttendeeCount)
				}
				if !slices.Equal(got, want) {
					a.Errorf("%s: %v people, want %v", name, got, want)
				}
			}

			// The organiser and Bo join without choosing; Cy watches.
			event := a.event(sport, "Loop", futureStart, ana, "Join", "Watch")
			join, watch := a.options(event)[0].ID, a.options(event)[1].ID
			a.expectChoice(ana, event, join)
			a.choose(bo, event, nil, http.StatusOK)
			a.choose(cy, event, watch, http.StatusOK)
			// Older data has no option.
			a.db.Model(&models.Attendance{}).Where("event_id = ? AND user_id = ?", event.ID, bo.ID).Update("event_option_id", nil)
			myOption(bo, event, join)
			edit(event, option{"id": watch, "text": "Watch"}, option{"id": join, "text": "Join"})
			counts(event, 1, 2)
			for user, want := range map[*models.User]*uint{ana: join, bo: join, cy: watch} {
				a.expectChoice(user, event, want)
				myOption(user, event, want)
			}
			edit(event, option{"text": "New"}, option{"id": watch, "text": "Watch"}, option{"id": join, "text": "Join"})
			counts(event, 0, 1, 2)
			// Removing it moves them to the one that is first by then.
			edit(event, option{"id": watch, "text": "Watch"})
			counts(event, 3)

			// From no options to several, which are then reordered, and back.
			simple := a.event(sport, "Simple", futureStart, ana)
			a.attend(simple, bo)
			myOption(bo, simple, nil)
			edit(simple, option{"text": "Join"}, option{"text": "Watch"})
			join, watch = a.options(simple)[0].ID, a.options(simple)[1].ID
			a.expectChoice(ana, simple, join)
			a.expectChoice(bo, simple, join)
			edit(simple, option{"id": watch, "text": "Watch"}, option{"id": join, "text": "Join"})
			counts(simple, 0, 2)
			a.expectChoice(bo, simple, join)
			edit(simple, option{"text": ""})
			counts(simple, 2)
			a.expectChoice(ana, simple, nil)
			myOption(bo, simple, nil)
			edit(simple, option{"text": "Play"}, option{"text": "Look"})
			counts(simple, 2, 0)
		}
	})
}

// A column is added while the API runs, as an upgrade does. The connections that have read the
// table before then refuse to do so once more.
func TestFailedReadsAreNotAnswered(t *testing.T) {
	a := newRatingsTest(t)
	ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
	event := a.event(models.SportPadel, "Doubles", futureStart, ana)
	a.signUp(ana, event, option{"text": "Join", "max_attendees": 4, "price_per_player": 5}, option{"text": "Watch"})
	watch := a.options(event)[1].ID
	a.choose(bo, event, watch, http.StatusOK)
	reads := []string{path(event), "/events", "/events?sport=padel", path(event) + "/attendees", "/user/events"}
	intact := func() {
		t.Helper()
		a.expectOptions(event, "Join: 1 of 4 for 5", "Watch: 1 of - for -")
		a.expectChoice(bo, event, watch)
	}

	for i, table := range []string{"event_options", "padel_details"} {
		failed := 0
		for j, target := range reads {
			before := a.request(ana, http.MethodGet, target, "", "").Body.String()
			if err := a.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN extra%d%d int", table, i, j)).Error; err != nil {
				t.Fatal(err)
			}
			// Each connection fails at most once per query.
			for range 10 {
				w := a.request(ana, http.MethodGet, target, "", "")
				if w.Code == http.StatusInternalServerError {
					failed++
				} else if w.Code != http.StatusOK || w.Body.String() != before {
					t.Errorf("%s: got %d %s, want %s", target, w.Code, w.Body, before)
				}
			}
		}
		if failed < len(reads) {
			t.Errorf("only %d reads failed after changing %s", failed, table)
		}
		intact()
	}

	// If a table can't be read at all, nothing is saved, and saving again works.
	create := signUpForm(event, option{"text": "Join"})
	edit := signUpForm(event, option{"id": 1, "text": "Play"})
	for _, table := range []string{"event_options", "padel_details", "attendances"} {
		rename := func(from, to string) {
			t.Helper()
			if err := a.db.Exec("ALTER TABLE " + from + " RENAME TO " + to).Error; err != nil {
				t.Fatal(err)
			}
		}
		rename(table, "gone")
		for _, target := range reads {
			a.send(ana, http.MethodGet, target, "", http.StatusInternalServerError)
		}
		a.send(ana, http.MethodPost, "/padel", create, http.StatusInternalServerError)
		a.send(ana, http.MethodPut, path(event), edit, http.StatusInternalServerError)
		a.send(a.admin, http.MethodPut, "/admin"+path(event), edit, http.StatusInternalServerError)
		rename("gone", table)
		intact()
	}
	var events int64
	if a.db.Model(&models.Event{}).Count(&events); events != 1 {
		t.Errorf("there are %d events", events)
	}
	a.expectActions()
}

// What a create or edit answers is read before it is saved for good, so nothing that is saved
// is answered with an error. If that read fails, nothing is saved.
func TestSavedChangesAreNotAnsweredWithAnError(t *testing.T) {
	a := newAdminTest(t)
	event := a.event(models.SportPadel, "Doubles", futureStart, a.admin, "Join")
	fail := false
	err := a.db.Callback().Row().Before("gorm:row").Register("test:fail", func(tx *gorm.DB) {
		// The people per option are only counted for the answer here, as nothing has a maximum.
		if fail && tx.Statement.Table == "attendances" {
			tx.AddError(gorm.ErrInvalidData)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer models.UseDB(a.db)()
	for _, fail = range []bool{true, false} {
		want := http.StatusOK
		if fail {
			want = http.StatusInternalServerError
		}
		a.send(a.admin, http.MethodPost, "/padel", signUpForm(event, option{"text": "Join"}), want)
		a.send(a.admin, http.MethodPut, path(event), signUpFormWith(event, map[string]any{"name": "Mine"}, option{"id": 1, "text": "Join"}), want)
		a.send(a.admin, http.MethodPut, "/admin"+path(event), signUpFormWith(event, map[string]any{"name": "Ours"}, option{"id": 1, "text": "Join"}), want)
		var saved []string
		a.db.Model(&models.Event{}).Order("id").Pluck("name", &saved)
		expected := []string{"Doubles"}
		if !fail {
			expected = []string{"Ours", "Doubles"}
		}
		if !slices.Equal(saved, expected) || len(a.actions()) != len(expected)-1 {
			t.Errorf("failing: %v, saved %q and recorded %q", fail, saved, a.actions())
		}
	}
}

func TestAdminEditsSignUpOptions(t *testing.T) {
	a := newAdminTest(t)
	event := a.event(models.SportPadel, "Doubles", futureStart, a.user("Ana", "ana@example.com"), "Join", "Watch")
	edit := func(options ...option) {
		t.Helper()
		a.send(a.admin, http.MethodPut, "/admin"+path(event), signUpForm(event, options...), http.StatusOK)
	}
	edit(option{"id": 1, "text": "Join", "price_per_player": 6.5}, option{"id": 2, "text": "Watch", "price_per_player": 6.5})
	a.expectActions()
	edit(option{"id": 1, "text": "Join", "max_attendees": 4, "price_per_player": 5}, option{"id": 2, "text": "Watch"})
	edit(option{"id": 1, "text": "Join", "max_attendees": 4, "price_per_player": 5}, option{"id": 2, "text": "Watch"})
	edit(option{"id": 1, "text": "Watch", "max_attendees": 4, "price_per_player": 5}, option{"text": "New", "max_attendees": 1})
	a.expectOptions(event, "Watch: 1 of 4 for 5", "New: 0 of 1 for -")
	a.expectActions(
		`edit padel 1 Doubles: {"options":{"new":[{"id":1,"max_attendees":4,"price_per_player":5,"text":"Join"},{"id":2,"text":"Watch"}],`+
			`"old":[{"id":1,"price_per_player":6.5,"text":"Join"},{"id":2,"price_per_player":6.5,"text":"Watch"}]}}`,
		`edit padel 1 Doubles: {"options":{"new":[{"id":1,"max_attendees":4,"price_per_player":5,"text":"Watch"},{"id":3,"max_attendees":1,"text":"New"}],`+
			`"old":[{"id":1,"max_attendees":4,"price_per_player":5,"text":"Join"},{"id":2,"text":"Watch"}]}}`,
	)
}

// olderForm returns what the edit form of a website from before Wivvus/web#82 sends: everything in
// the response, with the texts of the options, and what someone changed.
func (a *adminTest) olderForm(event *models.Event, changes, padelChanges map[string]any) string {
	a.Helper()
	fields := map[string]any{}
	if err := json.Unmarshal([]byte(a.send(a.admin, http.MethodGet, path(event), "", http.StatusOK)), &fields); err != nil {
		a.Fatal(err)
	}
	texts := []string{}
	for _, o := range fields["options"].([]any) {
		texts = append(texts, o.(map[string]any)["text"].(string))
	}
	fields["options"] = texts
	if padel, ok := fields["padel"].(map[string]any); ok {
		maps.Copy(padel, padelChanges)
		if padel["price_per_player"] == nil {
			padel["currency"] = ""
		}
	}
	maps.Copy(fields, changes)
	body, _ := json.Marshal(fields)
	return string(body)
}

func TestOlderWebsiteEditsOlderEvents(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana, bo := a.user("Ana", "ana@example.com"), a.user("Bo", "bo@example.com")
		event := a.limited(sport, 8, ana, "Short", "Long")
		price := priceText(sport)
		edit := func(changes, padel map[string]any) {
			a.Helper()
			a.send(ana, http.MethodPut, path(event), a.olderForm(event, changes, padel), http.StatusOK)
		}
		edit(map[string]any{"name": "Renamed"}, nil)
		a.expectOptions(event, "Short: 1 of 8 for "+price, "Long: 0 of - for "+price)
		a.choose(bo, event, a.options(event)[1].ID, http.StatusOK)

		// What it changes is what it shows and saves next time.
		edit(map[string]any{"max_attendees": 2, "options": []string{"Short", "Long", "Longer"}}, map[string]any{"price_per_player": 7})
		if sport == models.SportPadel {
			price = "7"
		}
		a.expectOptions(event, "Short: 1 of 2 for "+price, "Long: 1 of - for "+price, "Longer: 0 of - for "+price)
		a.expectLimit(event, 2, "2")
		edit(map[string]any{"options": []string{"Long", "Longer"}}, nil)
		a.expectOptions(event, "Long: 2 of 2 for "+price, "Longer: 0 of - for "+price)
		edit(map[string]any{"max_attendees": nil, "options": []string{}}, map[string]any{"price_per_player": nil})
		a.expectOptions(event, ": 2 of - for -")

		// With an open option, the page of the event must not say that nobody can join.
		a.setLimit(event, 2)
		edit(map[string]any{"options": []string{"Short", "Long"}}, nil)
		if got := a.send(bo, http.MethodGet, path(event)+"/attendees", "", http.StatusOK); !strings.Contains(got, `"max_attendees":null}`) {
			t.Errorf("got %s", got)
		}
	})
}

func TestOlderWebsiteKeepsNewOptions(t *testing.T) {
	everySport(t, func(a *adminTest, sport string) {
		ana := a.user("Ana", "ana@example.com")
		event := a.event(sport, "Loop", futureStart, ana)
		stale := a.olderForm(event, nil, nil) // a form that was open all along
		check := func(price any, want ...string) {
			a.Helper()
			for target, user := range map[string]*models.User{path(event): ana, "/admin" + path(event): a.admin} {
				a.send(user, http.MethodPut, target, a.olderForm(event, map[string]any{"name": "Renamed " + user.Name}, nil), http.StatusOK)
				a.expectOptions(event, want...)
				if got := a.answer(event); got.Name != "Renamed "+user.Name || (sport == models.SportPadel && got.Padel.Currency != "EUR") {
					t.Errorf("saved %+v", got)
				}
				refused := []string{
					a.olderForm(event, map[string]any{"max_attendees": 9}, nil),
					a.olderForm(event, map[string]any{"options": []string{"Else"}}, nil),
				}
				if sport == models.SportPadel {
					refused = append(refused, a.olderForm(event, nil, map[string]any{"price_per_player": 9, "currency": "EUR"}))
				}
				if price != nil {
					refused = append(refused, a.olderForm(event, nil, map[string]any{"currency": "GBP"}))
				}
				for _, body := range append(refused, stale) {
					got := a.send(user, http.MethodPut, target, body, http.StatusConflict)
					if got != `{"error":"each option of this event can now have its own maximum and price. Please reload the page to change them"}` {
						t.Errorf("got %s", got)
					}
				}
				a.expectOptions(event, want...)
			}
		}
		five, shown := priceFor(sport, 5), "-"
		if five != nil {
			shown = "5"
		}
		a.signUp(ana, event, option{"text": "Join", "max_attendees": 4, "price_per_player": five}, option{"text": "Watch"})
		check(five, "Join: 1 of 4 for "+shown, "Watch: 0 of - for -")
		a.expectLimit(event, 1, "null")
		a.signUp(ana, event, option{"id": 1, "text": "Join", "max_attendees": 4}, option{"id": 2, "text": "Watch", "max_attendees": 3, "price_per_player": five})
		check(nil, "Join: 1 of 4 for -", "Watch: 0 of 3 for "+shown)
		a.expectLimit(event, 1, "7")
		a.signUp(ana, event, option{"max_attendees": 4, "price_per_player": priceFor(sport, 5)})
		check(five, ": 1 of 4 for "+shown)
		a.expectLimit(event, 1, "4")
	})
}

// An older website's edit that arrives while options are saved with their own maximum must wait
// and see them, or it would overwrite them.
func TestOlderWebsiteWaitsForNewOptions(t *testing.T) {
	a := newAdminTest(t)
	ana := a.user("Ana", "ana@example.com")
	for prefix, user := range map[string]*models.User{"": ana, "/admin": a.admin} {
		event := a.event(models.SportRun, "Loop", futureStart, ana, "Join", "Watch")
		join, watch := a.options(event)[0].ID, a.options(event)[1].ID
		older := a.olderForm(event, map[string]any{"max_attendees": 9}, nil)
		newer := signUpForm(event, option{"id": join, "text": "Join", "max_attendees": 4}, option{"id": watch, "text": "Watch", "max_attendees": 3})

		// Holds up both edits, so that they are let through in the order in which they arrived.
		other := a.db.Begin()
		defer other.Rollback()
		if err := other.Exec("SELECT 1 FROM events WHERE id = ? FOR UPDATE", event.ID).Error; err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		edit := func(user *models.User, target, body string, want int) {
			wg.Go(func() {
				if w := a.request(user, http.MethodPut, target, "application/json", body); w.Code != want {
					t.Errorf("%s: got %d %s, want %d", target, w.Code, w.Body, want)
				}
			})
		}
		edit(ana, path(event), newer, http.StatusOK)
		a.waitForAllBlocked(other, 1)
		edit(user, prefix+path(event), older, http.StatusConflict)
		a.waitForAllBlocked(other, 2)
		if err := other.Commit().Error; err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		a.expectOptions(event, "Join: 1 of 4 for -", "Watch: 0 of 3 for -")
	}
}

func TestRepeatedCreateKeepsOptions(t *testing.T) {
	a := newAdminTest(t)
	draft := &models.Event{Sport: models.SportPadel, Name: "Doubles", Location: models.Location{Lat: 51.5, Long: -0.1}}
	event := &models.Event{Model: gorm.Model{ID: 1}, Sport: models.SportPadel}
	bo := a.user("Bo", "bo@example.com")
	for i, limit := range []int{4, 5} {
		body := signUpFormWith(draft, map[string]any{"creation_key": testKey}, option{"text": "Join", "max_attendees": limit, "price_per_player": 5}, option{"text": "Watch"})
		a.send(a.admin, http.MethodPost, "/padel", body, http.StatusOK)
		if i == 0 {
			a.choose(bo, event, 2, http.StatusOK)
		}
		a.expectOptions(event, fmt.Sprintf("Join: 1 of %d for 5", limit), "Watch: 1 of - for -")
	}
}

// Newcomers and people who switch compete for the last places of two options.
func TestLastPlacePerOption(t *testing.T) {
	a := newAdminTest(t)
	users := []*models.User{}
	for i := range 24 {
		users = append(users, a.user("Runner", fmt.Sprintf("runner%d@example.com", i)))
	}
	for round := range 10 {
		event := a.event(models.Sports[round%len(models.Sports)], "Loop", futureStart, a.admin)
		a.signUp(a.admin, event, option{"text": "Join", "max_attendees": 4}, option{"text": "Balls", "max_attendees": 1}, option{"text": "Watch"})
		options := a.options(event)
		for _, user := range users[:12] {
			a.choose(user, event, options[2].ID, http.StatusOK)
		}
		var wg sync.WaitGroup
		for i, user := range users {
			wg.Go(func() {
				body, _ := json.Marshal(map[string]any{"option_id": options[i%2].ID})
				if w := a.request(user, http.MethodPost, path(event)+"/attend", "application/json", string(body)); w.Code != http.StatusOK && w.Code != http.StatusConflict {
					t.Errorf("got %d %s", w.Code, w.Body)
				}
			})
		}
		wg.Wait()
		got := a.options(event)
		// Whoever was refused still watches, if they did before.
		if got[0].AttendeeCount != 4 || got[1].AttendeeCount != 1 || got[2].AttendeeCount < 12-4 {
			t.Errorf("%d, %d and %d people", got[0].AttendeeCount, got[1].AttendeeCount, got[2].AttendeeCount)
		}
		for _, user := range users[:12] {
			if !(&models.AttendanceRepo{}).IsAttending(event.ID, user.ID) {
				t.Error("someone who switched is gone")
			}
		}
	}
}
