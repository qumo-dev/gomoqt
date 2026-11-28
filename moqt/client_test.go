package moqt

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
	"github.com/qumo-dev/gomoqt/moqt/internal/quicgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startClientTestServer(
	tb testing.TB,
	mux *TrackMux,
	fetchHandler FetchHandler,
	onAccept func(*Session),
	nextSessionURI string,
) (*Server, string) {
	tb.Helper()
	addr := freePort(tb)
	server := &Server{
		Addr: addr,
		TLSConfig: &tls.Config{
			NextProtos:   []string{NextProtoH3, NextProtoMOQ},
			Certificates: []tls.Certificate{generateTestCert(tb)},
		},
		QUICConfig:     &quic.Config{EnableDatagrams: true},
		TrackMux:       mux,
		FetchHandler:   fetchHandler,
		NextSessionURI: nextSessionURI,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Handler: HandleFunc(func(sess *Session) {
			if onAccept != nil {
				onAccept(sess)
			}
			<-sess.Context().Done()
		}),
	}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, ErrServerClosed) {
			tb.Logf("server: %v", err)
		}
	}()
	tb.Cleanup(func() { _ = server.Close() })
	return server, "moqt://" + addr + "/"
}

func newTestClientDialer(onDial func(addr string)) *Dialer {
	return &Dialer{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test-only self-signed cert
		DialQUICFunc: func(ctx context.Context, addr string, tlsConfig *tls.Config, quicConfig *quic.Config) (StreamConn, error) {
			if onDial != nil {
				onDial(addr)
			}
			return quicgo.DialAddrEarly(ctx, addr, tlsConfig, quicConfig)
		},
	}
}

func TestClient_PoolSingleflightAndDefaultMuxIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// Publish a track on DefaultMux and ensure a remote server using the Client
	// session cannot subscribe to it.
	defaultCtx, cancelDefault := context.WithCancel(ctx)
	defer cancelDefault()
	DefaultMux.PublishFunc(defaultCtx, "/local-secret", publishEcho)

	var dials atomic.Int32
	var acceptedSess atomic.Pointer[Session]
	mux := NewTrackMux(0)
	mux.PublishFunc(ctx, "/live/a", publishEcho)
	mux.PublishFunc(ctx, "/live/b", publishEcho)

	_, addrURL := startClientTestServer(t, mux, nil, func(sess *Session) {
		acceptedSess.Store(sess)
	}, "")

	client := &Client{Dialer: newTestClientDialer(func(string) { dials.Add(1) })}
	t.Cleanup(func() { _ = client.Close() })

	var wg sync.WaitGroup
	var tr1, tr2 *TrackReader
	var err1, err2 error
	wg.Go(func() { tr1, err1 = client.Subscribe(ctx, addrURL+"#fragment", "/live/a", "video", nil) })
	wg.Go(func() { tr2, err2 = client.Subscribe(ctx, addrURL, "/live/b", "audio", nil) })
	wg.Wait()

	require.NoError(t, err1)
	require.NoError(t, err2)
	defer func() {
		_ = tr1.Close()
		_ = tr2.Close()
	}()
	assert.Equal(t, int32(1), dials.Load(), "concurrent subscribes share one singleflight dial")
	assert.Equal(t, "video:0", readEcho(t, ctx, tr1))
	assert.Equal(t, "audio:0", readEcho(t, ctx, tr2))

	require.Eventually(t, func() bool { return acceptedSess.Load() != nil }, 5*time.Second, 10*time.Millisecond)
	_, errSecret := acceptedSess.Load().Subscribe(ctx, "/local-secret", "video", nil)
	subErr, ok := errors.AsType[*SubscribeError](errSecret)
	require.True(t, ok, "server subscribing back must not hit DefaultMux, got %v", errSecret)
	assert.Equal(t, SubscribeErrorCodeNotFound, subErr.SubscribeErrorCode())
}

