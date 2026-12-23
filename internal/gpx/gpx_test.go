package gpx

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

const header = `<?xml version="1.0" encoding="UTF-8"?><gpx version="1.1" xmlns="http://www.topografix.com/GPX/1/1">`

// segment returns a track segment going north, 0.001 degrees (111 m) per point,
// with the given elevations.
func segment(lat float64, elevations ...float64) string {
	b := strings.Builder{}
	b.WriteString("<trkseg>")
	for i, ele := range elevations {
		fmt.Fprintf(&b, `<trkpt lat="%.6f" lon="2"><ele>%g</ele></trkpt>`, lat+float64(i)/1000, ele)
	}
	b.WriteString("</trkseg>")
	return b.String()
}

func track(segments ...string) string {
	return header + "<trk>" + strings.Join(segments, "") + "</trk></gpx>"
}

func TestParse(t *testing.T) {
	const (
		trackPoints = `<trkseg><trkpt lat="41" lon="2"/><trkpt lat="41.1" lon="2"/></trkseg>`
		routePoints = `<rtept lat="41" lon="2"/><rtept lat="41.2" lon="2"/>`
	)
	cases := []struct {
		name     string
		file     string
		distance float64
		gain     float64
		lines    int
	}{
		{"1.1 track", header + "<trk>" + trackPoints + "</trk></gpx>", 11.1, 0, 1},
		{"1.0 track", `<gpx version="1.0" xmlns="http://www.topografix.com/GPX/1/0"><trk>` + trackPoints + "</trk></gpx>", 11.1, 0, 1},
		{"no namespace", "<gpx><trk>" + trackPoints + "</trk></gpx>", 11.1, 0, 1},
		{"namespace prefix", `<g:gpx xmlns:g="http://www.topografix.com/GPX/1/1"><g:rte><g:rtept lat="41" lon="2"/><g:rtept lat="41.1" lon="2"/></g:rte></g:gpx>`, 11.1, 0, 1},
		{"byte order mark", "\ufeff" + header + "<trk>" + trackPoints + "</trk></gpx>", 11.1, 0, 1},
		{"route", header + "<rte>" + routePoints + "</rte></gpx>", 22.2, 0, 1},
		{"route planned for the track", header + "<rte>" + routePoints + "</rte><trk>" + trackPoints + "</trk></gpx>", 11.1, 0, 1},
		{"route with an empty track", header + "<trk><trkseg/></trk><rte>" + routePoints + "</rte></gpx>", 22.2, 0, 1},
		{"gap between segments", track(segment(41, 0, 100), segment(42, 500, 600)), 0.2, 200, 2},
		{"pause between segments", track(segment(41, 0, 3), segment(41.0012, 3, 6)), 0.2, 6, 1},
		{"several tracks", header + "<trk>" + segment(41, 0, 0) + "</trk><trk>" + segment(42, 0, 0) + "</trk></gpx>", 0.2, 0, 2},
		{"unknown elevations", track(segment(41, 10, math.NaN(), -32768, 30)), 0.3, 20, 1},
		{"old encoding", `<?xml version="1.0" encoding="ISO-8859-1"?><gpx><name>Vall` + "\xe8" + `s</name><trk>` + trackPoints + "</trk></gpx>", 11.1, 0, 1},
		{"extensions named like GPX elements", `<gpx xmlns="http://www.topografix.com/GPX/1/1" xmlns:x="x"><x:trk><x:trkseg><x:trkpt lat="bad"/></x:trkseg></x:trk><trk><extensions><trkseg><trkpt/></trkseg></extensions>` + trackPoints + "</trk></gpx>", 11.1, 0, 1},
	}
	for _, c := range cases {
		route, err := Parse(strings.NewReader(c.file))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if route.DistanceKm != c.distance || route.ElevationGainM != c.gain || len(route.Polyline) != c.lines {
			t.Errorf("%s: got %v km, %v m, %d lines; want %v km, %v m, %d lines",
				c.name, route.DistanceKm, route.ElevationGainM, len(route.Polyline), c.distance, c.gain, c.lines)
		}
	}
}

