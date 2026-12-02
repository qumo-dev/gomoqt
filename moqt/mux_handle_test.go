package moqt

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// patternHandlersOf snapshots mux's pattern handlers under its lock: a
// replaced or ended handler is removed from another goroutine.
func patternHandlersOf(tb testing.TB, mux *TrackMux) []*patternHandler {
	tb.Helper()
	mux.mu.RLock()
	defer mux.mu.RUnlock()
	return slices.Clone(mux.patternHandlers)
}

// mustPathPattern parses s, failing tb if it is invalid.
func mustPathPattern(tb testing.TB, s string) PathPattern {
	tb.Helper()
	p, err := ParsePathPattern(s)
	require.NoError(tb, err)
	return p
}

// servedBy registers a handler for each pattern on mux and reports which
// pattern serves a subscription to path, "" for none.
func servedBy(tb testing.TB, mux *TrackMux, patterns []string, path BroadcastPath) string {
	tb.Helper()
	served := ""
	for _, p := range patterns {
		mux.HandleFunc(tb.Context(), p, func(*TrackWriter) { served = p })
	}
	mux.serveTrack(&TrackWriter{BroadcastPath: path})
	return served
}

func TestTrackMux_Handle(t *testing.T) {
	mux := NewTrackMux(0)
	var id, rest string
	mux.HandleFunc(t.Context(), "/room/{id}/{rest...}", func(tw *TrackWriter) {
		id, rest = tw.PathValue("id"), tw.PathValue("rest")
	})

	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1/alice/cam"})

	assert.Equal(t, "1", id)
	assert.Equal(t, "alice/cam", rest)
}

