package subset

import "math"

// cff2Coordinate is an absolute coordinate of a CharString being rounded:
// the sum of the relative operands so far.
// HarfBuzz equivalent: cff2_cs_rounding_t::coordinate_t in
// hb-subset-cff2-round.hh:15-41 (full instances: no surviving deltas)
type cff2Coordinate struct {
	value float64
}

// round adds the relative operand v and returns the difference between
// the rounded new and the rounded previous absolute value, with OpenType
// rounding (floor(x + .5), also for negative half-integers).
func (c *cff2Coordinate) round(v float64) float64 {
	previous := c.value
	c.value += v
	return math.Floor(c.value+.5) - math.Floor(previous+.5)
}

// cff2Rounding rounds the operands of a full CFF2 instance on absolute
// coordinates, so that rounding errors do not accumulate along a contour
// and stem edges stay in place.
// HarfBuzz equivalent: cff2_cs_rounding_t in hb-subset-cff2-round.hh
// (HarfBuzz de3011962, f30667652)
type cff2Rounding struct {
	point [2]cff2Coordinate
}

// alternating rounds args alternately on the x and y coordinate,
// starting with axis.
// HarfBuzz equivalent: cff2_cs_rounding_t::alternating in
// hb-subset-cff2-round.hh:143-151
func (r *cff2Rounding) alternating(args []float64, axis int) {
	for i := range args {
		args[i] = r.point[axis].round(args[i])
		axis = 1 - axis
	}
}

// round rounds the operands of operator op in place. It reports false
// for an operand count the operator does not take, and for an operator
// it does not expect.
// HarfBuzz equivalent: cff2_cs_rounding_t::round in
// hb-subset-cff2-round.hh:43-140
func (r *cff2Rounding) round(op int, args []float64) bool {
	n := len(args)
	axisOf := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	switch op {
	case csOpRmoveto:
		if n != 2 {
			return false
		}
		r.alternating(args, 0)
	case csOpHmoveto, csOpVmoveto:
		if n != 1 {
			return false
		}
		axis := axisOf(op == csOpVmoveto)
		args[0] = r.point[axis].round(args[0])
	case csOpRlineto:
		if n == 0 || n%2 != 0 {
			return false
		}
		r.alternating(args, 0)
	case csOpRrcurveto:
		if n == 0 || n%6 != 0 {
			return false
		}
		r.alternating(args, 0)
	case csOpRcurveline:
		if n < 8 || (n-2)%6 != 0 {
			return false
		}
		r.alternating(args, 0)
	case csOpRlinecurve:
		if n < 8 || n%2 != 0 {
			return false
		}
		r.alternating(args, 0)
	case csOpHlineto, csOpVlineto:
		if n == 0 {
			return false
		}
		r.alternating(args, axisOf(op == csOpVlineto))
	case csOpHhcurveto, csOpVvcurveto:
		if n < 4 || n%4 > 1 {
			return false
		}
		axis := axisOf(op == csOpVvcurveto)
		i := 0
		if n&1 != 0 {
			args[0] = r.point[1-axis].round(args[0])
			i++
		}
		for ; i < n; i += 4 {
			args[i] = r.point[axis].round(args[i])
			args[i+1] = r.point[0].round(args[i+1])
			args[i+2] = r.point[1].round(args[i+2])
			args[i+3] = r.point[axis].round(args[i+3])
		}
	case csOpHvcurveto, csOpVhcurveto:
		if n < 4 || n%4 > 1 {
			return false
		}
		axis := axisOf(op == csOpVhcurveto)
		for i := 0; i+4 <= n; i, axis = i+4, 1-axis {
			args[i] = r.point[axis].round(args[i])
			args[i+1] = r.point[0].round(args[i+1])
			args[i+2] = r.point[1].round(args[i+2])
			args[i+3] = r.point[1-axis].round(args[i+3])
			if i+5 == n {
				args[i+4] = r.point[axis].round(args[i+4])
				return true
			}
		}
	case csOpFlex:
		if n != 13 {
			return false
		}
		r.alternating(args[:12], 0)
		// The flex depth is not a coordinate.
		var depth cff2Coordinate
		args[12] = depth.round(args[12])
	case csOpHflex, csOpHflex1:
		want := 9
		if op == csOpHflex {
			want = 7
		}
		if n != want {
			return false
		}
		// These operators return to the initial y coordinate.
		y := r.point[1]
		for i := range args {
			var isY bool
			if op == csOpHflex {
				isY = i == 2
			} else {
				isY = i == 1 || i == 3 || i == 7
			}
			args[i] = r.point[axisOf(isY)].round(args[i])
		}
		r.point[1] = y
	case csOpHstem, csOpHstemhm, csOpVstem, csOpVstemhm, csOpHintmask, csOpCntrmask:
		// Stem operands are successive edges, relative to zero per
		// operator. A mask's operands declare implicit vertical stems.
		if n%2 != 0 {
			return false
		}
		var stem cff2Coordinate
		for i := range args {
			args[i] = stem.round(args[i])
		}
	default:
		return false
	}
	return true
}
