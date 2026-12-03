package moqt

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGroupSequence_String(t *testing.T) {
	tests := map[string]struct {
		seq  GroupSequence
		want string
	}{
		"min sequence": {
			seq:  MinGroupSequence,
			want: "0",
		},
		"normal sequence": {
			seq:  GroupSequence(42),
			want: "42",
		},
		"max sequence": {
			seq:  MaxGroupSequence,
			want: "4611686018427387903",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := tt.seq.String()
			assert.Equal(t, tt.want, result)
		})
	}
}

func TestGroupSequence_Next(t *testing.T) {
	tests := map[string]struct {
		seq  GroupSequence
		want GroupSequence
	}{
		"from min": {
			seq:  MinGroupSequence,
			want: GroupSequence(1),
		},
		"normal increment": {
			seq:  GroupSequence(42),
			want: GroupSequence(43),
		},
		"from max wraps to min": {
			seq:  MaxGroupSequence,
			want: MinGroupSequence,
		},
		"near max": {
			seq:  MaxGroupSequence - 1,
			want: MaxGroupSequence,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := tt.seq.Next()
			assert.Equal(t, tt.want, result)
		})
	}
}