func TestTrackMux_Handle_Precedence(t *testing.T) {
	tests := map[string]struct {
		patterns []string
		path     BroadcastPath
		want     string
	}{
		"literal beats wildcard":           {patterns: []string{"/room/{id}/host", "/room/1/host"}, path: "/room/1/host", want: "/room/1/host"},
		"wildcard beats prefix":            {patterns: []string{"/room/", "/room/{id}"}, path: "/room/1", want: "/room/{id}"},
		"longer literal beats prefix":      {patterns: []string{"/room/{id}/", "/room/{id}/host"}, path: "/room/1/host", want: "/room/{id}/host"},
		"root serves what nothing else":    {patterns: []string{"/", "/room/{id}"}, path: "/lobby", want: "/"},
		"anchor beats prefix":              {patterns: []string{"/room/", "/room/{$}"}, path: "/room/", want: "/room/{$}"},
		"no matching pattern serves none":  {patterns: []string{"/room/{id}"}, path: "/lobby/1", want: ""},
		"exact path beats deeper wildcard": {patterns: []string{"/room/{id}/{rest...}", "/room/1"}, path: "/room/1", want: "/room/1"},
		"order of registration aside":      {patterns: []string{"/room/1/host", "/room/{id}/host"}, path: "/room/1/host", want: "/room/1/host"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := servedBy(t, NewTrackMux(0), tt.patterns, tt.path)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTrackMux_Handle_Conflict(t *testing.T) {
	tests := map[string]struct {
		first, second string
		wantPanic     bool
	}{
		"overlapping, neither more specific": {first: "/{a}/host", second: "/room/{b}", wantPanic: true},
		"same paths, other names":            {first: "/room/{id}", second: "/room/{name}", wantPanic: true},
		"prefix and rest wildcard":           {first: "/room/", second: "/room/{rest...}", wantPanic: true},
		"one more specific":                  {first: "/room/{id}", second: "/room/1"},
		"disjoint literals":                  {first: "/room/{id}", second: "/lobby/{id}"},
		"empty segment and wildcard":         {first: "/room//x", second: "/room/{id}/x"},
		"exact and its prefix":               {first: "/room", second: "/room/"},
		"same pattern again":                 {first: "/room/{id}", second: "/room/{id}"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			mux := NewTrackMux(0)
			mux.HandleFunc(t.Context(), tt.first, func(*TrackWriter) {})

			register := func() { mux.HandleFunc(t.Context(), tt.second, func(*TrackWriter) {}) }

			if tt.wantPanic {
				assert.Panics(t, register)
				return
			}
			assert.NotPanics(t, register)
		})
	}
}

func TestPathPattern_compare(t *testing.T) {
	tests := map[string]struct {
		a, b string
		want patternRelation
	}{
		"same literal":               {a: "/room/1", b: "/room/1", want: relEquivalent},
		"literal under wildcard":     {a: "/room/1", b: "/room/{id}", want: relMoreSpecific},
		"wildcard over literal":      {a: "/room/{id}", b: "/room/1", want: relMoreGeneral},
		"path under prefix":          {a: "/room/1/a", b: "/room/", want: relMoreSpecific},
		"root over all":              {a: "/", b: "/room/{id}/", want: relMoreGeneral},
		"crossing wildcards":         {a: "/{a}/host", b: "/room/{b}", want: relOverlaps},
		"different literals":         {a: "/room/1", b: "/room/2", want: relDisjoint},
		"different lengths":          {a: "/room/{id}", b: "/room/{id}/host", want: relDisjoint},
		"anchor under prefix":        {a: "/room/{$}", b: "/room/", want: relMoreSpecific},
		"anchor apart from wildcard": {a: "/room/{$}", b: "/room/{id}", want: relDisjoint},
		"prefix equals rest":         {a: "/room/", b: "/room/{rest...}", want: relEquivalent},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := mustPathPattern(t, tt.a).compare(mustPathPattern(t, tt.b))

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTrackMux_Handle_AnnouncedPathWins(t *testing.T) {
	mux := NewTrackMux(0)
	served := ""
	mux.HandleFunc(t.Context(), "/room/{id}/", func(*TrackWriter) { served = "pattern" })
	mux.PublishFunc(t.Context(), "/room/1/alice", func(*TrackWriter) { served = "announced" })

	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1/alice"})

	assert.Equal(t, "announced", served)
}

func TestTrackMux_Handle_ServesBeneathAPublishedPath(t *testing.T) {
	mux := NewTrackMux(0)
	served := ""
	mux.HandleFunc(t.Context(), "/room/{id}/", func(*TrackWriter) { served = "pattern" })
	mux.PublishFunc(t.Context(), "/room/1", func(*TrackWriter) { served = "route" })

	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1/alice"})

	assert.Equal(t, "pattern", served, "a published path serves only itself")
}

func TestTrackMux_Handle_ServesBesideAnotherRoute(t *testing.T) {
	mux := NewTrackMux(0)
	var id string
	mux.HandleFunc(t.Context(), "/room/{id}/", func(tw *TrackWriter) { id = tw.PathValue("id") })
	mux.PublishFunc(t.Context(), "/room/1", func(*TrackWriter) {})

	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/2/alice"})

	assert.Equal(t, "2", id)
}

func TestTrackMux_Handle_ReplacesSamePattern(t *testing.T) {
	mux := NewTrackMux(0)
	served := ""
	mux.HandleFunc(t.Context(), "/room/{id}", func(*TrackWriter) { served = "first" })
	mux.HandleFunc(t.Context(), "/room/{id}", func(*TrackWriter) { served = "second" })

	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1"})

	assert.Equal(t, "second", served)
	assert.Len(t, patternHandlersOf(t, mux), 1)
}

func TestTrackMux_Handle_EndsWithContext(t *testing.T) {
	mux := NewTrackMux(0)
	ctx, cancel := context.WithCancel(t.Context())
	mux.HandleFunc(ctx, "/room/{id}", func(*TrackWriter) {})

	cancel()

	assert.Eventually(t, func() bool {
		return len(patternHandlersOf(t, mux)) == 0
	}, time.Second, time.Millisecond, "an ended pattern is removed")
}

func TestTrackMux_Handle_InvalidPattern(t *testing.T) {
	tests := map[string]string{
		"no leading /":        "room/{id}",
		"wildcard in segment": "/room/a{id}",
	}

	for name, pattern := range tests {
		t.Run(name, func(t *testing.T) {
			mux := NewTrackMux(0)

			assert.Panics(t, func() { mux.HandleFunc(t.Context(), pattern, func(*TrackWriter) {}) })
		})
	}
}

func TestTrackMux_TrackHandler_Pattern(t *testing.T) {
	mux := NewTrackMux(0)
	served := false
	mux.HandleFunc(t.Context(), "/room/{id}", func(*TrackWriter) { served = true })

	ann, handler := mux.TrackHandler("/room/1")
	require.NotNil(t, handler)
	handler.ServeTrack(&TrackWriter{BroadcastPath: "/room/1"})

	assert.Nil(t, ann)
	assert.True(t, served)
}

func TestTrackMux_ServeTrack_RoutesARewrittenPathAgain(t *testing.T) {
	inner := NewTrackMux(0)
	var id, tenant string
	inner.HandleFunc(t.Context(), "/room/{id}/mix", func(tw *TrackWriter) {
		id, tenant = tw.PathValue("id"), tw.PathValue("tenant")
	})
	outer := NewTrackMux(0)
	var outerTenant string
	outer.HandleFunc(t.Context(), "/t/{tenant}/{rest...}", func(tw *TrackWriter) {
		outerTenant = tw.PathValue("tenant")
		tw.BroadcastPath = BroadcastPath("/" + tw.PathValue("rest"))
		inner.ServeTrack(tw)
	})

	outer.ServeTrack(&TrackWriter{BroadcastPath: "/t/acme/room/42/mix"})

	assert.Equal(t, "acme", outerTenant)
	assert.Equal(t, "42", id)
	assert.Equal(t, "", tenant, "routing again replaces the outer values")
}

func TestTrackMux_ServeTrack_EndsARoutingLoop(t *testing.T) {
	tests := map[string]func(t *testing.T) *TrackMux{
		"a mux published as its own handler": func(t *testing.T) *TrackMux {
			mux := NewTrackMux(0)
			mux.Publish(t.Context(), "/a", mux)
			return mux
		},
		"two muxes handling each other": func(t *testing.T) *TrackMux {
			a, b := NewTrackMux(0), NewTrackMux(0)
			a.Handle(t.Context(), "/{p}", b)
			b.Handle(t.Context(), "/{p}", a)
			return a
		},
	}

	for name, newMux := range tests {
		t.Run(name, func(t *testing.T) {
			mux := newMux(t)
			stream := &fakeQUICStream{}
			tw := newTrackWriter("/a", "video", newReceiveSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{}),
				func(context.Context) (transport.SendStream, error) { return &fakeQUICSendStream{}, nil }, func() {})

			mux.serveTrack(tw)

			var streamErr *transport.StreamError
			require.ErrorAs(t, context.Cause(stream.Context()), &streamErr)
			assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeInternal), streamErr.ErrorCode)
			_, found := mux.trackInfo("/a", "video")
			assert.False(t, found, "TRACK_INFO for the loop ends too")
		})
	}
}

func TestTrackMux_trackInfo_ThroughANestedMux(t *testing.T) {
	info := PublishInfo{Priority: 3, Timescale: 90_000}
	b := NewBroadcast()
	require.NoError(t, b.RegisterWithInfo("video", info, TrackHandlerFunc(func(*TrackWriter) {})))
	inner := NewTrackMux(0)
	inner.Publish(t.Context(), "/live/alice", b)
	inner.PublishFunc(t.Context(), "/live/plain", func(*TrackWriter) {})
	outer := NewTrackMux(0)
	outer.Handle(t.Context(), "/live/{user}", inner)

	got, found := outer.trackInfo("/live/alice", "video")
	require.True(t, found)
	assert.Equal(t, info, got)
	_, found = outer.trackInfo("/live/alice", "audio")
	assert.False(t, found, "a track the broadcast does not have")
	got, found = outer.trackInfo("/live/plain", "anything")
	require.True(t, found, "a published handler without TrackInfo gets the defaults")
	assert.Equal(t, PublishInfo{}, got)
	_, found = outer.trackInfo("/live/bob", "video")
	assert.False(t, found, "a path the inner mux does not serve")
}

func TestTrackMux_trackInfo_PublishedMuxServingByPattern(t *testing.T) {
	inner := NewTrackMux(0)
	inner.HandleFunc(t.Context(), "/live/{user}", func(*TrackWriter) {})
	outer := NewTrackMux(0)
	outer.Publish(t.Context(), "/live/alice", inner)

	got, found := outer.trackInfo("/live/alice", "video")

	require.True(t, found, "an announced path gets the defaults when a nested pattern serves it")
	assert.Equal(t, PublishInfo{}, got)
}

func TestTrackMux_ServeTrack_AnnouncedPathClearsValues(t *testing.T) {
	inner := NewTrackMux(0)
	value := "unset"
	inner.PublishFunc(t.Context(), "/room/42", func(tw *TrackWriter) { value = tw.PathValue("id") })
	outer := NewTrackMux(0)
	outer.HandleFunc(t.Context(), "/{id}", func(tw *TrackWriter) {
		tw.BroadcastPath = BroadcastPath("/room/" + tw.PathValue("id"))
		inner.ServeTrack(tw)
	})

	outer.ServeTrack(&TrackWriter{BroadcastPath: "/42"})

	assert.Equal(t, "", value)
}

func TestTrackWriter_PathValue_Announced(t *testing.T) {
	mux := NewTrackMux(0)
	value := "unset"
	mux.PublishFunc(t.Context(), "/room/1", func(tw *TrackWriter) { value = tw.PathValue("id") })

	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1"})

	assert.Equal(t, "", value)
}

func TestTrackMux_Handle_RejectsUnusableHandlers(t *testing.T) {
	mux := NewTrackMux(0)
	var nilMux *TrackMux
	tests := map[string]TrackHandler{
		"nil func":    TrackHandlerFunc(nil),
		"nil mux":     nilMux,
		"nil handler": nil,
	}

	for name, handler := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Panics(t, func() { mux.Handle(t.Context(), "/room/{id}", handler) })
		})
	}
}

