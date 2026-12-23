package gpx

import (
	"container/heap"
	"math"
)

const (
	maxPolylinePoints = 500
	toleranceM        = 5 // about the width of a road

	coordinatePrecision = 1e5 // 5 decimal places, about 1 m
)

// Polyline is a simplified route for drawing on a map: one or more lines, each a
// list of [latitude, longitude] pairs. There are several if the route has gaps.
type Polyline [][][2]float64

// span is part of a line that could be drawn in more detail.
type span struct {
	line        int
	first, last int
	undrawn     bool    // whether none of the line is drawn yet
	farthest    int     // the point that would improve the drawing the most
	deviation   float64 // how far that point is from the drawing, in metres
}

type spans []span

func (s spans) Len() int           { return len(s) }
func (s spans) Less(i, j int) bool { return s[i].deviation > s[j].deviation }
func (s spans) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s *spans) Push(x any)        { *s = append(*s, x.(span)) }
func (s *spans) Pop() any {
	last := len(*s) - 1
	x := (*s)[last]
	*s = (*s)[:last]
	return x
}

// simplify uses the Douglas-Peucker algorithm, but always adds the point that
// improves the drawing the most, until it is good enough or has
// maxPolylinePoints. Each point added takes at most one pass over the route, so
// no input can make this slow, unlike the usual recursive version.
func simplify(lines [][]point) Polyline {
	flat := make([][][2]float64, len(lines))
	keep := make([][]bool, len(lines))
	queue := &spans{}
	add := func(s span) {
		s.farthest, s.deviation = farthest(flat[s.line], s)
		if s.deviation > toleranceM || s.undrawn {
			heap.Push(queue, s)
		}
	}
	for i, line := range lines {
		flat[i] = flatten(line)
		keep[i] = make([]bool, len(line))
		if len(line) > 1 {
			add(span{line: i, last: len(line) - 1, undrawn: true})
		}
	}

	for count := 0; queue.Len() > 0 && count < maxPolylinePoints; {
		s := heap.Pop(queue).(span)
		if s.undrawn {
			// Lines too small to see are left out, unless there is nothing else.
			if count > 0 && s.deviation <= toleranceM {
				break
			}
			if count+2 > maxPolylinePoints {
				continue
			}
			keep[s.line][s.first], keep[s.line][s.last] = true, true
			count += 2
			add(span{line: s.line, first: s.first, last: s.last})
			continue
		}
		keep[s.line][s.farthest] = true
		count++
		add(span{line: s.line, first: s.first, last: s.farthest})
		add(span{line: s.line, first: s.farthest, last: s.last})
	}

	polyline := Polyline{}
	for i, line := range lines {
		var kept [][2]float64
		for j, p := range line {
			if keep[i][j] {
				kept = append(kept, [2]float64{roundCoordinate(p.lat), roundCoordinate(p.lng)})
			}
		}
		if kept != nil {
			polyline = append(polyline, kept)
		}
	}
	return polyline
}

func roundCoordinate(degrees float64) float64 {
	return math.Round(degrees*coordinatePrecision) / coordinatePrecision
}

// flatten converts a line to metres on a flat map, which is accurate enough for
// choosing points.
func flatten(line []point) [][2]float64 {
	const metresPerDegree = earthRadiusM * math.Pi / 180
	flat := make([][2]float64, len(line))
	for i, p := range line {
		flat[i] = [2]float64{p.lng * metresPerDegree * math.Cos(line[0].lat*math.Pi/180), p.lat * metresPerDegree}
	}
	return flat
}

// farthest returns the point of the span that is farthest from the straight line
// between its ends, or from its start if nothing is drawn yet, and how far it is.
func farthest(line [][2]float64, s span) (index int, deviation float64) {
	start, end := line[s.first], line[s.last]
	if s.undrawn {
		end = start
	}
	dx, dy := end[0]-start[0], end[1]-start[1]
	lengthSquared := dx*dx + dy*dy
	for i := s.first + 1; i <= s.last; i++ {
		x, y := line[i][0]-start[0], line[i][1]-start[1]
		if lengthSquared > 0 {
			t := min(max((x*dx+y*dy)/lengthSquared, 0), 1)
			x, y = x-t*dx, y-t*dy
		}
		if d := x*x + y*y; d > deviation {
			index, deviation = i, d
		}
	}
	return index, math.Sqrt(deviation)
}
