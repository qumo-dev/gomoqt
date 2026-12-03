package message_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProbeMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.ProbeMessage
	}{
		"valid_message": {
			input: message.ProbeMessage{Bitrate: 1000000, RTT: 50},
		},
		"zero_bitrate": {
			input: message.ProbeMessage{Bitrate: 0, RTT: 0},
		},
		"large_bitrate": {
			input: message.ProbeMessage{Bitrate: 1 << 48, RTT: 100},
		},
		"zero_rtt": {
			input: message.ProbeMessage{Bitrate: 5000, RTT: 0},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.ProbeMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

func TestProbeMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"empty_reader":      {data: []byte{}, want: io.EOF},
		"truncated_length":  {data: []byte{0xff}, want: io.ErrUnexpectedEOF},
		"truncated_body":    {data: []byte{0x02, 0x05}, want: io.ErrUnexpectedEOF},
		"truncated_bitrate": {data: []byte{0x01, 0x40}, want: io.EOF},
		"missing_rtt":       {data: []byte{0x01, 0x05}, want: io.EOF},
		"extra_data":        {data: []byte{0x03, 0x05, 0x05, 0xff}, want: message.ErrMessageTooShort},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var pm message.ProbeMessage
			err := pm.Decode(bytes.NewReader(tc.data))
			assert.ErrorIs(t, err, tc.want)
		})
	}
}
