package moqt

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"testing/synctest"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewHopID_Fits62BitVarint(t *testing.T) {
	const maxHopID uint64 = 0x3FFFFFFFFFFFFFFF

	for range 1000 {
		id := NewHopID()
		assert.NotZero(t, id, "NewHopID should never return zero")
		assert.LessOrEqual(t, id, maxHopID, "NewHopID should fit within 62-bit varint range")
	}
}

// Test Mux.PublishFunc method
func TestMux_PublishFunc(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/test")

	called := false
	mux.PublishFunc(ctx, path, func(tw *TrackWriter) {
		called = true
		assert.Equal(t, path, tw.BroadcastPath)
	})

	// Verify handler is registered and called
	tw := &TrackWriter{BroadcastPath: path}
	mux.serveTrack(tw)

	assert.True(t, called, "handler function should be called")
}

// Test path validation
func TestMux_Publish_InvalidPath(t *testing.T) {
	mux := NewTrackMux(0)
	handler := TrackHandlerFunc(func(tw *TrackWriter) {})

	tests := map[string]BroadcastPath{
		"empty_path":       "",
		"no_leading_slash": "test",
	}

	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Panics(t, func() {
				mux.Publish(t.Context(), path, handler)
			}, "should panic for invalid path: %s", path)
		})
	}
}

// Publish with nil context should panic
func TestMux_Publish_NilContext_Panic(t *testing.T) {
	mux := NewTrackMux(0)
	path := BroadcastPath("/test/nilctx")
	var handler TrackHandler = TrackHandlerFunc(func(tw *TrackWriter) {})
	assert.Panics(t, func() {
		var nilCtx context.Context
		mux.Publish(nilCtx, path, handler)
	}, "Publish should panic when context is nil")
}

// Announce with nil handler: TrackHandler should be NotFound and serveTrack should close with TrackNotFoundErrorCode
func TestMux_Announce_WithNilHandler_ClosesTrack(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/announce/nilhandler")

	ann, end := NewAnnouncement(ctx, path)
	defer end()

	// Announce with nil handler
	mux.Announce(ann, nil)

	a, h := mux.TrackHandler(path)
	assert.Nil(t, a, "Announcement should be treated as not found when handler is nil")
	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(h).Pointer())

	// Now try serveTrack - should call CloseWithError and stream CancelWrite/CancelRead with TrackNotFoundErrorCode
	mockStream := &fakeQUICStream{}

	tw := newTrackWriter(path, TrackName("test"), newReceiveSubscribeStream(SubscribeID(1), func() transport.Stream { return mockStream }(), &SubscribeConfig{}), func(_ context.Context) (transport.SendStream, error) {
		return &fakeQUICSendStream{}, nil
	}, func() {})

	// serveTrack will call CloseWithError
	mux.serveTrack(tw)

	var cancelWriteErr1 *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr1)
	assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeNotFound), cancelWriteErr1.ErrorCode)
	_, readErr1 := mockStream.Read(make([]byte, 1))
	var cancelReadErr1 *transport.StreamError
	require.ErrorAs(t, readErr1, &cancelReadErr1)
	assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeNotFound), cancelReadErr1.ErrorCode)
}

// serveTrack not found should close the stream with TrackNotFoundErrorCode
func TestMux_ServeTrack_NotFound_ClosesWithError(t *testing.T) {
	mux := NewTrackMux(0)
	path := BroadcastPath("/not/found/close")

	mockStream := &fakeQUICStream{}

	tw := newTrackWriter(path, TrackName("test"), newReceiveSubscribeStream(SubscribeID(1), func() transport.Stream { return mockStream }(), &SubscribeConfig{}), func(_ context.Context) (transport.SendStream, error) {
		return &fakeQUICSendStream{}, nil
	}, func() {})

	mux.serveTrack(tw)

	var cancelWriteErr *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
	assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeNotFound), cancelWriteErr.ErrorCode)
	_, readErr := mockStream.Read(make([]byte, 1))
	var cancelReadErr *transport.StreamError
	require.ErrorAs(t, readErr, &cancelReadErr)
	assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeNotFound), cancelReadErr.ErrorCode)
}

// Typed-nil handler should be treated as NotFound by TrackHandler
func TestMux_TrackHandler_TypedNilHandler_TreatedAsNotFound(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/typed/nil/handler")

	var hf TrackHandlerFunc = nil
	mux.Publish(ctx, path, hf)

	a, h := mux.TrackHandler(path)
	assert.Nil(t, a, "Announcement should be nil for typed nil handler")
	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(h).Pointer())
}

// serveAnnouncements(nil) should not panic
func TestMux_ServeAnnouncements_NilAnnouncementWriter_NoPanic(t *testing.T) {
	mux := NewTrackMux(0)
	assert.NotPanics(t, func() { mux.serveAnnouncements(nil) })
}

// Test ServeTrack with registered handler
func TestMux_ServeTrack(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/test/path")

	receivedTW := make(chan *TrackWriter, 1)
	handler := TrackHandlerFunc(func(tw *TrackWriter) {
		receivedTW <- tw
	})

	mux.Publish(ctx, path, handler)

	// Create track writer and serve
	tw := &TrackWriter{
		BroadcastPath: path,
		TrackName:     TrackName("test_track"),
	}
	mux.serveTrack(tw)

	// Verify handler was called with correct track writer
	select {
	case received := <-receivedTW:
		assert.Equal(t, tw, received, "handler should receive the same track writer")
	case <-time.After(100 * time.Millisecond):
		t.Fatal("handler should have been called")
	}
}

// Test ServeTrack with nil TrackWriter
func TestMux_ServeTrack_NilTrackWriter(t *testing.T) {
	mux := NewTrackMux(0)

	assert.NotPanics(t, func() {
		mux.serveTrack(nil)
	}, "ServeTrack with nil should not panic")
}

// Test TrackHandler method
func TestMux_TrackHandler(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/test")

	// Initially should return NotFoundHandler
	a, handler := mux.TrackHandler(path)
	assert.Nil(t, a, "Announcement should be nil for unregistered path")
	// Compare handler functions by reflect.Value since func == func is invalid
	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler), reflect.ValueOf(handler), "Handler should be NotFoundTrackHandler for unregistered path")

	// Register handler
	expectedHandler := TrackHandlerFunc(func(tw *TrackWriter) {})
	mux.Publish(ctx, path, expectedHandler)

	// Should return registered handler
	a, handler = mux.TrackHandler(path)
	assert.NotNil(t, a, "Announcement should not be nil for registered path")
	assert.Equal(t, reflect.ValueOf(expectedHandler), reflect.ValueOf(handler), "Handler should be the registered handler")
}