func TestParseRejects(t *testing.T) {
	points := func(attributes string) string {
		return header + `<trk><trkseg><trkpt lat="41" lon="2"/><trkpt ` + attributes + `/></trkseg></trk></gpx>`
	}
	cases := []struct {
		name string
		file string
		want error
	}{
		{"empty file", "", errInvalid},
		{"not XML", "\x89PNG\r\n\x1a\n\x00\x00", errInvalid},
		{"other XML", "<html><body/></html>", errInvalid},
		{"cut short", strings.TrimSuffix(track(segment(41, 0, 0)), "</gpx>"), errInvalid},
		{"UTF-16", "\xff\xfe<\x00g\x00p\x00x\x00", errInvalid},
		{"unknown encoding", `<?xml version="1.0" encoding="EBCDIC"?><gpx/>`, errInvalid},
		{"invalid UTF-8", header + "<name>\xff</name></gpx>", errInvalid},
		{"entity expansion", `<!DOCTYPE gpx [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]><gpx><name>&b;</name></gpx>`, errInvalid},
		{"deep nesting", header + strings.Repeat("<a>", 1_000_000), errInvalid},
		{"only waypoints", header + `<wpt lat="41" lon="2"/><wpt lat="42" lon="2"/></gpx>`, errNoRoute},
		{"one point", track(segment(41, 0)), errNoRoute},
		{"one place", header + `<rte><rtept lat="41" lon="2"/><rtept lat="41" lon="2"/></rte></gpx>`, errNoRoute},
		{"one point per segment", track(segment(41, 0), segment(42, 0)), errNoRoute},
		{"no longitude", points(`lat="41"`), errCoordinates},
		{"not a number", points(`lat="41,5" lon="2"`), errCoordinates},
		{"NaN", points(`lat="NaN" lon="2"`), errCoordinates},
		{"infinity", points(`lat="41" lon="-Inf"`), errCoordinates},
		{"huge number", points(`lat="41" lon="1e999"`), errCoordinates},
		{"latitude out of range", points(`lat="90.1" lon="2"`), errCoordinates},
		{"longitude out of range", points(`lat="41" lon="-180.1"`), errCoordinates},
		{"too many points", track("<trkseg>" + strings.Repeat(`<trkpt lat="1" lon="2"/>`, maxPoints+1) + "</trkseg>"), errTooMany},
		{"too much climbing", track(segment(41, 0, 6000, 0, 6000)), errTooHigh},
	}
	for _, c := range cases {
		if _, err := Parse(strings.NewReader(c.file)); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
}

func TestElevationGain(t *testing.T) {
	nan := math.NaN()
	cases := []struct {
		name       string
		elevations []float64
		want       float64
	}{
		{"unknown", []float64{nan, nan}, 0},
		{"flat but noisy", []float64{100, 102, 99, 101, 98, 102, 100}, 0},
		{"down", []float64{100, 50, 0}, 0},
		{"gradual climb", []float64{100, 101, 102, 103, 104, 105, 106, 107}, 7},
		{"noisy climb", []float64{100, 120, 117, 140, 138, 160}, 60},
		{"rolling", []float64{100, 90, 120, 80, 110}, 60},
		{"ends going down", []float64{0, 50, 47, 30}, 50},
		{"unknown in the middle", []float64{0, nan, 50}, 50},
	}
	for _, c := range cases {
		line := []point{}
		for i, ele := range c.elevations {
			line = append(line, point{lat: float64(i) / 1000, ele: ele}) // too far apart to be averaged
		}
		if got := elevationGain(line); math.Abs(got-c.want) > 1e-6 {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}

	// One point every 7 m, as if recorded once a second, with 6 m of noise on
	// top of two climbs of 100 m.
	recorded := []point{}
	for i := range 4000 {
		ele := 50 - 50*math.Cos(float64(i)/2000*2*math.Pi) + float64(i%2)*6
		recorded = append(recorded, point{lat: float64(i) * 7 / 111195, ele: ele})
	}
	if got := elevationGain(recorded); math.Abs(got-200) > 2 {
		t.Errorf("recorded: got %v, want about 200", got)
	}
}

func countPoints(p Polyline) int {
	n := 0
	for _, line := range p {
		n += len(line)
	}
	return n
}

func TestSimplify(t *testing.T) {
	line := func(n int, at func(i float64) (lat, lng float64)) []point {
		points := make([]point, n)
		for i := range points {
			points[i].lat, points[i].lng = at(float64(i))
		}
		return points
	}

	straight := line(1000, func(i float64) (float64, float64) { return 41 + i/10000, 2 })
	if got := fmt.Sprint(simplify([][]point{straight})); got != "[[[41 2] [41.0999 2]]]" {
		t.Errorf("straight line = %v", got)
	}

	corner := []point{{lat: 41, lng: 2}, {lat: 41.05, lng: 2.00001}, {lat: 41.123456789, lng: 2}, {lat: 41.1, lng: 2.1}}
	if got := fmt.Sprint(simplify([][]point{corner})); got != "[[[41 2] [41.12346 2] [41.1 2.1]]]" {
		t.Errorf("corner = %v", got)
	}

	// A loop starts and ends in the same place, but must not vanish.
	loop := line(361, func(i float64) (float64, float64) {
		return 41 + math.Sin(i*math.Pi/180)/100, 2 + math.Cos(i*math.Pi/180)/100
	})
	if n := countPoints(simplify([][]point{loop})); n < 10 || n > 100 {
		t.Errorf("loop has %d points", n)
	}

	// A long line is worth more detail than one too small to see.
	speck := line(2, func(i float64) (float64, float64) { return 42 + i/1e6, 2 })
	if got := simplify([][]point{speck, straight}); len(got) != 1 || got[0][0][0] != 41 {
		t.Errorf("speck was drawn: %v", got)
	}
	if got := simplify([][]point{speck}); len(got) != 1 {
		t.Errorf("the only line was not drawn: %v", got)
	}
}

// Shapes that make the usual recursive algorithm slow or its result big.
func TestSimplifyHostileShapes(t *testing.T) {
	shapes := map[string]func(i int) point{
		"zigzag":  func(i int) point { return point{lat: float64(i%2) * 80, lng: float64(i) / maxPoints} },
		"growing": func(i int) point { return point{lat: float64(i%2*2-1) * float64(i) / maxPoints * 80} },
		"curve":   func(i int) point { x := float64(i) / maxPoints; return point{lat: x * x * 80, lng: x * 170} },
	}
	for name, shape := range shapes {
		one := make([]point, maxPoints)
		var pairs [][]point
		for i := range one {
			one[i] = shape(i)
			if i%2 == 1 {
				pairs = append(pairs, one[i-1:i+1])
			}
		}
		for kind, lines := range map[string][][]point{"line": {one}, "pairs": pairs} {
			start := time.Now()
			n := countPoints(simplify(lines))
			if n < 2 || n > maxPolylinePoints {
				t.Errorf("%s %s has %d points", name, kind, n)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("%s %s took %v", name, kind, took)
			}
		}
	}
}
