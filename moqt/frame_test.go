package moqt

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewFrame(t *testing.T) {
	tests := map[string]struct {
		capacity int
		data     []byte
		expected []byte
	}{
		"normal data": {
			capacity: 100,
			data:     []byte("test frame data"),
			expected: []byte("test frame data"),
		},
		"empty data": {
			capacity: 10,
			data:     []byte{},
			expected: []byte{},
		},
		"binary data": {
			capacity: 50,
			data:     []byte{0x00, 0x01, 0x02, 0xFF},
			expected: []byte{0x00, 0x01, 0x02, 0xFF},
		},
		"zero capacity": {
			capacity: 0,
			data:     nil,
			expected: []byte{},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			frame := NewFrame(tt.capacity)
			assert.NotNil(t, frame)

			if len(tt.data) > 0 {
				_, _ = frame.Write(tt.data)
			}

			assert.Equal(t, tt.expected, frame.Body())
		})
	}
}

func TestFrame_WriteGrowth(t *testing.T) {
	// Test that Write correctly grows the body buffer when needed
	frame := NewFrame(5)
	assert.Equal(t, 5, frame.Cap())
	assert.Equal(t, 0, frame.Len())

	// Write data within capacity
	_, _ = frame.Write([]byte("abc"))
	assert.Equal(t, 3, frame.Len())
	assert.Equal(t, []byte("abc"), frame.Body())

	// Write more data to trigger growth
	_, _ = frame.Write([]byte("defghij"))
	assert.Equal(t, 10, frame.Len())
	assert.Equal(t, []byte("abcdefghij"), frame.Body())
	assert.True(t, frame.Cap() >= 10)
}

func TestFrame_Reset(t *testing.T) {
	// Test that Reset clears the body while preserving capacity
	frame := NewFrame(20)
	_, _ = frame.Write([]byte("some data"))
	assert.Equal(t, 9, frame.Len())
	originalCap := frame.Cap()

	frame.Reset()
	assert.Equal(t, 0, frame.Len())
	assert.Equal(t, originalCap, frame.Cap())
	assert.Len(t, frame.Body(), 0)

	// Verify we can write again after reset
	_, _ = frame.Write([]byte("new data"))
	assert.Equal(t, 8, frame.Len())
	assert.Equal(t, []byte("new data"), frame.Body())
}

func TestFrame_Clone(t *testing.T) {
	// Test that Clone creates an independent copy
	originalData := []byte("original data")
	frame := NewFrame(len(originalData))
	_, _ = frame.Write(originalData)

	clone := frame.Clone()
	assert.NotNil(t, clone)
	assert.Equal(t, frame.Body(), clone.Body())

	// Modify original and verify clone is unchanged
	frame.Reset()
	_, _ = frame.Write([]byte("modified"))
	assert.Equal(t, []byte("modified"), frame.Body())
	assert.Equal(t, originalData, clone.Body())

	// Verify bodies point to different underlying arrays
	assert.NotSame(t, &frame.Body()[0], &clone.Body()[0])
}

func TestFrame_EncodeDecode_RoundTrip(t *testing.T) {
	// Test encode/decode round trip with various payloads
	tests := []struct {
		name    string
		payload []byte
	}{
		{"empty", []byte{}},
		{"small", []byte("test")},
		{"medium", []byte("this is a medium-sized payload for testing")},
		{"binary", []byte{0x00, 0x01, 0x02, 0xFF, 0xFE}},
		{"large", make([]byte, 1024)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Run two scenarios for each payload:
			//  - preallocated: frame initialized with enough capacity to avoid realloc
			//  - realloc: frame initialized with a tiny capacity to force growth/realloc
			scenarios := []struct {
				name    string
				initalC int
			}{
				{"preallocated", len(tt.payload) + 8},
				{"realloc", 2},
			}

			for _, sc := range scenarios {
				t.Run(sc.name, func(t *testing.T) {
					// Create and encode frame
					frame := NewFrame(sc.initalC)
					_, _ = frame.Write(tt.payload)

					var buf bytes.Buffer
					// encode must succeed (fatal for this subtest)
					require.NoError(t, (&frameCodec{}).encode(&buf, frame))

					// Skip the timestamp delta varint, then ensure the encoded
					// length equals the payload length
					r := bytes.NewReader(buf.Bytes())
					delta, err := message.ReadMessageLength(r)
					require.NoError(t, err)
					require.Equal(t, uint64(0), delta)
					n, err := message.ReadMessageLength(r)
					require.NoError(t, err)
					require.Equal(t, uint64(len(tt.payload)), n)

					// Read the payload and compare exact bytes
					got := make([]byte, n)
					_, err = io.ReadFull(r, got)
					require.NoError(t, err)
					assert.Equal(t, tt.payload, got)

					// There must be no extra trailing bytes
					rem := make([]byte, 1)
					nn, _ := r.Read(rem)
					assert.Equal(t, 0, nn)
				})
			}
		})
	}
}