func TestTrackMux_Handle_EndingRefusesServedTracks(t *testing.T) {
	mux := NewTrackMux(0)
	ctx, cancel := context.WithCancel(t.Context())
	serving := make(chan struct{})
	mux.HandleFunc(ctx, "/room/{id}", func(tw *TrackWriter) {
		close(serving)
		<-tw.Context().Done()
	})
	stream := &fakeQUICStream{}
	tw := newTrackWriter("/room/1", "video", newReceiveSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{}),
		func(context.Context) (transport.SendStream, error) { return &fakeQUICSendStream{}, nil }, func() {})
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.serveTrack(tw)
	}()
	<-serving

	cancel()

	<-done
	var streamErr *transport.StreamError
	require.ErrorAs(t, context.Cause(stream.Context()), &streamErr)
	assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeNotFound), streamErr.ErrorCode)
}

func TestTrackMux_Handle_ReplacementEndsTheOldHandler(t *testing.T) {
	mux := NewTrackMux(0)
	mux.HandleFunc(t.Context(), "/room/{id}", func(*TrackWriter) {})
	old := patternHandlersOf(t, mux)[0]

	mux.HandleFunc(t.Context(), "/room/{id}", func(*TrackWriter) {})

	assert.Error(t, old.ctx.Err(), "the tracks the old handler serves are closed")
	assert.NotSame(t, old, patternHandlersOf(t, mux)[0])
}

