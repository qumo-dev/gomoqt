package moqt

import (
	"errors"
	"math"
	"math/bits"
	"time"
)

// DefaultTimescale is the timescale used when a publisher does not specify
// one: 1,000,000 units per second (microsecond timestamps).
const DefaultTimescale uint64 = 1_000_000

// maxTimescale is the finest timescale a time.Duration can represent.
const maxTimescale = uint64(time.Second)

// MediaTime returns the timestamp of tick n of a media clock of rate ticks per
// second, rounded to the nearest nanosecond: a sample number at the sample rate,
// an RTP timestamp at 90000, or, at 30000/1001 frames a second, frame f as
// MediaTime(f*1001, 30000).
//
// Computing each timestamp from its tick keeps the error below a nanosecond,
// where adding up an interval such as time.Second/48000 accumulates it. A result
// past the largest Duration is the largest Duration. A rate of 0 panics.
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

// timescale converts between timestamps and a track's wire units, of which
// there are timescale per second. Zero is DefaultTimescale.
//
// Both directions round to the nearest, so units come back unchanged through a
// Duration at any timescale up to maxTimescale: a relay that sends them at the
// timescale it received them at passes them on exactly.
type timescale uint64

func (s timescale) orDefault() uint64 {
	if s == 0 {
		return DefaultTimescale
	}
	return uint64(s)
}

// units returns d in wire units, false when it is negative or not encodable.
func (s timescale) units(d time.Duration) (uint64, bool) {
	if d < 0 {
		return 0, false
	}
	u, ok := mulDivRound(uint64(d), s.orDefault(), uint64(time.Second))
	return u, ok && u <= math.MaxInt64
}

// duration returns u wire units, false when a Duration cannot hold them.
func (s timescale) duration(u uint64) (time.Duration, bool) {
	ns, ok := mulDivRound(u, uint64(time.Second), s.orDefault())
	if !ok || ns > math.MaxInt64 {
		return 0, false
	}
	return time.Duration(ns), true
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