func TestClient_Subscribe_Redirects(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	var victimCalls atomic.Int32
	muxB := NewTrackMux(0)
	muxB.Publish(ctx, "/b/alias", RedirectHandler(Redirect{BroadcastPath: "/b/real"}))
	muxB.PublishFunc(ctx, "/b/real", publishEcho)
	muxB.PublishFunc(ctx, "/victim/secret", func(tw *TrackWriter) {
		victimCalls.Add(1)
		publishEcho(tw)
	})
	_, urlB := startClientTestServer(t, muxB, nil, nil, "")

	muxA := NewTrackMux(0)
	muxA.PublishFunc(ctx, "/local", publishEcho)
	muxA.Publish(ctx, "/hop1", RedirectHandler(Redirect{BroadcastPath: "/hop2"}))
	muxA.Publish(ctx, "/hop2", RedirectHandler(Redirect{BroadcastPath: "/local"}))
	muxA.Publish(ctx, "/hop0", RedirectHandler(Redirect{BroadcastPath: "/hop1"}))
	muxA.Publish(ctx, "/.abr/cam1", RedirectHandler(Redirect{URI: urlB, BroadcastPath: "/b/alias", TrackName: "hd"}))
	muxA.Publish(ctx, "/.abr/evil", RedirectHandler(Redirect{URI: urlB, BroadcastPath: "/victim/secret"}))
	_, urlA := startClientTestServer(t, muxA, nil, nil, "")

	t.Run("default stops cross-session and caps same-session at 2", func(t *testing.T) {
		var dialsB atomic.Int32
		client := &Client{
			Dialer: newTestClientDialer(func(addr string) {
				if strings.Contains(addr, strings.TrimPrefix(strings.TrimSuffix(urlB, "/"), "moqt://")) {
					dialsB.Add(1)
				}
			}),
		}
		t.Cleanup(func() { _ = client.Close() })

		tr, err := client.Subscribe(ctx, urlA, "/hop1", "video", nil)
		require.NoError(t, err)
		assert.Equal(t, BroadcastPath("/local"), tr.BroadcastPath)
		assert.Equal(t, "video:0", readEcho(t, ctx, tr))
		_ = tr.Close()

		_, err = client.Subscribe(ctx, urlA, "/hop0", "video", nil)
		assert.ErrorIs(t, err, ErrTooManyRedirects)

		_, err = client.Subscribe(ctx, urlA, "/.abr/cam1", "video", nil)
		re, ok := errors.AsType[*RedirectError](err)
		require.True(t, ok, "want *RedirectError, got %v", err)
		assert.Equal(t, urlB, re.Redirect.URI)
		assert.Zero(t, dialsB.Load(), "must not dial target relay by default")
	})

	t.Run("custom CheckRedirect receives via[0] URI, follows Relay A -> Relay B, and vetoes", func(t *testing.T) {
		type call struct {
			to  Redirect
			via []Redirect
		}
		var calls []call
		var sessionHookURIs []string
		errOutOfScope := errors.New("outside prefix")

		client := &Client{
			Dialer: newTestClientDialer(nil),
			OnSession: func(_ context.Context, uri string, _ *Session) error {
				sessionHookURIs = append(sessionHookURIs, uri)
				return nil
			},
			CheckRedirect: func(to Redirect, via []Redirect) error {
				calls = append(calls, call{to: to, via: slices.Clone(via)})
				for i := range via {
					via[i].BroadcastPath = "/tampered"
				}
				if calls[len(calls)-1].via[0].BroadcastPath == "/.abr/evil" {
					return errOutOfScope
				}
				return nil
			},
		}
		t.Cleanup(func() { _ = client.Close() })

		tr, err := client.Subscribe(ctx, urlA, "/.abr/cam1", "video", nil)
		require.NoError(t, err)
		defer func() { _ = tr.Close() }()
		assert.Equal(t, BroadcastPath("/b/real"), tr.BroadcastPath)
		assert.Equal(t, TrackName("hd"), tr.TrackName)
		assert.Equal(t, "hd:0", readEcho(t, ctx, tr))

		assert.Equal(t, []call{
			{
				to:  Redirect{URI: urlB, BroadcastPath: "/b/alias", TrackName: "hd"},
				via: []Redirect{{URI: urlA, BroadcastPath: "/.abr/cam1", TrackName: "video"}},
			},
			{
				to: Redirect{BroadcastPath: "/b/real", TrackName: "hd"},
				via: []Redirect{
					{URI: urlA, BroadcastPath: "/.abr/cam1", TrackName: "video"},
					{URI: urlB, BroadcastPath: "/b/alias", TrackName: "hd"},
				},
			},
		}, calls)
		assert.Equal(t, []string{urlA, urlB}, sessionHookURIs)

		_, err = client.Subscribe(ctx, urlA, "/.abr/evil", "video", nil)
		assert.ErrorIs(t, err, errOutOfScope)
		assert.Zero(t, victimCalls.Load())
	})
}