func TestTrackMux_Handle_EndedContext(t *testing.T) {
	mux := NewTrackMux(0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	mux.HandleFunc(ctx, "/room/{id}", func(*TrackWriter) {})

	assert.Empty(t, patternHandlersOf(t, mux))
}

func TestTrackMux_Handle_CanceledPatternAllowsImmediateConflictAndFallback(t *testing.T) {
	mux := NewTrackMux(0)
	served := ""
	mux.HandleFunc(t.Context(), "/room/", func(*TrackWriter) { served = "prefix" })
	ctx, cancel := context.WithCancel(t.Context())
	mux.HandleFunc(ctx, "/room/{id}", func(*TrackWriter) { served = "wildcard" })

	cancel()

	// Fallback must be immediate even before AfterFunc removes the canceled entry.
	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1"})
	assert.Equal(t, "prefix", served)

	// An overlapping pattern must register immediately without panicking.
	assert.NotPanics(t, func() {
		mux.HandleFunc(t.Context(), "/room/{name}", func(*TrackWriter) { served = "replacement" })
	})
	mux.serveTrack(&TrackWriter{BroadcastPath: "/room/1"})
	assert.Equal(t, "replacement", served)
}

func TestSession_HandleTrackStream_Pattern(t *testing.T) {
	tests := map[string]struct {
		handler   TrackHandler
		track     string
		wantReset bool
		wantInfo  message.TrackInfoMessage
	}{
		"non-TrackInfoProvider resets stream": {
			handler:   TrackHandlerFunc(func(*TrackWriter) {}),
			track:     "video",
			wantReset: true,
		},
		"TrackInfoProvider returns known track": {
			handler: func() TrackHandler {
				b := NewBroadcast()
				require.NoError(t, b.Register("video", TrackHandlerFunc(func(*TrackWriter) {})))
				return b
			}(),
			track: "video",
			wantInfo: message.TrackInfoMessage{
				Timescale: DefaultTimescale,
			},
		},
		"TrackInfoProvider reports unknown track": {
			handler: func() TrackHandler {
				b := NewBroadcast()
				require.NoError(t, b.Register("video", TrackHandlerFunc(func(*TrackWriter) {})))
				return b
			}(),
			track:     "audio",
			wantReset: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			mux := NewTrackMux(0)
			mux.Handle(t.Context(), "/room/{id}", tt.handler)

			var request bytes.Buffer
			require.NoError(t, message.TrackMessage{
				BroadcastPath: "/room/1",
				TrackName:     tt.track,
			}.Encode(&request))

			stream := &fakeQUICStream{
				reads: []streamResult{{Data: request.Bytes()}},
			}
			conn := &fakeStreamConn{}
			sess := newSession(conn, mux, nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
			defer sess.CloseWithError(NoError, "")

			sess.handleTrackStream(stream)

			if tt.wantReset {
				assert.Equal(t,
					[]transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeNotFound)},
					stream.CancelWriteCodes(),
				)
				return
			}

			var got message.TrackInfoMessage
			require.NoError(t, got.Decode(bytes.NewReader(stream.Written())))
			assert.Equal(t, tt.wantInfo, got)
		})
	}
}

