package moqt

import (
	"math"
	"math/bits"
	"time"
)

// Timescale is the number of timestamp units per second of a track's frame
// timestamps, as TRACK_INFO carries it. Zero is DefaultTimescale.
//
// Its methods convert between timestamps and durations, rounded to the nearest:
// a frame's Timestamp at its track's Timescale, and as well a sample number at
// the sample rate, an RTP timestamp at 90000, or frame f at 30000/1001 frames a
// second as Timescale(30000).Duration(f*1001). Computing each time from its
// timestamp keeps the error below a nanosecond, where adding up an interval
// such as time.Second/48000 accumulates it.
type Timescale uint64

// DefaultTimescale is the timescale used when a publisher does not specify
// one: 1000 units per second (millisecond timestamps).
const DefaultTimescale Timescale = 1000

// orDefault returns s, substituting DefaultTimescale for zero so the wire value
// is always valid.
func (s Timescale) orDefault() Timescale {
	if s == 0 {
		return DefaultTimescale
	}
	return s
}

// Duration returns timestamp ts as a duration, rounded to the nearest
// nanosecond. A result past the largest Duration is the largest Duration.
func (s Timescale) Duration(ts uint64) time.Duration {
	ns, ok := mulDivRound(ts, uint64(time.Second), uint64(s.orDefault()))
	if !ok || ns > math.MaxInt64 {
		return math.MaxInt64
	}
	return time.Duration(ns)
}

// Timestamp returns d as a timestamp, rounded to the nearest: the inverse of
// Duration, as frame.Timestamp = info.Timescale.Timestamp(elapsed). A negative
// d is 0, and a result past the largest uint64 is the largest uint64.
//
// For timescales up to 1e9, s.Timestamp(s.Duration(ts)) is ts, as long as
// Duration did not stop at the largest Duration. A frame carries its timestamp
// as a delta of at most 2^61-1 from the previous one, and a group's first frame
// from 0, so a first frame's timestamp is at most 2^61-1.
func (s Timescale) Timestamp(d time.Duration) uint64 {
	if d <= 0 {
		return 0
	}
	t, ok := mulDivRound(uint64(d), uint64(s.orDefault()), uint64(time.Second))
	if !ok {
		return math.MaxUint64
	}
	return t
}

// mulDivRound returns v*num/den rounded to the nearest, computed in 128 bits;
// false when the result exceeds a uint64.
func mulDivRound(v, num, den uint64) (uint64, bool) {
	hi, lo := bits.Mul64(v, num)
	lo, carry := bits.Add64(lo, den/2, 0)
	hi += carry
	if hi >= den {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, den)
	return q, true
}
