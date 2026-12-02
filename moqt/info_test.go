package moqt

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestInfoZeroValue(t *testing.T) {
	var info PublishInfo

	assert.Equal(t, PublishInfo{}, info)
}

func TestPublishInfo_String(t *testing.T) {
	info := PublishInfo{
		Priority:  5,
		MaxAge:    100 * time.Millisecond,
		Timescale: 90000,
	}

	result := info.String()
	assert.Contains(t, result, "priority: 5")
	assert.Contains(t, result, "max_age: 100ms")
	assert.NotContains(t, result, "ordered")
	assert.Contains(t, result, "timescale: 90000")
}

func TestTimescale_OrDefault(t *testing.T) {
	tests := map[string]struct {
		scale    Timescale
		expected Timescale
	}{
		"zero value defaults to 1000": {scale: 0, expected: DefaultTimescale},
		"explicit timescale is kept":  {scale: 48000, expected: 48000},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.scale.orDefault())
		})
	}
}