func TestFrame_WriteTo(t *testing.T) {
	// Test WriteTo writes the payload to a writer
	tests := []struct {
		name    string
		payload []byte
	}{
		{"empty", []byte{}},
		{"text", []byte("hello world")},
		{"binary", []byte{0x00, 0x01, 0x02, 0xFF}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := NewFrame(len(tt.payload) + 8)
			_, _ = frame.Write(tt.payload)

			var buf bytes.Buffer
			n, err := frame.WriteTo(&buf)
			assert.NoError(t, err)
			assert.Equal(t, int64(len(tt.payload)), n)
			// For empty payload, buf.Bytes() returns nil, not empty slice
			if len(tt.payload) == 0 {
				assert.Len(t, buf.Bytes(), 0)
			} else {
				assert.Equal(t, tt.payload, buf.Bytes())
			}
		})
	}
}

// A failed write still reports the bytes it wrote, as io.WriterTo asks.
func TestFrame_WriteTo_ReportsPartialWrite(t *testing.T) {
	frame := NewFrame(8)
	_, err := frame.Write([]byte("payload"))
	require.NoError(t, err)
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(r, make([]byte, 3))
		done <- errors.Join(err, r.CloseWithError(io.ErrClosedPipe))
	}()

	n, err := frame.WriteTo(w)

	assert.ErrorIs(t, err, io.ErrClosedPipe)
	assert.Equal(t, int64(3), n)
	require.NoError(t, <-done)
}

func TestFrame_LenAndCap(t *testing.T) {
	// Test Len and Cap methods reflect internal state correctly
	frame := NewFrame(50)
	assert.Equal(t, 0, frame.Len())
	assert.Equal(t, 50, frame.Cap())

	_, _ = frame.Write([]byte("test"))
	assert.Equal(t, 4, frame.Len())
	assert.Equal(t, 50, frame.Cap())

	// After growth
	largeData := make([]byte, 100)
	_, _ = frame.Write(largeData)
	assert.Equal(t, 104, frame.Len())
	assert.True(t, frame.Cap() >= 104)
}

func TestFrame_EncodeHeaderLayout(t *testing.T) {
	// Test that encode correctly uses the header buffer for length encoding
	// This verifies the MOQ encoding optimization where header stores length varint
	frame := NewFrame(10)
	_, _ = frame.Write([]byte("test"))

	var buf bytes.Buffer
	err := (&frameCodec{}).encode(&buf, frame)
	assert.NoError(t, err)

	encoded := buf.Bytes()
	assert.NotEmpty(t, encoded)
	// First byte(s) should be length header, followed by payload
	assert.True(t, len(encoded) > len([]byte("test")))
}

func TestFrame_Write(t *testing.T) {
	// Test Write implements io.Writer interface
	tests := []struct {
		name  string
		data  [][]byte
		total int
	}{
		{"single write", [][]byte{[]byte("hello")}, 5},
		{"multiple writes", [][]byte{[]byte("hello"), []byte(" "), []byte("world")}, 11},
		{"empty write", [][]byte{[]byte("")}, 0},
		{"binary data", [][]byte{{0x00, 0x01, 0x02}}, 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := NewFrame(100)
			totalWritten := 0

			for _, data := range tt.data {
				n, err := frame.Write(data)
				assert.NoError(t, err)
				assert.Equal(t, len(data), n)
				totalWritten += n
			}

			assert.Equal(t, tt.total, frame.Len())
			assert.Equal(t, tt.total, totalWritten)
		})
	}
}

