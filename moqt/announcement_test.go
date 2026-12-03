package moqt

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNewAnnouncement(t *testing.T) {
	announcement, end := NewAnnouncement(t.Context(), "/test/path")
	defer end()

	assert.Equal(t, BroadcastPath("/test/path"), announcement.BroadcastPath())
	assert.True(t, announcement.IsActive())
}

func TestNewAnnouncement_InvalidPaths(t *testing.T) {
	invalid := map[string]BroadcastPath{
		"empty":            BroadcastPath(""),
		"no leading slash": BroadcastPath("test/path"),
	}

	for name, p := range invalid {
		t.Run(name, func(t *testing.T) {
			assert.Panics(t, func() { _, _ = NewAnnouncement(t.Context(), p) })
		})
	}
}

func TestNewAnnouncement_EndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	announcement, _ := NewAnnouncement(ctx, "/test/path")

	assert.False(t, announcement.IsActive())
}

func TestAnnouncement_ContextCancelEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	announcement, _ := NewAnnouncement(ctx, "/test/path")

	cancel()

	select {
	case <-announcement.Done():
	case <-time.After(time.Second):
		t.Fatal("cancelling the context did not end the announcement")
	}
	assert.False(t, announcement.IsActive())
}

func TestAnnouncement_String(t *testing.T) {
	announcement, end := NewAnnouncement(t.Context(), "/test/path")

	assert.Equal(t, "{ announce_status: active, broadcast_path: /test/path }", announcement.String())
	end()
	assert.Equal(t, "{ announce_status: ended, broadcast_path: /test/path }", announcement.String())
}

// End should be idempotent; calling it multiple times should not panic and all after funcs should run only once
func TestAnnouncement_End_Idempotent_WithMultipleAfterFuncs(t *testing.T) {
	ann, end := NewAnnouncement(t.Context(), BroadcastPath("/announce/idempotent"))

	var calledCount atomic.Int32
	const n = 10
	for range n {
		ann.AfterFunc(func() { calledCount.Add(1) })
	}

	end()
	end()

	assert.Equal(t, int32(n), calledCount.Load())
	assert.False(t, ann.IsActive())
	select {
	case <-ann.Done():
	default:
		t.Fatal("Done channel not closed after end")
	}
}

// AfterFunc stop function should prevent the callback from being executed on end
func TestAnnouncement_AfterFunc_StopPreventsCall(t *testing.T) {
	ann, end := NewAnnouncement(t.Context(), BroadcastPath("/announce/afterfunc/stop"))

	called := false
	stop := ann.AfterFunc(func() { called = true })

	assert.True(t, stop(), "stop should return true for active handler")

	// end runs the remaining after funcs before it returns.
	end()
	assert.False(t, called, "after func was called despite being stopped")
}

// stop() should return false if called after the announcement has already ended
func TestAnnouncement_Stop_ReturnsFalse_AfterEnd(t *testing.T) {
	ann, end := NewAnnouncement(t.Context(), BroadcastPath("/announce/stop/after/end"))

	called := false
	stop := ann.AfterFunc(func() { called = true })

	end()

	assert.True(t, called, "after func should be called during end")
	assert.False(t, stop(), "stop should return false after the handler has been executed")
}

// An after func registered once the announcement ended is called at once, in
// its own goroutine, and its stop reports false.
func TestAnnouncement_Stop_ReturnsFalse_IfRegisteredAfterEnd(t *testing.T) {
	ann, end := NewAnnouncement(t.Context(), BroadcastPath("/announce/stop/after/registered"))
	end()

	calledCh := make(chan struct{})
	stop := ann.AfterFunc(func() { close(calledCh) })

	select {
	case <-calledCh:
	case <-time.After(time.Second):
		t.Fatal("handler was not called")
	}
	assert.False(t, stop())
}

// After funcs registered from many goroutines each run exactly once. There are
// more of them than end runs inline, so end hands them to its workers.
func TestAnnouncement_AfterFunc_ConcurrentRegistration(t *testing.T) {
	ann, end := NewAnnouncement(t.Context(), BroadcastPath("/announce/concurrent"))

	var called atomic.Int32
	const n = 200
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			ann.AfterFunc(func() { called.Add(1) })
		})
	}
	wg.Wait()

	end()

	assert.Equal(t, int32(n), called.Load())
}
