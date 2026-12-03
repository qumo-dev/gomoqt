package message_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscribeUpdateMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.SubscribeUpdateMessage
	}{
		"valid message": {
			input: message.SubscribeUpdateMessage{
				SubscriberPriority: 5,
			},
		},
		"frame bounds": {
			input: message.SubscribeUpdateMessage{
				SubscriberPriority: 1,
				SubscriberMaxAge:   0,
				GroupStart:         9,
				GroupEnd:           10,
				FrameStart:         4,
				FrameEnd:           8,
			},
		},
		"zero priority": {
			input: message.SubscribeUpdateMessage{
				SubscriberPriority: 0,
			},
		},
		"max priority": {
			input: message.SubscribeUpdateMessage{
				SubscriberPriority: 255,
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.SubscribeUpdateMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

func TestSubscribeUpdateMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":           {data: []byte{}, want: io.EOF},
		"body cut short":      {data: []byte{0x0a, 0x00}, want: io.ErrUnexpectedEOF},
		"no priority":         {data: []byte{0x00}, want: message.ErrMessageTooShort},
		"max age cut short":   {data: []byte{0x02, 0x01, 0x40}, want: io.EOF},
		"frame end cut short": {data: []byte{0x06, 0x01, 0x00, 0x00, 0x00, 0x00, 0x40}, want: io.EOF},
		"trailing bytes":      {data: []byte{0x07, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff}, want: message.ErrMessageTooShort},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var sum message.SubscribeUpdateMessage
			err := sum.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
