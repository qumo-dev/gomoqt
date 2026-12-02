package moqt

import "context"

// pendingInfo is a track's TRACK_INFO while its answer is awaited. A subscriber
// cannot read frame timestamps before it (moq-lite-06 §5.1.4).
type pendingInfo struct {
	// done is closed once info or err is set.
	done   chan struct{}
	info   *PublishInfo
	err    error
	cancel context.CancelFunc
}

// requestInfo asks for a track's TRACK_INFO without waiting for the answer. The
// request ends with the session, or when the result is cancelled.
func (sess *Session) requestInfo(path BroadcastPath, name TrackName) *pendingInfo {
	ctx, cancel := context.WithCancel(sess.ctx)
	p := &pendingInfo{done: make(chan struct{}), cancel: cancel}
	go func() {
		defer cancel()
		defer close(p.done)
		p.info, p.err = sess.askInfo(ctx, path, name)
	}()
	return p
}

// failure returns the error TRACK_INFO ended with, nil while it is awaited.
func (p *pendingInfo) failure() error {
	if p == nil {
		return nil
	}
	select {
	case <-p.done:
		return p.err
	default:
		return nil
	}
}
