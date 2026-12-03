package moqt

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSubscribeConfig_String(t *testing.T) {
	config := SubscribeConfig{
		Priority:   128,
		MaxAge:     250 * time.Millisecond,
		StartGroup: 5,
		EndGroup:   10,
	}

	result := config.String()
	assert.Contains(t, result, "subscriber_priority: 128")
	assert.Contains(t, result, "max_age: 250ms")
	assert.NotContains(t, result, "ordered")
	assert.Contains(t, result, "start_group: 5")
	assert.Contains(t, result, "end_group: 10")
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
	assert.Zero(t, conn.OpenCalls(), "no stream opened")
}
