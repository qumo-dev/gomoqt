package message_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.GroupMessage
	}{
		"valid message": {
			input: message.GroupMessage{
				SubscribeID:   1,
				GroupSequence: 1,
			},
		},
		"partial group": {
			input: message.GroupMessage{
				SubscribeID:   1,
				GroupSequence: 7,
				FrameStart:    15,
			},
		},
		"max values": {
			input: message.GroupMessage{
				SubscribeID:   1<<(64-2) - 1, // maxVarInt8 (uint62 max)
				GroupSequence: 1<<(64-2) - 1, // maxVarInt8 (uint62 max)
			},
		},
		"zero values": {
			input: message.GroupMessage{},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.GroupMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

// A field beyond the varint range is a programming error, not a peer's.
func TestGroupMessage_Encode_PanicsOnOversizedField(t *testing.T) {
	msg := message.GroupMessage{SubscribeID: 1<<64 - 1}

	assert.Panics(t, func() { _ = msg.Encode(io.Discard) })
}

func TestGroupMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":                {data: []byte{}, want: io.EOF},
		"body cut short":           {data: []byte{0x0a, 0x00}, want: io.ErrUnexpectedEOF},
		"subscribe id cut short":   {data: []byte{0x01, 0x40}, want: io.EOF},
		"group sequence cut short": {data: []byte{0x02, 0x01, 0x40}, want: io.EOF},
		"frame start cut short":    {data: []byte{0x03, 0x01, 0x01, 0x40}, want: io.EOF},
		"trailing bytes":           {data: []byte{0x04, 0x01, 0x01, 0x00, 0x00}, want: message.ErrMessageTooShort},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var g message.GroupMessage
			err := g.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
