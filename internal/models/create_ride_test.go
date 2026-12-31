package models

import (
	"errors"
	"sync"
	"testing"

	"github.com/Wivvus/api/internal/gpx"
)

func newRide(creator uint, name string) *Event {
	ride := newRun(creator, testKey, name)
	ride.Sport = SportRide
	return ride
}

func TestCreateRideSimultaneously(t *testing.T) {
	connectPostgres(t)
	const requests = 30
	var wg sync.WaitGroup
	var mu sync.Mutex
	ids, total := map[uint]bool{}, 0
	for range requests {
		wg.Go(func() {
			er, rr := EventRepo{}, RideDetailsRepo{}
			ride := newRide(1, "Sunday loop")
			_, created, err := er.Create(ride, SportDetails{Ride: &RideDetails{RideType: RideTypeRoad, AvgSpeedKmh: 25}}, texts("Long route"))
			if err != nil {
				t.Errorf("request failed: %v", err)
				return
			}
			// The details must be there as soon as any of the requests is answered.
			if details := rr.ForEvent(ride.ID); details == nil || details.AvgSpeedKmh != 25 {
				t.Errorf("ride details = %+v", details)
			}
			mu.Lock()
			defer mu.Unlock()
			ids[ride.ID] = true
			if created {
				total++
			}
		})
	}
	wg.Wait()
	if n := countRuns(t); len(ids) != 1 || total != 1 || n != 1 {
		t.Errorf("got %d IDs, %d created and %d saved, want 1 of each", len(ids), total, n)
	}
}

func TestRepeatedCreateRide(t *testing.T) {
	connectPostgres(t)
	er, rr := EventRepo{}, RideDetailsRepo{}
	first := newRide(1, "Sunday loop")
	if _, _, err := er.Create(first, SportDetails{Ride: &RideDetails{RideType: RideTypeRoad, AvgSpeedKmh: 25, ElevationGainM: 300}}, SignUp{}); err != nil {
		t.Fatal(err)
	}
	line := gpx.Polyline{{{41, 2}, {42, 3}}}

	// The second repeat arrives after the route was uploaded, which must not count as an edit.
	for _, key := range []string{"gpx/a.gpx", ""} {
		again := newRide(1, "Longer loop")
		_, created, err := er.Create(again, SportDetails{Ride: &RideDetails{RideType: RideTypeGravel, AllSpeeds: true}}, SignUp{})
		if created || err != nil || again.ID != first.ID {
			t.Fatalf("Create = %v, %v with ID %d, want false, nil with ID %d", created, err, again.ID, first.ID)
		}
		details := rr.ForEvent(first.ID)
		if details.RideType != RideTypeGravel || !details.AllSpeeds || details.AvgSpeedKmh != 0 || details.ElevationGainM != 0 {
			t.Errorf("changed details weren't saved: %+v", details)
		}
		if key != "" {
			if _, err := rr.ReplaceRoute(again.ID, key, line, 0); err != nil {
				t.Fatal(err)
			}
		} else if details.RouteGPXKey != "gpx/a.gpx" || len(details.RoutePolyline) != 1 {
			t.Errorf("the repeat changed the route: %+v", details)
		}
	}

	// Someone else can use the same key.
	other := newRide(2, "Other loop")
	if _, created, err := er.Create(other, SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}}, SignUp{}); !created || err != nil || other.ID == first.ID {
		t.Errorf("another user: Create = %v, %v with ID %d", created, err, other.ID)
	}

	first.Name = "Edited"
	if _, err := er.Update(first, SportDetails{Ride: &RideDetails{RideType: RideTypeMTB}}, SignUp{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := er.Create(newRide(1, "Sunday loop"), SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}}, SignUp{}); err != ErrRepeatEdited {
		t.Errorf("repeat after an edit: %v", err)
	}
	if details := rr.ForEvent(first.ID); details.RideType != RideTypeMTB {
		t.Errorf("the repeat undid the edit: %+v", details)
	}
}

func TestCreateWithKeyOfAnotherSport(t *testing.T) {
	for _, first := range Sports {
		t.Run(first, func(t *testing.T) {
			connectPostgres(t)
			er := EventRepo{}
			create := func(sport, name string) error {
				event := newRun(1, testKey, name)
				event.Sport = sport
				_, _, err := er.Create(event, SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}, Padel: validPadel()}, SignUp{})
				return err
			}
			if err := create(first, "First"); err != nil {
				t.Fatal(err)
			}
			for _, second := range Sports {
				if second == first {
					continue
				}
				if err := create(second, "Second"); !errors.Is(err, ErrRepeatSport) {
					t.Errorf("%s: err = %v, want %v", second, err, ErrRepeatSport)
				}
			}
			saved, rides, padel := Event{}, int64(0), int64(0)
			db.First(&saved)
			db.Model(&RideDetails{}).Count(&rides)
			db.Model(&PadelDetails{}).Count(&padel)
			if n := countRuns(t); n != 1 || saved.Name != "First" || saved.Sport != first || (rides == 1) != (first == SportRide) || (padel == 1) != (first == SportPadel) {
				t.Errorf("%d events, %d ride details and %d padel details were saved, with %+v", n, rides, padel, saved)
			}
		})
	}
}