// Test nested paths
func TestMux_NestedPaths(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()

	paths := []BroadcastPath{
		BroadcastPath("/"),
		BroadcastPath("/api"),
		BroadcastPath("/api/v1"),
		BroadcastPath("/api/v1/users"),
		BroadcastPath("/api/v2"),
	}

	calledPaths := make(map[BroadcastPath]bool)
	mu := sync.Mutex{}

	// Register handlers for all paths
	for _, path := range paths {
		p := path // capture loop variable
		mux.PublishFunc(ctx, p, func(tw *TrackWriter) {
			mu.Lock()
			calledPaths[p] = true
			mu.Unlock()
		})
	}

	// Test each path
	for _, path := range paths {
		tw := &TrackWriter{BroadcastPath: path}
		mux.serveTrack(tw)

		mu.Lock()
		called := calledPaths[path]
		mu.Unlock()

		assert.True(t, called, "handler for path %s should be called", path)
	}
}

// Test concurrent access
func TestMux_ConcurrentAccess(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	const numGoroutines = 50
	const pathsPerGoroutine = 10

	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	// Concurrent registration and serving
	for i := range numGoroutines {
		go func(id int) {
			defer wg.Done()

			for j := range pathsPerGoroutine {
				path := BroadcastPath(fmt.Sprintf("/test/%d/%d", id, j))

				// Register handler
				mux.PublishFunc(ctx, path, func(tw *TrackWriter) {
					// Handler called
				})

				// Serve track
				tw := &TrackWriter{BroadcastPath: path}
				mux.serveTrack(tw)

				// Small delay to increase chance of race conditions
				time.Sleep(time.Microsecond)
			}
		}(i)
	}

	wg.Wait()
}

// Test path validation function
func TestIsValidPath(t *testing.T) {
	tests := map[string]struct {
		path  BroadcastPath
		valid bool
	}{
		"root":             {path: "/", valid: true},
		"simple":           {path: "/test", valid: true},
		"double_dots":      {path: "/../test", valid: true},
		"empty":            {path: "", valid: false},
		"no_leading_slash": {path: "test", valid: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.valid, isValidPath(tt.path))
		})
	}
}

// Test prefix validation function
func TestIsValidPrefix(t *testing.T) {
	tests := map[string]struct {
		prefix string
		valid  bool
	}{
		"valid_basic":               {prefix: "/test/", valid: true},
		"valid_root":                {prefix: "/", valid: true},
		"invalid_empty":             {prefix: "", valid: false},
		"invalid_no_leading_slash":  {prefix: "test/", valid: false},
		"invalid_no_trailing_slash": {prefix: "/test", valid: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.valid, isValidPrefix(tt.prefix))
		})
	}
}

// useFreshDefaultMux points DefaultMux at an empty TrackMux for the test, so
// the package-level functions neither see nor leave published paths that
// sessions dialed with a nil TrackMux would serve.
func useFreshDefaultMux(tb testing.TB) {
	tb.Helper()
	saved := DefaultMux
	DefaultMux = NewTrackMux(0)
	tb.Cleanup(func() { DefaultMux = saved })
}

func TestPublish(t *testing.T) {
	useFreshDefaultMux(t)
	path := BroadcastPath("/default/test")

	called := false
	Publish(t.Context(), path, TrackHandlerFunc(func(tw *TrackWriter) {
		called = true
	}))

	DefaultMux.serveTrack(&TrackWriter{BroadcastPath: path})

	assert.True(t, called, "default handler should be called")
}

func TestPublishFunc(t *testing.T) {
	useFreshDefaultMux(t)
	path := BroadcastPath("/default/test2")

	called := false
	PublishFunc(t.Context(), path, func(tw *TrackWriter) {
		called = true
	})

	DefaultMux.serveTrack(&TrackWriter{BroadcastPath: path})

	assert.True(t, called, "default handler function should be called")
}

// Test Mux.Announce method
func TestMux_Announce(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/test")

	announcement, end := NewAnnouncement(ctx, path)
	defer end() // Ensure cleanup

	called := false
	handler := TrackHandlerFunc(func(tw *TrackWriter) { called = true })

	// Test direct announce
	mux.Announce(announcement, handler)

	// Verify handler is registered
	tw := &TrackWriter{BroadcastPath: path}
	mux.serveTrack(tw)
	assert.True(t, called, "announced handler should be called")
}

// Test with inactive announcement
func TestMux_Announce_Inactive(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/test")

	announcement, end := NewAnnouncement(ctx, path)
	end() // Make it inactive immediately

	handler := TrackHandlerFunc(func(tw *TrackWriter) {})

	// Should not register handler for inactive announcement
	mux.Announce(announcement, handler)

	// Handler should not be registered
	a, foundHandler := mux.TrackHandler(path)
	assert.Nil(t, a, "Announcement should be nil for inactive announcement")
	handlerPtr := reflect.ValueOf(foundHandler).Pointer()
	notFoundPtr := reflect.ValueOf(NotFoundTrackHandler).Pointer()
	assert.Equal(t, notFoundPtr, handlerPtr, "Handler should be NotFoundTrackHandler for inactive announcement")
}

// Publish should remove the handler when the context is cancelled
func TestMux_Publish_CleanupOnContextCancel(t *testing.T) {
	mux := NewTrackMux(0)
	ctx, cancel := context.WithCancel(context.Background())
	path := BroadcastPath("/publish/cleanup")

	mux.Publish(ctx, path, TrackHandlerFunc(func(tw *TrackWriter) {}))

	a, _ := mux.TrackHandler(path)
	require.NotNil(t, a, "Announcement should be present after Publish")

	cancel()

	assert.Eventually(t, func() bool {
		a, _ := mux.TrackHandler(path)
		return a == nil
	}, time.Second, time.Millisecond, "Publish handler was not removed after context cancel")
}

// Announce twice on same path should overwrite the previous handler and end it
func TestMux_Announce_OverwriteHandler(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := t.Context()
	path := BroadcastPath("/announce/overwrite")

	ann1, _ := NewAnnouncement(ctx, path)
	mux.Announce(ann1, TrackHandlerFunc(func(tw *TrackWriter) {}))

	ann2, _ := NewAnnouncement(ctx, path)
	handler2 := TrackHandlerFunc(func(tw *TrackWriter) {})
	mux.Announce(ann2, handler2)

	a, h := mux.TrackHandler(path)
	assert.Equal(t, ann2, a)
	assert.Equal(t, reflect.ValueOf(handler2), reflect.ValueOf(h), "Handler should be replaced by the second announce")
	assert.False(t, ann1.IsActive(), "the replaced announcement ends")
}

