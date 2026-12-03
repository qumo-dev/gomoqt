package moqt

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestConfig_Clone(t *testing.T) {
	original := &Config{
		SetupTimeout:  30 * time.Second,
		ProbeInterval: 200 * time.Millisecond,
		ProbeMaxAge:   5 * time.Second,
		ProbeMaxDelta: 0.25,
	}

	cloned := original.Clone()

	assert.Equal(t, original, cloned)
	assert.NotSame(t, original, cloned)
}

func TestConfig_Clone_Nil(t *testing.T) {
	var c *Config

	assert.Nil(t, c.Clone())
}

func TestConfig_setupTimeout(t *testing.T) {
	tests := map[string]struct {
		config *Config
		want   time.Duration
	}{
		"nil config is the default": {config: nil, want: 5 * time.Second},
		"zero is the default":       {config: &Config{}, want: 5 * time.Second},
		"negative is the default":   {config: &Config{SetupTimeout: -time.Second}, want: 5 * time.Second},
		"positive is kept":          {config: &Config{SetupTimeout: 30 * time.Second}, want: 30 * time.Second},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.config.setupTimeout())
		})
	}
}
