package ot

import (
	"encoding/binary"
	"math"
)

// TagAvar is the table tag for the axis variations table.
var TagAvar = MakeTag('a', 'v', 'a', 'r')

// Avar represents a parsed avar (Axis Variations) table.
// It provides non-linear mapping for normalized axis values.
type Avar struct {
	data      []byte
	axisMaps  []axisValueMap
	axisCount int
}

// axisValueMap holds the segment map for one axis.
type axisValueMap struct {
	segments []avarSegment
}

// avarSegment is a single segment in the axis value map.
type avarSegment struct {
	fromCoord int16 // F2DOT14
	toCoord   int16 // F2DOT14
}

// ParseAvar parses an avar table.
func ParseAvar(data []byte) (*Avar, error) {
	if len(data) < 8 {
		return nil, ErrInvalidTable
	}

	// Check version
	major := binary.BigEndian.Uint16(data[0:])
	minor := binary.BigEndian.Uint16(data[2:])
	if major != 1 || minor != 0 {
		return nil, ErrInvalidFormat
	}

	// reserved := binary.BigEndian.Uint16(data[4:])
	axisCount := int(binary.BigEndian.Uint16(data[6:]))

	a := &Avar{
		data:      data,
		axisCount: axisCount,
		axisMaps:  make([]axisValueMap, axisCount),
	}

	// Parse axis segment maps
	offset := 8
	for i := 0; i < axisCount; i++ {
		if offset+2 > len(data) {
			return nil, ErrInvalidOffset
		}

		positionMapCount := int(binary.BigEndian.Uint16(data[offset:]))
		offset += 2

		if offset+positionMapCount*4 > len(data) {
			return nil, ErrInvalidOffset
		}

		a.axisMaps[i].segments = make([]avarSegment, positionMapCount)
		for j := 0; j < positionMapCount; j++ {
			a.axisMaps[i].segments[j] = avarSegment{
				fromCoord: int16(binary.BigEndian.Uint16(data[offset:])),
				toCoord:   int16(binary.BigEndian.Uint16(data[offset+2:])),
			}
			offset += 4
		}
	}

	return a, nil
}

// HasData returns true if the avar table has valid data.
func (a *Avar) HasData() bool {
	return a != nil && a.axisCount > 0
}

// MapValue maps a normalized coordinate through the avar segment map.
// Both input and output are in F2DOT14 format.
func (a *Avar) MapValue(axisIndex int, value int) int {
	if a == nil || axisIndex < 0 || axisIndex >= a.axisCount {
		return value
	}

	segments := a.axisMaps[axisIndex].segments
	if len(segments) == 0 {
		return value
	}

	// Find the segment containing this value
	v := int16(value)

	// Before first segment
	if v <= segments[0].fromCoord {
		return int(segments[0].toCoord)
	}

	// After last segment
	if v >= segments[len(segments)-1].fromCoord {
		return int(segments[len(segments)-1].toCoord)
	}

	// Find interpolation segment
	for i := 1; i < len(segments); i++ {
		if v < segments[i].fromCoord {
			// Interpolate between segments[i-1] and segments[i]
			from1 := int(segments[i-1].fromCoord)
			from2 := int(segments[i].fromCoord)
			to1 := int(segments[i-1].toCoord)
			to2 := int(segments[i].toCoord)

			// Linear interpolation
			// result = to1 + (v - from1) * (to2 - to1) / (from2 - from1)
			if from2 == from1 {
				return to1
			}

			result := to1 + (int(v)-from1)*(to2-to1)/(from2-from1)
			return result
		}
	}

	return value
}

// MapCoords maps an array of normalized coordinates through avar.
// Input and output are in F2DOT14 format.
func (a *Avar) MapCoords(coords []int) []int {
	if a == nil || len(coords) == 0 {
		return coords
	}

	result := make([]int, len(coords))
	for i, v := range coords {
		if i < a.axisCount {
			result[i] = a.MapValue(i, v)
		} else {
			result[i] = v
		}
	}
	return result
}