func TestNotFound(t *testing.T) {
	t.Run("nil track writer", func(t *testing.T) {
		assert.NotPanics(t, func() { NotFound(nil) })
	})

	t.Run("closes the track with not found", func(t *testing.T) {
		stream := &fakeQUICStream{}
		tw := newTrackWriter(BroadcastPath("/test"), TrackName("test"),
			newReceiveSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{}),
			func(_ context.Context) (transport.SendStream, error) {
				return &fakeQUICSendStream{}, nil
			}, func() {})

		NotFoundTrackHandler.ServeTrack(tw)

		assert.Equal(t,
			[]transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeNotFound)},
			stream.CancelWriteCodes(),
		)
	})
}

func TestTrackHandlerFunc(t *testing.T) {
	called := false
	var receivedTrackWriter *TrackWriter

	handler := TrackHandlerFunc(func(tw *TrackWriter) {
		called = true
		receivedTrackWriter = tw
	})

	// Create a proper TrackWriter with a valid receiveSubscribeStream
	testTrackWriter := newTrackWriter(BroadcastPath("/test"), TrackName("test"),
		newReceiveSubscribeStream(SubscribeID(1), func() transport.Stream {
			return &fakeQUICStream{}
		}(), &SubscribeConfig{}),
		func(_ context.Context) (transport.SendStream, error) {
			return &fakeQUICSendStream{}, nil
		}, func() {})

	handler.ServeTrack(testTrackWriter)

	assert.True(t, called, "handler function was not called")
	assert.Equal(t, testTrackWriter, receivedTrackWriter, "handler did not receive the correct track writer")
}

func TestMux_AnnouncementTreeCleanup(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/cleanup")

	announcement, end := NewAnnouncement(ctx, path)
	defer end()

	handler := TrackHandlerFunc(func(tw *TrackWriter) {})
	mux.Announce(announcement, handler)

	// Simulate listener disconnect
	end()

	// After cleanup, handler should not be registered
	a, h := mux.TrackHandler(path)
	assert.Nil(t, a, "Announcement should be nil after cleanup")
	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(h).Pointer(), "Handler should be NotFoundTrackHandler after cleanup")
}

func TestMux_Announce_NilAnnouncement_Panics(t *testing.T) {
	mux := NewTrackMux(0)
	// Announce with nil Announcement should panic deliberately
	assert.Panics(t, func() {
		mux.Announce(nil, TrackHandlerFunc(func(*TrackWriter) {}))
	}, "Announce with nil Announcement should panic")
}

func TestMux_SimultaneousAnnounceAndPublish(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/race")

	var wg sync.WaitGroup
	wg.Add(2)

	handler := TrackHandlerFunc(func(tw *TrackWriter) {})
	announcement, end := NewAnnouncement(ctx, path)
	defer end()

	go func() {
		defer wg.Done()
		mux.Announce(announcement, handler)
	}()
	go func() {
		defer wg.Done()
		mux.Publish(ctx, path, handler)
	}()

	wg.Wait()
	// Whichever registered last serves the path.
	a, _ := mux.TrackHandler(path)
	assert.NotNil(t, a, "a handler should be registered after simultaneous Announce and Publish")
}

// Test serveAnnouncements: initialization sends existing announcements to the writer
func TestMux_ServeAnnouncements_InitSendsExistingAnnouncements(t *testing.T) {
	tests := map[string]struct {
		announcePath BroadcastPath
		writerPrefix string
	}{
		"prefix": {announcePath: BroadcastPath("/test/stream1"), writerPrefix: "/test/"},
		"root":   {announcePath: BroadcastPath("/rootstream"), writerPrefix: "/"},
	}

	for name, tc := range tests {
		synctest.Test(t, func(t *testing.T) {
			mux := NewTrackMux(0)
			ctx := context.Background()

			// Create an announcement and register it
			ann, end := NewAnnouncement(ctx, tc.announcePath)
			defer end()
			mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {}))

			// Prepare mock stream for AnnouncementWriter
			streamCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// Allow write calls (init + potential active messages)
			writeCh := make(chan struct{}, 1)
			mockStream := &fakeQUICStream{
				parentCtx:   streamCtx,
				writeNotify: writeCh,
			}

			aw := newAnnouncementWriter(mockStream, tc.writerPrefix, 0, 0, nil, nil)

			var wg sync.WaitGroup
			wg.Go(func() {
				mux.serveAnnouncements(aw)
			})

			select {
			case <-writeCh:
				// ok
			case <-time.After(500 * time.Millisecond):
				t.Fatalf("expected Write to be called on mockStream during init for case %s", name)
			}

			// stop serveAnnouncements by cancelling the writer's underlying context
			cancel()

			// wait for goroutine to finish
			ch := make(chan struct{})
			go func() {
				wg.Wait()
				close(ch)
			}()
			select {
			case <-ch:
			case <-time.After(500 * time.Millisecond):
				t.Fatalf("serveAnnouncements did not exit after cancelling context for case %s", name)
			}
		})
	}
}

// Test serveAnnouncements: invalid prefix causes CloseWithError -> CancelWrite/CancelRead
func TestMux_ServeAnnouncements_InvalidPrefix_ClosesWithError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)

		mockStream := &fakeQUICStream{}

		aw := newAnnouncementWriter(mockStream, "/test/", 0, 0, nil, nil)
		// Force invalid prefix for this test case (no trailing slash)
		aw.prefix = "/test"

		var wg sync.WaitGroup
		wg.Go(func() {
			mux.serveAnnouncements(aw)
		})

		// Wait up to 500ms for CancelWrite to be called
		deadline := time.Now().Add(500 * time.Millisecond)
		found := false
		for time.Now().Before(deadline) {
			var streamErr *transport.StreamError
			found = errors.As(context.Cause(mockStream.Context()), &streamErr)
			if found {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		if !found {
			t.Fatal("expected CancelWrite to be called on mockStream for invalid prefix")
		}

		var cancelWriteErr *transport.StreamError
		require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
		assert.Equal(t, transport.StreamErrorCode(AnnounceErrorCodeInvalidPrefix), cancelWriteErr.ErrorCode)
		_, readErr := mockStream.Read(make([]byte, 1))
		var cancelReadErr *transport.StreamError
		require.ErrorAs(t, readErr, &cancelReadErr)
		assert.Equal(t, transport.StreamErrorCode(AnnounceErrorCodeInvalidPrefix), cancelReadErr.ErrorCode)

		// ensure goroutine terminates
		ch := make(chan struct{})
		go func() {
			wg.Wait()
			close(ch)
		}()
		select {
		case <-ch:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("serveAnnouncements did not exit for invalid prefix")
		}
	})
}

