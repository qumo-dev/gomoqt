package moqt

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaTime(t *testing.T) {
	tests := map[string]struct {
		n, rate uint64
		want    time.Duration
	}{
		"zero":                          {n: 0, rate: 48_000, want: 0},
		"RTP clock":                     {n: 90_000, rate: 90_000, want: time.Second},
		"rounds to the nearest, down":   {n: 1, rate: 48_000, want: 20_833},
		"rounds to the nearest, up":     {n: 2, rate: 48_000, want: 41_667},
		"an hour of samples":            {n: 3600 * 48_000, rate: 48_000, want: time.Hour},
		"frame 30000 at 30000/1001 fps": {n: 30_000 * 1001, rate: 30_000, want: 1001 * time.Second},
		"product past 64 bits":          {n: 1000 * 3600 * 90_000, rate: 90_000, want: 1000 * time.Hour},
		"largest Duration":              {n: math.MaxInt64, rate: 1_000_000_000, want: math.MaxInt64},
		"saturates past an int64":       {n: math.MaxInt64 + 1, rate: 1_000_000_000, want: math.MaxInt64},
		"saturates past a uint64":       {n: math.MaxUint64, rate: 1, want: math.MaxInt64},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, MediaTime(tt.n, tt.rate))
		})
	}
	assert.Panics(t, func() { MediaTime(1, 0) }, "a rate of 0")
}

// A relay reads wire units into a Duration and writes them again: they must come
// out as they went in.
func TestTimescale_UnitsSurviveADuration(t *testing.T) {
	for _, s := range []timescale{0, 1, 1000, 30_000, 44_100, 48_000, 90_000, 999_999_937, timescale(maxTimescale)} {
		largest, ok := s.units(math.MaxInt64)
		require.True(t, ok)
		for i := range 10_000 {
			u := rand.Uint64N(largest)
			if i < 100 {
				u = min(uint64(i), largest)
			}
			d, ok := s.duration(u)
			require.True(t, ok, "%d units at %d", u, s)
			got, ok := s.units(d)
			require.True(t, ok, "%d units at %d", u, s)
			require.Equal(t, u, got, "at %d units per second", s)
		}
	}
}

func TestTimescale_OutOfRange(t *testing.T) {
	_, ok := timescale(1000).units(-1)
	assert.False(t, ok, "negative")
	_, ok = timescale(1000).duration(math.MaxUint64)
	assert.False(t, ok, "more than a uint64 of nanoseconds")
	_, ok = timescale(maxTimescale).duration(math.MaxInt64 + 1)
	assert.False(t, ok, "more than a Duration of nanoseconds")
}

func TestMaxAge_Wire(t *testing.T) {
	tests := map[string]struct {
		d    time.Duration
		ms   uint64
		back time.Duration
	}{
		"zero":               {d: 0, ms: 0, back: 0},
		"below one is 0":     {d: 999 * time.Microsecond, ms: 0, back: 0},
		"whole milliseconds": {d: 400 * time.Millisecond, ms: 400, back: 400 * time.Millisecond},
		"truncates":          {d: 1500 * time.Microsecond, ms: 1, back: time.Millisecond},
		"largest":            {d: math.MaxInt64, ms: math.MaxInt64 / 1_000_000, back: math.MaxInt64 / 1_000_000 * 1_000_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := maxAgeToWire(tt.d)

			assert.Equal(t, tt.ms, got)
			assert.Equal(t, tt.back, maxAgeFromWire(got))
		})
	}
	assert.Equal(t, time.Duration(math.MaxInt64), maxAgeFromWire(math.MaxUint64), "past a Duration")
}

func TestSubscribeConfig_Validate_NegativeMaxAge(t *testing.T) {
	assert.ErrorIs(t, SubscribeConfig{MaxAge: -1}.validate(), errNegativeMaxAge)
	assert.NoError(t, SubscribeConfig{MaxAge: 0}.validate())
}

// A negative Max Age is refused before anything is sent.
func TestSession_Subscribe_NegativeMaxAge(t *testing.T) {
	sess, conn := newTestSessionWithConn(t)

	_, err := sess.Subscribe(t.Context(), "/live", "video", &SubscribeConfig{MaxAge: -time.Second})

	assert.ErrorIs(t, err, errNegativeMaxAge)
	conn.mu.Lock()
	defer conn.mu.Unlock()
	assert.Zero(t, conn.openCalls, "no stream opened")
}
