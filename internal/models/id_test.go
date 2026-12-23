package models

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestParseID(t *testing.T) {
	if id, err := parseID("42"); err != nil || id != 42 {
		t.Errorf("parseID(42) = %d, %v", id, err)
	}
	for _, s := range []string{"", " 1", "-1", "+1", "1.5", "abc", "1 OR 1=1", "id in (1,2)", "9223372036854775808"} {
		if _, err := parseID(s); err == nil {
			t.Errorf("parseID(%q) should fail", s)
		}
	}
}

// db is nil here, so these panic if an unparsed ID ever reaches GORM.
func TestFindByIDRejectsSQL(t *testing.T) {
	const id = "id in (1,2)"
	if e, err := (&EventRepo{}).FindByID(id); e != nil || !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("EventRepo.FindByID = %v, %v, want nil, ErrRecordNotFound", e, err)
	}
	if _, err := (&EventRepo{}).DeleteByID(id); err == nil {
		t.Error("EventRepo.DeleteByID should fail")
	}
	if u := (&UserRepo{}).FindByID(id); u == nil || u.ID != 0 {
		t.Errorf("UserRepo.FindByID = %v, want empty user", u)
	}
}
