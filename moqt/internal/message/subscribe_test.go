package message_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscribeMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.SubscribeMessage
	}{
		"valid message": {
			input: message.SubscribeMessage{
				SubscribeID:        1,
				BroadcastPath:      "path/to/track",
				SubscriberPriority: 5,
			},
		},
		"empty track path": {
			input: message.SubscribeMessage{
				SubscribeID:        1,
				BroadcastPath:      "",
				SubscriberPriority: 5,
			},
		},
		"full range with frame bounds": {
			input: message.SubscribeMessage{
				SubscribeID:        2,
				BroadcastPath:      "/live/alice",
				TrackName:          "video",
				SubscriberPriority: 200,
				SubscriberMaxAge:   1500,
				GroupStart:         5,
				GroupEnd:           11,
				FrameStart:         15,
				FrameEnd:           31,
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.SubscribeMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

func TestSubscribeMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":              {data: []byte{}, want: io.EOF},
		"body cut short":         {data: []byte{0x0a, 0x00}, want: io.ErrUnexpectedEOF},
		"subscribe id cut short": {data: []byte{0x01, 0x40}, want: io.EOF},
		"broadcast path past body": {
			data: []byte{0x02, 0x01, 0x05}, // path length 5, no bytes
			want: io.EOF,
		},
		"track name past body": {
			data: []byte{0x04, 0x01, 0x01, 'a', 0x05}, // name length 5, no bytes
			want: io.EOF,
		},
		"no priority": {
			data: []byte{0x05, 0x01, 0x01, 'a', 0x01, 'b'},
			want: message.ErrMessageTooShort,
		},
		"max age cut short": {
			data: []byte{0x07, 0x01, 0x01, 'a', 0x01, 'b', 0x01, 0x40},
			want: io.EOF,
		},
		"trailing bytes": {
			data: []byte{0x0c, 0x01, 0x01, 'a', 0x01, 'b', 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff},
			want: message.ErrMessageTooShort,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var s message.SubscribeMessage
			err := s.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}
