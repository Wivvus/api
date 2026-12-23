package models

import "testing"

func TestResolveTime(t *testing.T) {
	cases := []struct {
		name    string
		loc     Location
		local   string
		wantTZ  string
		wantUTC string
	}{
		{"London winter", Location{Lat: 51.5074, Long: -0.1278}, "2026-12-24T09:00", "Europe/London", "2026-12-24T09:00:00Z"},
		{"London summer", Location{Lat: 51.5074, Long: -0.1278}, "2026-07-01T09:00", "Europe/London", "2026-07-01T08:00:00Z"},
		{"Madrid", Location{Lat: 40.4168, Long: -3.7038}, "2026-12-24T09:00", "Europe/Madrid", "2026-12-24T08:00:00Z"},
		{"New York", Location{Lat: 40.7128, Long: -74.0060}, "2026-12-24T09:00", "America/New_York", "2026-12-24T14:00:00Z"},
	}
	for _, c := range cases {
		e := &Event{Location: c.loc}
		if err := e.ResolveTime(c.local); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if e.Timezone != c.wantTZ {
			t.Errorf("%s: tz = %q, want %q", c.name, e.Timezone, c.wantTZ)
		}
		if got := e.StartTime.UTC().Format("2006-01-02T15:04:05Z"); got != c.wantUTC {
			t.Errorf("%s: utc = %s, want %s", c.name, got, c.wantUTC)
		}
		if got := e.LocalStartTime().Format("2006-01-02T15:04"); got != c.local {
			t.Errorf("%s: local = %s, want %s", c.name, got, c.local)
		}
	}
	if err := (&Event{}).ResolveTime("garbage"); err == nil {
		t.Error("expected error for invalid local time")
	}
}
