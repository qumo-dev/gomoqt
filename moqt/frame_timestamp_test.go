package moqt

import (
	"bytes"
	"io"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupWriterReader_TimestampRoundTrip(t *testing.T) {
	tests := map[string]struct {
		timestamps []time.Duration
	}{
		"increasing timestamps": {timestamps: []time.Duration{time.Second, 2 * time.Second, 3 * time.Second}},
		"decreasing timestamps": {timestamps: []time.Duration{3 * time.Second, 2 * time.Second, time.Second}},
		"equal timestamps":      {timestamps: []time.Duration{time.Second, time.Second, time.Second}},
		"zero first timestamp":  {timestamps: []time.Duration{0, 33 * time.Millisecond, 66 * time.Millisecond}},
		"large first timestamp": {timestamps: []time.Duration{200 * 365 * 24 * time.Hour, 200*365*24*time.Hour + time.Microsecond}},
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
	frame.Timestamp = time.Second
	_, _ = frame.Write([]byte("abc"))

	clone := frame.Clone()

	assert.Equal(t, frame.Timestamp, clone.Timestamp)
	assert.Equal(t, frame.Body(), clone.Body())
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
			frame.Timestamp = 5033 * time.Microsecond
			payload := bytes.Repeat([]byte{7}, size)
			_, err := frame.Write(payload)
			require.NoError(t, err)
			blocked := &fakeBlockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
			done := make(chan error, 1)
			go func() {
				done <- (&frameCodec{prev: 5000}).encode(blocked, frame)
				close(blocked.entered)
			}()

			var other bytes.Buffer
			for range blocked.entered {
				other.Reset()
				require.NoError(t, (&frameCodec{}).encode(&other, frame))
				blocked.release <- struct{}{}
			}
			require.NoError(t, <-done)

			for prev, stream := range map[uint64]*bytes.Buffer{5000: &blocked.got, 0: &other} {
				got := NewFrame(0)
				require.NoError(t, (&frameCodec{prev: prev}).decode(stream, got))
				assert.Equal(t, 5033*time.Microsecond, got.Timestamp, "delta from %d", prev)
				assert.True(t, bytes.Equal(payload, got.Body()), "payload, delta from %d", prev)
				assert.Zero(t, stream.Len(), "nothing after the frame, delta from %d", prev)
			}
		})
	}
}

func TestFrame_Reset_ClearsTimestamp(t *testing.T) {
	frame := NewFrame(4)
	frame.Timestamp = time.Second
	_, err := frame.Write([]byte("abc"))
	require.NoError(t, err)

	frame.Reset()

	assert.Zero(t, frame.Timestamp)
	assert.Empty(t, frame.Body())
}

// Write and WriteTo concern the payload alone.
func TestFrame_PayloadOperations_LeaveTimestamp(t *testing.T) {
	src, dst := NewFrame(4), NewFrame(4)
	src.Timestamp, dst.Timestamp = 2*time.Second, time.Second

	_, err := src.Write([]byte("abc"))
	require.NoError(t, err)
	_, err = src.WriteTo(dst)
	require.NoError(t, err)

	assert.Equal(t, 2*time.Second, src.Timestamp)
	assert.Equal(t, time.Second, dst.Timestamp)
	assert.Equal(t, []byte("abc"), dst.Body())
}

func TestFrame_Encode_RejectsOutOfRangeTimestamp(t *testing.T) {
	// A timestamp that cannot be encoded returns ErrTimestampOutOfRange instead
	// of panicking inside WriteVarint or wrapping on the wire.
	tests := map[string]struct {
		ts    time.Duration
		prev  uint64
		scale timescale
	}{
		"negative":             {ts: -1},
		"smallest":             {ts: math.MinInt64},
		"large positive delta": {ts: math.MaxInt64, scale: timescale(time.Second)},
		"large negative delta": {ts: 1, prev: math.MaxInt64},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := NewFrame(0)
			f.Timestamp = tt.ts
			var buf bytes.Buffer

			err := (&frameCodec{prev: tt.prev, scale: tt.scale}).encode(&buf, f)
			assert.ErrorIs(t, err, ErrTimestampOutOfRange)
		})
	}
}
