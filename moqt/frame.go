package moqt

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
)

// frameWriteChunk is the most of a frame that encode copies to write it
// together with its wire prefix: a few packets, so that a short frame takes one
// write and a long one does not start with a packet holding the prefix alone.
const frameWriteChunk = 4 * 1024

// frameWriteBuffers holds the buffers encode assembles that first write in.
var frameWriteBuffers = sync.Pool{New: func() any {
	b := make([]byte, 0, frameWriteChunk)
	return &b
}}

// frameReadChunk is the least a frame's buffer grows by while its payload is
// read, so a large frame is read in a few doubling steps.
const frameReadChunk = 64 * 1024

// Frame represents a MOQ frame.
// It provides methods to build, read, and encode MOQ payloads.
//
// Body, Len, Cap, Write and WriteTo concern the payload alone. Reset and
// Clone concern the whole frame, its Timestamp included. Copying a payload
// into a reused frame therefore leaves the Timestamp to set:
//
//	dst.Reset()
//	dst.Timestamp = src.Timestamp
//	dst.Write(src.Body())
//
// Writing a frame to a group does not change it, so one frame may be written
// to several groups at once, as long as nothing modifies it meanwhile.
type Frame struct {
	// Timestamp is the frame's presentation timestamp: the time since an origin
	// the publisher chose, so on its own it is not a point in time. On the wire
	// it is rounded to the track's Timescale. It must not be negative.
	Timestamp time.Duration

	body []byte
}

// NewFrame creates a new Frame with the specified payload capacity.
// The frame is initialized with empty payload and a zero Timestamp, and ready
// for data to be appended.
func NewFrame(cap int) *Frame {
	f := &Frame{}
	f.init(cap)
	return f
}

// Reset returns the frame to the state NewFrame made it in, an empty payload
// and a zero Timestamp, while preserving the buffer capacity. This allows the
// frame to be reused without reallocation.
func (f *Frame) Reset() {
	f.Timestamp = 0
	f.body = f.body[:0]
}

// Body returns the frame payload bytes.
// Use Write to add data and Reset to clear the frame.
func (f *Frame) Body() []byte {
	return f.body
}

// init moves the payload to a new buffer of the given capacity.
func (f *Frame) init(cap int) {
	f.body = append(make([]byte, 0, cap), f.body...)
}

// append appends bytes to the frame payload and grows the buffer when needed.
// This helper is used by Write and Clone.
func (f *Frame) append(b []byte) {
	if len(b)+len(f.body) > cap(f.body) {
		// Reallocate the body buffer if necessary
		cap := max(len(f.body)+len(b), 2*cap(f.body))
		f.init(cap)
	}

	f.body = append(f.body, b...)
}

// Len returns the current length of the payload in bytes.
func (f *Frame) Len() int {
	return len(f.body)
}

// Cap returns the current capacity of the payload buffer.
func (f *Frame) Cap() int {
	return cap(f.body)
}

// frameCodec writes or reads the frames of one group stream, where each
// timestamp is a zigzag delta from the previous one in the track's units.
type frameCodec struct {
	// prev is the previous frame's timestamp in wire units, 0 before the first.
	prev  uint64
	scale timescale
}

// encode writes f in MOQ format: timestamp delta, varint length, then payload.
// It only reads the frame: the prefix depends on the stream it is written to,
// and a blocked Write holds on to its buffer, so neither may live in a frame
// several streams share.
func (c *frameCodec) encode(w io.Writer, f *Frame) error {
	ts, ok := c.scale.units(f.Timestamp)
	if !ok {
		return ErrTimestampOutOfRange
	}
	// The zigzag-mapped delta must fit the varint's 62 bits, or WriteVarint
	// panics: a delta outside [-2^61, 2^61-1] is refused.
	signed := int64(ts) - int64(c.prev)
	if signed > 1<<61-1 || signed < -1<<61 {
		return ErrTimestampOutOfRange
	}

	buf := frameWriteBuffers.Get().(*[]byte)
	defer frameWriteBuffers.Put(buf)
	b, _ := message.WriteVarint((*buf)[:0], message.ZigzagEncode(signed))
	b, _ = message.WriteMessageLength(b, uint64(len(f.body)))
	n := min(len(f.body), cap(b)-len(b))
	b = append(b, f.body[:n]...)
	if _, err := w.Write(b); err != nil {
		return err
	}
	if n < len(f.body) {
		if _, err := w.Write(f.body[n:]); err != nil {
			return err
		}
	}
	c.prev = ts
	return nil
}

// decode reads a frame from src into f. The payload buffer is reused or
// reallocated as needed.
//
// io.EOF means src ended cleanly before the frame; once its first byte is read,
// an end of src is a truncated frame, io.ErrUnexpectedEOF. A timestamp below
// zero, or past what a time.Duration holds, is ErrTimestampOutOfRange.
func (c *frameCodec) decode(src io.Reader, f *Frame) error {
	delta, err := message.ReadMessageLength(src)
	if err != nil {
		return err
	}
	units := int64(c.prev) + message.ZigzagDecode(delta)
	if units < 0 {
		return ErrTimestampOutOfRange
	}
	ts, ok := c.scale.duration(uint64(units))
	if !ok {
		return ErrTimestampOutOfRange
	}
	f.Timestamp = ts

	num, err := message.ReadMessageLength(src)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}

	// If payload length is zero, reset the slice to zero length
	if num == 0 {
		f.body = f.body[:0]
		c.prev = uint64(units)
		return nil
	}

	if num > message.MaxFrameSize {
		return message.ErrMessageTooLarge
	}

	// Grow the buffer as payload bytes arrive, not to the declared length up
	// front: otherwise a peer could declare MaxFrameSize on many streams and
	// make this endpoint reserve all of it without sending a byte. A reused
	// buffer that already fits the payload is read into in one go.
	f.body = f.body[:0]
	for remaining := int(num); remaining > 0; {
		if len(f.body) == cap(f.body) {
			f.init(min(len(f.body)+remaining, max(frameReadChunk, 2*cap(f.body))))
		}
		start := len(f.body)
		n := min(remaining, cap(f.body)-start)
		f.body = f.body[:start+n]
		if _, err := io.ReadFull(src, f.body[start:]); err != nil {
			// A frame whose header was read is whole or truncated: a stream
			// ending in its payload, even before the payload's first byte, is
			// never the clean end of the group that io.EOF means.
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		remaining -= n
	}

	c.prev = uint64(units)
	return nil
}

// Clone creates a deep copy of the frame: its payload and its Timestamp.
// The cloned frame is completely independent from the original.
func (f *Frame) Clone() *Frame {
	clone := NewFrame(f.Cap())
	clone.Timestamp = f.Timestamp
	clone.append(f.Body())
	return clone
}

// WriteTo implements io.WriterTo for the payload, returning the number of bytes
// written. The Timestamp is not part of it.
func (f *Frame) WriteTo(w io.Writer) (int64, error) {
	n, err := w.Write(f.body)
	return int64(n), err
}

// Write implements io.Writer interface for frame payloads.
// It appends the provided bytes to the payload and returns the number of bytes written.
func (f *Frame) Write(p []byte) (int, error) {
	f.append(p)
	return len(p), nil
}