func TestClient_OnSession_ErrorClosesSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	mux := NewTrackMux(0)
	mux.PublishFunc(ctx, "/live/cam", publishEcho)
	_, urlA := startClientTestServer(t, mux, nil, nil, "")

	errAuth := errors.New("auth denied")
	client := &Client{
		Dialer: newTestClientDialer(nil),
		OnSession: func(context.Context, string, *Session) error {
			return errAuth
		},
	}
	t.Cleanup(func() { _ = client.Close() })

	tr, err := client.Subscribe(ctx, urlA, "/live/cam", "video", nil)
	assert.Nil(t, tr)
	assert.ErrorIs(t, err, errAuth)
}

func TestClient_RemoteBroadcast_FetchGroupAndTrackInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	muxB := NewTrackMux(0)
	infoB := PublishInfo{Priority: 2, MaxAge: 1500, Timescale: 90000}
	bB := NewBroadcast()
	require.NoError(t, bB.RegisterWithInfo("video-hd", infoB, TrackHandlerFunc(publishEcho)))
	muxB.Publish(ctx, "/origin/cam1", bB)

	fetchHandlerB := FetchHandlerFunc(func(w *GroupWriter, r *FetchRequest) {
		f := NewFrame(64)
		f.Write(fmt.Appendf(nil, "fetch:%s:%s:%d", r.BroadcastPath, r.TrackName, r.GroupSequence))
		_ = w.WriteFrame(f)
		_ = w.Close()
	})
	_, urlB := startClientTestServer(t, muxB, fetchHandlerB, nil, "")

	muxA := NewTrackMux(0)
	muxA.Publish(ctx, "/.abr/cam1", RedirectHandler(Redirect{URI: urlB, BroadcastPath: "/origin/cam1", TrackName: "video-hd"}))
	_, urlA := startClientTestServer(t, muxA, nil, nil, "")

	client := &Client{
		Dialer:        newTestClientDialer(nil),
		CheckRedirect: func(Redirect, []Redirect) error { return nil },
	}
	t.Cleanup(func() { _ = client.Close() })

	rb := client.Broadcast(urlA, "/.abr/cam1")
	assert.Equal(t, urlA, rb.URI())
	assert.Equal(t, urlA, rb.ResolvedURI())
	assert.Equal(t, BroadcastPath("/.abr/cam1"), rb.ResolvedBroadcastPath())

	tr, err := rb.Subscribe(ctx, "video", nil)
	require.NoError(t, err)
	defer func() { _ = tr.Close() }()
	assert.Equal(t, "video-hd:0", readEcho(t, ctx, tr))
	assert.Equal(t, urlB, rb.ResolvedURI())
	assert.Equal(t, BroadcastPath("/origin/cam1"), rb.ResolvedBroadcastPath())

	gr, err := rb.FetchGroup(ctx, "video", 42)
	require.NoError(t, err)
	f := NewFrame(64)
	require.NoError(t, gr.ReadFrame(f))
	assert.Equal(t, "fetch:/origin/cam1:video-hd:42", string(f.Body()))
	assert.ErrorIs(t, gr.ReadFrame(f), io.EOF)

	gotInfo, err := rb.TrackInfo(ctx, "video")
	require.NoError(t, err)
	assert.Equal(t, &infoB, gotInfo)
}

