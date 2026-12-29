package models

import (
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// filterSQL returns the listing query for the filters, without a database.
func filterSQL(t *testing.T, f Filters) string {
	t.Helper()
	dry, err := gorm.Open(postgres.Open("host=localhost"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return dry.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return applyFilters(tx, f).Find(&Events{})
	})
}

func TestApplyFilters(t *testing.T) {
	const join = "LEFT JOIN ride_details"
	const padelJoin = "LEFT JOIN padel_details"
	cases := []struct {
		name    string
		filters Filters
		want    []string
		notWant []string
	}{
		{"all sports", Filters{}, nil, []string{"sport", join, padelJoin}},
		{"runs", Filters{Sport: SportRun}, []string{"sport = 'run'"}, []string{join}},
		{"pace leaves other sports alone", Filters{MinPace: 5, MaxPace: 6}, []string{
			"AND (sport <> 'run' OR all_paces = true OR pace_min_km >= 5)",
			"AND (sport <> 'run' OR all_paces = true OR pace_min_km <= 6)",
		}, []string{join}},
		{"speed leaves other sports alone", Filters{MinSpeed: 20, MaxSpeed: 30}, []string{
			join,
			"AND (sport <> 'ride' OR all_speeds = true OR avg_speed_kmh >= 20)",
			"AND (sport <> 'ride' OR all_speeds = true OR avg_speed_kmh <= 30)",
		}, nil},
		{"length leaves padel alone", Filters{MinLength: 5, MaxLength: 10}, []string{
			"AND (sport = 'padel' OR distance_km >= 5)",
			"AND (sport = 'padel' OR distance_km <= 10)",
		}, []string{join, padelJoin}},
		{"level leaves other sports alone", Filters{Level: PadelLevelBeginner}, []string{
			padelJoin, "AND (sport <> 'padel' OR padel_details.level IN ('beginner','all'))",
		}, []string{join}},
		{"level with ride type", Filters{Level: PadelLevelBeginner, RideType: RideTypeRoad}, []string{join, padelJoin}, nil},
		{"ride type", Filters{Sport: SportRide, RideType: RideTypeGravel}, []string{
			join, "sport = 'ride'", "AND (sport <> 'ride' OR ride_type = 'gravel')",
		}, nil},
	}
	for _, c := range cases {
		sql := filterSQL(t, c.filters)
		for _, w := range append(c.want, "start_time >= ", "ORDER BY events.start_time, events.id", `"events"."deleted_at" IS NULL`) {
			if !strings.Contains(sql, w) {
				t.Errorf("%s: missing %q in %s", c.name, w, sql)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(sql, w) {
				t.Errorf("%s: unexpected %q in %s", c.name, w, sql)
			}
		}
	}
}