// Test serveAnnouncements: init returns a StreamError and serveAnnouncements should close with InternalAnnounceErrorCode
func TestMux_ServeAnnouncements_InitWriteError_ClosesWithInternalError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)
		ctx := context.Background()

		// Create an announcement so that aw.init will attempt to write
		ann, end := NewAnnouncement(ctx, BroadcastPath("/test/stream1"))
		defer end()
		mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {}))

		streamError := &transport.StreamError{
			StreamID:  transport.StreamID(1),
			ErrorCode: transport.StreamErrorCode(42),
		}

		mockStream := &fakeQUICStream{
			writes: []streamResult{{Err: streamError}},
		}

		aw := newAnnouncementWriter(mockStream, "/test/", 0, 0, nil, nil)

		var wg sync.WaitGroup
		wg.Go(func() {
			mux.serveAnnouncements(aw)
		})

		// Wait up to 500ms for CancelWrite to be called
		deadline := time.Now().Add(500 * time.Millisecond)
		found := false
		for time.Now().Before(deadline) {
			var streamErr *transport.StreamError
			found = errors.As(context.Cause(mockStream.Context()), &streamErr)
			if found {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		if !found {
			t.Fatal("expected CancelWrite to be called on mockStream when init write fails")
		}

		var cancelWriteErr *transport.StreamError
		require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
		assert.Equal(t, transport.StreamErrorCode(AnnounceErrorCodeInternal), cancelWriteErr.ErrorCode)
		_, readErr := mockStream.Read(make([]byte, 1))
		var cancelReadErr *transport.StreamError
		require.ErrorAs(t, readErr, &cancelReadErr)
		assert.Equal(t, transport.StreamErrorCode(AnnounceErrorCodeInternal), cancelReadErr.ErrorCode)

		ch := make(chan struct{})
		go func() {
			wg.Wait()
			close(ch)
		}()
		select {
		case <-ch:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("serveAnnouncements did not exit after init write error")
		}
	})
}

// Test serveAnnouncements: SendAnnouncement (after init) returns write error and serveAnnouncements should close with InternalAnnounceErrorCode
func TestMux_ServeAnnouncements_SendAnnouncementWriteError_ClosesWithInternalError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)
		ctx := context.Background()

		// Prepare a new announcement to be announced later
		annLater, endLater := NewAnnouncement(ctx, BroadcastPath("/test/stream2"))
		defer endLater()

		// ANNOUNCE_OK is written; the ANNOUNCE_START after it fails.
		streamErr := &transport.StreamError{StreamID: transport.StreamID(2), ErrorCode: transport.StreamErrorCode(99)}
		writeCh := make(chan struct{}, 1)
		mockStream := &fakeQUICStream{
			writeNotify: writeCh,
			writes:      []streamResult{{}, {Err: streamErr}},
		}

		aw := newAnnouncementWriter(mockStream, "/test/", 0, 0, nil, nil)

		var wg sync.WaitGroup
		wg.Go(func() {
			mux.serveAnnouncements(aw)
		})

		// Wait until serveAnnouncements has registered (if init writes), or proceed if not
		select {
		case <-writeCh:
		case <-time.After(50 * time.Millisecond):
		}

		// Announce the later announcement; this should trigger SendAnnouncement which will cause the second Write to fail
		mux.Announce(annLater, TrackHandlerFunc(func(tw *TrackWriter) {}))

		// Wait for CancelWrite to be called
		deadline := time.Now().Add(500 * time.Millisecond)
		found := false
		for time.Now().Before(deadline) {
			var streamErr *transport.StreamError
			found = errors.As(context.Cause(mockStream.Context()), &streamErr)
			if found {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		if !found {
			t.Fatal("expected CancelWrite to be called on mockStream after SendAnnouncement write error")
		}

		var cancelWriteErr *transport.StreamError
		require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
		assert.Equal(t, transport.StreamErrorCode(AnnounceErrorCodeInternal), cancelWriteErr.ErrorCode)
		_, readErr := mockStream.Read(make([]byte, 1))
		var cancelReadErr *transport.StreamError
		require.ErrorAs(t, readErr, &cancelReadErr)
		assert.Equal(t, transport.StreamErrorCode(AnnounceErrorCodeInternal), cancelReadErr.ErrorCode)

		ch := make(chan struct{})
		go func() {
			wg.Wait()
			close(ch)
		}()
		select {
		case <-ch:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("serveAnnouncements did not exit after SendAnnouncement write error")
		}
	})
}

// Test serveAnnouncements: cancelling the writer context stops the loop
func TestMux_ServeAnnouncements_ContextCancel_StopsLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)

		streamCtx, cancel := context.WithCancel(context.Background())
		// allow Write if init happens
		writeCh := make(chan struct{}, 1)
		mockStream := &fakeQUICStream{
			parentCtx:   streamCtx,
			writeNotify: writeCh,
		}

		aw := newAnnouncementWriter(mockStream, "/test/", 0, 0, nil, nil)

		var wg sync.WaitGroup
		wg.Go(func() {
			mux.serveAnnouncements(aw)
		})

		// wait for serveAnnouncements to register (if it writes during init); short 50ms fallback
		select {
		case <-writeCh:
		case <-time.After(50 * time.Millisecond):
		}

		// Cancel the underlying stream context - this should cancel aw.Context()
		cancel()

		// wait for goroutine to exit
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()

		select {
		case <-done:
			// ok
		case <-time.After(500 * time.Millisecond):
			t.Fatal("serveAnnouncements did not exit after cancelling writer context")
		}

		// Ensure CancelWrite/CancelRead were not called (normal cancellation path)
		var streamErr *transport.StreamError
		if errors.As(context.Cause(mockStream.Context()), &streamErr) {
			t.Fatal("unexpected CancelWrite")
		}
		_, readErr := mockStream.Read(make([]byte, 1))
		if errors.As(readErr, &streamErr) {
			t.Fatal("unexpected CancelRead")
		}
	})
}

