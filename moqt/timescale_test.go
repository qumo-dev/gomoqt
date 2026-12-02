package moqt

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTimescale_Duration(t *testing.T) {
	tests := map[string]struct {
		n    uint64
		rate Timescale
		want time.Duration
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
			assert.Equal(t, tt.want, tt.rate.Duration(tt.n))
		})
	}
	assert.Equal(t, time.Second, Timescale(0).Duration(uint64(DefaultTimescale)), "a timescale of 0 is DefaultTimescale")
}

func TestTimescale_Timestamp(t *testing.T) {
	tests := map[string]struct {
		d    time.Duration
		rate Timescale
		want uint64
	}{
		"zero":                     {d: 0, rate: 90_000, want: 0},
		"negative is 0":            {d: -time.Second, rate: 90_000, want: 0},
		"20 s at 90 kHz":           {d: 20 * time.Second, rate: 90_000, want: 1_800_000},
		"rounds to the nearest":    {d: time.Second / 30, rate: 1000, want: 33},
		"half a tick rounds up":    {d: 500 * time.Microsecond, rate: 1000, want: 1},
		"product past 64 bits":     {d: 1000 * time.Hour, rate: 90_000, want: 324_000_000_000},
		"saturates past a uint64":  {d: math.MaxInt64, rate: math.MaxUint64, want: math.MaxUint64},
		"largest at a nanosecond":  {d: math.MaxInt64, rate: 1_000_000_000, want: math.MaxInt64},
		"one tick a second, 1.5 s": {d: 1500 * time.Millisecond, rate: 1, want: 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rate.Timestamp(tt.d))
		})
	}
	assert.Equal(t, uint64(DefaultTimescale), Timescale(0).Timestamp(time.Second), "a timescale of 0 is DefaultTimescale")
}

// Timestamps come back unchanged through a Duration at any timescale up to 1e9.
func TestTimescale_Timestamp_InvertsDuration(t *testing.T) {
	for _, rate := range []Timescale{1, 1000, 30_000, 44_100, 48_000, 90_000, 999_999_937, 1_000_000_000} {
		largest := rate.Timestamp(math.MaxInt64)
		for i := range 10_000 {
			n := rand.Uint64N(largest)
			if i < 100 {
				n = min(uint64(i), largest)
			}
			require.Equal(t, n, rate.Timestamp(rate.Duration(n)), "%d ticks at %d per second", n, rate)
		}
	}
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
