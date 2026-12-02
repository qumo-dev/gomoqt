package moqt

import (
	"math"
	"math/bits"
	"time"
)

// MediaTime is a timestamp together with its timescale, the number of
// timestamp units per second: a frame's Timestamp at its track's Timescale, a
// sample number at the sample rate, an RTP timestamp at 90000, or frame f at
// 30000/1001 frames a second as NewMediaTime(f*1001, 30000).
//
// Its conversions are computed in 128 bits and rounded once, to the nearest, so
// computing each time from its timestamp does not drift where adding up an
// interval such as time.Second/48000 would, and no product overflows.
// For timescales up to 1e9, MediaTimeOf(t.Duration(), t.Timescale()) has t's
// timestamp, as long as Duration did not stop at the largest Duration. The
// zero MediaTime is timestamp 0 at DefaultTimescale.
type MediaTime struct {
	ts        uint64
	timescale uint64
}

// NewMediaTime returns timestamp ts at timescale units per second. A timescale
// of 0 is DefaultTimescale, as a PublishInfo's zero Timescale is.
func NewMediaTime(ts, timescale uint64) MediaTime {
	return MediaTime{ts: ts, timescale: defaultedTimescale(timescale)}
}

// MediaTimeOf returns d as a timestamp at timescale units per second, rounded
// to the nearest: frame.Timestamp = MediaTimeOf(elapsed, info.Timescale).Timestamp().
// A negative d is 0, and a timestamp past the largest uint64 is the largest
// uint64. A timescale of 0 is DefaultTimescale.
func MediaTimeOf(d time.Duration, timescale uint64) MediaTime {
	t := NewMediaTime(0, timescale)
	if d <= 0 {
		return t
	}
	ts, ok := mulDivRound(uint64(d), t.timescale, uint64(time.Second))
	if !ok {
		ts = math.MaxUint64
	}
	t.ts = ts
	return t
}

// Timestamp returns the timestamp, in units of Timescale.
func (t MediaTime) Timestamp() uint64 { return t.ts }

// Timescale returns the number of timestamp units per second, never 0.
func (t MediaTime) Timescale() uint64 { return t.orDefault().timescale }

// Duration returns the time from timestamp 0 to t, rounded to the nearest
// nanosecond. A result past the largest Duration is the largest Duration.
func (t MediaTime) Duration() time.Duration {
	t = t.orDefault()
	ns, ok := mulDivRound(t.ts, uint64(time.Second), t.timescale)
	if !ok || ns > math.MaxInt64 {
		return math.MaxInt64
	}
	return time.Duration(ns)
}

// In returns t at another timescale, rounded to the nearest unit, as
// NewMediaTime(rtpTimestamp, 48000).In(1_000_000) gives microseconds. A
// timestamp past the largest uint64 is the largest uint64. A timescale of 0 is
// DefaultTimescale.
//
// Unlike time.Time's In, a coarser timescale loses what it cannot represent, so
// converting back need not give t's timestamp.
func (t MediaTime) In(timescale uint64) MediaTime {
	t = t.orDefault()
	to := NewMediaTime(0, timescale)
	ts, ok := mulDivRound(t.ts, to.timescale, t.timescale)
	if !ok {
		ts = math.MaxUint64
	}
	to.ts = ts
	return to
}

// orDefault gives the zero MediaTime its DefaultTimescale.
func (t MediaTime) orDefault() MediaTime {
	t.timescale = defaultedTimescale(t.timescale)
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