func TestClient_Discover_GoawayMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	muxB := NewTrackMux(0)
	muxB.PublishFunc(ctx, "/live/survives", publishEcho)
	muxB.PublishFunc(ctx, "/live/only-b", publishEcho)
	_, urlB := startClientTestServer(t, muxB, nil, nil, "")

	muxA := NewTrackMux(0)
	vanishCtx, cancelVanish := context.WithCancel(ctx)
	defer cancelVanish()
	muxA.PublishFunc(ctx, "/live/survives", publishEcho)
	muxA.PublishFunc(vanishCtx, "/live/vanishes", publishEcho)
	muxA.PublishFunc(ctx, "/live/drops-on-migrate", publishEcho)
	srvA, urlA := startClientTestServer(t, muxA, nil, nil, urlB)

	goaways := make(chan [2]string, 1)
	client := &Client{
		Dialer: newTestClientDialer(nil),
		OnGoaway: func(uri, next string) {
			goaways <- [2]string{uri, next}
		},
		goawayGrace: 80 * time.Millisecond,
	}
	t.Cleanup(func() { _ = client.Close() })

	discCtx, cancelDisc := context.WithCancel(ctx)
	defer cancelDisc()

	discovered := make(chan *RemoteBroadcast, 8)
	discErr := make(chan error, 1)
	go func() {
		for rb, err := range client.Discover(discCtx, urlA, "/live/") {
			if err != nil {
				discErr <- err
				return
			}
			discovered <- rb
		}
		discErr <- nil
	}()

	byPath := make(map[BroadcastPath]*RemoteBroadcast)
	for len(byPath) < 3 {
		select {
		case rb := <-discovered:
			byPath[rb.BroadcastPath()] = rb
		case err := <-discErr:
			t.Fatalf("unexpected discover end: %v", err)
		}
	}

	// Normal ANNOUNCE_END before GOAWAY ends /live/vanishes.
	cancelVanish()
	select {
	case <-byPath["/live/vanishes"].Done():
		assert.False(t, byPath["/live/vanishes"].IsActive())
	case <-time.After(5 * time.Second):
		t.Fatal("vanishes broadcast did not end on ANNOUNCE_END")
	}

	// Shutdown Relay A -> sends GOAWAY(urlB), Discover migrates seamlessly.
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownCtx, c := context.WithTimeout(ctx, 5*time.Second)
		defer c()
		shutdownDone <- srvA.Shutdown(shutdownCtx)
	}()

	select {
	case g := <-goaways:
		assert.Equal(t, [2]string{urlA, urlB}, g)
	case <-time.After(5 * time.Second):
		t.Fatal("OnGoaway did not fire")
	}

	select {
	case rb := <-discovered:
		assert.Equal(t, BroadcastPath("/live/only-b"), rb.BroadcastPath())
		byPath[rb.BroadcastPath()] = rb
	case <-time.After(5 * time.Second):
		t.Fatal("new broadcast on relay B was not yielded after GOAWAY")
	}

	// Surviving broadcast must not end or duplicate, and updates URI to urlB.
	assert.True(t, byPath["/live/survives"].IsActive())
	require.Eventually(t, func() bool {
		return byPath["/live/survives"].URI() == urlB
	}, 2*time.Second, 10*time.Millisecond)

	// Broadcast absent on Relay B ends after goawayGrace.
	select {
	case <-byPath["/live/drops-on-migrate"].Done():
		assert.False(t, byPath["/live/drops-on-migrate"].IsActive())
	case <-time.After(5 * time.Second):
		t.Fatal("drops-on-migrate did not end after GOAWAY grace period")
	}

	// New Subscribe using original urlA routes directly to urlB via recorded migration.
	tr, err := client.Subscribe(ctx, urlA, "/live/only-b", "video", nil)
	require.NoError(t, err)
	assert.Equal(t, "video:0", readEcho(t, ctx, tr))
	_ = tr.Close()

	cancelDisc()
	require.NoError(t, <-discErr)
	require.NoError(t, <-shutdownDone)
}

