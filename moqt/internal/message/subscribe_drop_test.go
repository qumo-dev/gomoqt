package message

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscribeDropMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input SubscribeDropMessage
	}{
		"valid message": {
			input: SubscribeDropMessage{GroupStart: 42, GroupEnd: 43, ErrorCode: 3},
		},
		"zero groups": {
			input: SubscribeDropMessage{GroupStart: 0, GroupEnd: 0, ErrorCode: 1},
		},
		"max values": {
			input: SubscribeDropMessage{GroupStart: maxVarInt8, GroupEnd: maxVarInt8, ErrorCode: maxVarInt8},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tt.input.Encode(&buf))

			var decoded SubscribeDropMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tt.input, decoded)
		})
	}
}

func TestSubscribeDropMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":             {data: []byte{}, want: io.EOF},
		"body cut short":        {data: []byte{0x10, 0x00}, want: io.ErrUnexpectedEOF},
		"group start cut short": {data: []byte{0x01, 0x80}, want: io.EOF},
		"group end cut short":   {data: []byte{0x02, 0x00, 0x80}, want: io.EOF},
		"error code cut short":  {data: []byte{0x03, 0x00, 0x01, 0x80}, want: io.EOF},
		"trailing bytes":        {data: []byte{0x04, 0x00, 0x01, 0x02, 0xff}, want: ErrMessageTooShort},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var sdm SubscribeDropMessage
			err := sdm.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
