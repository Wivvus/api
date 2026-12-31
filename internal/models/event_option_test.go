package models

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
)

func TestMatchOptions(t *testing.T) {
	// Each existing option's ID is its position in the list, starting from 1.
	type wanted struct {
		id   uint
		text string
	}
	tests := []struct {
		name     string
		existing []string
		wanted   []wanted
		wantIDs  []uint // 0 means a new option, or one without a text
	}{
		{"unchanged", []string{"A", "B"}, []wanted{{0, "A"}, {0, "B"}}, []uint{1, 2}},
		{"reordered", []string{"A", "B"}, []wanted{{0, "B"}, {0, "A"}}, []uint{2, 1}},
		{"added first", []string{"A", "B"}, []wanted{{0, "C"}, {0, "A"}, {0, "B"}}, []uint{0, 1, 2}},
		{"removed", []string{"A", "B", "C"}, []wanted{{0, "B"}, {0, "C"}}, []uint{2, 3}},
		{"renamed", []string{"A", "B"}, []wanted{{0, "A"}, {0, "b"}}, []uint{1, 0}},
		{"all removed", []string{"A", "B"}, []wanted{{0, ""}}, []uint{0}},
		{"first options", nil, []wanted{{0, "A"}, {0, "B"}}, []uint{0, 0}},
		{"none before or after", nil, []wanted{{0, ""}}, []uint{0}},
		{"duplicates unchanged", []string{"A", "A", "B"}, []wanted{{0, "A"}, {0, "A"}, {0, "B"}}, []uint{1, 2, 3}},
		{"duplicate added", []string{"A", "B"}, []wanted{{0, "A"}, {0, "A"}, {0, "B"}}, []uint{1, 0, 2}},
		{"duplicate removed", []string{"A", "A", "B"}, []wanted{{0, "A"}, {0, "B"}}, []uint{1, 3}},
		{"renamed by ID", []string{"A", "B"}, []wanted{{1, "A"}, {2, "b"}}, []uint{1, 2}},
		{"texts swapped by ID", []string{"A", "B"}, []wanted{{1, "B"}, {2, "A"}}, []uint{1, 2}},
		{"ID before text", []string{"A", "B"}, []wanted{{0, "A"}, {1, "C"}}, []uint{0, 1}},
		{"text removed by ID", []string{"A"}, []wanted{{1, ""}}, []uint{0}},
		{"unknown ID", []string{"A"}, []wanted{{2, "A"}}, nil},
		{"ID twice", []string{"A"}, []wanted{{1, "A"}, {1, "B"}}, nil},
		{"ID without options", nil, []wanted{{1, "A"}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rows, options []*EventOption
			for i, text := range tt.existing {
				rows = append(rows, &EventOption{ID: uint(i + 1), EventID: 7, Text: text, SortOrder: i})
			}
			for _, w := range tt.wanted {
				options = append(options, &EventOption{ID: w.id, Text: w.text})
			}

			got, err := matchOptions(completeOptions(&Event{}, nil, rows), options)

			if tt.wantIDs == nil {
				if err != ErrUnknownOption {
					t.Errorf("got %v, want %v", err, ErrUnknownOption)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var ids []uint
			for i, opt := range got {
				ids = append(ids, opt.ID)
				if opt.SortOrder != i || opt.Text != tt.wanted[i].text {
					t.Errorf("option %d is %+v", i, opt)
				}
				if options[i].ID != tt.wanted[i].id {
					t.Error("the request changed")
				}
			}
			if !reflect.DeepEqual(ids, tt.wantIDs) {
				t.Errorf("option IDs = %v, want %v", ids, tt.wantIDs)
			}
		})
	}
}

func TestReadAndValidateSignUpOptions(t *testing.T) {
	const (
		none     = "there must be at least one sign-up option"
		text     = "every sign-up option must have a text, which can only be empty if there is no other option"
		noMax    = "say what the maximum number of people is, or leave it empty"
		noPrice  = "say what the price per player is, or leave it empty"
		onlyMax  = "the maximum number of people must be a whole number between 2 and 10,000, or empty for no limit"
		firstMax = `the maximum number of people for "A" must be a whole number between 2 and 10,000, or empty for no limit, as the organiser takes the first option`
		otherMax = `the maximum number of people for "B" must be a whole number between 1 and 10,000, or empty for no limit`
		price    = "price per player must be a number above 0 and up to 1,000, with at most two decimals, or empty"
		priceB   = `the price per player for "B" must be a number above 0 and up to 1,000, with at most two decimals, or empty`
		noSport  = "only padel events can have a price"
		unknown  = "one of the sign-up options no longer exists, please reload the page and try again"
		currency = "currency must be one of EUR, GBP, USD, CHF, SEK, NOK, DKK, PLN, MAD"
	)
	single := func(values string) string { return `[{"text":"",` + values + `}]` }
	second := func(values string) string {
		return `[{"id":1,"text":"A","max_attendees":4,"price_per_player":null},{"id":null,"text":" B ",` + values + `}]`
	}
	for _, tt := range []struct{ body, padel, run string }{
		{`null`, none, none},
		{`[]`, none, none},
		{`{}`, none, none},
		{`["A"]`, none, none},
		{`[null]`, text, text},
		{`[{"max_attendees":4,"price_per_player":null}]`, text, text},
		{`[{"text":7,"max_attendees":4,"price_per_player":null}]`, text, text},
		{`[{"text":"A\u0000","max_attendees":4,"price_per_player":null}]`, text, text},
		{`[{"text":"A","max_attendees":4,"price_per_player":null},{"text":" ","max_attendees":4,"price_per_player":null}]`, text, text},
		{`[{"id":0,"text":"A","max_attendees":4,"price_per_player":null}]`, unknown, unknown},
		{`[{"id":-1,"text":"A","max_attendees":4,"price_per_player":null}]`, unknown, unknown},
		{`[{"id":"1","text":"A","max_attendees":4,"price_per_player":null}]`, unknown, unknown},
		{single(`"max_attendees":null,"price_per_player":null`), "", ""},
		{single(`"max_attendees":2,"price_per_player":null`), "", ""},
		{single(`"max_attendees":10000,"price_per_player":null`), "", ""},
		{single(`"max_attendees":1,"price_per_player":null`), onlyMax, onlyMax},
		{single(`"max_attendees":10001,"price_per_player":null`), onlyMax, onlyMax},
		{single(`"max_attendees":2.5,"price_per_player":null`), onlyMax, onlyMax},
		{single(`"max_attendees":"4","price_per_player":null`), onlyMax, onlyMax},
		{single(`"price_per_player":null`), noMax, noMax},
		{single(`"max_attendees":4`), noPrice, ""},
		{single(`"max_attendees":4,"price_per_player":5`), "", noSport},
		{single(`"max_attendees":4,"price_per_player":0`), price, noSport},
		{single(`"max_attendees":4,"price_per_player":"5"`), price, noSport},
		{second(`"max_attendees":1,"price_per_player":null`), "", ""},
		{second(`"max_attendees":0,"price_per_player":null`), otherMax, otherMax},
		{second(`"max_attendees":10001,"price_per_player":null`), otherMax, otherMax},
		{second(`"max_attendees":1.5,"price_per_player":null`), otherMax, otherMax},
		{second(`"max_attendees":null,"price_per_player":6.55`), "", noSport},
		{second(`"max_attendees":null,"price_per_player":1000`), "", noSport},
		{second(`"max_attendees":null,"price_per_player":1000.01`), priceB, noSport},
		{second(`"max_attendees":null,"price_per_player":6.555`), priceB, noSport},
		{second(`"max_attendees":null,"price_per_player":-5`), priceB, noSport},
		{`[{"text":"A","max_attendees":1,"price_per_player":null},{"text":"B","max_attendees":4,"price_per_player":null}]`, firstMax, firstMax},
		{`[{"text":"A","max_attendees":"x","price_per_player":null},{"text":"B","max_attendees":4,"price_per_player":null}]`, firstMax, firstMax},
	} {
		for sport, want := range map[string]string{SportPadel: tt.padel, SportRun: tt.run, SportRide: tt.run} {
			options, err := ReadSignUpOptions([]byte(tt.body), sport)
			if err == nil {
				details := SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}, Padel: validPadel()}
				err = ValidateEvent(validEvent(sport), details, SignUp{Options: options})
			}
			if errorText(err) != want {
				t.Errorf("%s %s: got %q, want %q", sport, tt.body, errorText(err), want)
			}
		}
	}

	// The currency is needed if any option has a price, and otherwise removed.
	for _, tt := range []struct {
		price          *float64
		currency, want string
		err            string
	}{{ptr(5.0), "GBP", "GBP", ""}, {ptr(5.0), "", "", currency}, {nil, "GBP", "", ""}, {nil, "x", "", ""}} {
		padel := validPadel()
		padel.Currency = tt.currency
		options := []*EventOption{{Text: "A"}, {Text: "B", PricePerPlayer: tt.price}}
		err := ValidateEvent(validEvent(SportPadel), SportDetails{Padel: padel}, SignUp{Options: options})
		if errorText(err) != tt.err || padel.Currency != tt.want || padel.PricePerPlayer != nil {
			t.Errorf("%v %s: got %v with %+v", tt.price, tt.currency, err, padel)
		}
	}
}