func TestClient_IdleTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	mux := NewTrackMux(0)
	mux.PublishFunc(ctx, "/live/cam", publishEcho)

	var accepted atomic.Pointer[Session]
	_, urlA := startClientTestServer(t, mux, nil, func(sess *Session) {
		accepted.Store(sess)
	}, "")

	client := &Client{
		Dialer:      newTestClientDialer(nil),
		IdleTimeout: 60 * time.Millisecond,
	}

	tr, err := client.Subscribe(ctx, urlA, "/live/cam", "video", nil)
	require.NoError(t, err)
	assert.Equal(t, "video:0", readEcho(t, ctx, tr))

	require.Eventually(t, func() bool { return accepted.Load() != nil }, 5*time.Second, 10*time.Millisecond)
	sess := accepted.Load()

	// Session must remain open while tr is active, even past IdleTimeout.
	time.Sleep(100 * time.Millisecond)
	assert.NoError(t, sess.Context().Err())

	// Closing tr drops refs to 0 and schedules idle close.
	require.NoError(t, tr.Close())
	require.Eventually(t, func() bool { return sess.Context().Err() != nil }, 2*time.Second, 10*time.Millisecond)

	require.NoError(t, client.Close())
	_, err = client.Subscribe(ctx, urlA, "/live/cam", "video", nil)
	assert.ErrorIs(t, err, ErrClientClosed)
	rb := client.Broadcast(urlA, "/live/cam")
	assert.False(t, rb.IsActive())
}

func acceptFirstAnnouncement(ctx context.Context, sess *Session, prefix string, out chan<- *Announcement, errCh chan<- error) {
	ar, err := sess.AcceptAnnounce(prefix)
	if err != nil {
		select {
		case errCh <- err:
		default:
		}
		return
	}
	defer func() { _ = ar.Close() }()
	for {
		ann, rErr := ar.ReceiveAnnouncement(ctx)
		if rErr != nil {
			if ctx.Err() == nil {
				select {
				case errCh <- rErr:
				default:
				}
			}
			return
		}
		select {
		case out <- ann:
		case <-ctx.Done():
			return
		}
	}
}

func TestClient_TrackInfo_InvalidArgs(t *testing.T) {
	var dials atomic.Int32
	client := &Client{Dialer: newTestClientDialer(func(string) { dials.Add(1) })}
	t.Cleanup(func() { _ = client.Close() })

	tests := map[string]struct {
		ctx  context.Context
		path BroadcastPath
	}{
		"nil context":  {ctx: nil, path: "/room/1/alice"},
		"invalid path": {ctx: t.Context(), path: "invalid"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			info, err := client.TrackInfo(tt.ctx, "moqt://127.0.0.1:4443/", tt.path, "video")
			assert.Nil(t, info)
			assert.Error(t, err)
			assert.Zero(t, dials.Load())
		})
	}
}

func TestClient_Publish_InvalidArgs(t *testing.T) {
	var dials atomic.Int32
	client := &Client{Dialer: newTestClientDialer(func(string) { dials.Add(1) })}
	t.Cleanup(func() { _ = client.Close() })

	tests := map[string]struct {
		call    func() (*Publication, error)
		wantErr error
	}{
		"nil context": {
			call: func() (*Publication, error) {
				return client.Publish(nil, "moqt://127.0.0.1:4443/", "/room/1/alice", TrackHandlerFunc(publishEcho)) //nolint:staticcheck // testing nil context guard
			},
		},
		"invalid path": {
			call: func() (*Publication, error) {
				return client.Publish(t.Context(), "moqt://127.0.0.1:4443/", "invalid", TrackHandlerFunc(publishEcho))
			},
		},
		"nil handler": {
			call: func() (*Publication, error) {
				return client.Publish(t.Context(), "moqt://127.0.0.1:4443/", "/room/1/alice", nil)
			},
		},
		"nil PublishFunc": {
			call: func() (*Publication, error) {
				return client.PublishFunc(t.Context(), "moqt://127.0.0.1:4443/", "/room/1/alice", nil)
			},
		},
		"invalid scheme": {
			call: func() (*Publication, error) {
				return client.PublishFunc(t.Context(), "http://bad.example/", "/room/1/alice", publishEcho)
			},
			wantErr: ErrInvalidScheme,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			pub, err := tt.call()
			assert.Nil(t, pub)
			assert.Error(t, err)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			}
			assert.Zero(t, dials.Load())
		})
	}
}