func TestFrame_Write_AsIOWriter(t *testing.T) {
	// Test that Frame can be used as io.Writer with io.Copy
	frame := NewFrame(100)

	// Write to frame using io.Copy
	source := bytes.NewReader([]byte("test data from reader"))
	n, err := io.Copy(frame, source)
	assert.NoError(t, err)
	assert.Equal(t, int64(21), n)
	assert.Equal(t, []byte("test data from reader"), frame.Body())
}

func TestFrame_Encode(t *testing.T) {
	// Verify that encode writes exactly the u16 length header followed by payload
	tests := map[string]struct {
		payload []byte
	}{
		"empty":  {payload: []byte{}},
		"small":  {payload: []byte("a")},
		"medium": {payload: make([]byte, 1000)},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			frame := NewFrame(len(tt.payload) + 8)
			if len(tt.payload) > 0 {
				_, _ = frame.Write(tt.payload)
			}

			var buf bytes.Buffer
			require.NoError(t, (&frameCodec{}).encode(&buf, frame))

			// Build expected bytes: varint(timestamp delta = 0), varint(length),
			// then payload
			expectedHeader, _ := message.WriteVarint(nil, 0)
			expectedHeader, _ = message.WriteMessageLength(expectedHeader, uint64(len(tt.payload)))
			expected := append(expectedHeader, tt.payload...)

			got := buf.Bytes()
			// The encode implementation writes header right-aligned in an 8-byte area
			// but the result should equal header+payload exactly (no extra zeros)
			assert.Equal(t, expected, got)
		})
	}
}

// TestFrame_decode_RejectsOversizedLength ensures Frame.decode rejects a payload
// length prefix exceeding MaxFrameSize with ErrMessageTooLarge before growing its
// buffer, preventing an OOM DoS via a maxUint62 payload length.
func TestFrame_decode_RejectsOversizedLength(t *testing.T) {
	// Largest value expressible in a QUIC varint (uint62 max), encoded as the
	// payload length prefix. No payload bytes follow.
	// The wire prefix is the timestamp delta varint followed by the length.
	lengthPrefix, _ := message.WriteVarint(nil, 0)
	lengthPrefix, _ = message.WriteMessageLength(lengthPrefix, 1<<62-1)

	f := NewFrame(0)
	err := (&frameCodec{}).decode(bytes.NewReader(lengthPrefix), f)
	assert.ErrorIs(t, err, message.ErrMessageTooLarge)
}

// TestFrame_decode_GrowsWithArrivingBytes ensures a declared frame length
// reserves nothing by itself: a peer that declares a large frame but sends only
// a few bytes leaves the buffer at one read chunk, not the declared size.
func TestFrame_decode_GrowsWithArrivingBytes(t *testing.T) {
	wire, _ := message.WriteVarint(nil, 0)
	wire, _ = message.WriteMessageLength(wire, 40<<20)
	wire = append(wire, "short"...)

	f := NewFrame(0)
	err := (&frameCodec{}).decode(bytes.NewReader(wire), f)

	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.LessOrEqual(t, f.Cap(), frameReadChunk)
}

// TestFrame_decode_TruncatedAtChunkBoundary ensures a stream that ends exactly
// where a read chunk ends, short of the declared payload, is reported as a
// truncated frame, not as io.EOF, which ReadFrame passes on as the clean end of
// the group.
func TestFrame_decode_TruncatedAtChunkBoundary(t *testing.T) {
	wire, _ := message.WriteVarint(nil, 0)
	wire, _ = message.WriteMessageLength(wire, 2*frameReadChunk)
	wire = append(wire, make([]byte, frameReadChunk)...)

	f := NewFrame(0)
	err := (&frameCodec{}).decode(bytes.NewReader(wire), f)

	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

// TestFrame_decode_LargePayload ensures a payload larger than one read chunk
// decodes intact, both into a fresh frame and into a reused one that already
// has room for it.
func TestFrame_decode_LargePayload(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), (5*frameReadChunk+7)/16)
	wire, _ := message.WriteVarint(nil, 0)
	wire, _ = message.WriteMessageLength(wire, uint64(len(payload)))
	wire = append(wire, payload...)

	tests := map[string]*Frame{
		"fresh":  NewFrame(0),
		"reused": NewFrame(len(payload)),
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, (&frameCodec{}).decode(bytes.NewReader(wire), f))
			assert.Equal(t, payload, f.Body())
		})
	}
}