func TestLegacyMax(t *testing.T) {
	five, huge := &EventOption{MaxAttendees: ptr(5)}, &EventOption{MaxAttendees: ptr(9000)}
	open := &EventOption{}
	old, perOption := &Event{MaxAttendees: ptr(5)}, &Event{MaxAttendees: ptr(5), PerOption: true}
	for _, tt := range []struct {
		name         string
		event        *Event
		options      []*EventOption
		counts       []int64
		form, onPage string
	}{
		{"one", old, []*EventOption{five}, []int64{5}, "5", "5"},
		{"old, first full", old, []*EventOption{five, open}, []int64{5, 0}, "5", "null"},
		{"old, second taken", old, []*EventOption{five, open}, []int64{1, 4}, "5", "null"},
		{"old, few people", old, []*EventOption{five, open}, []int64{1, 3}, "5", "5"},
		{"one with an open option", perOption, []*EventOption{five, open}, []int64{5, 0}, "null", "null"},
		{"all full", perOption, []*EventOption{five, five}, []int64{5, 5}, "10", "10"},
		{"too many in one", perOption, []*EventOption{five, five}, []int64{8, 2}, "10", "null"},
		{"more than a form accepts", perOption, []*EventOption{huge, huge}, []int64{1, 1}, "null", "null"},
	} {
		form, _ := json.Marshal(legacyMax(tt.event, tt.options))
		onPage, _ := json.Marshal(legacyMaxOnPage(tt.event, tt.options, tt.counts))
		if string(form) != tt.form || string(onPage) != tt.onPage {
			t.Errorf("%s: got %s and %s, want %s and %s", tt.name, form, onPage, tt.form, tt.onPage)
		}
	}
}

