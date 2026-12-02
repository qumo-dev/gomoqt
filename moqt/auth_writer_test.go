package moqt

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthWriter_Grant_InvalidPattern(t *testing.T) {
	scope := newAuthScope(func() {})
	w := &AuthWriter{scope: scope}

	err := w.Grant(Grant{Root: "/", Subscribe: []string{"/room/1/", "room"}})

	assert.ErrorIs(t, err, ErrInvalidGrant)
	assert.False(t, scope.canSubscribe("/room/1"), "the invalid grant is not applied")
}

func TestAuthWriter_Grant_ReusedSlice(t *testing.T) {
	changes := 0
	scope := newAuthScope(func() { changes++ })
	w := &AuthWriter{scope: scope}
	g := Grant{Root: "/", Subscribe: []string{"/room/1/"}}
	require.NoError(t, w.Grant(g))

	g.Subscribe[0] = "/room/2/"
	require.NoError(t, w.Grant(g))

	assert.False(t, scope.canSubscribe("/room/1/host"))
	assert.True(t, scope.canSubscribe("/room/2/host"))
	assert.Equal(t, 2, changes, "editing the slice in place and granting again changes the scope")
}

func TestParseGrant(t *testing.T) {
	tests := map[string]struct {
		grant   Grant
		wantErr bool
	}{
		"empty grants nothing":              {grant: Grant{}},
		"root only":                         {grant: Grant{Root: "/room/1/"}},
		"patterns under a root":             {grant: Grant{Root: "/room/1/", Subscribe: []string{"/"}, Publish: []string{"/{id}/audio"}}},
		"patterns without a root":           {grant: Grant{Subscribe: []string{"/"}}, wantErr: true},
		"root that is a path":               {grant: Grant{Root: "/room/1"}, wantErr: true},
		"root with a wildcard":              {grant: Grant{Root: "/room/{id}/", Subscribe: []string{"/"}}, wantErr: true},
		"pattern without a slash":           {grant: Grant{Root: "/room/1/", Subscribe: []string{"host"}}, wantErr: true},
		"pattern with an embedded wildcard": {grant: Grant{Root: "/room/1/", Subscribe: []string{"/a{id}"}}, wantErr: true},
		"pattern with a rest wildcard":      {grant: Grant{Root: "/room/1/", Subscribe: []string{"/{rest...}"}}, wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseGrant(tt.grant)

			if tt.wantErr {
				assert.ErrorIs(t, err, ErrInvalidGrant)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestParseGrant_PatternsJoinRoot(t *testing.T) {
	g, err := parseGrant(Grant{Root: "/room/1/", Subscribe: []string{"/{id}/audio"}})
	require.NoError(t, err)

	assert.True(t, matchAny(g.subscribe, "/room/1/alice/audio"))
	assert.True(t, matchAny(g.subscribe, "/room/1/alice/audio/hd"))
	assert.False(t, matchAny(g.subscribe, "/room/2/alice/audio"))
	assert.False(t, matchAny(g.subscribe, "/alice/audio"))
}

func TestAuthScope_canList(t *testing.T) {
	tests := map[string]struct {
		grant  Grant
		prefix prefix
		want   bool
	}{
		"the root":                 {grant: Grant{Root: "/room/1/", Subscribe: []string{"/"}}, prefix: "/room/1/", want: true},
		"beneath the root":         {grant: Grant{Root: "/room/1/", Subscribe: []string{"/"}}, prefix: "/room/1/alice/", want: true},
		"above the root":           {grant: Grant{Root: "/room/1/", Subscribe: []string{"/"}}, prefix: "/room/", want: false},
		"another root":             {grant: Grant{Root: "/room/1/", Subscribe: []string{"/"}}, prefix: "/room/2/", want: false},
		"a sibling path":           {grant: Grant{Root: "/room/1/", Subscribe: []string{"/"}}, prefix: "/room/10/", want: false},
		"publish-only cannot list": {grant: Grant{Root: "/room/1/", Publish: []string{"/"}}, prefix: "/room/1/", want: false},
		"disjoint subscribe":       {grant: Grant{Root: "/", Subscribe: []string{"/public/"}}, prefix: "/private/", want: false},
		"intersecting subscribe":   {grant: Grant{Root: "/", Subscribe: []string{"/room/1/alice"}}, prefix: "/room/1/", want: true},
		"wildcard subscribe":       {grant: Grant{Root: "/", Subscribe: []string{"/room/{id}/alice"}}, prefix: "/room/1/", want: true},
		"wildcard skips empty":     {grant: Grant{Root: "/", Subscribe: []string{"/room/{id}/alice"}}, prefix: "/room//", want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			scope := newAuthScope(func() {})
			require.NoError(t, (&AuthWriter{scope: scope}).Grant(tt.grant))

			assert.Equal(t, tt.want, scope.canList(tt.prefix))
		})
	}
}

func TestAuthWriter_Grant_NegativeMaxAge(t *testing.T) {
	scope := newAuthScope(func() {})
	w := &AuthWriter{scope: scope}

	err := w.Grant(Grant{Root: "/", Subscribe: []string{"/"}, MaxAge: -time.Second})

	assert.Error(t, err)
	assert.False(t, scope.canSubscribe("/room/1"), "the invalid grant is not applied")
}

func TestAuthWriter_Grant_MaxAge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scope := newAuthScope(func() {})
		w := &AuthWriter{scope: scope}
		require.NoError(t, w.Grant(Grant{Root: "/", Subscribe: []string{"/"}, MaxAge: time.Second}))

		time.Sleep(2 * time.Second)
		synctest.Wait()

		assert.False(t, scope.canSubscribe("/room/1"))
		assert.ErrorIs(t, w.Grant(Grant{}), ErrAuthEnded, "an expired grant ends its token")
	})
}

