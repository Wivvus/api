package models

import (
	"errors"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
)

// A failed query must not look like a missing event or an empty list.
func TestEventRepoReportsDatabaseErrors(t *testing.T) {
	defer UseDB(dbtest.Unreachable())()

	er := EventRepo{}
	if _, err := er.FindByID("7"); !errors.Is(err, dbtest.ErrUnreachable) {
		t.Errorf("FindByID error = %v, want %v", err, dbtest.ErrUnreachable)
	}
	if _, err := er.All(Filters{}); !errors.Is(err, dbtest.ErrUnreachable) {
		t.Errorf("All error = %v, want %v", err, dbtest.ErrUnreachable)
	}
	if _, err := er.AllInBounds(BoundingBox{}, Filters{}); !errors.Is(err, dbtest.ErrUnreachable) {
		t.Errorf("AllInBounds error = %v, want %v", err, dbtest.ErrUnreachable)
	}
	if _, err := er.AllByCreator(7); !errors.Is(err, dbtest.ErrUnreachable) {
		t.Errorf("AllByCreator error = %v, want %v", err, dbtest.ErrUnreachable)
	}
}