// pathInfoProvider is a TrackInfoProvider for many broadcasts: it reports
// the info stored for each path and records the paths it was asked about.
type pathInfoProvider struct {
	mu    sync.Mutex
	info  map[BroadcastPath]PublishInfo
	asked []BroadcastPath
}

func (p *pathInfoProvider) ServeTrack(*TrackWriter) {}

func (p *pathInfoProvider) TrackInfo(path BroadcastPath, _ TrackName) (PublishInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, path)
	info, ok := p.info[path]
	return info, ok
}

func TestSession_handleTrackStream_PatternProviderGetsThePath(t *testing.T) {
	provider := &pathInfoProvider{info: map[BroadcastPath]PublishInfo{
		"/live/alice": {Priority: 1, Timescale: 90_000},
		"/live/bob":   {Priority: 2, Timescale: 48_000},
	}}
	mux := NewTrackMux(0)
	mux.Handle(t.Context(), "/live/{user}", provider)
	tests := map[string]struct {
		path      BroadcastPath
		want      message.TrackInfoMessage
		wantReset bool
	}{
		"alice":                  {path: "/live/alice", want: message.TrackInfoMessage{PublisherPriority: 1, Timescale: 90_000}},
		"bob":                    {path: "/live/bob", want: message.TrackInfoMessage{PublisherPriority: 2, Timescale: 48_000}},
		"a broadcast not served": {path: "/live/carol", wantReset: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var request bytes.Buffer
			require.NoError(t, message.TrackMessage{BroadcastPath: string(tt.path), TrackName: "video"}.Encode(&request))
			stream := &fakeQUICStream{reads: []streamResult{{Data: request.Bytes()}}}
			sess := newSession(&fakeStreamConn{}, mux, nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
			defer sess.CloseWithError(NoError, "")

			sess.handleTrackStream(stream)

			if tt.wantReset {
				assert.Equal(t,
					[]transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeNotFound)},
					stream.CancelWriteCodes(),
				)
				return
			}
			var got message.TrackInfoMessage
			require.NoError(t, got.Decode(bytes.NewReader(stream.Written())))
			assert.Equal(t, tt.want, got)
		})
	}
	assert.ElementsMatch(t, []BroadcastPath{"/live/alice", "/live/bob", "/live/carol"}, provider.asked)
}

func TestHandlerTrackInfo_UsesTheResolvedHandler(t *testing.T) {
	// SUBSCRIBE takes its Max Age timescale from the handler it resolved for
	// the Hop ID check, which for a pattern comes with no Announcement.
	provider := &pathInfoProvider{info: map[BroadcastPath]PublishInfo{"/live/alice": {Timescale: 90_000}}}
	mux := NewTrackMux(0)
	mux.Handle(t.Context(), "/live/{user}", provider)

	ann, handler := mux.TrackHandler("/live/alice")
	info, found := handlerTrackInfo(ann, handler, "/live/alice", "video")
	require.True(t, found)
	assert.Equal(t, uint64(90_000), defaultedTimescale(info.Timescale))

	ann, handler = mux.TrackHandler("/elsewhere")
	_, found = handlerTrackInfo(ann, handler, "/elsewhere", "video")
	assert.False(t, found, "NotFoundTrackHandler describes no track")
}