func TestAuthWriter_Grant_RegrantExtends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scope := newAuthScope(func() {})
		w := &AuthWriter{scope: scope}
		g := Grant{Root: "/", Subscribe: []string{"/"}, MaxAge: time.Second}
		require.NoError(t, w.Grant(g))

		time.Sleep(700 * time.Millisecond)
		require.NoError(t, w.Grant(g))
		time.Sleep(700 * time.Millisecond)
		synctest.Wait()

		assert.True(t, scope.canSubscribe("/room/1"), "the second grant restarts the expiry")
	})
}

func TestAuthScope_set_SamePatterns(t *testing.T) {
	changes := 0
	scope := newAuthScope(func() { changes++ })
	w := &AuthWriter{scope: scope}
	g, err := parseGrant(Grant{Root: "/", Subscribe: []string{"/room/1/"}})
	require.NoError(t, err)
	again, err := parseGrant(Grant{Root: "/", Subscribe: []string{"/room/1/"}, MaxAge: time.Minute})
	require.NoError(t, err)

	scope.set(w, g)
	scope.set(w, again)

	assert.Equal(t, 1, changes, "extending a grant does not change the scope")
}

func TestAuthReason(t *testing.T) {
	long := strings.Repeat("あ", maxAuthReasonLength)
	tests := map[string]struct {
		reason string
		want   string
	}{
		"valid":        {reason: "unknown ticket", want: "unknown ticket"},
		"invalid utf8": {reason: "bad\xffbyte", want: "bad�byte"},
		"too long":     {reason: long, want: long[:maxAuthReasonLength-maxAuthReasonLength%3]},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := authReason(tt.reason)

			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got))
			assert.LessOrEqual(t, len(got), maxAuthReasonLength)
		})
	}
}

// fakeScopeWatcher counts its rescopes.
type fakeScopeWatcher struct{ rescopes int }

func (w *fakeScopeWatcher) rescope() { w.rescopes++ }

var _ scopeWatcher = (*fakeScopeWatcher)(nil)

func TestAuthScope_watch(t *testing.T) {
	scope := newAuthScope(func() {})
	w := &fakeScopeWatcher{}

	unwatch := scope.watch(w)
	require.Equal(t, []scopeWatcher{w}, scope.watching())
	unwatch()

	assert.Empty(t, scope.watching())
}

func TestAnnouncementWriter_rescope(t *testing.T) {
	tests := map[string]struct {
		prefix      prefix
		closedFirst bool
		wantReset   bool
	}{
		"within the root":           {prefix: "/room/1/"},
		"outside every root":        {prefix: "/room/2/", wantReset: true},
		"outside, but closed first": {prefix: "/room/2/", closedFirst: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			scope := newAuthScope(func() {})
			require.NoError(t, (&AuthWriter{scope: scope}).Grant(Grant{Root: "/room/1/", Subscribe: []string{"/"}}))
			stream := &fakeQUICStream{}
			aw := newAnnouncementWriter(stream, tt.prefix, 0, 0, nil, scope)
			if tt.closedFirst {
				require.NoError(t, aw.Close())
			}

			aw.applyRescope()

			assert.Equal(t, tt.wantReset, slices.Contains(stream.CancelWriteCodes(), transport.StreamErrorCode(AnnounceErrorCodeUnauthorized)))
		})
	}
}

