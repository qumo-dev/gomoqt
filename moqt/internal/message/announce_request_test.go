package message_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnnounceRequestMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.AnnounceRequestMessage
	}{
		"valid message": {
			input: message.AnnounceRequestMessage{
				BroadcastPathPrefix: "part1/part2",
			},
		},
		"empty prefix": {
			input: message.AnnounceRequestMessage{
				BroadcastPathPrefix: "",
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.AnnounceRequestMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

func TestAnnounceRequestMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":      {data: []byte{}, want: io.EOF},
		"body cut short": {data: []byte{0x0a, 0x00}, want: io.ErrUnexpectedEOF},
		"string past body": {
			data: []byte{0x01, 0x05}, // prefix length 5, no bytes
			want: io.EOF,
		},
		"trailing bytes": {data: []byte{0x02, 0x00, 0xff}, want: message.ErrMessageTooShort},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var aim message.AnnounceRequestMessage
			err := aim.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
