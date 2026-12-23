package models

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var errUnreachable = errors.New("database unreachable")

// unreachable is a database that refuses every connection.
type unreachable struct{}

func (unreachable) Connect(context.Context) (driver.Conn, error) { return nil, errUnreachable }
func (unreachable) Driver() driver.Driver                        { return nil }

// A failed query must not look like a missing event or an empty list.
func TestEventRepoReportsDatabaseErrors(t *testing.T) {
	broken, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(unreachable{})}),
		&gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	original := db
	db = broken
	defer func() { db = original }()

	er := EventRepo{}
	if _, err := er.FindByID("7"); !errors.Is(err, errUnreachable) {
		t.Errorf("FindByID error = %v, want %v", err, errUnreachable)
	}
	if _, err := er.All(Filters{}); !errors.Is(err, errUnreachable) {
		t.Errorf("All error = %v, want %v", err, errUnreachable)
	}
	if _, err := er.AllInBounds(BoundingBox{}, Filters{}); !errors.Is(err, errUnreachable) {
		t.Errorf("AllInBounds error = %v, want %v", err, errUnreachable)
	}
}