func TestNewAnnouncementWriter_UnwatchesWhenTheStreamEnds(t *testing.T) {
	scope := newAuthScope(func() {})
	aw := newAnnouncementWriter(&fakeQUICStream{}, "/room/1/", 0, 0, nil, scope)
	require.Len(t, scope.watching(), 1)

	require.NoError(t, aw.Close())

	assert.Eventually(t, func() bool { return len(scope.watching()) == 0 }, time.Second, time.Millisecond)
}

func TestAnnouncementWriter_FilterAndRescope(t *testing.T) {
	scope := newAuthScope(func() {})
	writer := &AuthWriter{scope: scope}
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/alice"}}))

	stream := &fakeQUICStream{}
	aw := newAnnouncementWriter(stream, "/room/", 0, 0, nil, scope)
	defer func() { _ = aw.Close() }() // not actionable: the test is over

	annAlice, endAlice := NewAnnouncement(t.Context(), "/room/alice")
	defer endAlice()
	annBob, endBob := NewAnnouncement(t.Context(), "/room/bob")
	defer endBob()

	require.NoError(t, aw.init(map[*Announcement]struct{}{
		annAlice: {},
		annBob:   {},
	}))

	// Initial ANNOUNCE_OK carries ActiveCount=1 (alice only; bob is hidden).
	r := bytes.NewReader(stream.Written())
	var okMsg message.AnnounceOkMessage
	require.NoError(t, okMsg.Decode(r))
	assert.Equal(t, uint64(1), okMsg.ActiveCount)

	events := readAnnounceEvents(t, stream.Written())
	require.Equal(t, []announceEvent{
		{typ: message.MessageTypeAnnounceStart, suffix: "alice", hops: []uint64{}},
	}, events)

	// An unauthorized announcement sent after init is hidden, not sent.
	annCarol, endCarol := NewAnnouncement(t.Context(), "/room/carol")
	defer endCarol()
	require.NoError(t, aw.SendAnnouncement(annCarol))
	assert.Len(t, readAnnounceEvents(t, stream.Written()), 1)

	// Widening scope reveals the hidden routes (bob and carol).
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/"}}))
	aw.applyRescope()
	events = readAnnounceEvents(t, stream.Written())
	require.Len(t, events, 3)
	idBySuffix := make(map[string]uint64, len(events))
	var started []string
	for i, ev := range events {
		if ev.typ == message.MessageTypeAnnounceStart {
			started = append(started, ev.suffix)
			idBySuffix[ev.suffix] = uint64(i)
		}
	}
	assert.ElementsMatch(t, []string{"alice", "bob", "carol"}, started)

	// Shrinking scope ends unauthorized routes with ANNOUNCE_END, keeping bob active.
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/bob"}}))
	aw.applyRescope()
	events = readAnnounceEvents(t, stream.Written())
	require.Len(t, events, 5)
	assert.Equal(t, message.MessageTypeAnnounceEnd, events[3].typ)
	assert.Equal(t, message.MessageTypeAnnounceEnd, events[4].typ)
	assert.ElementsMatch(t, []uint64{idBySuffix["alice"], idBySuffix["carol"]}, []uint64{events[3].id, events[4].id})

	// Widening back re-announces alice.
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/alice", "/bob"}}))
	aw.applyRescope()
	events = readAnnounceEvents(t, stream.Written())
	require.Len(t, events, 6)
	assert.Equal(t, announceEvent{typ: message.MessageTypeAnnounceStart, suffix: "alice", hops: []uint64{}}, events[5])

	// Revoking all Subscribe grants closes the stream with UNAUTHORIZED.
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Publish: []string{"/"}}))
	aw.applyRescope()
	assert.Contains(t, stream.CancelWriteCodes(), transport.StreamErrorCode(AnnounceErrorCodeUnauthorized))
}