func TestClient_Publish_PubSubSameSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// Publish something on DefaultMux to verify Client's per-session TrackMux
	// isolates both DefaultMux and redirected relays.
	defaultCtx, cancelDefault := context.WithCancel(ctx)
	defer cancelDefault()
	DefaultMux.PublishFunc(defaultCtx, "/default-secret", publishEcho)

	var acceptedA atomic.Int32
	var sessA atomic.Pointer[Session]
	annsA := make(chan *Announcement, 4)
	annErrA := make(chan error, 1)

	muxB := NewTrackMux(0)
	muxB.PublishFunc(ctx, "/origin/other", publishEcho)
	var sessB atomic.Pointer[Session]
	_, urlB := startClientTestServer(t, muxB, nil, func(sess *Session) {
		sessB.Store(sess)
	}, "")

	muxA := NewTrackMux(0)
	muxA.PublishFunc(ctx, "/server/track", publishEcho)
	muxA.Publish(ctx, "/.abr/other", RedirectHandler(Redirect{URI: urlB, BroadcastPath: "/origin/other"}))
	_, urlA := startClientTestServer(t, muxA, nil, func(sess *Session) {
		acceptedA.Add(1)
		sessA.Store(sess)
		go acceptFirstAnnouncement(ctx, sess, "/room/1/", annsA, annErrA)
	}, "")

	client := &Client{
		Dialer:        newTestClientDialer(nil),
		CheckRedirect: func(Redirect, []Redirect) error { return nil },
	}
	t.Cleanup(func() { _ = client.Close() })

	trSub, err := client.Subscribe(ctx, urlA, "/server/track", "video", nil)
	require.NoError(t, err)
	defer func() { _ = trSub.Close() }()
	assert.Equal(t, "video:0", readEcho(t, ctx, trSub))

	pub, err := client.PublishFunc(ctx, urlA, "/room/1/alice", publishEcho)
	require.NoError(t, err)
	defer func() { _ = pub.Close() }()
	assert.Equal(t, urlA, pub.URI())
	assert.Equal(t, BroadcastPath("/room/1/alice"), pub.BroadcastPath())
	assert.True(t, pub.IsActive())
	assert.NoError(t, pub.Err())

	// Same pooled session must be shared between Subscribe and Publish.
	assert.Equal(t, int32(1), acceptedA.Load())

	var ann *Announcement
	select {
	case ann = <-annsA:
	case aErr := <-annErrA:
		t.Fatalf("server AcceptAnnounce failed: %v", aErr)
	case <-time.After(5 * time.Second):
		t.Fatal("server did not receive client announcement")
	}
	assert.Equal(t, BroadcastPath("/room/1/alice"), ann.BroadcastPath())

	trFromClient, err := sessA.Load().Subscribe(ctx, "/room/1/alice", "audio", nil)
	require.NoError(t, err)
	assert.Equal(t, "audio:0", readEcho(t, ctx, trFromClient))
	_ = trFromClient.Close()

	// Cross-session redirect to Relay B must not expose Relay A publications or DefaultMux.
	trRedirected, err := client.Subscribe(ctx, urlA, "/.abr/other", "video", nil)
	require.NoError(t, err)
	assert.Equal(t, "video:0", readEcho(t, ctx, trRedirected))
	_ = trRedirected.Close()

	require.Eventually(t, func() bool { return sessB.Load() != nil }, 5*time.Second, 10*time.Millisecond)
	for _, isolatedPath := range []BroadcastPath{"/room/1/alice", "/default-secret"} {
		_, isoErr := sessB.Load().Subscribe(ctx, isolatedPath, "audio", nil)
		subErr, ok := errors.AsType[*SubscribeError](isoErr)
		require.True(t, ok, "redirected Relay B must not see %s, got %v", isolatedPath, isoErr)
		assert.Equal(t, SubscribeErrorCodeNotFound, subErr.SubscribeErrorCode())
	}
}

