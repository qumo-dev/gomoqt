package moqt

import (
	"errors"
	"math"
	"math/bits"
	"time"
)

// MediaTime returns tick n of a clock of rate ticks per second as a duration,
// rounded to the nearest nanosecond: a frame timestamp at the track's
// Timescale (MediaTime(frame.Timestamp, info.Timescale)), a sample number at
// the sample rate, an RTP timestamp at 90000, or, at 30000/1001 frames a
// second, frame f as MediaTime(f*1001, 30000).
//
// Computing each time from its tick keeps the error below a nanosecond, where
// adding up an interval such as time.Second/48000 accumulates it. A result past
// the largest Duration is the largest Duration. A rate of 0 panics.
func MediaTime(n, rate uint64) time.Duration {
	if rate == 0 {
		panic("moqt: MediaTime with a rate of 0")
	}
	ns, ok := mulDivRound(n, uint64(time.Second), rate)
	if !ok || ns > math.MaxInt64 {
		return math.MaxInt64
	}
	return time.Duration(ns)
}

// MediaTicks returns d in ticks of a clock of rate ticks per second, rounded to
// the nearest: the inverse of MediaTime, as frame.Timestamp =
// MediaTicks(elapsed, info.Timescale). A negative d is 0, and a result past the
// largest uint64 is the largest uint64. A rate of 0 panics.
//
// For rates up to 1e9, MediaTicks(MediaTime(n, rate), rate) is n.
func MediaTicks(d time.Duration, rate uint64) uint64 {
	if rate == 0 {
		panic("moqt: MediaTicks with a rate of 0")
	}
	if d <= 0 {
		return 0
	}
	t, ok := mulDivRound(uint64(d), rate, uint64(time.Second))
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

// errNegativeMaxAge is returned for a negative Max Age, which the wire cannot
// carry. Sent as 0, it would ask for the latest group alone.
var errNegativeMaxAge = errors.New("moqt: negative MaxAge")

// maxAgeToWire returns a Max Age in the whole milliseconds the wire carries,
// truncated: below a millisecond is 0, the latest group alone, which a few
// milliseconds hardly differ from. A negative one is 0; callers refuse it first.
func maxAgeToWire(d time.Duration) uint64 {
	return uint64(max(d.Milliseconds(), 0))
}

// maxAgeFromWire is the Max Age a peer sent, saturated to a Duration.
func maxAgeFromWire(ms uint64) time.Duration {
	if ms > uint64(math.MaxInt64/time.Millisecond) {
		return math.MaxInt64
	}
	return time.Duration(ms) * time.Millisecond
}