func TestAnnouncementWriter_AdmitsCoveringRoutesForNarrowSubscribe(t *testing.T) {
	t.Run("clamped coarse route admitted and ended hidden route stays silent", func(t *testing.T) {
		scope := newAuthScope(func() {})
		writer := &AuthWriter{scope: scope}
		require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/1/alice"}}))

		stream := &fakeQUICStream{}
		aw := newAnnouncementWriter(stream, "/room/1/", 0, 0, nil, scope)
		defer func() { _ = aw.Close() }() // not actionable: the test is over

		annCoarse, endCoarse := NewAnnouncement(t.Context(), "/room")
		defer endCoarse()
		annBob, endBob := NewAnnouncement(t.Context(), "/room/1/bob")

		require.NoError(t, aw.init(map[*Announcement]struct{}{
			annCoarse: {},
			annBob:    {},
		}))

		var okMsg message.AnnounceOkMessage
		require.NoError(t, okMsg.Decode(bytes.NewReader(stream.Written())))
		assert.Equal(t, uint64(1), okMsg.ActiveCount)

		want := []announceEvent{
			{typ: message.MessageTypeAnnounceStart, suffix: "", hops: []uint64{}},
		}
		assert.Equal(t, want, readAnnounceEvents(t, stream.Written()))

		// Ending a hidden route emits no ANNOUNCE_END and does not surface on widen.
		endBob()
		assert.Equal(t, want, readAnnounceEvents(t, stream.Written()))

		require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/"}}))
		aw.applyRescope()
		assert.Equal(t, want, readAnnounceEvents(t, stream.Written()))
	})

	t.Run("route covering trailing-slash subscribe grant is admitted", func(t *testing.T) {
		scope := newAuthScope(func() {})
		require.NoError(t, (&AuthWriter{scope: scope}).Grant(Grant{Root: "/room/", Subscribe: []string{"/alice/"}}))

		stream := &fakeQUICStream{}
		aw := newAnnouncementWriter(stream, "/room/", 0, 0, nil, scope)
		defer func() { _ = aw.Close() }() // not actionable: the test is over

		annAlice, endAlice := NewAnnouncement(t.Context(), "/room/alice")
		defer endAlice()
		annBob, endBob := NewAnnouncement(t.Context(), "/room/bob")
		defer endBob()

		require.NoError(t, aw.init(map[*Announcement]struct{}{
			annAlice: {},
			annBob:   {},
		}))

		var okMsg message.AnnounceOkMessage
		require.NoError(t, okMsg.Decode(bytes.NewReader(stream.Written())))
		assert.Equal(t, uint64(1), okMsg.ActiveCount)

		assert.Equal(t, []announceEvent{
			{typ: message.MessageTypeAnnounceStart, suffix: "alice", hops: []uint64{}},
		}, readAnnounceEvents(t, stream.Written()))
	})
}

// blockingWriter blocks every Write until release is closed, modelling a peer
// that stopped reading. It signals blocked on its first Write.
type blockingWriter struct {
	blocked chan<- struct{}
	release <-chan struct{}
}

func (w blockingWriter) Write(p []byte) (int, error) {
	select {
	case w.blocked <- struct{}{}:
	default:
	}
	<-w.release
	return len(p), nil
}

func TestAnnouncementWriter_rescope_DoesNotWaitOnAStalledPeer(t *testing.T) {
	scope := newAuthScope(func() {})
	writer := &AuthWriter{scope: scope}
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/alice"}}))
	stream := &fakeQUICStream{}
	aw := newAnnouncementWriter(stream, "/room/", 0, 0, nil, scope)
	annBob, endBob := NewAnnouncement(t.Context(), "/room/bob")
	defer endBob()
	require.NoError(t, aw.init(map[*Announcement]struct{}{annBob: {}}))

	blocked := make(chan struct{}, 1)
	release := make(chan struct{})
	stream.mu.Lock()
	stream.writeTo = blockingWriter{blocked: blocked, release: release}
	stream.mu.Unlock()

	// Widening reveals bob, whose ANNOUNCE_START blocks on the peer.
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Subscribe: []string{"/"}}))
	aw.rescope()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("the ANNOUNCE_START never reached the stream")
	}

	// A later change still returns at once.
	require.NoError(t, writer.Grant(Grant{Root: "/room/", Publish: []string{"/"}}))
	returned := make(chan struct{})
	go func() {
		aw.rescope()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("rescope waited on the stalled peer")
	}

	close(release)
	assert.Eventually(t, func() bool {
		return slices.Contains(stream.CancelWriteCodes(), transport.StreamErrorCode(AnnounceErrorCodeUnauthorized))
	}, time.Second, time.Millisecond, "the change that arrived meanwhile is applied once the peer reads")
}
