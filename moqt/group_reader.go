package moqt

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"sync"
	"time"

	"github.com/qumo-dev/gomoqt/transport"
)

func newGroupReader(sequence GroupSequence, stream transport.ReceiveStream, groupManager *groupReaderManager) *GroupReader {
	r := &GroupReader{
		sequence:     sequence,
		stream:       stream,
		wake:         make(chan struct{}, 1),
		groupManager: groupManager,
	}

	if groupManager != nil {
		groupManager.addGroup(r)
	}

	return r
}

// GroupReader receives group data for a subscribed track.
// Each GroupReader corresponds to a GroupSequence and provides methods to read frames.
type GroupReader struct {
	sequence GroupSequence

	stream     transport.ReceiveStream
	frameCount int64

	// codec decodes the group's frames. Its timescale is set from info before
	// the first frame is read; a nil info leaves the default.
	codec frameCodec
	info  *pendingInfo

	// waitMu guards what ends or bounds the wait for info.
	waitMu    sync.Mutex
	deadline  time.Time
	cancelled bool
	// wake tells the wait that either changed.
	wake chan struct{}

	groupManager *groupReaderManager

	// stop, when set, stops Fetch watching the request's context. It is
	// called when the group ends for this reader (ReadFrame returns an error,
	// or CancelRead is called); like any context.AfterFunc stop, it is safe
	// to call more than once.
	stop func() bool
}

// GroupSequence returns the GroupSequence this reader belongs to.
func (s *GroupReader) GroupSequence() GroupSequence {
	return s.sequence
}

// ReadFrame decodes the next Frame from the group stream into the provided frame buffer,
// replacing its payload and its Timestamp. On an error, what the frame holds is unspecified.
// If io.EOF is returned, the group stream has been closed. A reset is a
// *GroupError.
//
// The first call waits for the track's TRACK_INFO, without which timestamps
// cannot be read, and fails if the publisher does not answer it.
func (s *GroupReader) ReadFrame(frame *Frame) error {
	if frame == nil {
		panic("nil frame")
	}
	infoErr := s.awaitInfo()
	if errors.Is(infoErr, os.ErrDeadlineExceeded) {
		return infoErr
	}
	err := s.codec.decode(s.stream, frame)
	if err == nil {
		// Without TRACK_INFO the frame's timestamp means nothing. The stream was
		// read first, for a reset's code or an empty group's end to be reported.
		err = infoErr
	}
	if err != nil {
		// Any decode error ends the group stream for this reader.
		if s.stop != nil {
			s.stop()
		}
		if errors.Is(err, io.EOF) {
			return err
		}

		if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
			return &GroupError{StreamError: strErr}
		}

		return err
	}

	s.frameCount++

	return nil
}

// awaitInfo waits for the track's TRACK_INFO, until the read deadline. A
// cancelled group does not wait: reading its stream reports the cancellation.
func (s *GroupReader) awaitInfo() error {
	for s.info != nil {
		s.waitMu.Lock()
		deadline, cancelled := s.deadline, s.cancelled
		s.waitMu.Unlock()
		if cancelled {
			return nil
		}
		var expired <-chan time.Time
		if !deadline.IsZero() {
			expired = time.After(time.Until(deadline))
		}
		select {
		case <-s.info.done:
			if s.info.err != nil {
				return fmt.Errorf("moqt: no TRACK_INFO for the track: %w", s.info.err)
			}
			s.codec.scale = timescale(s.info.info.Timescale)
			s.info = nil
		case <-expired:
			return os.ErrDeadlineExceeded
		case <-s.wake:
		}
	}
	return nil
}

// wakeWait has awaitInfo look at the deadline and the cancellation again.
func (s *GroupReader) wakeWait() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// CancelRead cancels the group using the provided GroupErrorCode.
func (s *GroupReader) CancelRead(code GroupErrorCode) {
	s.waitMu.Lock()
	s.cancelled = true
	s.waitMu.Unlock()
	s.wakeWait()
	s.stream.CancelRead(transport.StreamErrorCode(code))
	if s.stop != nil {
		s.stop()
	}

	if s.groupManager != nil {
		s.groupManager.removeGroup(s)
	}
}

// SetReadDeadline sets the read deadline for read operations.
func (s *GroupReader) SetReadDeadline(t time.Time) error {
	s.waitMu.Lock()
	s.deadline = t
	s.waitMu.Unlock()
	s.wakeWait()
	return s.stream.SetReadDeadline(t)
}

// Frames returns a sequence that yields decoded frames from the group stream.
func (s *GroupReader) Frames(buf *Frame) iter.Seq[*Frame] {
	return func(yield func(*Frame) bool) {
		if buf == nil {
			buf = NewFrame(0)
		}
		var err error
		for {
			err = s.ReadFrame(buf)
			if err != nil {
				return
			}

			if !yield(buf) {
				return
			}
		}
	}
}
