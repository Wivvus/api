package models

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wivvus/api/internal/dbtest"
	"gorm.io/gorm"
)

func TestValidateCreationKey(t *testing.T) {
	if err := ValidateCreationKey(nil); err != nil {
		t.Errorf("no key: %v", err)
	}
	for _, key := range []string{strings.Repeat("a", 16), strings.Repeat("Z", 64), "0f8fad5b-d9cb-469f-a165-70867728950e"} {
		if err := ValidateCreationKey(&key); err != nil {
			t.Errorf("%q: %v", key, err)
		}
	}
	for _, key := range []string{"", strings.Repeat("a", 15), strings.Repeat("a", 65), "0123456789abcdef\n", "0123456789 abcdef", "0123456789abcdé0", "0123456789abcdef\x00"} {
		if ValidateCreationKey(&key) == nil {
			t.Errorf("%q was accepted", key)
		}
	}
}

func TestCreationKeyIsNotInJSON(t *testing.T) {
	key := "0123456789abcdef"
	b, err := json.Marshal(Event{CreationKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), key) {
		t.Errorf("event includes its creation key: %s", b)
	}
}

// connectPostgres makes the repos use a Postgres schema during the test, which only has
// users 1 and 2.
func connectPostgres(t *testing.T) {
	dsn := dbtest.PostgresDSN(t)
	restore := UseDB(nil)
	ConnectDB(dsn)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(20)
	if err := db.Create([]*User{{Name: "One"}, {Name: "Two"}}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sqlDB.Close()
		restore()
	})
}

const testKey = "0123456789abcdef"

func newRun(creator uint, key, name string) *Event {
	run := &Event{Sport: SportRun, Name: name, StartTime: time.Now().Add(48 * time.Hour), Timezone: "UTC", CreatorUserID: creator}
	if key != "" {
		run.CreationKey = &key
	}
	return run
}

// texts is what websites that only know options as texts send.
func texts(options ...string) SignUp {
	return SignUp{Legacy: LegacySignUp{Texts: options}}
}

func optionsOf(t *testing.T, eventID uint) []*EventOptionAPI {
	t.Helper()
	options, err := loadOptions(db, &Event{Model: gorm.Model{ID: eventID}}, nil)
	if err != nil {
		t.Error(err)
	}
	return textsAPI(options)
}

// choiceOf returns the option that is stored for someone attending.
func choiceOf(eventID, userID uint) *uint {
	attendance := Attendance{}
	db.First(&attendance, "event_id = ? AND user_id = ?", eventID, userID)
	return attendance.EventOptionID
}

