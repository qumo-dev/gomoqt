package moqt

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaTime_Duration(t *testing.T) {
	tests := map[string]struct {
		ts, timescale uint64
		want          time.Duration
	}{
		"zero":                          {ts: 0, timescale: 48_000, want: 0},
		"RTP clock":                     {ts: 90_000, timescale: 90_000, want: time.Second},
		"rounds to the nearest, down":   {ts: 1, timescale: 48_000, want: 20_833},
		"rounds to the nearest, up":     {ts: 2, timescale: 48_000, want: 41_667},
		"an hour of samples":            {ts: 3600 * 48_000, timescale: 48_000, want: time.Hour},
		"frame 30000 at 30000/1001 fps": {ts: 30_000 * 1001, timescale: 30_000, want: 1001 * time.Second},
		"product past 64 bits":          {ts: 1000 * 3600 * 90_000, timescale: 90_000, want: 1000 * time.Hour},
		"largest Duration":              {ts: math.MaxInt64, timescale: 1_000_000_000, want: math.MaxInt64},
		"saturates past an int64":       {ts: math.MaxInt64 + 1, timescale: 1_000_000_000, want: math.MaxInt64},
		"saturates past a uint64":       {ts: math.MaxUint64, timescale: 1, want: math.MaxInt64},
		"timescale 0 is the default":    {ts: 1000, timescale: 0, want: time.Second},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, NewMediaTime(tt.ts, tt.timescale).Duration())
		})
	}
}

func TestMediaTimeOf(t *testing.T) {
	tests := map[string]struct {
		d         time.Duration
		timescale uint64
		want      uint64
	}{
		"zero":                       {d: 0, timescale: 90_000, want: 0},
		"negative is 0":              {d: -time.Second, timescale: 90_000, want: 0},
		"20 s at 90 kHz":             {d: 20 * time.Second, timescale: 90_000, want: 1_800_000},
		"rounds to the nearest":      {d: time.Second / 30, timescale: 1000, want: 33},
		"half a unit rounds up":      {d: 500 * time.Microsecond, timescale: 1000, want: 1},
		"product past 64 bits":       {d: 1000 * time.Hour, timescale: 90_000, want: 324_000_000_000},
		"saturates past a uint64":    {d: math.MaxInt64, timescale: math.MaxUint64, want: math.MaxUint64},
		"largest at a nanosecond":    {d: math.MaxInt64, timescale: 1_000_000_000, want: math.MaxInt64},
		"timescale 0 is the default": {d: time.Second, timescale: 0, want: 1000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, MediaTimeOf(tt.d, tt.timescale).Timestamp())
		})
	}
}

func TestMediaTime_In(t *testing.T) {
	tests := map[string]struct {
		from MediaTime
		to   uint64
		want MediaTime
	}{
		"48 kHz samples in microseconds":     {from: NewMediaTime(1024, 48_000), to: 1_000_000, want: NewMediaTime(21_333, 1_000_000)},
		"frame 30000 at 29.97 fps in 90 kHz": {from: NewMediaTime(30_000*1001, 30_000), to: 90_000, want: NewMediaTime(90_090_000, 90_000)},
		"rounds to the nearest":              {from: NewMediaTime(2, 3), to: 1, want: NewMediaTime(1, 1)},
		"product past 64 bits":               {from: NewMediaTime(math.MaxUint64/4, 90_000), to: 180_000, want: NewMediaTime(math.MaxUint64/4*2, 180_000)},
		"saturates past a uint64":            {from: NewMediaTime(math.MaxUint64, 1), to: 2, want: NewMediaTime(math.MaxUint64, 2)},
		"timescale 0 is the default":         {from: NewMediaTime(1, 1), to: 0, want: NewMediaTime(1000, DefaultTimescale)},
		"the zero MediaTime":                 {from: MediaTime{}, to: 90_000, want: NewMediaTime(0, 90_000)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.from.In(tt.to))
		})
	}
}

func TestMediaTime_Timescale(t *testing.T) {
	assert.Equal(t, DefaultTimescale, MediaTime{}.Timescale(), "the zero MediaTime")
	assert.Equal(t, DefaultTimescale, NewMediaTime(5, 0).Timescale())
	assert.Equal(t, uint64(90_000), NewMediaTime(5, 90_000).Timescale())
	assert.True(t, NewMediaTime(5, 0) == NewMediaTime(5, DefaultTimescale), "a timescale of 0 is stored as the default, so == agrees")
}

// Timestamps come back unchanged through a Duration at any timescale up to 1e9.
func TestMediaTimeOf_InvertsDuration(t *testing.T) {
	for _, timescale := range []uint64{1, 1000, 30_000, 44_100, 48_000, 90_000, 999_999_937, 1_000_000_000} {
		largest := MediaTimeOf(math.MaxInt64, timescale).Timestamp()
		for i := range 10_000 {
			ts := rand.Uint64N(largest)
			if i < 100 {
				ts = min(uint64(i), largest)
			}
			d := NewMediaTime(ts, timescale).Duration()
			require.Equal(t, ts, MediaTimeOf(d, timescale).Timestamp(), "%d at %d per second", ts, timescale)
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
