package message_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscribeOkMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.SubscribeOkMessage
	}{
		"valid message": {
			input: message.SubscribeOkMessage{
				Group: 42,
			},
		},
		"zero group": {
			input: message.SubscribeOkMessage{
				Group: 0,
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.SubscribeOkMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

func TestSubscribeOkMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":       {data: []byte{}, want: io.EOF},
		"body cut short":  {data: []byte{0x0a, 0x00}, want: io.ErrUnexpectedEOF},
		"group cut short": {data: []byte{0x01, 0x40}, want: io.EOF},
		// A message longer than its single Group field must be rejected;
		// the version and extensions carry new fields, not the length.
		"trailing bytes": {data: []byte{0x02, 0x0a, 0x00}, want: message.ErrMessageTooShort},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var som message.SubscribeOkMessage
			err := som.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
