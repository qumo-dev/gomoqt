package moqt

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadSubscribeResponse_AllTypes(t *testing.T) {
	tests := map[string]struct {
		build    func(t *testing.T) []byte
		wantOK   bool
		wantEnd  bool
		wantDrop bool
		wantErr  bool
	}{
		"subscribe ok": {
			build: func(t *testing.T) []byte {
				var b bytes.Buffer
				require.NoError(t, (&message.SubscribeOkMessage{Group: 7}).Encode(&b))
				return append([]byte{byte(message.MessageTypeSubscribeOk)}, b.Bytes()...)
			},
			wantOK: true,
		},
		"subscribe end": {
			build: func(t *testing.T) []byte {
				var b bytes.Buffer
				require.NoError(t, (&message.SubscribeEndMessage{Group: 9}).Encode(&b))
				return append([]byte{byte(message.MessageTypeSubscribeEnd)}, b.Bytes()...)
			},
			wantEnd: true,
		},
		"subscribe drop": {
			build: func(t *testing.T) []byte {
				var b bytes.Buffer
				require.NoError(t, (&message.SubscribeDropMessage{
					GroupStart: 2, GroupEnd: 4, ErrorCode: 3,
				}).Encode(&b))
				return append([]byte{byte(message.MessageTypeSubscribeDrop)}, b.Bytes()...)
			},
			wantDrop: true,
		},
		"unknown type": {
			build:   func(t *testing.T) []byte { return []byte{0x09} },
			wantErr: true,
		},
		"truncated ok body": {
			build:   func(t *testing.T) []byte { return []byte{byte(message.MessageTypeSubscribeOk), 0x05} },
			wantErr: true,
		},
		"empty input": {
			build:   func(t *testing.T) []byte { return nil },
			wantErr: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			resp, err := readSubscribeResponse(bytes.NewReader(tt.build(t)))
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantOK, resp.ok != nil)
			assert.Equal(t, tt.wantEnd, resp.end != nil)
			assert.Equal(t, tt.wantDrop, resp.drop != nil)
		})
	}
}

// The response reader applies OK, END and DROP to the subscription.
func TestSendSubscribeStream_ReadSubscribeResponses_EndAndDrop(t *testing.T) {
	var buf bytes.Buffer

	writeFramed := func(msgType byte, encode func(*bytes.Buffer) error) {
		t.Helper()
		buf.WriteByte(msgType)
		require.NoError(t, encode(&buf))
	}

	writeFramed(byte(message.MessageTypeSubscribeOk),
		func(b *bytes.Buffer) error { return (&message.SubscribeOkMessage{Group: 5}).Encode(b) })
	writeFramed(byte(message.MessageTypeSubscribeEnd),
		func(b *bytes.Buffer) error { return (&message.SubscribeEndMessage{Group: 11}).Encode(b) })
	writeFramed(byte(message.MessageTypeSubscribeDrop),
		func(b *bytes.Buffer) error {
			return (&message.SubscribeDropMessage{GroupStart: 2, GroupEnd: 3, ErrorCode: 4}).Encode(b)
		})

	stream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Err: io.EOF}}}
	substr := newSendSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{})

	done := make(chan struct{})
	go func() {
		substr.readSubscribeResponses()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("readSubscribeResponses did not drain the stream")
	}

	start, ok := substr.resolvedStartOK()
	assert.True(t, ok, "OK resolves the start")
	assert.Equal(t, GroupSequence(5), start)
	end, ended := substr.end()
	assert.True(t, ended, "END ends the track")
	assert.Equal(t, GroupSequence(11), end)

	drops := substr.pendingDrops()
	require.Len(t, drops, 1)
	assert.Equal(t, SubscribeDrop{StartGroup: 2, EndGroup: 3, ErrorCode: 4}, drops[0])
}