// Test serveAnnouncements: two listeners for same prefix both receive announcements
func TestMux_ServeAnnouncements_MultipleListeners_ReceiveAnnouncement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)
		ctx := context.Background()

		// Prepare announcement to broadcast
		ann, end := NewAnnouncement(ctx, BroadcastPath("/multi/stream"))
		defer end()

		// First mock stream
		ctx1, cancel1 := context.WithCancel(context.Background())
		writeCh1 := make(chan struct{}, 1)
		mock1 := &fakeQUICStream{
			parentCtx:   ctx1,
			writeNotify: writeCh1,
		}
		aw1 := newAnnouncementWriter(mock1, "/multi/", 0, 0, nil, nil)

		// Second mock stream
		ctx2, cancel2 := context.WithCancel(context.Background())
		writeCh2 := make(chan struct{}, 1)
		mock2 := &fakeQUICStream{
			parentCtx:   ctx2,
			writeNotify: writeCh2,
		}
		aw2 := newAnnouncementWriter(mock2, "/multi/", 0, 0, nil, nil)

		// Start two serveAnnouncements goroutines
		var wg sync.WaitGroup
		wg.Go(func() {
			mux.serveAnnouncements(aw1)
		})
		wg.Go(func() {
			mux.serveAnnouncements(aw2)
		})
		// Deferred so a failed assertion still stops both writers before the
		// bubble exits, instead of burying it under a synctest deadlock panic.
		defer func() {
			cancel1()
			cancel2()
			wg.Wait()
		}()

		// Wait until both serveAnnouncements are ready (saw initial Write or timed out)
		select {
		case <-writeCh1:
		case <-time.After(50 * time.Millisecond):
		}
		select {
		case <-writeCh2:
		case <-time.After(50 * time.Millisecond):
		}

		// Announce - should be delivered to both listeners
		mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {}))

		// Wait for SendAnnouncement to be called on both streams
		deadline := time.Now().Add(500 * time.Millisecond)
		got1, got2 := false, false
		for time.Now().Before(deadline) {
			select {
			case <-writeCh1:
				got1 = true
			default:
			}
			select {
			case <-writeCh2:
				got2 = true
			default:
			}
			if got1 && got2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		if !got1 || !got2 {
			t.Fatalf("expected Write on both streams: got1=%v got2=%v", got1, got2)
		}
	})
}

func TestMux_Announce_ClosesBusySubscriber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)

		// Prepare a real AnnouncementWriter and serveAnnouncements
		mockStream := &fakeQUICStream{
			writeDelay: 50 * time.Millisecond,
		}

		aw := newAnnouncementWriter(mockStream, "/busy/", 0, 0, nil, nil)

		var wg sync.WaitGroup
		wg.Go(func() {
			mux.serveAnnouncements(aw)
		})
		// Deferred so a failed assertion still stops the writer before the
		// bubble exits; closing an already-closed writer is a no-op.
		defer func() {
			_ = aw.Close()
			wg.Wait()
		}()

		// Subscribed, the writer is stuck in its slow ANNOUNCE_OK write.
		synctest.Wait()

		// Announce more than the subscription buffers (8). Each stays active,
		// so the writer has to write every one; it cannot skip them.
		for i := range 16 {
			a, endf := NewAnnouncement(t.Context(), BroadcastPath(fmt.Sprintf("/busy/stream-%d", i)))
			defer endf()
			mux.Announce(a, TrackHandlerFunc(func(tw *TrackWriter) {}))
		}

		// The writer is closed once the slow writes in flight finish.
		select {
		case <-aw.Context().Done():
		case <-time.After(10 * time.Second):
			t.Fatal("the busy subscriber was not closed")
		}
		assert.Contains(t, mockStream.CancelWriteCodes(), transport.StreamErrorCode(AnnounceErrorCodeInternal),
			"a subscriber that falls behind is closed")
	})
}

// Test serveAnnouncements where Publish occurs after listener registers: the Write should be triggered
func TestMux_Publish_AfterServeAnnouncements_SendsAnnouncement(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()

	path := BroadcastPath("/pubafter/stream")

	// Prepare mock stream and writer
	streamCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writeCh := make(chan struct{}, 1)
	mockStream := &fakeQUICStream{
		parentCtx:   streamCtx,
		writeNotify: writeCh,
	}

	aw := newAnnouncementWriter(mockStream, "/pubafter/", 0, 0, nil, nil)

	var wg sync.WaitGroup
	wg.Go(func() {
		mux.serveAnnouncements(aw)
	})

	// Wait until serveAnnouncements registers (first init Write) or proceed quickly
	select {
	case <-writeCh:
	case <-time.After(50 * time.Millisecond):
	}

	// Now Publish (which calls Announce internally)
	mux.Publish(ctx, path, TrackHandlerFunc(func(tw *TrackWriter) {}))

	select {
	case <-writeCh:
		// ok
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected Write to be called on mockStream after Publish")
	}

	// stop serveAnnouncements by cancelling the writer's underlying context
	cancel()

	// wait for goroutine to finish
	ch := make(chan struct{})
	go func() {
		wg.Wait()
		close(ch)
	}()
	select {
	case <-ch:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("serveAnnouncements did not exit after cancelling context")
	}
}

// Stress test: multiple serveAnnouncements listeners and concurrent Announce calls should not deadlock or panic
func TestMux_ServeAnnouncements_ConcurrentAnnounce_NoDeadlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)
		ctx := context.Background()

		// Start several listeners (AnnouncementWriters)
		listeners := 5
		var aws []*AnnouncementWriter
		var cancels []context.CancelFunc
		for range listeners {
			// use cancellable contexts so we can stop goroutines later
			cctx, cancel := context.WithCancel(context.Background())
			cancels = append(cancels, cancel)
			aw := newAnnouncementWriter(&fakeQUICStream{parentCtx: cctx}, "/race/", 0, 0, nil, nil)
			aws = append(aws, aw)
		}

		var wg sync.WaitGroup
		wg.Add(len(aws))
		for _, aw := range aws {
			a := aw
			go func() {
				defer wg.Done()
				mux.serveAnnouncements(a)
			}()
		}

		// Let the listeners register and initialize before producing.
		synctest.Wait()

		// Concurrently call Announce many times
		var announceWg sync.WaitGroup
		producers := 10
		perProducer := 20
		announceWg.Add(producers)
		for p := range producers {
			go func(id int) {
				defer announceWg.Done()
				for j := range perProducer {
					ann, end := NewAnnouncement(ctx, BroadcastPath(fmt.Sprintf("/race/stream-%d-%d", id, j)))
					// announce and end quickly
					mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {}))
					end()
				}
			}(p)
		}

		// Wait for producers to finish
		announceWg.Wait()

		// Cleanup: cancel underlying mock contexts so listener goroutines exit
		for _, cancel := range cancels {
			cancel()
		}

		wg.Wait()
	})
}