func mustCreate(t *testing.T, run *Event, options ...string) (created bool) {
	t.Helper()
	er := EventRepo{}
	_, created, err := er.Create(run, SportDetails{}, texts(options...))
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func countRuns(t *testing.T) int64 {
	t.Helper()
	var n int64
	if err := db.Unscoped().Model(&Event{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateRunSimultaneously(t *testing.T) {
	connectPostgres(t)
	const requests = 50
	runs := make([]*Event, requests)
	created := make([]bool, requests)
	errs := make([]error, requests)
	var wg sync.WaitGroup
	for i := range requests {
		wg.Go(func() {
			er := EventRepo{}
			runs[i] = newRun(1, testKey, "Hill reps")
			_, created[i], errs[i] = er.Create(runs[i], SportDetails{}, texts("5 km", "10 km"))
			// Everything must be there as soon as any of the requests is answered.
			ar := AttendanceRepo{}
			if n := len(optionsOf(t, runs[i].ID)); n != 2 {
				t.Errorf("run has %d options, want 2", n)
			}
			if !ar.IsAttending(runs[i].ID, 1) {
				t.Error("creator isn't attending")
			}
		})
	}
	wg.Wait()
	total := 0
	for i := range requests {
		if errs[i] != nil {
			t.Errorf("request failed: %v", errs[i])
		}
		if runs[i].ID != runs[0].ID {
			t.Errorf("got run %d and run %d", runs[0].ID, runs[i].ID)
		}
		if created[i] {
			total++
		}
	}
	if n := countRuns(t); total != 1 || n != 1 {
		t.Errorf("%d requests created a run and %d were saved, want 1", total, n)
	}
}

func TestCreateRunSeparately(t *testing.T) {
	connectPostgres(t)
	for _, run := range []*Event{
		newRun(1, testKey, "Hill reps"),
		newRun(2, testKey, "Hill reps"),
		newRun(1, testKey+"0", "Hill reps"),
		newRun(1, "", "Hill reps"),
		newRun(1, "", "Hill reps"),
	} {
		if !mustCreate(t, run) {
			t.Error("run wasn't created")
		}
	}
	if n := countRuns(t); n != 5 {
		t.Errorf("%d runs were saved, want 5", n)
	}
}

func TestRepeatedCreateRun(t *testing.T) {
	connectPostgres(t)
	ar := AttendanceRepo{}
	first := newRun(1, testKey, "Hill reps")
	mustCreate(t, first, "5 km", "10 km")
	options := optionsOf(t, first.ID)
	if err := ar.Attend(first.ID, 2, &options[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := ar.Drop(first.ID, 1); err != nil {
		t.Fatal(err)
	}

	same := newRun(1, testKey, "Hill reps")
	if mustCreate(t, same, "5 km", "10 km") {
		t.Error("the same run was created again")
	}
	if same.ID != first.ID || !same.CreatedAt.Equal(first.CreatedAt.Truncate(time.Microsecond)) {
		t.Errorf("got run %d from %v, want %d from %v", same.ID, same.CreatedAt, first.ID, first.CreatedAt)
	}
	if after := optionsOf(t, first.ID); len(after) != 2 || *after[0] != *options[0] || *after[1] != *options[1] {
		t.Error("options changed")
	}
	if id := choiceOf(first.ID, 2); id == nil || *id != options[1].ID {
		t.Error("an attendee's option changed")
	}
	if ar.IsAttending(first.ID, 1) {
		t.Error("the creator is attending again")
	}

	// More than one changed repeat is possible.
	for _, name := range []string{"Longer hill reps", "Flat reps"} {
		if mustCreate(t, newRun(1, testKey, name), "10 km") {
			t.Error("a changed run was created again")
		}
		er := EventRepo{}
		runs, err := er.AllByCreator(1)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) != 1 || runs[0].ID != first.ID || runs[0].Name != name {
			t.Errorf("changes to %q weren't saved", name)
		}
		if after := optionsOf(t, first.ID); len(after) != 1 || *after[0] != *options[1] {
			t.Error("changed options weren't saved")
		}
	}
}

func TestRepeatedCreateRunRefused(t *testing.T) {
	tests := []struct {
		name   string
		change func(run *Event) error
		want   error
	}{
		{"deleted", func(run *Event) error { return db.Delete(run).Error }, ErrRepeatDeleted},
		{"started", func(run *Event) error {
			return db.Model(run).UpdateColumn("start_time", time.Now().Add(-time.Minute)).Error
		}, ErrRepeatStarted},
		{"edited", func(run *Event) error {
			er := EventRepo{}
			run.Name = "Edited"
			_, err := er.Update(run, SportDetails{}, SignUp{})
			return err
		}, ErrRepeatEdited},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			connectPostgres(t)
			run := newRun(1, testKey, "Hill reps")
			mustCreate(t, run)
			if err := tt.change(run); err != nil {
				t.Fatal(err)
			}
			before, after := Event{}, Event{}
			db.Unscoped().First(&before)
			er := EventRepo{}
			_, created, err := er.Create(newRun(1, testKey, "Hill reps"), SportDetails{}, SignUp{})
			if created || err != tt.want {
				t.Errorf("Create = %v, %v, want false, %v", created, err, tt.want)
			}
			db.Unscoped().First(&after)
			if n := countRuns(t); n != 1 || after.Name != before.Name || after.DeletedAt != before.DeletedAt || !after.StartTime.Equal(before.StartTime) {
				t.Errorf("the saved run changed from %+v to %+v (%d saved)", before, after, n)
			}
		})
	}
}

// A repeat must wait to find out whether the first request succeeds.
func TestCreateRunWaitsForFirstRequest(t *testing.T) {
	for _, commit := range []bool{true, false} {
		t.Run(map[bool]string{true: "saved", false: "rolled back"}[commit], func(t *testing.T) {
			connectPostgres(t)
			first := newRun(1, testKey, "First")
			tx := db.Begin()
			defer tx.Rollback()
			if err := tx.Create(first).Error; err != nil {
				t.Fatal(err)
			}

			second := newRun(1, testKey, "Second")
			var created bool
			done := make(chan error, 1)
			go func() {
				er := EventRepo{}
				var err error
				_, created, err = er.Create(second, SportDetails{}, texts("5 km"))
				done <- err
			}()
			waitForLock(t, done)

			end := tx.Rollback
			if commit {
				end = tx.Commit
			}
			if err := end().Error; err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if created == commit || (second.ID == first.ID) != commit {
				t.Errorf("created = %v with ID %d, and the first ID was %d", created, second.ID, first.ID)
			}
			if n := countRuns(t); n != 1 {
				t.Errorf("%d runs were saved, want 1", n)
			}
		})
	}
}

// waitForLock returns when a query in the test's schema is waiting for another transaction.
func waitForLock(t *testing.T, done <-chan error) {
	t.Helper()
	for range 500 {
		select {
		case err := <-done:
			t.Fatalf("Create didn't wait: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		var waiting int64
		err := db.Raw(`SELECT count(*) FROM pg_locks l JOIN pg_locks r ON r.pid = l.pid
			WHERE NOT l.granted AND r.relation = 'events'::regclass`).Scan(&waiting).Error
		if err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
	}
	t.Fatal("Create neither finished nor waited")
}

func TestMigrateExistingEvents(t *testing.T) {
	connectPostgres(t)
	mustCreate(t, newRun(1, "", "Before"))
	mustCreate(t, newRun(1, "", "Before"))
	// The schema without creation keys and limits.
	if err := db.Exec("ALTER TABLE events DROP COLUMN creation_key, DROP COLUMN max_attendees").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.AutoMigrate(&Event{}); err != nil {
			t.Fatal(err)
		}
	}
	var limited int64
	if db.Model(&Event{}).Where("max_attendees IS NOT NULL").Count(&limited); limited != 0 {
		t.Errorf("%d existing runs have a limit", limited)
	}
	mustCreate(t, newRun(1, testKey, "After"))
	err := db.Create(newRun(1, testKey, "After")).Error
	if err == nil || !strings.Contains(err.Error(), "idx_events_creation_key") {
		t.Errorf("saving a key twice returned %v, want a unique index violation", err)
	}
	if n := countRuns(t); n != 3 {
		t.Errorf("there are %d runs, want 3", n)
	}
}
