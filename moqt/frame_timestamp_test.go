package moqt

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupWriterReader_TimestampRoundTrip(t *testing.T) {
	tests := map[string]struct {
		timestamps []uint64
	}{
		"increasing timestamps": {timestamps: []uint64{1000, 2000, 3000}},
		"decreasing timestamps": {timestamps: []uint64{3000, 2000, 1000}},
		"equal timestamps":      {timestamps: []uint64{500, 500, 500}},
		"zero first timestamp":  {timestamps: []uint64{0, 33, 66}},
		"large first timestamp": {timestamps: []uint64{1 << 50, 1<<50 + 3000}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer

			writer := &GroupWriter{stream: &fakeQUICSendStream{writeTo: &buf}}
			for i, ts := range tt.timestamps {
				frame := NewFrame(8)
				frame.Timestamp = ts
				_, _ = frame.Write([]byte{byte(i)})
				require.NoError(t, writer.WriteFrame(frame))
			}

			reader := &GroupReader{stream: &fakeQUICReceiveStream{readFrom: &buf}}
			got := NewFrame(8)
			for i, want := range tt.timestamps {
				require.NoError(t, reader.ReadFrame(got))
				assert.Equal(t, want, got.Timestamp, "frame %d timestamp", i)
				assert.Equal(t, []byte{byte(i)}, got.Body(), "frame %d payload", i)
			}
		})
	}
}

func TestFrame_Clone_CopiesTimestamp(t *testing.T) {
	frame := NewFrame(4)
	frame.Timestamp = 90000
	_, _ = frame.Write([]byte("abc"))

	clone := frame.Clone()

	assert.Equal(t, frame.Timestamp, clone.Timestamp)
	assert.Equal(t, frame.Body(), clone.Body())
}

func TestFrame_Reset_ClearsTimestamp(t *testing.T) {
	frame := NewFrame(4)
	frame.Timestamp = 90000
	_, err := frame.Write([]byte("abc"))
	require.NoError(t, err)

	frame.Reset()

	assert.Zero(t, frame.Timestamp)
	assert.Empty(t, frame.Body())
}

// Write and WriteTo concern the payload alone.
func TestFrame_PayloadOperations_LeaveTimestamp(t *testing.T) {
	src, dst := NewFrame(4), NewFrame(4)
	src.Timestamp, dst.Timestamp = 90000, 33

	_, err := src.Write([]byte("abc"))
	require.NoError(t, err)
	_, err = src.WriteTo(dst)
	require.NoError(t, err)

	assert.Equal(t, uint64(90000), src.Timestamp)
	assert.Equal(t, uint64(33), dst.Timestamp)
	assert.Equal(t, []byte("abc"), dst.Body())
}

// low-level utility: an io.Writer that blocks with its argument in hand, as a
// QUIC stream does until the data is sent.
type fakeBlockedWriter struct {
	entered chan struct{}
	release chan struct{}
	got     bytes.Buffer
}

var _ io.Writer = (*fakeBlockedWriter)(nil)

func (w *fakeBlockedWriter) Write(p []byte) (int, error) {
	w.entered <- struct{}{}
	<-w.release
	return w.got.Write(p)
}

// One frame may be written to several groups at once, whose timestamp deltas
// differ: a subscriber that starts partway through a group has no earlier frame
// to take the delta from.
func TestFrame_Encode_SharedByBlockedStream(t *testing.T) {
	for name, size := range map[string]int{"empty": 0, "one write": 7, "two writes": 3 * frameWriteChunk} {
		t.Run(name, func(t *testing.T) {
			frame := NewFrame(size)
			frame.Timestamp = 5033
			payload := bytes.Repeat([]byte{7}, size)
			_, err := frame.Write(payload)
			require.NoError(t, err)
			blocked := &fakeBlockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
			done := make(chan error, 1)
			go func() {
				done <- frame.encode(blocked, 5000)
				close(blocked.entered)
			}()

			var other bytes.Buffer
			for range blocked.entered {
				other.Reset()
				require.NoError(t, frame.encode(&other, 0))
				blocked.release <- struct{}{}
			}
			require.NoError(t, <-done)

			for prev, stream := range map[uint64]*bytes.Buffer{5000: &blocked.got, 0: &other} {
				got := NewFrame(0)
				require.NoError(t, got.decode(stream, prev))
				assert.Equal(t, uint64(5033), got.Timestamp, "delta from %d", prev)
				assert.True(t, bytes.Equal(payload, got.Body()), "payload, delta from %d", prev)
				assert.Zero(t, stream.Len(), "nothing after the frame, delta from %d", prev)
			}
		})
	}
}

func TestFrame_Encode_RejectsOutOfRangeTimestamp(t *testing.T) {
	// A timestamp whose delta from prevTimestamp exceeds the 62-bit varint
	// range (reachable on a relay via uint64->int64 wraparound) must return
	// ErrTimestampOutOfRange instead of panicking inside WriteVarint.
	tests := map[string]struct {
		ts uint64
	}{
		"large positive delta": {ts: uint64(1<<63 - 1)},
		"wraparound negative":  {ts: 1},         // prev=1<<63-1 makes delta hugely negative
		"past an int64":        {ts: 1<<64 - 1}, // would wrap to -1
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := NewFrame(0)
			f.Timestamp = tt.ts
			var buf bytes.Buffer

			prev := uint64(0)
			if name == "wraparound negative" {
				prev = uint64(1<<63 - 1)
			}
			err := f.encode(&buf, prev)
			assert.ErrorIs(t, err, ErrTimestampOutOfRange)
		})
	}
}