// The limit of events from before options had their own is for the first option, and the price
// for all of them. Nothing is changed for that, so it doesn't matter when the upgrade stops, or
// whether the version before it is still saving events.
func TestUpgradeToSignUpOptions(t *testing.T) {
	dsn := dbtest.PostgresDSN(t)
	defer UseDB(nil)()
	ConnectDB(dsn)
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	save := func(first int) {
		t.Helper()
		exec(fmt.Sprintf(`INSERT INTO users (id, name) VALUES (%d, 'One')`, first))
		for i, sport := range []string{SportPadel, SportPadel, SportRun, SportRun} {
			exec(fmt.Sprintf(`INSERT INTO events (id, created_at, updated_at, sport, name, creator_user_id, max_attendees) VALUES (%d, now(), now(), '%s', 'Old', %d, 8)`, first+i, sport, first))
			exec(fmt.Sprintf(`INSERT INTO attendances (event_id, user_id) VALUES (%d, %d)`, first+i, first))
			if sport == SportPadel {
				exec(fmt.Sprintf(`INSERT INTO padel_details VALUES (%d, true, NULL, NULL, 90, true, 'Club', '', 6.5, 'EUR')`, first+i))
			}
			if i%2 == 0 {
				exec(fmt.Sprintf(`INSERT INTO event_options (event_id, text, sort_order) VALUES (%[1]d, 'B', 1), (%[1]d, 'A', 0)`, first+i))
			}
		}
	}
	contents := func() (rows []string) {
		for _, table := range []string{"events", "event_options", "padel_details", "attendances"} {
			var found []string
			if err := db.Raw("SELECT to_jsonb(t)::text FROM " + table + " t ORDER BY 1").Scan(&found).Error; err != nil {
				t.Fatal(err)
			}
			rows = append(rows, found...)
		}
		return rows
	}
	check := func(first uint) {
		t.Helper()
		var events Events
		if err := db.Order("id").Find(&events, "id >= ?", first).Error; err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{
			`[["A",8,6.5,1],["B",null,6.5,0]]`, `[["",8,6.5,1]]`, `[["A",8,null,1],["B",null,null,0]]`, `[["",8,null,1]]`,
		} {
			got := [][]any{}
			answer, err := events[i].ToAPI()
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range answer.SignUpOptions {
				got = append(got, []any{o.Text, o.MaxAttendees, o.PricePerPlayer, o.AttendeeCount})
			}
			if text, _ := json.Marshal(got); string(text) != want || *answer.MaxAttendees != 8 || events[i].PerOption {
				t.Errorf("event %d has %s, want %s", events[i].ID, text, want)
			}
		}
	}

	exec("ALTER TABLE events DROP COLUMN per_option")
	exec("ALTER TABLE event_options DROP COLUMN max_attendees, DROP COLUMN price_per_player")
	save(100)
	// It stopped after the first of these tables.
	if err := db.AutoMigrate(&Event{}); err != nil {
		t.Fatal(err)
	}
	ConnectDB(dsn)
	check(100)
	upgraded := contents()
	ConnectDB(dsn)
	if again := contents(); !reflect.DeepEqual(again, upgraded) {
		t.Errorf("starting again changed\n%s\nto\n%s", upgraded, again)
	}
	save(200)
	check(200)
}
