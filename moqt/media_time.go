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
	return NewMediaTime(0, timescale).Add(d)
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

// Add returns t moved by d, which is rounded to the nearest unit of t's
// timescale first. A result below 0 is 0, and one past the largest uint64 is
// the largest uint64.
//
// Each call rounds d on its own, so adding an interval that is not a whole
// number of units, such as time.Second/30 at 1000, again and again
// accumulates the rounding: add the total from a fixed base,
// base.Add(time.Duration(n)*interval), instead.
func (t MediaTime) Add(d time.Duration) MediaTime {
	t = t.orDefault()
	// The magnitude of d, valid for math.MinInt64 too.
	mag := uint64(d)
	if d < 0 {
		mag = -mag
	}
	units, ok := mulDivRound(mag, t.timescale, uint64(time.Second))
	switch {
	case d >= 0 && (!ok || units > math.MaxUint64-t.ts):
		t.ts = math.MaxUint64
	case d >= 0:
		t.ts += units
	case !ok || units > t.ts:
		t.ts = 0
	default:
		t.ts -= units
	}
	return t
}

// Sub returns the time from u to t, which may be at different timescales,
// computed from their Durations and so within a nanosecond while neither
// Duration stops at the largest Duration. Sub is 0 for two MediaTimes of one
// instant at different timescales, where == compares timestamp and timescale
// and reports them unequal.
func (t MediaTime) Sub(u MediaTime) time.Duration {
	return t.Duration() - u.Duration()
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
