package moqt

import (
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTimescale_OrDefault(t *testing.T) {
	assert.Equal(t, DefaultTimescale, Timescale(0).orDefault())
	assert.Equal(t, Timescale(48_000), Timescale(48_000).orDefault())
}

func TestTimescale_Units(t *testing.T) {
	tests := map[string]struct {
		scale Timescale
		d     time.Duration
		want  int64
	}{
		"zero duration":              {scale: 90_000, d: 0, want: 0},
		"20 s":                       {scale: 90_000, d: 20 * time.Second, want: 1_800_000},
		"zero scale is the default":  {scale: 0, d: 20 * time.Second, want: 20_000},
		"truncates":                  {scale: 1000, d: time.Second / 30, want: 33},
		"truncates toward zero":      {scale: 1000, d: -time.Second / 30, want: -33},
		"below one unit":             {scale: 1000, d: time.Microsecond, want: 0},
		"product past 64 bits":       {scale: 90_000, d: 1000 * time.Hour, want: 324_000_000_000},
		"largest duration":           {scale: 1_000_000_000, d: math.MaxInt64, want: math.MaxInt64},
		"smallest duration":          {scale: 1_000_000_000, d: math.MinInt64, want: math.MinInt64},
		"saturates":                  {scale: math.MaxUint64, d: time.Hour, want: math.MaxInt64},
		"saturates negative":         {scale: math.MaxUint64, d: -time.Hour, want: math.MinInt64},
		"one unit a second, 1.999 s": {scale: 1, d: 1999 * time.Millisecond, want: 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.scale.Units(tt.d))
		})
	}
}

func TestTimescale_Duration(t *testing.T) {
	tests := map[string]struct {
		scale Timescale
		units int64
		want  time.Duration
	}{
		"zero":                      {scale: 90_000, units: 0, want: 0},
		"20 s":                      {scale: 90_000, units: 1_800_000, want: 20 * time.Second},
		"zero scale is the default": {scale: 0, units: 1500, want: 1500 * time.Millisecond},
		"negative":                  {scale: 1000, units: -33, want: -33 * time.Millisecond},
		"truncates toward zero":     {scale: 3, units: -1, want: -333_333_333},
		"product past 64 bits":      {scale: 90_000, units: 324_000_000_000, want: 1000 * time.Hour},
		"saturates":                 {scale: 1, units: math.MaxInt64, want: math.MaxInt64},
		"saturates negative":        {scale: 1, units: math.MinInt64, want: math.MinInt64},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.scale.Duration(tt.units))
		})
	}
}

func TestTimescale_Add(t *testing.T) {
	tests := map[string]struct {
		scale Timescale
		ts    uint64
		d     time.Duration
		want  uint64
	}{
		"20 s later":              {scale: 90_000, ts: 5, d: 20 * time.Second, want: 1_800_005},
		"20 s earlier":            {scale: 90_000, ts: 1_800_005, d: -20 * time.Second, want: 5},
		"default scale":           {scale: 0, ts: 5, d: time.Second, want: 1005},
		"stops at zero":           {scale: 1000, ts: 10, d: -time.Second, want: 0},
		"stops at zero, smallest": {scale: 1_000_000_000, ts: 10, d: math.MinInt64, want: 0},
		"stops at the largest":    {scale: 1000, ts: maxTimestamp - 1, d: time.Second, want: maxTimestamp},
		"sum past 64 bits":        {scale: 1000, ts: math.MaxUint64 - 1, d: time.Second, want: maxTimestamp},
		"shift past an int64":     {scale: math.MaxUint64, ts: 0, d: time.Second, want: maxTimestamp},
		"back past an int64":      {scale: math.MaxUint64, ts: math.MaxUint64, d: -time.Second, want: 0},
		"back to a large one":     {scale: 1000, ts: math.MaxUint64, d: -time.Second, want: maxTimestamp},
		// An hour at 30 fps from a fixed start does not drift.
		"frame 108000 of 30 fps": {scale: 1000, ts: 500, d: 108_000 * time.Second / 30, want: 3_600_500},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.scale.Add(tt.ts, tt.d))
		})
	}
}

// What Add returns at its limit reaches the receiver as it is.
func TestTimescale_Add_LimitCanBeSent(t *testing.T) {
	frame := NewFrame(0)
	frame.Timestamp = Timescale(0).Add(math.MaxUint64, time.Second)
	var stream bytes.Buffer

	require.NoError(t, frame.encode(&stream, 0))

	got := NewFrame(0)
	require.NoError(t, got.decode(&stream, 0))
	assert.Equal(t, frame.Timestamp, got.Timestamp)
}

func TestTimescale_Sub(t *testing.T) {
	tests := map[string]struct {
		scale Timescale
		a, b  uint64
		want  time.Duration
	}{
		"equal":               {scale: 90_000, a: 7, b: 7, want: 0},
		"later":               {scale: 90_000, a: 1_800_005, b: 5, want: 20 * time.Second},
		"earlier is negative": {scale: 90_000, a: 5, b: 1_800_005, want: -20 * time.Second},
		"default scale":       {scale: 0, a: 1500, b: 500, want: time.Second},
		"past an int64":       {scale: 1_000_000_000, a: 1<<63 + 9, b: 1 << 63, want: 9},
		"saturates":           {scale: 1000, a: math.MaxUint64, b: 0, want: math.MaxInt64},
		"saturates negative":  {scale: 1000, a: 0, b: math.MaxUint64, want: math.MinInt64},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.scale.Sub(tt.a, tt.b))
		})
	}
}
