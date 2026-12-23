// Package gpx reads the routes in GPX files, which come from users and so can't
// be trusted.
package gpx

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

const (
	maxPoints = 100_000 // more than a day of recording once a second
	maxDepth  = 32      // GPX itself needs 5; the rest is for extensions

	// maxElevationGainM is the biggest climb that a ride can have.
	maxElevationGainM = 10000

	minElevationM = -500 // the lowest roads are at the Dead Sea, at about -430 m
	maxElevationM = 9000

	// Recorded elevations are noisy, which would add up to a lot of climbing over
	// a long ride. So each one is averaged with those up to smoothingRadiusM away,
	// and then only changes of direction of at least climbThresholdM count.
	smoothingRadiusM = 50
	climbThresholdM  = 5

	// maxPauseM is how far apart two parts of a track can be and still be one
	// line. Many devices start a new part after every stop.
	maxPauseM = 50

	earthRadiusM = 6371008.8
)

// Every error returned by Parse can be shown to the user.
var (
	errInvalid     = errors.New("file is not valid GPX")
	errNoRoute     = errors.New("GPX file has no track or route")
	errTooMany     = fmt.Errorf("GPX file has more than %d points", maxPoints)
	errCoordinates = errors.New("GPX file has a point with invalid coordinates")
	errTooHigh     = fmt.Errorf("GPX route climbs more than %d m", maxElevationGainM)
)

// Route is a summary of the route in a GPX file, without anything else that the
// file says about the rider, such as times and heart rates.
type Route struct {
	DistanceKm     float64 // to one decimal place
	ElevationGainM float64 // to the nearest metre; 0 if the file has no elevations
	Polyline       Polyline
}

type point struct {
	lat, lng float64
	ele      float64 // NaN if unknown
}

// Parse reads a GPX 1.0 or 1.1 file. If it has any tracks then its routes are
// ignored, as they are usually the plan for the same ride.
func Parse(r io.Reader) (*Route, error) {
	tracks, routes, err := readLines(r)
	if err != nil {
		return nil, err
	}
	lines := tracks
	length := totalDistance(lines)
	if length == 0 {
		lines = routes
		length = totalDistance(lines)
	}
	if length == 0 {
		return nil, errNoRoute
	}

	lines = joinPauses(lines)
	gain := 0.0
	for _, line := range lines {
		gain += elevationGain(line)
	}
	gain = math.Round(gain)
	if gain > maxElevationGainM {
		return nil, errTooHigh
	}
	return &Route{
		DistanceKm:     math.Round(length/100) / 10,
		ElevationGainM: gain,
		Polyline:       simplify(lines),
	}, nil
}

// readLines returns the points of each track segment and of each route.
func readLines(r io.Reader) (tracks, routes [][]point, err error) {
	d := xml.NewDecoder(r)
	d.CharsetReader = charsetReader

	var (
		path      []string // the open elements
		hasRoot   bool
		namespace string // of the root element
		current   point
		elevation []byte
		points    int
	)
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, errInvalid
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if len(path) == 0 {
				if name != "gpx" {
					return nil, nil, errInvalid
				}
				hasRoot, namespace = true, t.Name.Space
			} else if t.Name.Space != namespace {
				name = "" // an extension, which can reuse the names of GPX elements
			}
			if len(path) == maxDepth {
				return nil, nil, errInvalid
			}
			path = append(path, name)
			switch strings.Join(path, "/") {
			case "gpx/trk/trkseg":
				tracks = append(tracks, nil)
			case "gpx/rte":
				routes = append(routes, nil)
			case "gpx/trk/trkseg/trkpt", "gpx/rte/rtept":
				if points++; points > maxPoints {
					return nil, nil, errTooMany
				}
				if current, err = readPoint(t.Attr); err != nil {
					return nil, nil, err
				}
			case "gpx/trk/trkseg/trkpt/ele", "gpx/rte/rtept/ele":
				elevation = elevation[:0]
			}
		case xml.CharData:
			if len(path) > 0 && path[len(path)-1] == "ele" {
				elevation = append(elevation, t...)
			}
		case xml.EndElement:
			switch strings.Join(path, "/") {
			case "gpx/trk/trkseg/trkpt":
				tracks[len(tracks)-1] = append(tracks[len(tracks)-1], current)
			case "gpx/rte/rtept":
				routes[len(routes)-1] = append(routes[len(routes)-1], current)
			case "gpx/trk/trkseg/trkpt/ele", "gpx/rte/rtept/ele":
				current.ele = parseElevation(string(elevation))
			}
			path = path[:len(path)-1]
		}
	}
	if !hasRoot {
		return nil, nil, errInvalid
	}
	return tracks, routes, nil
}

