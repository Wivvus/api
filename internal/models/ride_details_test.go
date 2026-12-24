package models

import (
	"errors"
	"strings"
	"testing"

	"github.com/Wivvus/api/internal/dbtest"
	"github.com/Wivvus/api/internal/gpx"
	"gorm.io/gorm"
)

func TestReplaceRouteAfterRemoval(t *testing.T) {
	line := gpx.Polyline{{{41, 2}, {42, 3}}}
	for _, stored := range []string{"", "gpx/old.gpx"} {
		ride := &RideDetails{RouteGPXKey: stored}
		before := ride.RouteRemovals

		// Uploads don't affect each other.
		for _, key := range []string{"gpx/a.gpx", "gpx/b.gpx"} {
			if err := ride.replaceRoute(key, line, before); err != nil || ride.RouteGPXKey != key || ride.RoutePolyline == nil {
				t.Errorf("upload: %+v, %v", ride, err)
			}
		}

		ride.RouteGPXKey = stored
		if err := ride.replaceRoute("", nil, 0); err != nil || ride.RouteGPXKey != "" || ride.RoutePolyline != nil {
			t.Errorf("removal: %+v, %v", ride, err)
		}
		if err := ride.replaceRoute("gpx/late.gpx", line, before); !errors.Is(err, ErrRouteRemoved) || ride.RouteGPXKey != "" || ride.RoutePolyline != nil {
			t.Errorf("upload from before the removal: %+v, %v", ride, err)
		}
		if err := ride.replaceRoute("gpx/new.gpx", line, ride.RouteRemovals); err != nil || ride.RouteGPXKey != "gpx/new.gpx" {
			t.Errorf("upload from after the removal: %+v, %v", ride, err)
		}
	}
}

func TestEditingRideKeepsRoute(t *testing.T) {
	sql := dbtest.Unreachable().ToSQL(func(tx *gorm.DB) *gorm.DB {
		if err := saveRideDetails(tx, 7, &RideDetails{RideType: RideTypeRoad}); err != nil {
			t.Error(err)
		}
		return tx
	})
	_, update, found := strings.Cut(sql, "DO UPDATE SET")
	if !found || !strings.Contains(update, "route_url") {
		t.Fatalf("unexpected SQL: %s", sql)
	}
	update, _, _ = strings.Cut(update, "RETURNING")
	for _, column := range []string{"route_gpx_key", "route_polyline", "route_removals"} {
		if strings.Contains(update, column) {
			t.Errorf("an edit changes %s: %s", column, update)
		}
	}
}
