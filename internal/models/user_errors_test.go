package models

import (
	"errors"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"gorm.io/gorm"
)

func TestUserLookupReportsDatabaseErrors(t *testing.T) {
	ur := UserRepo{}
	restore := UseDB(dbtest.Unreachable())
	if _, err := ur.Lookup("7"); !errors.Is(err, dbtest.ErrUnreachable) {
		t.Errorf("Lookup error = %v, want %v", err, dbtest.ErrUnreachable)
	}
	if _, err := ur.Lookup("abc"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("Lookup error for an invalid ID = %v, want %v", err, gorm.ErrRecordNotFound)
	}
	if user := ur.FindByID("7"); user == nil || user.ID != 0 {
		t.Errorf("FindByID = %v, want an empty user", user)
	}
	restore()

	defer UseDB(dbtest.Empty())()
	if _, err := ur.Lookup("7"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("Lookup error for a missing user = %v, want %v", err, gorm.ErrRecordNotFound)
	}
}

// Creating a user after a failed lookup could give someone a second account.
func TestUsersAreOnlyCreatedWhenThereIsNone(t *testing.T) {
	for _, tt := range []struct {
		name        string
		db          *gorm.DB
		wantCreated bool
	}{
		{"no user", dbtest.Empty(), true},
		{"failed lookup", dbtest.Unreachable(), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			created := false
			err := tt.db.Callback().Create().Replace("gorm:create", func(*gorm.DB) { created = true })
			if err != nil {
				t.Fatal(err)
			}
			defer UseDB(tt.db)()
			ur := UserRepo{}
			for name, create := range map[string]func() error{
				"Create": func() error { return ur.Create(&User{OauthID: "google-id"}) },
				"UpsertLocalPassword": func() error {
					_, err := ur.UpsertLocalPassword("zoe@example.com", "hash", "Zoe")
					return err
				},
			} {
				created = false
				err := create()
				if created != tt.wantCreated {
					t.Errorf("%s created a user: %v, want %v", name, created, tt.wantCreated)
				}
				if !tt.wantCreated && !errors.Is(err, dbtest.ErrUnreachable) {
					t.Errorf("%s error = %v, want %v", name, err, dbtest.ErrUnreachable)
				}
			}
		})
	}
}