// charsetReader supports the single-byte encodings used by older devices. The
// characters that differ between them only appear in text, which isn't used.
func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	charset = strings.ToLower(charset)
	for _, prefix := range []string{"iso-8859-", "windows-125", "us-ascii"} {
		if strings.HasPrefix(charset, prefix) {
			return asciiReader{input}, nil
		}
	}
	return nil, errInvalid
}

// asciiReader replaces everything that isn't ASCII with question marks.
type asciiReader struct{ io.Reader }

func (r asciiReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	for i, b := range p[:n] {
		if b >= 0x80 {
			p[i] = '?'
		}
	}
	return n, err
}

func readPoint(attrs []xml.Attr) (point, error) {
	p := point{lat: math.NaN(), lng: math.NaN(), ele: math.NaN()}
	for _, attr := range attrs {
		if attr.Name.Space != "" {
			continue
		}
		switch attr.Name.Local {
		case "lat":
			p.lat = parseNumber(attr.Value)
		case "lon":
			p.lng = parseNumber(attr.Value)
		}
	}
	// NaN fails these comparisons too.
	if !(math.Abs(p.lat) <= 90 && math.Abs(p.lng) <= 180) {
		return p, errCoordinates
	}
	return p, nil
}

// parseElevation returns NaN for values that can't be real, which some devices
// and programs write when they don't know the elevation.
func parseElevation(s string) float64 {
	if ele := parseNumber(s); ele >= minElevationM && ele <= maxElevationM {
		return ele
	}
	return math.NaN()
}

// parseNumber returns NaN if s isn't a number.
func parseNumber(s string) float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return math.NaN()
	}
	return n
}

// totalDistance returns the length of the lines in metres, without the gaps
// between them.
func totalDistance(lines [][]point) float64 {
	total := 0.0
	for _, line := range lines {
		for i := 1; i < len(line); i++ {
			total += distance(line[i-1], line[i])
		}
	}
	return total
}

// distance returns the great-circle distance in metres.
func distance(a, b point) float64 {
	const rad = math.Pi / 180
	sinLat := math.Sin((b.lat - a.lat) * rad / 2)
	sinLng := math.Sin((b.lng - a.lng) * rad / 2)
	h := sinLat*sinLat + math.Cos(a.lat*rad)*math.Cos(b.lat*rad)*sinLng*sinLng
	return 2 * earthRadiusM * math.Asin(math.Sqrt(min(h, 1)))
}

// joinPauses joins each line to the previous one if it starts where that one
// ended, and drops empty lines.
func joinPauses(lines [][]point) [][]point {
	var joined [][]point
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		if n := len(joined); n > 0 {
			previous := joined[n-1]
			if distance(previous[len(previous)-1], line[0]) <= maxPauseM {
				joined[n-1] = append(previous, line...)
				continue
			}
		}
		joined = append(joined, line)
	}
	return joined
}

// smoothElevations returns the known elevations of a line, each averaged with the
// ones around it.
func smoothElevations(line []point) []float64 {
	var positions []float64 // distances from the start
	sums := []float64{0}    // sums[i] is the total of the first i elevations
	position := 0.0
	for i, p := range line {
		if i > 0 {
			position += distance(line[i-1], p)
		}
		if !math.IsNaN(p.ele) {
			positions = append(positions, position)
			sums = append(sums, sums[len(sums)-1]+p.ele)
		}
	}
	smoothed := make([]float64, len(positions))
	first, end := 0, 0
	for i, position := range positions {
		for positions[first] < position-smoothingRadiusM {
			first++
		}
		for end < len(positions) && positions[end] <= position+smoothingRadiusM {
			end++
		}
		smoothed[i] = (sums[end] - sums[first]) / float64(end-first)
	}
	return smoothed
}

// elevationGain adds up the climbs in metres, from each low point to the next
// high point, ignoring changes of direction smaller than climbThresholdM.
func elevationGain(line []point) float64 {
	elevations := smoothElevations(line)
	if len(elevations) == 0 {
		return 0
	}
	gain := 0.0
	low, high := elevations[0], elevations[0] // of the current climb
	climbing := false
	for _, ele := range elevations {
		switch {
		case climbing && ele <= high-climbThresholdM:
			gain += high - low
			low, climbing = ele, false
		case climbing:
			high = max(high, ele)
		case ele >= low+climbThresholdM:
			high, climbing = ele, true
		default:
			low = min(low, ele)
		}
	}
	if climbing {
		gain += high - low
	}
	return gain
}