func TestClient_Publish_ReannounceAndSupersede(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	var acceptedSess atomic.Pointer[Session]
	anns := make(chan *Announcement, 8)
	annErr := make(chan error, 1)

	_, urlA := startClientTestServer(t, NewTrackMux(0), nil, func(sess *Session) {
		acceptedSess.Store(sess)
		go acceptFirstAnnouncement(ctx, sess, "/room/1/", anns, annErr)
	}, "")

	client := &Client{
		Dialer:      newTestClientDialer(nil),
		IdleTimeout: 60 * time.Millisecond,
	}
	t.Cleanup(func() { _ = client.Close() })

	pub1, err := client.PublishFunc(ctx, urlA, "/room/1/alice", publishEcho)
	require.NoError(t, err)

	var ann1 *Announcement
	select {
	case ann1 = <-anns:
	case aErr := <-annErr:
		t.Fatalf("AcceptAnnounce failed: %v", aErr)
	case <-time.After(5 * time.Second):
		t.Fatal("initial announcement not received")
	}

	require.NoError(t, pub1.Reannounce(ctx))
	select {
	case <-ann1.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("old announcement did not end on Reannounce")
	}

	var ann2 *Announcement
	select {
	case ann2 = <-anns:
	case aErr := <-annErr:
		t.Fatalf("AcceptAnnounce failed after Reannounce: %v", aErr)
	case <-time.After(5 * time.Second):
		t.Fatal("reannounced announcement not received")
	}
	assert.True(t, ann2.IsActive())

	tr, err := acceptedSess.Load().Subscribe(ctx, "/room/1/alice", "audio", nil)
	require.NoError(t, err)
	assert.Equal(t, "audio:0", readEcho(t, ctx, tr))
	_ = tr.Close()

	// Publishing a replacement on the same (url, path) supersedes pub1 cleanly.
	pub2, err := client.PublishFunc(ctx, urlA, "/room/1/alice", func(tw *TrackWriter) {
		defer func() { _ = tw.Close() }()
		gw, gErr := tw.OpenGroup(tw.Context())
		if gErr != nil {
			return
		}
		f := NewFrame(16)
		f.Write([]byte("superseded-ok"))
		_ = gw.WriteFrame(f)
		_ = gw.Close()
	})
	require.NoError(t, err)

	select {
	case <-pub1.Done():
		assert.False(t, pub1.IsActive())
		assert.NoError(t, pub1.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("superseded publication did not end")
	}

	tr2, err := acceptedSess.Load().Subscribe(ctx, "/room/1/alice", "audio", nil)
	require.NoError(t, err)
	assert.Equal(t, "superseded-ok", readEcho(t, ctx, tr2))
	_ = tr2.Close()

	// Session stays open past IdleTimeout while pub2 is active.
	time.Sleep(100 * time.Millisecond)
	assert.NoError(t, acceptedSess.Load().Context().Err())

	// Closing pub2 drops refs to 0 and triggers IdleTimeout close.
	require.NoError(t, pub2.Close())
	assert.False(t, pub2.IsActive())
	assert.NoError(t, pub2.Err())
	assert.ErrorIs(t, pub2.Reannounce(ctx), ErrPublicationClosed)

	require.Eventually(t, func() bool {
		return acceptedSess.Load().Context().Err() != nil
	}, 2*time.Second, 10*time.Millisecond)
}

func TestClient_Publish_GoawayMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	var acceptedB atomic.Pointer[Session]
	annsB := make(chan *Announcement, 4)
	annErrB := make(chan error, 1)
	_, urlB := startClientTestServer(t, NewTrackMux(0), nil, func(sess *Session) {
		acceptedB.Store(sess)
		go acceptFirstAnnouncement(ctx, sess, "/room/1/", annsB, annErrB)
	}, "")

	annsA := make(chan *Announcement, 4)
	annErrA := make(chan error, 1)
	srvA, urlA := startClientTestServer(t, NewTrackMux(0), nil, func(sess *Session) {
		go acceptFirstAnnouncement(ctx, sess, "/room/1/", annsA, annErrA)
	}, urlB)

	sessionURIs := make(chan string, 4)
	client := &Client{
		Dialer: newTestClientDialer(nil),
		OnSession: func(_ context.Context, uri string, _ *Session) error {
			sessionURIs <- uri
			return nil
		},
	}
	t.Cleanup(func() { _ = client.Close() })

	pub, err := client.PublishFunc(ctx, urlA, "/room/1/alice", publishEcho)
	require.NoError(t, err)
	assert.Equal(t, urlA, <-sessionURIs)

	select {
	case ann := <-annsA:
		assert.Equal(t, BroadcastPath("/room/1/alice"), ann.BroadcastPath())
	case aErr := <-annErrA:
		t.Fatalf("Relay A AcceptAnnounce failed: %v", aErr)
	case <-time.After(5 * time.Second):
		t.Fatal("Relay A did not receive announcement")
	}

	shutdownDone := make(chan error, 1)
	go func() {
		shutdownCtx, c := context.WithTimeout(ctx, 5*time.Second)
		defer c()
		shutdownDone <- srvA.Shutdown(shutdownCtx)
	}()

	select {
	case uri := <-sessionURIs:
		assert.Equal(t, urlB, uri)
	case <-time.After(5 * time.Second):
		t.Fatal("OnSession did not fire for migrated session B")
	}

	assert.True(t, pub.IsActive())
	require.Eventually(t, func() bool { return pub.URI() == urlB }, 2*time.Second, 10*time.Millisecond)

	select {
	case ann := <-annsB:
		assert.Equal(t, BroadcastPath("/room/1/alice"), ann.BroadcastPath())
	case aErr := <-annErrB:
		t.Fatalf("Relay B AcceptAnnounce failed: %v", aErr)
	case <-time.After(5 * time.Second):
		t.Fatal("Relay B did not receive migrated announcement")
	}

	trB, err := acceptedB.Load().Subscribe(ctx, "/room/1/alice", "audio", nil)
	require.NoError(t, err)
	assert.Equal(t, "audio:0", readEcho(t, ctx, trB))
	_ = trB.Close()

	// Relay A's Shutdown must complete cleanly once pub migrates and releases session A.
	select {
	case sErr := <-shutdownDone:
		require.NoError(t, sErr)
	case <-time.After(5 * time.Second):
		t.Fatal("Relay A Shutdown timed out waiting for draining session")
	}

	// Involuntary session drop without GOAWAY ends pub with a non-nil error.
	_ = acceptedB.Load().CloseWithError(InternalSessionErrorCode, "drop")
	select {
	case <-pub.Done():
		assert.False(t, pub.IsActive())
		assert.Error(t, pub.Err())
	case <-time.After(5 * time.Second):
		t.Fatal("publication did not end after session close")
	}

	// Client.Close ends active publications with ErrClientClosed.
	_, urlC := startClientTestServer(t, NewTrackMux(0), nil, nil, "")
	pubC, err := client.PublishFunc(ctx, urlC, "/room/2/bob", publishEcho)
	require.NoError(t, err)
	require.NoError(t, client.Close())

	select {
	case <-pubC.Done():
		assert.False(t, pubC.IsActive())
		assert.ErrorIs(t, pubC.Err(), ErrClientClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("publication did not end on Client.Close")
	}

	_, err = client.PublishFunc(ctx, urlC, "/room/2/charlie", publishEcho)
	assert.ErrorIs(t, err, ErrClientClosed)
}

func TestClient_AcquireSession_LeaderCancelAndIdleTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var accepted atomic.Pointer[Session]
	_, urlA := startClientTestServer(t, NewTrackMux(0), nil, func(sess *Session) {
		accepted.Store(sess)
	}, "")

	enteredOnSession := make(chan struct{})
	releaseOnSession := make(chan struct{})
	client := &Client{
		Dialer:      newTestClientDialer(nil),
		IdleTimeout: 50 * time.Millisecond,
		OnSession: func(onCtx context.Context, _ string, _ *Session) error {
			close(enteredOnSession)
			select {
			case <-releaseOnSession:
				return nil
			case <-onCtx.Done():
				return onCtx.Err()
			}
		},
	}
	t.Cleanup(func() { _ = client.Close() })

	callCtx, callCancel := context.WithCancel(ctx)
	sessionErrCh := make(chan error, 1)
	go func() {
		_, err := client.Session(callCtx, urlA)
		sessionErrCh <- err
	}()

	select {
	case <-enteredOnSession:
	case <-ctx.Done():
		t.Fatal("timed out waiting for OnSession")
	}

	// Canceling the sole leader caller's context must unblock Session immediately
	// while the background dial finishes.
	callCancel()
	select {
	case err := <-sessionErrCh:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("singleflight leader did not honor caller context cancellation")
	}

	// Releasing OnSession installs an unreferenced session that must close once
	// IdleTimeout elapses rather than leaking.
	close(releaseOnSession)
	require.Eventually(t, func() bool {
		sess := accepted.Load()
		return sess != nil && sess.Context().Err() != nil
	}, 5*time.Second, 10*time.Millisecond)
}
