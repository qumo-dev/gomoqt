package message

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWriteVarint(t *testing.T) {
	tests := map[string]struct {
		input    uint64
		expected []byte
	}{
		"zero":            {input: 0, expected: []byte{0}},
		"one":             {input: 1, expected: []byte{1}},
		"max varint1":     {input: maxVarInt1, expected: []byte{0x3f}},
		"max varint1 + 1": {input: maxVarInt1 + 1, expected: []byte{0x40, 0x40}},
		"max varint2":     {input: maxVarInt2, expected: []byte{0x7f, 0xff}},
		"max varint2 + 1": {input: maxVarInt2 + 1, expected: []byte{0x80, 0x00, 0x40, 0x00}},
		"max varint4":     {input: maxVarInt4, expected: []byte{0xbf, 0xff, 0xff, 0xff}},
		"max varint4 + 1": {input: maxVarInt4 + 1, expected: []byte{0xc0, 0x00, 0x00, 0x00, 0x40, 0x00, 0x00, 0x00}},
		"max varint8":     {input: maxVarInt8, expected: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result, n := WriteVarint([]byte{}, tt.input)
			assert.Equal(t, tt.expected, result)
			assert.Equal(t, len(tt.expected), n)
		})
	}
}

func TestWriteVarint_Panic(t *testing.T) {
	assert.Panics(t, func() {
		WriteVarint([]byte{}, maxVarInt8+1)
	})
}

func TestWriteBytes(t *testing.T) {
	tests := map[string]struct {
		input    []byte
		expected []byte
	}{
		"empty":     {input: []byte{}, expected: []byte{0}},
		"non-empty": {input: []byte{1, 2, 3}, expected: []byte{3, 1, 2, 3}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result, n := WriteBytes([]byte{}, tt.input)
			assert.Equal(t, tt.expected, result)
			assert.Equal(t, len(tt.expected), n)
		})
	}
}

func TestWriteString(t *testing.T) {
	tests := map[string]struct {
		input    string
		expected []byte
	}{
		"empty":     {input: "", expected: []byte{0}},
		"non-empty": {input: "abc", expected: []byte{3, 'a', 'b', 'c'}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result, n := WriteString([]byte{}, tt.input)
			assert.Equal(t, tt.expected, result)
			assert.Equal(t, len(tt.expected), n)
		})
	}
}

func TestWriteStringArray(t *testing.T) {
	tests := map[string]struct {
		input    []string
		expected []byte
	}{
		"empty":     {input: []string{}, expected: []byte{0}},
		"non-empty": {input: []string{"a", "bc"}, expected: []byte{2, 1, 'a', 2, 'b', 'c'}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result, n := WriteStringArray([]byte{}, tt.input)
			assert.Equal(t, tt.expected, result)
			assert.Equal(t, len(tt.expected), n)
		})
	}
}