func TestAnnounce(t *testing.T) {
	useFreshDefaultMux(t)
	announcement, end := NewAnnouncement(t.Context(), BroadcastPath("/test"))
	defer end()

	Announce(announcement, TrackHandlerFunc(func(tw *TrackWriter) {}))

	got, _ := DefaultMux.TrackHandler("/test")
	assert.Same(t, announcement, got, "the announcement is registered in DefaultMux")
}

// serveTrack should close the track when the announcement ends (via AfterFunc)
func TestMux_ServeTrack_ClosesWhenAnnouncementEnds(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := context.Background()
	path := BroadcastPath("/serve/close/when/announce/ends")

	ann, end := NewAnnouncement(ctx, path)
	defer end()

	started := make(chan struct{})
	mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {
		close(started)
		// Unblocked when the announcement ends and tw.Close() is called
		<-tw.Context().Done()
	}))

	// Mock receive stream expects Close / CancelRead to be called as part of Close()
	mockStream := &fakeQUICStream{}
	streamCtx := t.Context()
	mockStream.parentCtx = streamCtx

	tw := newTrackWriter(path, TrackName("test"), newReceiveSubscribeStream(SubscribeID(1), func() transport.Stream { return mockStream }(), &SubscribeConfig{}), func(_ context.Context) (transport.SendStream, error) {
		return &fakeQUICSendStream{}, nil
	}, func() {})

	// Serve in a goroutine so handler can block and we can end the announcement
	var wg sync.WaitGroup
	wg.Go(func() {
		mux.serveTrack(tw)
	})

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("serveTrack did not start the handler")
	}

	// End the announcement; this should trigger tw.Close through AfterFunc
	end()

	// Wait for the serveTrack to finish (handler should be unblocked by Close())
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("serveTrack did not exit after announcement end")
	}

	_, readErr := mockStream.Read(make([]byte, 1))
	// After tw.Close() the receive stream is no longer readable. The close is
	// asynchronous (via AfterFunc) and may surface as io.EOF (graceful Close)
	// or *transport.StreamError (CancelRead) depending on timing; either means
	// the stream was closed when the announcement ended.
	assert.Error(t, readErr)
}

// Test pathSegments and prefixSegments with corner cases (trailing slash, empty segment, root)
func TestPathAndPrefixSegments_EdgeCases(t *testing.T) {
	t.Run("path segments table", func(t *testing.T) {
		tests := map[string]struct {
			path       BroadcastPath
			wantPrefix []string
			wantLast   string
		}{
			"normal":         {BroadcastPath("/a/b/c"), []string{"a", "b"}, "c"},
			"trailing_slash": {BroadcastPath("/a/b/"), []string{"a", "b"}, ""},
			"root":           {BroadcastPath("/"), []string{}, ""},
			"double_slash":   {BroadcastPath("/a//b"), []string{"a", ""}, "b"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				gotPrefix, gotLast := pathSegments(tt.path)
				assert.Equal(t, tt.wantPrefix, gotPrefix)
				assert.Equal(t, tt.wantLast, gotLast)
			})
		}
	})

	t.Run("prefix segments table", func(t *testing.T) {
		tests := map[string]struct {
			prefix string
			want   []string
		}{
			"normal":       {"/a/b/", []string{"a", "b"}},
			"double_slash": {"/a//b/", []string{"a", "", "b"}},
			"root":         {"/", []string{}},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				got := prefixSegments(tt.prefix)
				assert.Equal(t, tt.want, got)
			})
		}
	})
}

// An ancestor and descendant AnnouncementWriter should both receive the same announcement
func TestMux_ServeAnnouncements_AncestorAndDescendantReceive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := NewTrackMux(0)
		ctx := context.Background()

		// Prepare announcement for /share/stream
		ann, end := NewAnnouncement(ctx, BroadcastPath("/share/stream"))
		defer end()

		// Root writer (prefix "/")
		rootStream := &fakeQUICStream{}
		rootCtx, cancelR := context.WithCancel(context.Background())
		defer cancelR()
		rootStream.parentCtx = rootCtx
		rootWriteCh := make(chan struct{}, 1)
		rootStream.writeNotify = rootWriteCh
		rootAW := newAnnouncementWriter(rootStream, "/", 0, 0, nil, nil)

		// Descendant writer (prefix /share/)
		shareStream := &fakeQUICStream{}
		shareCtx, cancelS := context.WithCancel(context.Background())
		defer cancelS()
		shareStream.parentCtx = shareCtx
		shareWriteCh := make(chan struct{}, 1)
		shareStream.writeNotify = shareWriteCh
		shareAW := newAnnouncementWriter(shareStream, "/share/", 0, 0, nil, nil)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			mux.serveAnnouncements(rootAW)
		}()
		go func() {
			defer wg.Done()
			mux.serveAnnouncements(shareAW)
		}()

		// Give listeners a moment to init
		select {
		case <-rootWriteCh:
		case <-time.After(200 * time.Millisecond):
		}
		select {
		case <-shareWriteCh:
		case <-time.After(200 * time.Millisecond):
		}

		// Announce the stream
		mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {}))

		// Wait for both streams to receive a write from Announce
		select {
		case <-rootWriteCh:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("timeout waiting for Write on root stream")
		}
		select {
		case <-shareWriteCh:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("timeout waiting for Write on share stream")
		}

		// cleanup
		cancelR()
		cancelS()
		wg.Wait()
	})
}

