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

func TestMediaTime_Add(t *testing.T) {
	tests := map[string]struct {
		from MediaTime
		d    time.Duration
		want MediaTime
	}{
		"20 s later at 90 kHz":       {from: NewMediaTime(1000, 90_000), d: 20 * time.Second, want: NewMediaTime(1_801_000, 90_000)},
		"earlier":                    {from: NewMediaTime(90_000, 90_000), d: -500 * time.Millisecond, want: NewMediaTime(45_000, 90_000)},
		"d rounds to the nearest":    {from: NewMediaTime(10, 1000), d: 1500 * time.Microsecond, want: NewMediaTime(12, 1000)},
		"stops at 0":                 {from: NewMediaTime(10, 1000), d: -time.Second, want: NewMediaTime(0, 1000)},
		"the most negative d":        {from: NewMediaTime(10, 1000), d: math.MinInt64, want: NewMediaTime(0, 1000)},
		"stops at the largest":       {from: NewMediaTime(math.MaxUint64-1, 1000), d: time.Second, want: NewMediaTime(math.MaxUint64, 1000)},
		"d past a uint64 of units":   {from: NewMediaTime(0, math.MaxUint64), d: math.MaxInt64, want: NewMediaTime(math.MaxUint64, math.MaxUint64)},
		"the zero MediaTime":         {from: MediaTime{}, d: time.Second, want: NewMediaTime(1000, DefaultTimescale)},
		"zero d keeps the timestamp": {from: NewMediaTime(7, 48_000), d: 0, want: NewMediaTime(7, 48_000)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.from.Add(tt.d))
		})
	}
}

func TestMediaTime_Sub(t *testing.T) {
	tests := map[string]struct {
		t, u MediaTime
		want time.Duration
	}{
		"same timescale":          {t: NewMediaTime(135_000, 90_000), u: NewMediaTime(90_000, 90_000), want: 500 * time.Millisecond},
		"negative":                {t: NewMediaTime(0, 1000), u: NewMediaTime(1000, 1000), want: -time.Second},
		"audio against video":     {t: NewMediaTime(48_000, 48_000), u: NewMediaTime(90_090, 90_000), want: -time.Millisecond},
		"within a nanosecond":     {t: NewMediaTime(1, 48_000), u: NewMediaTime(0, 90_000), want: 20_833},
		"equal across timescales": {t: NewMediaTime(2, 1000), u: NewMediaTime(2000, 1_000_000), want: 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.t.Sub(tt.u))
		})
	}
}

// Moving by d and back by -d returns the timestamp when d is a whole number of
// units and nothing saturates.
func TestMediaTime_Add_InvertsNegative(t *testing.T) {
	tests := map[string]struct {
		timescale uint64
	}{
		"seconds":      {timescale: 1},
		"milliseconds": {timescale: 1000},
		"microseconds": {timescale: 1_000_000},
		"nanoseconds":  {timescale: 1_000_000_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			unit := time.Second / time.Duration(tt.timescale)
			for range 10_000 {
				start := NewMediaTime(rand.Uint64N(1<<62), tt.timescale)
				// At most start's timestamp in units, so going back stops short of 0.
				units := rand.Uint64N(min(start.Timestamp(), uint64(math.MaxInt64/unit)) + 1)
				d := time.Duration(units) * unit
				require.Equal(t, start, start.Add(d).Add(-d), "%v moved by %v", start, d)
				require.Equal(t, start, start.Add(-d).Add(d), "%v moved by %v", start, -d)
			}
		})
	}
}

// The time between t and t.Add(d) is d to within half a unit (d is rounded to
// a unit) and a nanosecond (Sub rounds each Duration).
func TestMediaTime_Sub_InvertsAdd(t *testing.T) {
	tests := map[string]struct {
		timescale uint64
	}{
		"milliseconds":     {timescale: 1000},
		"30 kHz":           {timescale: 30_000},
		"44.1 kHz":         {timescale: 44_100},
		"48 kHz":           {timescale: 48_000},
		"90 kHz RTP clock": {timescale: 90_000},
		"microseconds":     {timescale: 1_000_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			halfUnit := time.Second / time.Duration(tt.timescale) / 2
			for range 10_000 {
				start := NewMediaTime(rand.Uint64N(1<<40), tt.timescale)
				d := time.Duration(rand.Int64N(1<<50) - 1<<49)
				moved := start.Add(d)
				if moved.Timestamp() == 0 {
					continue // stopped at 0
				}
				require.InDelta(t, float64(d), float64(moved.Sub(start)), float64(halfUnit+1), "%d moved by %v", start.Timestamp(), d)
			}
		})
	}
}

// Adding an interval that is not a whole number of units, call after call,
// accumulates its rounding; adding the total from a base does not.
func TestMediaTime_Add_RepeatedIntervalDrifts(t *testing.T) {
	interval := time.Second / 30 // 33.33 units of a millisecond
	base := NewMediaTime(0, 1000)

	stepped := base
	for range 30 {
		stepped = stepped.Add(interval)
	}

	assert.Equal(t, uint64(990), stepped.Timestamp(), "each call rounds 33.33 to 33")
	assert.Equal(t, uint64(1000), base.Add(30*interval).Timestamp(), "the total rounds once")
}

