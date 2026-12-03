package moqt

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qumo-dev/gomoqt/transport"
)

// countingSendStream wraps a transport.SendStream and counts the Write calls
// and bytes that go through it, changing nothing else, so a benchmark can
// report writes per frame.
type countingSendStream struct {
	inner transport.SendStream

	writeCalls   atomic.Int64
	bytesWritten atomic.Int64
}

var _ transport.SendStream = (*countingSendStream)(nil)

func newCountingSendStream(inner transport.SendStream) *countingSendStream {
	return &countingSendStream{inner: inner}
}

func (c *countingSendStream) Write(p []byte) (int, error) {
	n, err := c.inner.Write(p)
	c.writeCalls.Add(1)
	c.bytesWritten.Add(int64(n))
	return n, err
}

func (c *countingSendStream) CancelWrite(code transport.StreamErrorCode) {
	c.inner.CancelWrite(code)
}

func (c *countingSendStream) SetWriteDeadline(t time.Time) error {
	return c.inner.SetWriteDeadline(t)
}

func (c *countingSendStream) Close() error {
	return c.inner.Close()
}

func (c *countingSendStream) Context() context.Context {
	return c.inner.Context()
}

func (c *countingSendStream) SetPriority(urgency int8, incremental bool) {
	c.inner.SetPriority(urgency, incremental)
}

// writeCounters is a snapshot of a countingSendStream's counters.
type writeCounters struct {
	writeCalls   int64
	bytesWritten int64
}

func (c *countingSendStream) snapshot() writeCounters {
	return writeCounters{
		writeCalls:   c.writeCalls.Load(),
		bytesWritten: c.bytesWritten.Load(),
	}
}

// reset zeroes the counters, between benchmark iterations.
func (c *countingSendStream) reset() {
	c.writeCalls.Store(0)
	c.bytesWritten.Store(0)
}

// bytesWriterSink is an io.Writer that copies every Write into a growing
// buffer, unlike io.Discard, so a benchmark measures a real copy where
// standing up a QUIC pair is impractical. Benchmarks reset it per iteration.
type bytesWriterSink struct {
	mu  sync.Mutex
	buf []byte
}

var _ io.Writer = (*bytesWriterSink)(nil)

func newBytesWriterSink(cap int) *bytesWriterSink {
	return &bytesWriterSink{buf: make([]byte, 0, cap)}
}

func (s *bytesWriterSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.buf = append(s.buf, p...)
	s.mu.Unlock()
	return len(p), nil
}

// reset clears the buffer while keeping its capacity.
func (s *bytesWriterSink) reset() {
	s.mu.Lock()
	s.buf = s.buf[:0]
	s.mu.Unlock()
}
