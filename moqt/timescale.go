package moqt

import (
	"math"
	"math/bits"
	"time"
)

// Timescale is the number of timestamp units per second of a track's frame
// timestamps. Zero is DefaultTimescale. Its methods convert between those
// units and [time.Duration].
//
// Conversions truncate toward zero, and a result out of range saturates
// instead of wrapping. Stamp frames from the time elapsed since a fixed start:
// adding an interval to the previous timestamp accumulates the truncation.
//
//	frame.Timestamp = scale.Add(start, time.Duration(n)*time.Second/30)
//
// A timestamp's origin is the publisher's choice, so a timestamp alone is not
// a [time.Time].
type Timescale uint64

// DefaultTimescale is the timescale used when a publisher does not specify
// one: 1000 units per second (millisecond timestamps).
const DefaultTimescale Timescale = 1000

// maxTimestamp is the largest timestamp every frame can carry: a group's first
// frame sends it as a zigzag delta from 0 in a 62-bit varint.
const maxTimestamp = 1<<61 - 1

// orDefault returns s, substituting DefaultTimescale for zero so the value is
// always valid on the wire.
func (s Timescale) orDefault() Timescale {
	if s == 0 {
		return DefaultTimescale
	}
	return s
}

// Units returns d in timestamp units.
func (s Timescale) Units(d time.Duration) int64 {
	return withSign(d < 0, mulDiv(magnitude(int64(d)), uint64(s.orDefault()), uint64(time.Second)))
}

// Duration returns a number of timestamp units as a duration.
func (s Timescale) Duration(units int64) time.Duration {
	return time.Duration(withSign(units < 0, mulDiv(magnitude(units), uint64(time.Second), uint64(s.orDefault()))))
}

// Add returns the timestamp d after ts, or before it when d is negative. It
// stops at 0 and at 1<<61 - 1, the largest timestamp every frame can carry.
func (s Timescale) Add(ts uint64, d time.Duration) uint64 {
	units := mulDiv(magnitude(int64(d)), uint64(s.orDefault()), uint64(time.Second))
	if d < 0 {
		return min(ts-min(ts, units), maxTimestamp)
	}
	sum, carry := bits.Add64(ts, units, 0)
	if carry != 0 {
		return maxTimestamp
	}
	return min(sum, maxTimestamp)
}

// Sub returns the duration from timestamp b to timestamp a, negative when a is
// the earlier one.
func (s Timescale) Sub(a, b uint64) time.Duration {
	neg := a < b
	if neg {
		a, b = b, a
	}
	return time.Duration(withSign(neg, mulDiv(a-b, uint64(time.Second), uint64(s.orDefault()))))
}

// magnitude returns the absolute value of v, which for math.MinInt64 an int64
// cannot hold.
func magnitude(v int64) uint64 {
	if v < 0 {
		return -uint64(v)
	}
	return uint64(v)
}

// withSign returns mag, negated when neg, saturated to an int64.
func withSign(neg bool, mag uint64) int64 {
	if neg {
		if mag > math.MaxInt64 {
			return math.MinInt64
		}
		return -int64(mag)
	}
	return int64(min(mag, math.MaxInt64))
}

// mulDiv returns v*num/den truncated, computed in 128 bits and saturated to a
// uint64. den is not zero.
func mulDiv(v, num, den uint64) uint64 {
	hi, lo := bits.Mul64(v, num)
	if hi >= den {
		return math.MaxUint64
	}
	q, _ := bits.Div64(hi, lo, den)
	return q
}
