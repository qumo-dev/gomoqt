package moqt

import (
	"math"
	"math/bits"
	"time"
)

// TimestampDuration returns timestamp ts, in units of timescale per second, as
// a duration, rounded to the nearest nanosecond: a frame's Timestamp at its
// track's Timescale, and as well a sample number at the sample rate, an RTP
// timestamp at 90000, or frame f at 30000/1001 frames a second as
// TimestampDuration(f*1001, 30000).
//
// Computing each time from its timestamp keeps the error below a nanosecond,
// where adding up an interval such as time.Second/48000 accumulates it. A
// result past the largest Duration is the largest Duration. A timescale of 0 is
// DefaultTimescale, as a PublishInfo's zero Timescale is.
func TimestampDuration(ts, timescale uint64) time.Duration {
	ns, ok := mulDivRound(ts, uint64(time.Second), defaultedTimescale(timescale))
	if !ok || ns > math.MaxInt64 {
		return math.MaxInt64
	}
	return time.Duration(ns)
}

// DurationTimestamp returns d as a timestamp in units of timescale per second,
// rounded to the nearest: the inverse of TimestampDuration, as
// frame.Timestamp = DurationTimestamp(elapsed, info.Timescale). A negative d is
// 0, and a result past the largest uint64 is the largest uint64. A timescale of
// 0 is DefaultTimescale.
//
// For timescales up to 1e9, DurationTimestamp(TimestampDuration(ts, timescale),
// timescale) is ts, as long as TimestampDuration did not stop at the largest
// Duration. A frame carries its timestamp as a delta of at most 2^61-1 from the
// previous one, and a group's first frame from 0, so a first frame's timestamp
// is at most 2^61-1.
func DurationTimestamp(d time.Duration, timescale uint64) uint64 {
	if d <= 0 {
		return 0
	}
	t, ok := mulDivRound(uint64(d), defaultedTimescale(timescale), uint64(time.Second))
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