// MapFloat maps a normalized coordinate of an axis through its segment
// map, in float like HarfBuzz, with its error recovery for maps that do
// not map -1, 0 and +1.
// HarfBuzz equivalent: SegmentMaps::map_float in
// hb-ot-var-avar-table.hh:147-243
func (a *Avar) MapFloat(axisIndex int, value float32) float32 {
	if a == nil || axisIndex < 0 || axisIndex >= a.axisCount {
		return value
	}
	m := a.axisMaps[axisIndex].segments
	from := func(i int) float32 { return float32(m[i].fromCoord) / 16384 }
	to := func(i int) float32 { return float32(m[i].toCoord) / 16384 }

	if len(m) < 2 {
		if len(m) == 0 {
			return value
		}
		return value - from(0) + to(0)
	}

	start, end := 0, len(m)
	if from(start) == -1 && to(start) == -1 && from(start+1) == -1 {
		start++
	}
	if from(end-1) == 1 && to(end-1) == 1 && from(end-2) == 1 {
		end--
	}

	// Look for an exact match first.
	i := start
	for ; i < end; i++ {
		if value == from(i) {
			break
		}
	}
	if i < end {
		j := i
		for ; j+1 < end; j++ {
			if value != from(j+1) {
				break
			}
		}
		switch {
		case i == j:
			return to(i)
		case i+2 == j:
			return to(i + 1)
		case value < 0:
			return to(j)
		case value > 0:
			return to(i)
		}
		if abs32(to(i)) < abs32(to(j)) {
			return to(i)
		}
		return to(j)
	}

	// Find the segment the value is in and interpolate.
	for i = start; i < end; i++ {
		if value < from(i) {
			break
		}
	}
	if i == start {
		return value - from(start) + to(start)
	}
	if i == end {
		return value - from(end-1) + to(end-1)
	}
	denom := from(i) - from(i-1)
	return to(i-1) + ((to(i)-to(i-1))*(value-from(i-1)))/denom
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// MapCoords2_14 maps normalized coordinates in place, rounding each
// result to 2.14 (avar version 1 only).
// HarfBuzz equivalent: avar::map_coords_2_14 in
// hb-ot-var-avar-table.hh:620-640 (the avar2 part is not ported, ParseAvar
// rejects version 2)
func (a *Avar) MapCoords2_14(coords []float32) {
	if a == nil {
		return
	}
	for i := 0; i < min(len(coords), a.axisCount); i++ {
		v := roundf32(a.MapFloat(i, coords[i]) * 16384)
		coords[i] = float32(v) / 16384
	}
}

// MapCoords16_16 maps 16.16 normalized coordinates in place (avar
// version 1 only).
// HarfBuzz equivalent: avar::map_coords_16_16 in
// hb-ot-var-avar-table.hh:540-552
func (a *Avar) MapCoords16_16(coords []int) {
	if a == nil {
		return
	}
	for i := 0; i < min(len(coords), a.axisCount); i++ {
		coords[i] = int(roundf32(a.MapFloat(i, float32(coords[i])/65536) * 65536))
	}
}

// roundf32 rounds like HarfBuzz' roundf for float: floorf(v + .5f),
// towards +infinity at .5.
// HarfBuzz equivalent: _hb_roundf in hb-algs.hh:343-350
func roundf32(v float32) float32 {
	return float32(math.Floor(float64(v + .5)))
}

// NormalizeCoords returns the normalized coordinates in 2.14 of the
// design coordinates, one per fvar axis: normalized in 16.16, mapped
// through avar (version 1) and rounded to 2.14. This is how HarfBuzz
// sets the coordinates of a font, which its shaping and metrics use.
// avar may be nil.
// HarfBuzz equivalent: hb_ot_var_normalize_coords in hb-ot-var.cc:323-337
func NormalizeCoords(fvar *Fvar, avar *Avar, design []float32) []int {
	coords := make([]int, len(design))
	for i, v := range design {
		coords[i] = int(roundf32(fvar.NormalizeAxisValue(i, v) * 65536))
	}
	if avar.HasData() {
		avar.MapCoords16_16(coords)
	}
	for i := range coords {
		coords[i] = (coords[i] + 2) >> 2
	}
	return coords
}