// TestMux_ServeAnnouncements_ClampsCoveringRoutes verifies a route above the
// requested prefix reaches the request clamped to it (moq-lite-06 §5.1.1),
// whether it was announced before the request or after.
func TestMux_ServeAnnouncements_ClampsCoveringRoutes(t *testing.T) {
	tests := map[string]struct {
		route         BroadcastPath
		announceFirst bool
	}{
		"announced before the request":           {route: "/live", announceFirst: true},
		"announced after the request":            {route: "/live", announceFirst: false},
		"a route ending in / before the request": {route: "/live/", announceFirst: true},
		"a route ending in / after the request":  {route: "/live/", announceFirst: false},
		"the root after the request":             {route: "/", announceFirst: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mux := NewTrackMux(0)
				announce := func() {
					mux.Announce(func() *Announcement {
						ann, _ := NewAnnouncement(t.Context(), tt.route)
						return ann
					}(), TrackHandlerFunc(func(*TrackWriter) {}))
				}
				if tt.announceFirst {
					announce()
				}

				streamCtx, cancel := context.WithCancel(t.Context())
				stream := &fakeQUICStream{parentCtx: streamCtx}
				aw := newAnnouncementWriter(stream, "/live/alice/", 0, 0, nil, nil)
				done := make(chan struct{})
				go func() {
					defer close(done)
					mux.serveAnnouncements(aw)
				}()
				synctest.Wait()

				if !tt.announceFirst {
					announce()
					synctest.Wait()
				}

				events := readAnnounceEvents(t, stream.Written())
				require.Len(t, events, 1)
				assert.Equal(t, message.MessageTypeAnnounceStart, events[0].typ)
				assert.Equal(t, "", events[0].suffix, "the covering route presents as the request prefix")

				cancel()
				<-done
			})
		})
	}
}

func TestMux_CoveringAnnouncements(t *testing.T) {
	mux := NewTrackMux(0)
	paths := []BroadcastPath{"/", "/a", "/a/", "/a/b", "/a/b/c/", "/a/bc", "/a/bc/", "/a/b/c/d"}
	anns := make(map[BroadcastPath]*Announcement, len(paths))
	for _, p := range paths {
		ann, end := NewAnnouncement(t.Context(), p)
		defer end()
		anns[p] = ann
		mux.Announce(ann, TrackHandlerFunc(func(*TrackWriter) {}))
	}

	got := make(map[*Announcement]struct{})
	mux.coveringAnnouncements("/a/b/c/", got)

	assert.Len(t, got, 5)
	for _, p := range []BroadcastPath{"/", "/a", "/a/", "/a/b", "/a/b/c/"} {
		assert.Contains(t, got, anns[p], "%s covers /a/b/c/", p)
	}

	root := make(map[*Announcement]struct{})
	mux.coveringAnnouncements("/", root)
	assert.Equal(t, map[*Announcement]struct{}{anns["/"]: {}}, root, "only / covers the root prefix")
}

func TestMux_CoveringAnnouncements_EndedRouteIsNotListed(t *testing.T) {
	mux := NewTrackMux(0)
	ann, end := NewAnnouncement(t.Context(), "/live")
	mux.Announce(ann, TrackHandlerFunc(func(*TrackWriter) {}))
	end()

	got := make(map[*Announcement]struct{})
	mux.coveringAnnouncements("/live/alice/", got)

	assert.Empty(t, got)
	mux.mu.RLock()
	defer mux.mu.RUnlock()
	assert.Empty(t, mux.routeLens, "an ended route no longer counts its length")
}

func TestMux_TrackHandler_ServesOnlyThePublishedPath(t *testing.T) {
	tests := map[string]struct {
		published []BroadcastPath
		path      BroadcastPath
		want      BroadcastPath // "" for not found
	}{
		"exact path":                      {published: []BroadcastPath{"/live", "/live/alice"}, path: "/live/alice", want: "/live/alice"},
		"a path beneath a route":          {published: []BroadcastPath{"/live"}, path: "/live/alice/cam1", want: ""},
		"a path beneath a route ending /": {published: []BroadcastPath{"/live/"}, path: "/live/alice", want: ""},
		"a path beneath the root":         {published: []BroadcastPath{"/"}, path: "/live/alice", want: ""},
		"a clamped prefix path":           {published: []BroadcastPath{"/live"}, path: "/live/alice/", want: ""},
		"a sibling":                       {published: []BroadcastPath{"/live/bob"}, path: "/live/alice", want: ""},
		"a path above a route":            {published: []BroadcastPath{"/live/alice/cam1"}, path: "/live/alice", want: ""},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			mux := NewTrackMux(0)
			for _, p := range tt.published {
				mux.PublishFunc(t.Context(), p, func(*TrackWriter) {})
			}

			ann, _ := mux.TrackHandler(tt.path)

			if tt.want == "" {
				assert.Nil(t, ann)
				return
			}
			require.NotNil(t, ann)
			assert.Equal(t, tt.want, ann.BroadcastPath())
		})
	}
}

func TestMux_ServeTrack_PathBeneathARouteIsNotFound(t *testing.T) {
	mux := NewTrackMux(0)
	served := make(chan BroadcastPath, 1)
	mux.PublishFunc(t.Context(), "/live", func(tw *TrackWriter) { served <- tw.BroadcastPath })
	tw := &TrackWriter{BroadcastPath: "/live/alice", TrackName: "video"}

	mux.serveTrack(tw)

	assert.Empty(t, served, "a handler is not handed a path beneath the one it is published at")
}

func TestMux_TrackHandler_ReplacementSurvivesTheReplacedEnd(t *testing.T) {
	mux := NewTrackMux(0)
	mux.PublishFunc(t.Context(), "/live", func(*TrackWriter) {})
	// Replacing ends the first announcement, whose cleanup must not unpublish
	// its replacement.
	mux.PublishFunc(t.Context(), "/live", func(*TrackWriter) {})

	ann, _ := mux.TrackHandler("/live")

	require.NotNil(t, ann, "the replacing handler still serves the path")
	assert.Equal(t, BroadcastPath("/live"), ann.BroadcastPath())
}