// Converting to a timescale that is a multiple and back gives the timestamp.
func TestMediaTime_In_RoundTrip(t *testing.T) {
	tests := map[string]struct {
		from, to uint64
	}{
		"milliseconds through microseconds": {from: 1000, to: 1_000_000},
		"48 kHz through 96 kHz":             {from: 48_000, to: 96_000},
		"30 kHz through 90 kHz":             {from: 30_000, to: 90_000},
		"90 kHz through nanoseconds":        {from: 90_000, to: 1_800_000_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			largest := uint64(math.MaxUint64) / (tt.to / tt.from)
			for range 10_000 {
				start := NewMediaTime(rand.Uint64N(largest), tt.from)
				require.Equal(t, start, start.In(tt.to).In(tt.from), "%d", start.Timestamp())
			}
		})
	}
}

// A later timestamp is never converted to an earlier one.
func TestMediaTime_In_Monotonic(t *testing.T) {
	tests := map[string]struct {
		from, to uint64
	}{
		"48 kHz to 90 kHz":            {from: 48_000, to: 90_000},
		"90 kHz to 48 kHz":            {from: 90_000, to: 48_000},
		"30 kHz to milliseconds":      {from: 30_000, to: 1000},
		"44.1 kHz to microseconds":    {from: 44_100, to: 1_000_000},
		"nanoseconds to a coarse one": {from: 1_000_000_000, to: 7},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			for range 10_000 {
				a := rand.Uint64N(1 << 60)
				b := a + rand.Uint64N(1000)
				lo := NewMediaTime(a, tt.from).In(tt.to).Timestamp()
				hi := NewMediaTime(b, tt.from).In(tt.to).Timestamp()
				require.LessOrEqual(t, lo, hi, "%d and %d", a, b)
			}
		})
	}
}

// Frame n at 29.97 fps on a 90 kHz track is exactly 3003n, however long the
// stream runs, where adding 33.37 ms a frame would drift.
func TestMediaTime_In_NoDriftOverALongStream(t *testing.T) {
	tenYears := uint64(10 * 365 * 24 * 3600 * 30_000 / 1001)
	tests := map[string]struct {
		frame uint64
	}{
		"first frame":          {frame: 0},
		"second frame":         {frame: 1},
		"last of the first 30": {frame: 29},
		"about one second in":  {frame: 30},
		"about one minute in":  {frame: 1799},
		"about one hour in":    {frame: 107_892},
		"ten years in":         {frame: tenYears},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.frame*3003, NewMediaTime(tt.frame*1001, 30_000).In(90_000).Timestamp())
		})
	}
	t.Run("random frames", func(t *testing.T) {
		for range 10_000 {
			n := rand.Uint64N(tenYears)
			require.Equal(t, n*3003, NewMediaTime(n*1001, 30_000).In(90_000).Timestamp(), "frame %d", n)
		}
	})
}

// Audio and video timestamps of the same instant meet: AAC frame k (1024
// samples at 48 kHz) and the video timestamp computed for the same time.
func TestMediaTimeOf_AudioVideoSync(t *testing.T) {
	tests := map[string]struct {
		aacFrame  uint64
		wantVideo uint64
	}{
		"start":              {aacFrame: 0, wantVideo: 0},
		"first frame":        {aacFrame: 1, wantVideo: 1920},
		"eight seconds in":   {aacFrame: 375, wantVideo: 720_000},
		"about six hours in": {aacFrame: 1_000_000, wantVideo: 1_920_000_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			audio := NewMediaTime(tt.aacFrame*1024, 48_000)
			video := MediaTimeOf(audio.Duration(), 90_000)
			assert.Equal(t, tt.wantVideo, video.Timestamp())
			assert.Equal(t, time.Duration(0), video.Sub(audio))
		})
	}
}

func TestMediaTime_Timescale(t *testing.T) {
	tests := map[string]struct {
		mt   MediaTime
		want uint64
	}{
		"the zero MediaTime": {mt: MediaTime{}, want: DefaultTimescale},
		"0 is the default":   {mt: NewMediaTime(5, 0), want: DefaultTimescale},
		"an explicit one":    {mt: NewMediaTime(5, 90_000), want: 90_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.mt.Timescale())
		})
	}
}

func TestNewMediaTime_ZeroTimescaleEqualsDefault(t *testing.T) {
	// 0 is stored as the default, so == agrees with Timescale.
	assert.True(t, NewMediaTime(5, 0) == NewMediaTime(5, DefaultTimescale))
}

// Timestamps come back unchanged through a Duration at any timescale up to 1e9.
func TestMediaTimeOf_InvertsDuration(t *testing.T) {
	tests := map[string]struct {
		timescale uint64
	}{
		"seconds":                  {timescale: 1},
		"milliseconds":             {timescale: 1000},
		"30 kHz":                   {timescale: 30_000},
		"44.1 kHz":                 {timescale: 44_100},
		"48 kHz":                   {timescale: 48_000},
		"90 kHz RTP clock":         {timescale: 90_000},
		"a prime near nanoseconds": {timescale: 999_999_937},
		"nanoseconds":              {timescale: 1_000_000_000},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			largest := MediaTimeOf(math.MaxInt64, tt.timescale).Timestamp()
			for i := range 10_000 {
				ts := rand.Uint64N(largest)
				if i < 100 {
					ts = min(uint64(i), largest)
				}
				d := NewMediaTime(ts, tt.timescale).Duration()
				require.Equal(t, ts, MediaTimeOf(d, tt.timescale).Timestamp(), "%d", ts)
			}
		})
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