// TestFrame_decode_ShortReads ensures a payload larger than one read chunk
// decodes intact when the transport delivers it in pieces that do not line up
// with the chunks, or delivers the last bytes together with io.EOF.
func TestFrame_decode_ShortReads(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), (3*frameReadChunk+7)/16)
	wire, _ := message.WriteVarint(nil, 0)
	wire, _ = message.WriteMessageLength(wire, uint64(len(payload)))
	wire = append(wire, payload...)

	tests := map[string]io.Reader{
		"half reads":       iotest.HalfReader(bytes.NewReader(wire)),
		"data with io.EOF": iotest.DataErrReader(bytes.NewReader(wire)),
	}
	for name, src := range tests {
		t.Run(name, func(t *testing.T) {
			f := NewFrame(0)
			require.NoError(t, (&frameCodec{}).decode(src, f))
			assert.Equal(t, payload, f.Body())
		})
	}
}

// TestFrame_decode_ReadErrorMidFrame ensures a transport error after part of a
// frame has arrived is passed on as is, not reported as a truncated frame or
// as the clean end of the group.
func TestFrame_decode_ReadErrorMidFrame(t *testing.T) {
	wire := []byte{0x00, 0x02, 'a', 'b'}
	// One byte per read, so the timeout lands on the second read: after the
	// timestamp delta, before the length.
	src := iotest.TimeoutReader(iotest.OneByteReader(bytes.NewReader(wire)))

	err := (&frameCodec{}).decode(src, NewFrame(0))

	assert.ErrorIs(t, err, iotest.ErrTimeout)
}

// TestFrame_decode_Truncated ensures a stream that ends anywhere inside a
// frame, even before its payload's first byte, is a truncated frame, while one
// that ends before the frame is the clean end of the group, through a reader
// that is an io.ByteReader and through readers that are not: one that delivers
// a byte per Read and one that returns the last bytes together with io.EOF.
func TestFrame_decode_Truncated(t *testing.T) {
	tests := map[string]struct {
		wire []byte
		want error
	}{
		"before the frame":           {wire: nil, want: io.EOF},
		"inside the timestamp delta": {wire: []byte{0x40}, want: io.ErrUnexpectedEOF},
		"before the length":          {wire: []byte{0x00}, want: io.ErrUnexpectedEOF},
		"inside the length":          {wire: []byte{0x00, 0x40}, want: io.ErrUnexpectedEOF},
		"before the payload":         {wire: []byte{0x00, 0x02}, want: io.ErrUnexpectedEOF},
		"inside the payload":         {wire: []byte{0x00, 0x02, 'a'}, want: io.ErrUnexpectedEOF},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			readers := map[string]io.Reader{
				"byte reader":       bytes.NewReader(tt.wire),
				"one byte per read": iotest.OneByteReader(bytes.NewReader(tt.wire)),
				"data with io.EOF":  iotest.DataErrReader(bytes.NewReader(tt.wire)),
			}
			for readerName, r := range readers {
				t.Run(readerName, func(t *testing.T) {
					err := (&frameCodec{}).decode(r, NewFrame(0))

					assert.ErrorIs(t, err, tt.want)
				})
			}
		})
	}
}

// TestFrame_decode_NegativeTimestamp ensures a delta that takes a timestamp
// below zero is refused rather than wrapped.
func TestFrame_decode_NegativeTimestamp(t *testing.T) {
	tests := map[string]struct {
		wire []byte
		prev uint64
	}{
		"a first frame before zero": {wire: []byte{0x01, 0x00}},                   // zigzag 1 = -1
		"a later frame before zero": {wire: []byte{0x4b, 0xb9, 0x00}, prev: 1000}, // zigzag 3001 = -1501
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := (&frameCodec{prev: tt.prev}).decode(bytes.NewReader(tt.wire), NewFrame(0))

			assert.ErrorIs(t, err, ErrTimestampOutOfRange)
		})
	}
}