func TestTrackMux_Announce_ReannounceAfterAllEndedKeepsSubscriber(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := t.Context()

	writeCh := make(chan struct{}, 8)
	subCtx, cancelSub := context.WithCancel(ctx)
	stream := &fakeQUICStream{
		parentCtx:   subCtx,
		writeNotify: writeCh,
	}
	aw := newAnnouncementWriter(stream, "/room/1/", 0, 0, nil, nil)

	var wg sync.WaitGroup
	wg.Go(func() {
		mux.serveAnnouncements(aw)
	})
	defer func() {
		cancelSub()
		wg.Wait()
	}()

	// Wait until ANNOUNCE_OK is written.
	select {
	case <-writeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial ANNOUNCE_OK")
	}

	// Announce and end the only announcement beneath /room/1/.
	ann1, end1 := NewAnnouncement(ctx, BroadcastPath("/room/1/alice"))
	mux.Announce(ann1, TrackHandlerFunc(func(*TrackWriter) {}))
	select {
	case <-writeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first ANNOUNCE_START")
	}
	end1()
	<-ann1.Done()

	// Wait for ANNOUNCE_END write.
	select {
	case <-writeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ANNOUNCE_END")
	}

	// Ended announcement must be removed from root and intermediate ancestors
	// while keeping the subscribed branch attached.
	root := &mux.announcementTree
	require.Eventually(t, func() bool {
		root.mu.RLock()
		_, inRoot := root.announcements[ann1]
		roomNode := root.children["room"]
		root.mu.RUnlock()
		if inRoot || roomNode == nil {
			return false
		}
		roomNode.mu.RLock()
		_, inRoom := roomNode.announcements[ann1]
		roomNode.mu.RUnlock()
		return !inRoom
	}, 2*time.Second, 5*time.Millisecond, "ended announcement must be cleared from ancestors while subscribed node stays attached")

	// Re-announcing under /room/1/ must still reach the subscribed AnnouncementWriter.
	ann2, end2 := NewAnnouncement(ctx, BroadcastPath("/room/1/alice"))
	mux.Announce(ann2, TrackHandlerFunc(func(*TrackWriter) {}))
	select {
	case <-writeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("subscriber node was orphaned; re-announced broadcast not received")
	}

	end2()
	<-ann2.Done()
	cancelSub()
	wg.Wait()

	require.Eventually(t, func() bool {
		root.mu.RLock()
		defer root.mu.RUnlock()
		return root.children["room"] == nil && len(root.announcements) == 0
	}, 2*time.Second, 5*time.Millisecond, "branch must prune once subscriber and announcements end")
}

func TestTrackMux_Announce_SiblingEndedClearsAncestors(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := t.Context()

	annAlice, endAlice := NewAnnouncement(ctx, BroadcastPath("/room/1/alice"))
	annBob, endBob := NewAnnouncement(ctx, BroadcastPath("/room/1/bob"))
	defer endBob()

	mux.Announce(annAlice, TrackHandlerFunc(func(*TrackWriter) {}))
	mux.Announce(annBob, TrackHandlerFunc(func(*TrackWriter) {}))

	endAlice()
	<-annAlice.Done()

	root := &mux.announcementTree
	require.Eventually(t, func() bool {
		root.mu.RLock()
		_, aliceInRoot := root.announcements[annAlice]
		_, bobInRoot := root.announcements[annBob]
		roomNode := root.children["room"]
		root.mu.RUnlock()
		if aliceInRoot || !bobInRoot || roomNode == nil {
			return false
		}
		roomNode.mu.RLock()
		_, aliceInRoom := roomNode.announcements[annAlice]
		_, bobInRoom := roomNode.announcements[annBob]
		oneNode := roomNode.children["1"]
		roomNode.mu.RUnlock()
		if aliceInRoom || !bobInRoom || oneNode == nil {
			return false
		}
		oneNode.mu.RLock()
		_, aliceInOne := oneNode.announcements[annAlice]
		_, bobInOne := oneNode.announcements[annBob]
		oneNode.mu.RUnlock()
		return !aliceInOne && bobInOne
	}, 2*time.Second, 5*time.Millisecond)

	endBob()
	<-annBob.Done()

	require.Eventually(t, func() bool {
		root.mu.RLock()
		defer root.mu.RUnlock()
		return root.children["room"] == nil && len(root.announcements) == 0
	}, 2*time.Second, 5*time.Millisecond)
}

func TestTrackMux_Announce_SameAnnouncementConcurrently(t *testing.T) {
	// Announcing an announcement again ends it and runs the cleanup of its
	// earlier registration, which strips it from the nodes another Announce
	// of it may still be walking.
	mux := NewTrackMux(0)
	for range 500 {
		ann, end := NewAnnouncement(t.Context(), "/a/b/c/d/e/f/g/h")
		mux.Announce(ann, TrackHandlerFunc(func(*TrackWriter) {}))
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				assert.NotPanics(t, func() { mux.Announce(ann, TrackHandlerFunc(func(*TrackWriter) {})) })
			})
		}
		wg.Wait()
		end()
	}

	root := &mux.announcementTree
	require.Eventually(t, func() bool {
		root.mu.RLock()
		defer root.mu.RUnlock()
		return len(root.announcements) == 0 && len(root.children) == 0
	}, 2*time.Second, 5*time.Millisecond)
}

func TestAnnouncingNode_prune_PassesOverARemovedNode(t *testing.T) {
	mux := NewTrackMux(0)
	root := &mux.announcementTree
	leaf := root.createNode([]prefixSegment{"room", "1"})
	require.NotNil(t, leaf)
	room := leaf.parent
	ann, end := NewAnnouncement(t.Context(), "/room/1/a")
	defer end()
	require.True(t, room.addAnnouncement(ann))

	// A first prune removes the leaf but stops at room, which still holds the
	// announcement.
	leaf.prune()
	require.True(t, leaf.removed)
	require.False(t, room.removed)

	// The announcement's own removal then prunes from the removed leaf.
	leaf.removeAnnouncement(ann)

	assert.True(t, room.removed, "the emptied ancestor is pruned")
	root.mu.RLock()
	defer root.mu.RUnlock()
	assert.Empty(t, root.children)
}

func TestTrackMux_Announce_ConcurrentAnnounceAndSubscribe(t *testing.T) {
	mux := NewTrackMux(0)
	ctx := t.Context()

	var wg sync.WaitGroup
	for _, path := range []BroadcastPath{"/room/1/a", "/room/1/b"} {
		wg.Go(func() {
			for range 20 {
				ann, end := NewAnnouncement(ctx, path)
				mux.Announce(ann, TrackHandlerFunc(func(*TrackWriter) {}))
				end()
				<-ann.Done()
			}
		})
	}
	for range 2 {
		wg.Go(func() {
			for range 20 {
				subCtx, cancel := context.WithCancel(ctx)
				stream := &fakeQUICStream{parentCtx: subCtx}
				aw := newAnnouncementWriter(stream, "/room/1/", 0, 0, nil, nil)
				done := make(chan struct{})
				go func() {
					defer close(done)
					mux.serveAnnouncements(aw)
				}()
				cancel()
				<-done
			}
		})
	}
	wg.Wait()

	root := &mux.announcementTree
	require.Eventually(t, func() bool {
		root.mu.RLock()
		defer root.mu.RUnlock()
		return len(root.announcements) == 0 && len(root.children) == 0
	}, 2*time.Second, 5*time.Millisecond)
}
