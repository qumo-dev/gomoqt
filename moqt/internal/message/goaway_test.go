package message_test

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoawayMessage_EncodeDecode(t *testing.T) {
	tests := map[string]struct {
		input message.GoawayMessage
	}{
		"empty uri": {
			input: message.GoawayMessage{
				NewSessionURI: "",
			},
		},
		"with redirect uri": {
			input: message.GoawayMessage{
				NewSessionURI: "https://new.example.com/moq",
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.input.Encode(&buf))

			var decoded message.GoawayMessage
			require.NoError(t, decoded.Decode(&buf))

			assert.Equal(t, tc.input, decoded)
		})
	}
}

func TestGoawayMessage_DecodeErrors(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"no length":      {data: []byte{}, want: io.EOF},
		"body cut short": {data: []byte{0x0a, 0x00}, want: io.ErrUnexpectedEOF},
		"string past body": {
			data: []byte{0x01, 0x05}, // URI length 5, no bytes
			want: io.EOF,
		},
		"trailing bytes": {data: []byte{0x02, 0x00, 0xff}, want: message.ErrMessageTooShort},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var gm message.GoawayMessage
			err := gm.Decode(bytes.NewReader(tt.data))
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestGoawayMessage_URILengthLimit(t *testing.T) {
	t.Run("encode refuses an over-long uri", func(t *testing.T) {
		gm := message.GoawayMessage{NewSessionURI: strings.Repeat("a", message.MaxNewSessionURILen+1)}
		assert.ErrorIs(t, gm.Encode(io.Discard), message.ErrNewSessionURITooLong)
	})

	t.Run("a uri at the limit round-trips", func(t *testing.T) {
		gm := message.GoawayMessage{NewSessionURI: strings.Repeat("a", message.MaxNewSessionURILen)}
		var buf bytes.Buffer
		require.NoError(t, gm.Encode(&buf))
		var decoded message.GoawayMessage
		require.NoError(t, decoded.Decode(&buf))
		assert.Equal(t, gm, decoded)
	})

	t.Run("decode rejects an over-long uri", func(t *testing.T) {
		uri := strings.Repeat("a", message.MaxNewSessionURILen+1)
		body, _ := message.WriteString(nil, uri)
		full, _ := message.WriteMessageLength(nil, uint64(len(body)))
		full = append(full, body...)

		var decoded message.GoawayMessage
		assert.ErrorIs(t, decoded.Decode(bytes.NewReader(full)), message.ErrNewSessionURITooLong)
	})

	t.Run("decode accepts a uri whose length uses a longer varint", func(t *testing.T) {
		uri := strings.Repeat("a", message.MaxNewSessionURILen-1)
		// 8191 in the 4-byte varint form, then the URI.
		body := append([]byte{0x80, 0x00, 0x1f, 0xff}, uri...)
		full, _ := message.WriteMessageLength(nil, uint64(len(body)))
		full = append(full, body...)
		var decoded message.GoawayMessage

		err := decoded.Decode(bytes.NewReader(full))

		require.NoError(t, err)
		assert.Equal(t, uri, decoded.NewSessionURI)
	})
}
