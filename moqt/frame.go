package moqt

import (
	"errors"
	"io"
	"math"
	"sync"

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
	// Timestamp is the frame's presentation timestamp, expressed in the
	// track's Timescale (units per second, carried in TRACK_INFO).
	// It is encoded on the wire as a zigzag delta from the previous frame
	// on the same group stream; the first frame is delta-encoded from 0.
	Timestamp uint64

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

// encode writes the frame in MOQ format: zigzag timestamp delta relative to
// prevTimestamp, varint length, then payload. It only reads the frame: the
// prefix depends on the stream it is written to, and a blocked Write holds on to
// its buffer, so neither may live in a frame several streams share.
func (f *Frame) encode(w io.Writer, prevTimestamp uint64) error {
	// The timestamp delta is zigzag-mapped then varint-encoded, which only
	// fits a 62-bit value. A delta outside [-2^61, 2^61-1] would overflow the
	// varint and panic inside WriteVarint. That cannot be produced by a
	// well-formed local publisher, but a relay re-publishing frames whose
	// timestamps were reconstructed from a malicious/crafted upstream can
	// drive the uint64→int64 cast into wraparound. Reject it explicitly
	// rather than crashing the process on untrusted input.
	const (
		maxFrameTimestampDelta = int64(1)<<61 - 1
		minFrameTimestampDelta = -int64(1) << 61
	)
	if f.Timestamp > math.MaxInt64 {
		// It would wrap to a negative timestamp, which no receiver accepts.
		return ErrTimestampOutOfRange
	}
	signed := int64(f.Timestamp) - int64(prevTimestamp)
	if signed > maxFrameTimestampDelta || signed < minFrameTimestampDelta {
		return ErrTimestampOutOfRange
	}
	delta := message.ZigzagEncode(signed)

	buf := frameWriteBuffers.Get().(*[]byte)
	defer frameWriteBuffers.Put(buf)
	b, _ := message.WriteVarint((*buf)[:0], delta)
	b, _ = message.WriteMessageLength(b, uint64(len(f.body)))
	n := min(len(f.body), cap(b)-len(b))
	b = append(b, f.body[:n]...)
	if _, err := w.Write(b); err != nil {
		return err
	}
	if n == len(f.body) {
		return nil
	}
	_, err := w.Write(f.body[n:])
	return err
}

// decode reads a MOQ frame from the reader, updating the timestamp and payload.
// prevTimestamp is the previous frame's timestamp on the same stream (0 for the
// first frame). The payload buffer is reused or reallocated as needed.
//
// io.EOF means src ended cleanly before the frame; once its first byte is read,
// an end of src is a truncated frame, io.ErrUnexpectedEOF. A timestamp the
// delta would take below zero is ErrTimestampOutOfRange.
func (f *Frame) decode(src io.Reader, prevTimestamp uint64) error {
	delta, err := message.ReadMessageLength(src)
	if err != nil {
		return err
	}
	timestamp := int64(prevTimestamp) + message.ZigzagDecode(delta)
	if timestamp < 0 {
		return ErrTimestampOutOfRange
	}
	f.Timestamp = uint64(timestamp)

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
