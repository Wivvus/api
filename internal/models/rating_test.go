package models

import (
	"bytes"
	"errors"
	"log"
	"slices"
	"strings"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
)

func TestStartRemovesRatingsOfDeletedUsers(t *testing.T) {
	dsn := dbtest.PostgresDSN(t)
	defer UseDB(nil)()
	logs := &bytes.Buffer{}
	output := log.Writer()
	log.SetOutput(logs)
	defer log.SetOutput(output)
	start := func() (logged string) {
		t.Helper()
		if db != nil {
			closeDB(t)
		}
		logs.Reset()
		ConnectDB(dsn)
		return logs.String()
	}
	defer func() { closeDB(t) }()
	// Ratings as "event user", with user 9 missing from the database.
	expect := func(want ...string) {
		t.Helper()
		got := []string{}
		if err := db.Raw("SELECT event_id || ' ' || user_id FROM ratings ORDER BY event_id, user_id").Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("ratings %q, want %q", got, want)
		}
	}
	exec := func(statement string) {
		t.Helper()
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}

	if logged := start(); logged != "" {
		t.Errorf("the first start logged %q", logged)
	}
	exec("INSERT INTO users (id, name, deleted_at) VALUES (1, 'Live', NULL), (2, 'Gone', now()), (3, 'Gone too', now() - interval '1 year'), (4, 'Live too', NULL)")
	exec("INSERT INTO ratings (event_id, user_id, score) VALUES (1, 1, 5), (1, 4, 4), (1, 9, 3)")
	if logged := start(); logged != "" {
		t.Errorf("logged %q without anything to remove", logged)
	}
	expect("1 1", "1 4", "1 9")

	exec("INSERT INTO ratings (event_id, user_id, score, comment) VALUES (1, 2, 1, 'Secret'), (2, 2, 1, ''), (2, 3, 2, ''), (3, 1, 3, '')")
	exec("CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$")
	exec("CREATE TRIGGER refuse BEFORE DELETE ON ratings FOR EACH ROW EXECUTE FUNCTION refuse()")
	if logged := start(); !strings.Contains(logged, "failed to delete the ratings of deleted users: ERROR: refused") || strings.Contains(logged, "Secret") {
		t.Errorf("logged %q about a failure", logged)
	}
	expect("1 1", "1 2", "1 4", "1 9", "2 2", "2 3", "3 1")
	exec("DROP TRIGGER refuse ON ratings")

	if logged := start(); !strings.HasSuffix(logged, " deleted 3 ratings of deleted users\n") || strings.Count(logged, "\n") != 1 {
		t.Errorf("logged %q", logged)
	}
	expect("1 1", "1 4", "1 9", "3 1")
	if logged := start(); logged != "" {
		t.Errorf("the second time logged %q", logged)
	}
	expect("1 1", "1 4", "1 9", "3 1")
}

func closeDB(t *testing.T) {
	t.Helper()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.Close()
}

func TestRatingIsNotSavedIfTheUserCannotBeChecked(t *testing.T) {
	rr := RatingRepo{}
	restore := UseDB(dbtest.Unreachable())
	if err := rr.Upsert(&Rating{EventID: 1, UserID: 1, Score: 3}); !errors.Is(err, dbtest.ErrUnreachable) || errors.Is(err, ErrUserDeleted) {
		t.Errorf("error = %v, want %v", err, dbtest.ErrUnreachable)
	}
	restore()

	connectPostgres(t)
	for user, want := range map[uint]error{1: nil, 9: ErrUserDeleted} {
		if err := rr.Upsert(&Rating{EventID: 1, UserID: user, Score: 3}); !errors.Is(err, want) {
			t.Errorf("user %d: error = %v, want %v", user, err, want)
		}
		if saved := rr.FindByEventAndUser(1, user) != nil; saved != (want == nil) {
			t.Errorf("user %d: saved is %v", user, saved)
		}
	}
}