// muxChain returns the first of n TrackMuxes, each handing every one-segment
// path to the next, the last to last.
func muxChain(t *testing.T, n int, last TrackHandler) *TrackMux {
	t.Helper()
	next := last
	var first *TrackMux
	for range n {
		m := NewTrackMux(0)
		m.Handle(t.Context(), "/{p}", next)
		next, first = m, m
	}
	return first
}

func TestTrackMux_RouteDepthBoundary(t *testing.T) {
	tests := map[string]struct {
		muxes     int
		wantServe bool
	}{
		"as many muxes as the bound": {muxes: maxRouteDepth, wantServe: true},
		"one mux past the bound":     {muxes: maxRouteDepth + 1, wantServe: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			provider := &pathInfoProvider{info: map[BroadcastPath]PublishInfo{"/a": {Priority: 7}}}
			served := false
			last := trackInfoHandler{serve: func(*TrackWriter) { served = true }, info: provider}
			first := muxChain(t, tt.muxes, last)
			stream := &fakeQUICStream{}
			tw := newTrackWriter("/a", "video", newReceiveSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{}),
				func(context.Context) (transport.SendStream, error) { return &fakeQUICSendStream{}, nil }, func() {})

			first.serveTrack(tw)
			_, found := first.trackInfo("/a", "video")

			assert.Equal(t, tt.wantServe, served)
			assert.Equal(t, tt.wantServe, found, "TRACK_INFO reaches as far as serving does")
			assert.Zero(t, tw.routeDepth, "the depth is restored once routing returns")
			if !tt.wantServe {
				var streamErr *transport.StreamError
				require.ErrorAs(t, context.Cause(stream.Context()), &streamErr)
				assert.Equal(t, transport.StreamErrorCode(SubscribeErrorCodeInternal), streamErr.ErrorCode)
			}
		})
	}
}

// trackInfoHandler serves with serve and describes tracks with info.
type trackInfoHandler struct {
	serve TrackHandlerFunc
	info  TrackInfoProvider
}

func (h trackInfoHandler) ServeTrack(tw *TrackWriter) { h.serve(tw) }

func (h trackInfoHandler) TrackInfo(path BroadcastPath, name TrackName) (PublishInfo, bool) {
	return h.info.TrackInfo(path, name)
}

func TestTrackMux_ServeTrack_RoutesTheSameTrackAgainAfterReturning(t *testing.T) {
	// A proxy may route one TrackWriter through a mux more than once in turn;
	// the depth of the first routing does not count against the next.
	inner := muxChain(t, maxRouteDepth-1, TrackHandlerFunc(func(*TrackWriter) {}))
	routed := 0
	outer := NewTrackMux(0)
	outer.HandleFunc(t.Context(), "/{p}", func(tw *TrackWriter) {
		for range 3 {
			inner.ServeTrack(tw)
			routed++
		}
	})
	stream := &fakeQUICStream{}
	tw := newTrackWriter("/a", "video", newReceiveSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{}),
		func(context.Context) (transport.SendStream, error) { return &fakeQUICSendStream{}, nil }, func() {})

	outer.serveTrack(tw)

	assert.Equal(t, 3, routed)
	assert.Empty(t, stream.CancelWriteCodes(), "no routing hit the bound")
}

func TestBroadcast_Register_RejectsANilTrackMux(t *testing.T) {
	var nilMux *TrackMux
	assert.Error(t, NewBroadcast().Register("video", nilMux))
}

func TestTrackMux_Publish_TypedNilMuxTreatedAsNotFound(t *testing.T) {
	mux := NewTrackMux(0)
	var nilMux *TrackMux
	mux.Publish(t.Context(), "/live", nilMux)

	ann, handler := mux.TrackHandler("/live")
	assert.Nil(t, ann)
	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(handler).Pointer())

	stream := &fakeQUICStream{}
	tw := newTrackWriter("/live", "video", newReceiveSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{}),
		func(context.Context) (transport.SendStream, error) { return &fakeQUICSendStream{}, nil }, func() {})
	assert.NotPanics(t, func() {
		mux.ServeTrack(tw)
	})
	assert.Equal(t,
		[]transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeNotFound)},
		stream.CancelWriteCodes(),
	)
}
