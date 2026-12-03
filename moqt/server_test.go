package moqt

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/moqt/internal/webtransportgo"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestNativeQUICConn(tb testing.TB, opts ...func(*fakeStreamConn)) *fakeStreamConn {
	tb.Helper()
	conn := &fakeStreamConn{}
	conn.tlsState = &tls.ConnectionState{NegotiatedProtocol: NextProtoMOQ}
	for _, opt := range opts {
		opt(conn)
	}
	return conn
}

// withClientSetup returns a fakeStreamConn option that makes the connection's
// first uni stream carry a SETUP message with the given Path (the client's
// mandatory Setup Stream on a native-QUIC connection). An empty path omits the
// Path parameter. Subsequent AcceptUniStream calls return io.EOF, modeling a
// connection with no further inbound uni streams.
func withClientSetup(path string) func(*fakeStreamConn) {
	return withClientSetupMessage(func(sm *message.SetupMessage) {
		if path != "" {
			sm.AddPath(path)
		}
	})
}

// withClientSetupMessage queues the client's Setup Stream carrying the SETUP
// build fills in.
func withClientSetupMessage(build func(*message.SetupMessage)) func(*fakeStreamConn) {
	return func(conn *fakeStreamConn) {
		var buf bytes.Buffer
		if err := message.StreamTypeSetup.Encode(&buf); err != nil {
			panic(err)
		}
		var sm message.SetupMessage
		build(&sm)
		if err := sm.Encode(&buf); err != nil {
			panic(err)
		}
		data := buf.Bytes()
		conn.acceptUniStreams = []recvStreamResult{
			{Stream: &fakeQUICReceiveStream{reads: []streamResult{{Data: data}}}},
			{Err: io.EOF},
		}
	}
}

func TestServer_Init(t *testing.T) {
	s := &Server{}
	s.init()

	assert.NotNil(t, s.listeners)
	assert.NotNil(t, s.connManager)
	assert.NotNil(t, s.WebTransportServer)
}

// TestServer_defaultWebTransportHandler_WiresServerFields guards against the
// regression where Server.init() passed a nil HTTP handler to
// NewWebTransportServer, causing every WebTransport request to 404. The default
// handler must now carry the Server's Handler so upgraded sessions dispatch.
func TestServer_defaultWebTransportHandler_WiresServerFields(t *testing.T) {
	h := HandleFunc(func(*Session) {})
	cfg := &Config{}
	mux := NewTrackMux(0)

	s := &Server{Config: cfg, TrackMux: mux, Handler: h}
	got := s.defaultWebTransportHandler()

	wth, ok := got.(*WebTransportHandler)
	require.True(t, ok, "default handler must be a *WebTransportHandler")
	assert.NotNil(t, wth.Handler, "Handler must be wired (was nil -> 404 before the fix)")
	_, isHandleFunc := wth.Handler.(HandleFunc)
	assert.True(t, isHandleFunc, "Handler must be the Server's HandleFunc")
	assert.Equal(t, cfg, wth.Config)
	assert.Equal(t, mux, wth.TrackMux)
}

// TestWebTransportHandler_ServeHTTP_NilHandlerFallsBack ensures a
// WebTransportHandler with no configured Handler does not panic (the previous
// path called u.Handler.ServeMOQ unconditionally) and instead falls back.
func TestWebTransportHandler_ServeHTTP_NilHandlerFallsBack(t *testing.T) {
	u := &WebTransportHandler{} // Handler and FallbackHandler are both nil

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodConnect, "/broadcast", nil)

	require.NotPanics(t, func() {
		u.ServeHTTP(rr, req)
	})

	// With no Handler and no FallbackHandler, the fallback returns 400.
	assert.Equal(t, http.StatusBadRequest, rr.Code)
}

// TestServer_WebTransportDial_UpgradesSession is an end-to-end regression
// test. Before the fix, Server.init() wired a nil HTTP handler, so a
// WebTransport dial to the server 404'd (see BenchmarkStreamIo_RealQUIC's
// b.Skipf and BenchmarkBroadcastServer_HighLoad reporting 0 frames/op).
// After the fix, the default WebTransportHandler upgrades the request and
// dispatches the upgraded session to the Server's Handler.
func TestServer_WebTransportDial_UpgradesSession(t *testing.T) {
	// Grab a free UDP port for the QUIC listener.
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := pc.LocalAddr().String()
	_ = pc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var handlerCalled atomic.Bool
	server := &Server{
		Addr: addr,
		TLSConfig: &tls.Config{
			NextProtos:         []string{NextProtoH3, NextProtoMOQ},
			Certificates:       []tls.Certificate{generateTestCert(t)},
			InsecureSkipVerify: true,
		},
		Handler: HandleFunc(func(sess *Session) {
			handlerCalled.Store(true)
			<-sess.Context().Done()
		}),
	}

	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, ErrServerClosed) {
			t.Logf("server ListenAndServe: %v", err)
		}
	}()
	// Close the server with a bounded wait. Server.Close() blocks on
	// <-connManager.Done(), and a peer connection closed immediately before
	// Close is not always removed from the connManager in time, so an
	// unbounded Close would hang the test. That drain race is tracked
	// separately; here we just keep the test from hanging.
	defer func() {
		done := make(chan struct{})
		go func() { _ = server.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Log("server.Close() did not complete in 3s (connManager drain race; see #181)")
		}
	}()

	client := &Dialer{
		TLSConfig: &tls.Config{InsecureSkipVerify: true},
	}

	// Retry the dial until the QUIC listener is ready (it binds asynchronously
	// in the ListenAndServe goroutine) or the window expires. A fixed sleep
	// here would race with listener startup under CI load.
	var sess *Session
	require.Eventually(t, func() bool {
		s, err := client.Dial(ctx, "https://"+addr+"/moqt", nil)
		if err != nil {
			return false
		}
		sess = s
		return true
	}, 5*time.Second, 50*time.Millisecond, "dial should upgrade to a MOQ session once the listener is ready")
	defer func() {
		if sess != nil {
			sess.CloseWithError(NoError, "test done")
		}
	}()

	require.Eventually(t, handlerCalled.Load, time.Second, 10*time.Millisecond,
		"server Handler must be invoked for the upgraded session")
}

// TestBroadcastServer_PublishSubscribeRoundTrip validates the full broadcast
// flow on the fixed WebTransport path: a Server publishes a track on DefaultMux
// (sessions use DefaultMux when Server.TrackMux is nil), and a client dials,
// accepts the announce, subscribes, and reads at least one frame. This is the
// flow BenchmarkBroadcastServer_HighLoad / BenchmarkStreamIo_RealQUIC exercise.
func TestBroadcastServer_PublishSubscribeRoundTrip(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := pc.LocalAddr().String()
	_ = pc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Use a private TrackMux (not the package-level DefaultMux) so this test
	// does not read or write global state shared across the suite.
	mux := NewTrackMux(0)
	server := &Server{
		Addr: addr,
		TLSConfig: &tls.Config{
			NextProtos:         []string{NextProtoH3, NextProtoMOQ},
			Certificates:       []tls.Certificate{generateTestCert(t)},
			InsecureSkipVerify: true,
		},
		QUICConfig: &quic.Config{Allow0RTT: true, EnableDatagrams: true},
		TrackMux:   mux,
		// Keep each session alive; the mux routes incoming subscribes to the
		// published track automatically.
		Handler: HandleFunc(func(sess *Session) { <-sess.Context().Done() }),
	}

	mux.PublishFunc(ctx, "/server.broadcast", func(tw *TrackWriter) {
		frame := NewFrame(1024)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				gw, err := tw.OpenGroup(ctx)
				if err != nil {
					return
				}
				frame.Reset()
				frame.Write([]byte("frame"))
				if err := gw.WriteFrame(frame); err != nil {
					gw.CancelWrite(InternalGroupErrorCode)
					return
				}
				gw.Close()
			}
		}
	})

	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, ErrServerClosed) {
			t.Logf("server: %v", err)
		}
	}()
	defer func() {
		done := make(chan struct{})
		go func() { _ = server.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Log("server.Close timed out (#181)")
		}
	}()

	// Wait for the listener before launching the client (which dials once).
	probe := &Dialer{TLSConfig: &tls.Config{InsecureSkipVerify: true}}
	require.Eventually(t, func() bool {
		s, err := probe.Dial(ctx, "https://"+addr+"/broadcast", nil)
		if err != nil {
			return false
		}
		_ = s.CloseWithError(NoError, "probe")
		return true
	}, 15*time.Second, 50*time.Millisecond, "listener should accept a dial")

	var frames, bytes atomic.Int64
	var clientErr atomic.Value
	go func() {
		if err := runBroadcastClient(ctx, "https://"+addr+"/broadcast", &frames, &bytes); err != nil {
			clientErr.Store(err)
		}
	}()
	defer func() {
		if e, ok := clientErr.Load().(error); ok && e != nil {
			t.Logf("broadcast client returned error: %v", e)
		}
	}()

	// Real-network publish -> accept-announce -> subscribe -> frame flow is
	// slow under -race; give it a generous window.
	require.Eventually(t, func() bool { return frames.Load() > 0 }, 30*time.Second, 20*time.Millisecond,
		"client should receive at least one broadcast frame")
}

func TestServer_connContext_AppliesCustomAndInjectsServer(t *testing.T) {
	type customKey struct{}

	s := &Server{
		ConnContext: func(ctx context.Context, conn StreamConn) context.Context {
			return context.WithValue(ctx, customKey{}, "ok")
		},
	}
	s.init()

	ctx := s.connContext(context.Background(), &fakeStreamConn{})

	assert.Equal(t, "ok", ctx.Value(customKey{}))
	ctxServer, ok := ctx.Value(serverContextKey).(*connManager)
	assert.True(t, ok)
	assert.Equal(t, s.connManager, ctxServer)
}

func TestServer_connContext_PanicsOnNilCustomContext(t *testing.T) {
	s := &Server{
		ConnContext: func(ctx context.Context, conn StreamConn) context.Context {
			return nil
		},
	}

	assert.Panics(t, func() {
		_ = s.connContext(context.Background(), &fakeStreamConn{})
	})
}

func TestServer_ServeQUICListener_ShuttingDown(t *testing.T) {
	s := &Server{}
	s.inShutdown.Store(true)
	s.init()
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}

	err := s.ServeQUICListener(&fakeEarlyListener{})
	assert.Equal(t, ErrServerClosed, err)
}

func TestServer_ServeQUICConn_UnsupportedProtocol(t *testing.T) {
	s := &Server{}
	conn := &fakeStreamConn{}
	conn.tlsState = &tls.ConnectionState{NegotiatedProtocol: "unknown"}

	err := s.ServeQUICConn(conn)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported protocol")
}

func TestServer_ServeQUICConn_WebTransport(t *testing.T) {
	s := &Server{WebTransportServer: &fakeWebTransportServer{}}
	conn := &fakeStreamConn{}
	conn.tlsState = &tls.ConnectionState{NegotiatedProtocol: NextProtoH3}

	err := s.ServeQUICConn(conn)
	assert.NoError(t, err)
}

func TestServer_ServeQUICConn_NativeQUICValidSetupCallsHandler(t *testing.T) {
	called := false
	s := &Server{
		Handler: HandleFunc(func(sess *Session) {
			called = true
		}),
	}

	// The native-QUIC router reads the client's SETUP (carrying the Path) before
	// constructing the Session, so the connection must offer a Setup Stream.
	conn := newTestNativeQUICConn(t, withClientSetup("/live"))

	err := s.ServeQUICConn(conn)
	assert.NoError(t, err)
	assert.True(t, called)
}

func TestServer_ServeQUICConn_NativeQUICWithoutHandlerReturnsError(t *testing.T) {
	s := &Server{}
	conn := newTestNativeQUICConn(t)

	err := s.ServeQUICConn(conn)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no native QUIC handler configured")
}

func TestServer_ListenAndServe_RequiresTLSConfig(t *testing.T) {
	s := &Server{}
	err := s.ListenAndServe()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "configuration for TLS is required")
}

func TestServer_ListenAndServe_ConfiguresDefaultsBeforeListen(t *testing.T) {
	called := false
	var gotTLS *tls.Config
	var gotQUIC *quic.Config

	s := &Server{
		Addr:      "localhost:0",
		TLSConfig: &tls.Config{},
		ListenFunc: func(addr string, tlsConfig *tls.Config, quicConfig *quic.Config) (QUICListener, error) {
			called = true
			gotTLS = tlsConfig
			gotQUIC = quicConfig
			return nil, errors.New("listen failed")
		},
	}

	err := s.ListenAndServe()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to start QUIC listener")
	assert.True(t, called)
	assert.NotNil(t, gotTLS)
	assert.Equal(t, []string{NextProtoH3, NextProtoMOQ}, gotTLS.NextProtos)
	assert.NotNil(t, gotQUIC)
	assert.True(t, gotQUIC.EnableDatagrams)
	assert.True(t, gotQUIC.EnableStreamResetPartialDelivery)
	assert.True(t, gotQUIC.RequireStreamCreditRelease)
	// Ensure original server TLS config was not modified in place.
	assert.Len(t, s.TLSConfig.NextProtos, 0)
}

func TestServer_ListenAndServeTLS_ShuttingDown(t *testing.T) {
	s := &Server{}
	s.inShutdown.Store(true)
	s.init()
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}
	err := s.ListenAndServeTLS("cert.pem", "key.pem")
	assert.Equal(t, ErrServerClosed, err)
}

func TestServer_ListenAndServeTLS_InvalidKeyPair(t *testing.T) {
	s := &Server{Addr: "localhost:0"}
	err := s.ListenAndServeTLS("missing-cert.pem", "missing-key.pem")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load X509 key pair")
}

func TestServer_Close_ClosesListenersAndWTServer(t *testing.T) {
	wts := &fakeWebTransportServer{}
	s := &Server{WebTransportServer: wts}
	s.init()

	ln := &fakeEarlyListener{}
	s.listeners[ln] = struct{}{}

	err := s.Close()
	assert.NoError(t, err)
	assert.True(t, s.shuttingDown())
	assert.True(t, ln.closed)
	assert.Equal(t, 1, wts.CloseCalls(), "Server.Close must close the WebTransport server")
}

// TestServer_Close_ReturnsWithActiveSession is a regression test for #181:
// Server.Close() previously hung on <-connManager.Done() because the
// "terminate sessions" loop had an empty goroutine body (active connections
// were never closed) and peer-/force-closed sessions were never removed from
// the manager. With the fix, Close() closes active connections (so their
// sessions unblock and clean up) and returns promptly.
func TestServer_Close_ReturnsWithActiveSession(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := pc.LocalAddr().String()
	_ = pc.Close()

	server := &Server{
		Addr: addr,
		TLSConfig: &tls.Config{
			NextProtos:         []string{NextProtoH3, NextProtoMOQ},
			Certificates:       []tls.Certificate{generateTestCert(t)},
			InsecureSkipVerify: true,
		},
		Handler: HandleFunc(func(sess *Session) { <-sess.Context().Done() }),
	}

	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, ErrServerClosed) {
			t.Logf("server: %v", err)
		}
	}()

	// Dial and keep the client session open so the server has an ACTIVE session.
	client := &Dialer{TLSConfig: &tls.Config{InsecureSkipVerify: true}}
	var active *Session
	require.Eventually(t, func() bool {
		s, derr := client.Dial(context.Background(), "https://"+addr+"/moqt", nil)
		if derr != nil {
			return false
		}
		active = s
		return true
	}, 5*time.Second, 50*time.Millisecond, "listener should accept a dial")
	defer func() {
		if active != nil {
			_ = active.CloseWithError(NoError, "test done")
		}
	}()

	// Server.Close() must return promptly even with the active session.
	done := make(chan struct{})
	go func() {
		_ = server.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Server.Close() hung with an active connection (regression #181)")
	}
}

func TestServer_Shutdown_NoSessions(t *testing.T) {
	s := &Server{}
	s.init()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := s.Shutdown(ctx)
	assert.NoError(t, err)
	assert.True(t, s.shuttingDown())
}

func TestServer_addRemoveSession_ShutdownCompletesWhenLastSessionLeaves(t *testing.T) {
	s := &Server{}
	s.init()
	s.inShutdown.Store(true)
	s.init()
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}

	conn := &fakeStreamConn{}

	sess := newSession(conn, nil, nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
	t.Cleanup(func() { _ = sess.CloseWithError(NoError, "") })

	s.connManager.addConn(conn)
	done := s.connManager.Done()
	s.connManager.removeConn(conn)

	select {
	case <-done:
		// expected
	case <-time.After(100 * time.Millisecond):
		t.Fatal("doneChan should be closed when last session is removed during shutdown")
	}
}

func TestWebTransportHandler_upgradeWebTransport_WithoutServerContext(t *testing.T) {
	u := &WebTransportHandler{
		UpgradeFunc: func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
			conn := &fakeWebTransportSession{}
			return conn, nil
		},
	}
	r := &http.Request{TLS: &tls.ConnectionState{}}
	conn, err := u.upgradeWebTransport(&fakeHTTPResponseWriter{}, r)
	require.NoError(t, err)
	require.NotNil(t, conn)
}

func TestWebTransportHandler_upgradeWebTransport_PlainHTTPRejected(t *testing.T) {
	u := &WebTransportHandler{}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	r.TLS = nil
	r.RemoteAddr = "127.0.0.1:443"

	w := &fakeHTTPResponseWriter{}

	_, err := u.upgradeWebTransport(w, r)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "expected CONNECT request")
}

func TestWebTransportHandler_upgradeWebTransport_UsesCustomUpgradeFunc(t *testing.T) {
	s := &Server{}
	s.init()

	u := &WebTransportHandler{
		TrackMux: NewTrackMux(0),
		UpgradeFunc: func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
			conn := &fakeWebTransportSession{}
			conn.remoteAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 443}
			conn.localAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8443}
			return conn, nil
		},
	}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	r.TLS = &tls.ConnectionState{}

	w := &fakeHTTPResponseWriter{}

	conn, err := u.upgradeWebTransport(w, r)
	require.NoError(t, err)
	require.NotNil(t, conn)
}

func TestServer_handleNativeQUIC_NoHandlerConfigured(t *testing.T) {
	s := &Server{}
	conn := &fakeStreamConn{}
	err := s.handleNativeQUIC(conn)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no native QUIC handler configured")
	assert.Equal(t, []closeCall{{Code: transport.ConnErrorCode(InternalSessionErrorCode), Reason: "no handler"}}, conn.CloseCalls())
}

// TestServer_handleNativeQUIC_ClosesConnOnSetupFailure verifies a connection
// that never becomes a session is closed with PROTOCOL_VIOLATION: no Session
// owns it, so nothing else would close it.
func TestServer_handleNativeQUIC_ClosesConnOnSetupFailure(t *testing.T) {
	tests := map[string]struct {
		opts   []func(*fakeStreamConn)
		reason string
	}{
		"no setup stream": {reason: "setup failed"},
		"unrooted path":   {opts: []func(*fakeStreamConn){withClientSetup("live")}, reason: "invalid Path parameter"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := &Server{
				Handler: HandleFunc(func(*Session) { t.Fatal("handler must not be called") }),
			}
			conn := newTestNativeQUICConn(t, tt.opts...)

			require.Error(t, s.handleNativeQUIC(conn))

			assert.Equal(t, []closeCall{{Code: transport.ConnErrorCode(ProtocolViolationErrorCode), Reason: tt.reason}}, conn.CloseCalls())
		})
	}
}

func TestServer_handleNativeQUIC_CallsHandlerOnValidSetup(t *testing.T) {
	called := false
	s := &Server{
		Handler: HandleFunc(func(sess *Session) {
			called = true
		}),
	}

	conn := newTestNativeQUICConn(t, withClientSetup("/live"))

	err := s.handleNativeQUIC(conn)
	assert.NoError(t, err)
	assert.True(t, called)
}

// TestServer_handleNativeQUIC_HandlerSeesSetupPath verifies the end-to-end
// contract the Path parameter exists for: the path a client puts in its SETUP
// reaches the handler as Session.RequestURI. Nothing else asserts that the router's
// learned path survives into the Session.
func TestServer_handleNativeQUIC_HandlerSeesSetupPath(t *testing.T) {
	var got string
	s := &Server{
		Handler: HandleFunc(func(sess *Session) {
			got = sess.RequestURI()
		}),
	}

	conn := newTestNativeQUICConn(t, withClientSetup("/live/alice"))

	require.NoError(t, s.handleNativeQUIC(conn))
	assert.Equal(t, "/live/alice", got)
}

// TestServer_handleNativeQUIC_HandlerSeesSetupQuery verifies a query the client
// appended to its SETUP Path after "?" reaches the handler in
// Session.RequestURI, as received, the same form WebTransport reports.
func TestServer_handleNativeQUIC_HandlerSeesSetupQuery(t *testing.T) {
	for _, setupPath := range []string{"/live/alice?jwt=a.b.c&hub=east", "/?jwt=a.b.c"} {
		t.Run(setupPath, func(t *testing.T) {
			var got string
			s := &Server{
				Handler: HandleFunc(func(sess *Session) { got = sess.RequestURI() }),
			}
			conn := newTestNativeQUICConn(t, withClientSetup(setupPath))

			require.NoError(t, s.handleNativeQUIC(conn))

			assert.Equal(t, setupPath, got)
		})
	}
}

// TestServer_handleNativeQUIC_DefaultPath verifies moq-lite-06 §7.3.2: an
// omitted Path, an empty one, and one that is only a query all ask for the
// server's default path, "/".
func TestServer_handleNativeQUIC_DefaultPath(t *testing.T) {
	tests := map[string]struct {
		build func(*message.SetupMessage)
		want  string
	}{
		"omitted":    {build: func(*message.SetupMessage) {}, want: "/"},
		"empty":      {build: func(sm *message.SetupMessage) { sm.AddPath("") }, want: "/"},
		"query only": {build: func(sm *message.SetupMessage) { sm.AddPath("?jwt=a.b.c") }, want: "/?jwt=a.b.c"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var got string
			s := &Server{
				Handler: HandleFunc(func(sess *Session) { got = sess.RequestURI() }),
			}
			conn := newTestNativeQUICConn(t, withClientSetupMessage(tt.build))

			require.NoError(t, s.handleNativeQUIC(conn))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestListenAndServe_PackageLevel(t *testing.T) {
	err := ListenAndServe("", nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "configuration for TLS is required")
}

func TestStreamConnContext_Context(t *testing.T) {
	ctx := context.WithValue(context.Background(), serverContextKey, "test-value")
	inner := &fakeStreamConn{}
	w := &streamConnContext{StreamConn: inner, ctx: ctx}

	assert.Equal(t, ctx, w.Context())
	assert.Equal(t, "test-value", w.Context().Value(serverContextKey))
}

func TestStreamConnContext_QUICConn_NoProvider(t *testing.T) {
	inner := &fakeStreamConn{}
	w := &streamConnContext{StreamConn: inner, ctx: context.Background()}

	assert.Nil(t, w.QUICConn())
}

func TestWebTransportHandler_ServeHTTP_UpgradeSuccess(t *testing.T) {
	handlerCalled := false
	u := &WebTransportHandler{
		TrackMux: NewTrackMux(0),
		UpgradeFunc: func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
			sess := &fakeWebTransportSession{}
			sess.remoteAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 443}
			sess.localAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8443}
			return sess, nil
		},
		Handler: HandleFunc(func(sess *Session) {
			handlerCalled = true
		}),
	}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	r.TLS = &tls.ConnectionState{}
	w := &fakeHTTPResponseWriter{}

	u.ServeHTTP(w, r)
	assert.True(t, handlerCalled)
}

// TestWebTransportHandler_ServeHTTP_HandlerSeesRequestURI verifies the
// WebTransport half of Session.RequestURI: the handler observes the HTTP request's
// path, the same value a native-QUIC handler gets from the SETUP Path
// parameter, so a handler serving both bindings has one way to ask.
func TestWebTransportHandler_ServeHTTP_HandlerSeesRequestURI(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		want string
	}{
		{name: "Path", url: "https://example.com/live/alice", want: "/live/alice"},
		{name: "EmptyPathDefaultsToRoot", url: "https://example.com", want: "/"},
		{name: "Query", url: "https://example.com/live/alice?jwt=a.b.c", want: "/live/alice?jwt=a.b.c"},
		{name: "QueryOnRoot", url: "https://example.com?jwt=a.b.c", want: "/?jwt=a.b.c"},
		{name: "EscapedPathKeptEscaped", url: "https://example.com/live/alice%20smith?jwt=a.b.c", want: "/live/alice%20smith?jwt=a.b.c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			u := &WebTransportHandler{
				TrackMux: NewTrackMux(0),
				UpgradeFunc: func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
					sess := &fakeWebTransportSession{}
					sess.remoteAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 443}
					sess.localAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8443}
					return sess, nil
				},
				Handler: HandleFunc(func(sess *Session) {
					got = sess.RequestURI()
				}),
			}

			r, _ := http.NewRequest(http.MethodGet, tc.url, nil)
			r.TLS = &tls.ConnectionState{}

			u.ServeHTTP(&fakeHTTPResponseWriter{}, r)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWebTransportHandler_ServeHTTP_UpgradeSuccessWithConnManager(t *testing.T) {
	s := &Server{}
	s.init()

	handlerCalled := false
	u := &WebTransportHandler{
		TrackMux: NewTrackMux(0),
		UpgradeFunc: func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
			sess := &fakeWebTransportSession{}
			sess.remoteAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 443}
			sess.localAddrValue = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8443}
			return sess, nil
		},
		Handler: HandleFunc(func(sess *Session) {
			handlerCalled = true
		}),
	}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	ctx := context.WithValue(r.Context(), serverContextKey, s.connManager)
	r = r.WithContext(ctx)
	r.TLS = &tls.ConnectionState{}
	w := &fakeHTTPResponseWriter{}

	u.ServeHTTP(w, r)
	assert.True(t, handlerCalled)
}

func TestWebTransportHandler_ServeHTTP_UpgradeFailFallback(t *testing.T) {
	u := &WebTransportHandler{
		UpgradeFunc: func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
			return nil, errors.New("upgrade failed")
		},
		FallbackHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
	}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	w := &fakeHTTPResponseWriter{}

	u.ServeHTTP(w, r)
}

func TestWebTransportHandler_Fallback_WithHandler(t *testing.T) {
	called := false
	h := &WebTransportHandler{
		FallbackHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
		}),
	}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	w := &fakeHTTPResponseWriter{}

	h.fallback(w, r)
	assert.True(t, called)
}

func TestWebTransportHandler_Fallback_NoHandler(t *testing.T) {
	h := &WebTransportHandler{}

	r, _ := http.NewRequest(http.MethodGet, "https://example.com/moq", nil)
	w := &fakeHTTPResponseWriter{}

	h.fallback(w, r)
}

func TestServer_ServeQUICListener_AcceptsAndServesConn(t *testing.T) {
	served := make(chan StreamConn, 1)
	s := &Server{
		WebTransportServer: &fakeWebTransportServer{
			serveNotify: served,
		},
	}

	conn := &fakeStreamConn{}
	conn.tlsState = &tls.ConnectionState{NegotiatedProtocol: NextProtoH3}

	// Hand out the connection exactly once, then park: without the trailing
	// Block the repeated last entry would re-accept the same connection in a
	// tight loop, spawning an unbounded number of serve goroutines.
	ln := &fakeEarlyListener{
		accepts: []connResult{{Conn: conn}, {Block: true}},
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.ServeQUICListener(ln)
	}()

	// Wait for the connection to be served
	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for connection to be served")
	}

	// Shut down the server to stop the listener loop
	s.inShutdown.Store(true)
	s.init()
	if s.shutdownCancel != nil {
		s.shutdownCancel()
	}
	ln.Close()

	select {
	case err := <-errCh:
		assert.Equal(t, ErrServerClosed, err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ServeQUICListener to return")
	}
}

func TestServer_ServeQUICListener_AcceptError(t *testing.T) {
	s := &Server{}
	ln := &fakeEarlyListener{
		accepts: []connResult{{Err: errors.New("accept failed")}},
	}

	err := s.ServeQUICListener(ln)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to accept QUIC connection")
	require.NotNil(t, s.Counters)
	assert.Equal(t, int64(1), s.Counters.AcceptErrors.Load())
	assert.Equal(t, int64(0), s.Counters.QUICAccepts.Load())
}

func TestServer_Counters_AutoInitialized(t *testing.T) {
	s := &Server{}
	s.init()

	require.NotNil(t, s.Counters, "Server.init should allocate a default ServerCounters when none is set")
}

func TestServer_Counters_PreservesCallerSupplied(t *testing.T) {
	counters := &ServerCounters{}
	s := &Server{Counters: counters}
	s.init()

	assert.Same(t, counters, s.Counters, "Server.init must not overwrite a caller-supplied ServerCounters")
}

func TestServer_handleNativeQUIC_IncrementsNativeSessions(t *testing.T) {
	called := make(chan struct{})
	s := &Server{
		Handler: HandleFunc(func(sess *Session) {
			close(called)
		}),
	}
	s.init()

	conn := newTestNativeQUICConn(t, withClientSetup("/live"))
	err := s.ServeQUICConn(conn)
	assert.NoError(t, err)

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Handler to be called")
	}

	assert.Equal(t, int64(1), s.Counters.NativeSessions.Load())
}

func TestServer_ServeQUICConn_NilTLS(t *testing.T) {
	s := &Server{}
	conn := &fakeStreamConn{} // TLS returns nil by default

	err := s.ServeQUICConn(conn)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "does not have TLS information")
}

func TestServer_goAway_SendsGoawayMessage(t *testing.T) {
	stream := &fakeQUICStream{}

	connCtx, connCancel := context.WithCancel(context.Background())
	conn := &fakeStreamConn{
		openStreams: []biStreamResult{{Stream: stream}},
		parentCtx:   connCtx,
	}

	// Cancel the connection context to simulate connection close
	connCancel()

	s := &Server{NextSessionURI: "https://new-server.example.com"}
	err := s.goAway(context.Background(), conn)
	assert.NoError(t, err)
	assert.NotEmpty(t, stream.Written())
}

func TestServer_goAway_OpenStreamError(t *testing.T) {
	conn := &fakeStreamConn{
		openStreams: []biStreamResult{{Err: errors.New("stream error")}},
	}
	s := &Server{}

	err := s.goAway(context.Background(), conn)

	require.ErrorContains(t, err, "stream error")
	assert.Contains(t, conn.CloseCalls(), closeCall{
		Code:   transport.ConnErrorCode(GoAwayTimeoutErrorCode),
		Reason: GoAwayTimeoutErrorCode.String(),
	}, "a connection that cannot be told to go away is closed, not left open")
}

func TestServer_goAway_ContextCanceled(t *testing.T) {
	conn := &fakeStreamConn{
		openStreams: []biStreamResult{{Stream: &fakeQUICStream{}}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &Server{}

	_ = s.goAway(ctx, conn) // not actionable: whether GOAWAY went out first races the close

	assert.Contains(t, conn.CloseCalls(), closeCall{
		Code:   transport.ConnErrorCode(GoAwayTimeoutErrorCode),
		Reason: GoAwayTimeoutErrorCode.String(),
	})
}

func TestServer_Shutdown_ReturnsWhenCtxEnds(t *testing.T) {
	s := &Server{}
	s.init()
	// A connection whose session never leaves keeps the connection manager
	// open, as a stream handler that never returns does.
	conn := &fakeStreamConn{openStreams: []biStreamResult{{Stream: &fakeQUICStream{}}}}
	s.connManager.addConn(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- s.Shutdown(ctx) }()

	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown outlived its context (#513)")
	}
	assert.Contains(t, conn.CloseCalls(), closeCall{
		Code:   transport.ConnErrorCode(GoAwayTimeoutErrorCode),
		Reason: GoAwayTimeoutErrorCode.String(),
	}, "the connection still open is closed")
}

func TestServer_addListener_removeListener(t *testing.T) {
	s := &Server{}
	s.init()

	ln := &fakeEarlyListener{}
	s.addListener(ln)

	s.listenerMu.RLock()
	_, ok := s.listeners[ln]
	s.listenerMu.RUnlock()
	assert.True(t, ok)

	s.removeListener(ln)

	s.listenerMu.RLock()
	_, ok = s.listeners[ln]
	s.listenerMu.RUnlock()
	assert.False(t, ok)
}

func TestServer_removeListener_NotPresent(t *testing.T) {
	s := &Server{}
	s.init()

	ln := &fakeEarlyListener{}
	// Removing a listener that was never added should not panic
	s.removeListener(ln)
}

func TestServer_addListener_NilMap(t *testing.T) {
	s := &Server{}
	// Don't call init — listeners map is nil
	ln := &fakeEarlyListener{}
	s.addListener(ln)

	s.listenerMu.RLock()
	_, ok := s.listeners[ln]
	s.listenerMu.RUnlock()
	assert.True(t, ok)
}

func TestServer_ListenAndServeTLS_ConfiguresDefaults(t *testing.T) {
	called := false
	var gotTLS *tls.Config
	var gotQUIC *quic.Config

	s := &Server{
		Addr: "localhost:0",
		ListenFunc: func(addr string, tlsConfig *tls.Config, quicConfig *quic.Config) (QUICListener, error) {
			called = true
			gotTLS = tlsConfig
			gotQUIC = quicConfig
			return nil, errors.New("listen failed")
		},
	}

	// Use the example certs if available, otherwise use a temp cert
	certFile := "../examples/cert/localhost.crt"
	keyFile := "../examples/cert/localhost.key"

	err := s.ListenAndServeTLS(certFile, keyFile)
	if err != nil && !called {
		// Cert files may not exist; skip the rest of the test
		t.Skipf("skipping: cert files not available: %v", err)
	}

	assert.Error(t, err) // listen failed
	assert.True(t, called)
	assert.NotNil(t, gotTLS)
	assert.Equal(t, []string{NextProtoH3, NextProtoMOQ}, gotTLS.NextProtos)
	assert.NotNil(t, gotQUIC)
	assert.True(t, gotQUIC.EnableDatagrams)
	assert.True(t, gotQUIC.EnableStreamResetPartialDelivery)
	assert.True(t, gotQUIC.RequireStreamCreditRelease)
}

func TestNewWebTransportServer(t *testing.T) {
	mux := http.NewServeMux()
	wts := NewWebTransportServer(mux)
	assert.NotNil(t, wts)
}

func TestNewWebTransportServer_NilHandler(t *testing.T) {
	wts := NewWebTransportServer(nil)
	assert.NotNil(t, wts)
}

func TestNewWebTransportServer_DefaultConfig(t *testing.T) {
	wts := NewWebTransportServer(nil)
	wtsImpl, ok := wts.(*webtransportgo.Server)
	require.True(t, ok)
	require.NotNil(t, wtsImpl.Config)
	assert.Equal(t, int64(DefaultWebTransportMaxStreams), wtsImpl.Config.MaxIncomingStreams)
	assert.Equal(t, int64(DefaultWebTransportMaxUniStreams), wtsImpl.Config.MaxIncomingUniStreams)
	assert.Equal(t, int64(DefaultWebTransportMaxData), wtsImpl.Config.MaxIncomingData)
}

func TestNewWebTransportServerWithConfig(t *testing.T) {
	customCfg := &WebTransportConfig{
		MaxIncomingStreams:    50,
		MaxIncomingUniStreams: 200,
		MaxIncomingData:       5 * 1024 * 1024,
	}
	wts := NewWebTransportServerWithConfig(nil, customCfg)
	wtsImpl, ok := wts.(*webtransportgo.Server)
	require.True(t, ok)
	require.NotNil(t, wtsImpl.Config)
	assert.Equal(t, int64(50), wtsImpl.Config.MaxIncomingStreams)
	assert.Equal(t, int64(200), wtsImpl.Config.MaxIncomingUniStreams)
	assert.Equal(t, int64(5*1024*1024), wtsImpl.Config.MaxIncomingData)
}

func TestServer_Init_ResolvesWebTransportConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		s := &Server{}
		s.init()
		wtsImpl, ok := s.WebTransportServer.(*webtransportgo.Server)
		require.True(t, ok)
		require.NotNil(t, wtsImpl.Config)
		assert.Equal(t, int64(DefaultWebTransportMaxStreams), wtsImpl.Config.MaxIncomingStreams)
		assert.Equal(t, int64(DefaultWebTransportMaxUniStreams), wtsImpl.Config.MaxIncomingUniStreams)
	})

	t.Run("inherits from QUICConfig", func(t *testing.T) {
		s := &Server{
			QUICConfig: &quic.Config{
				MaxIncomingStreams:    42,
				MaxIncomingUniStreams: 84,
			},
		}
		s.init()
		wtsImpl, ok := s.WebTransportServer.(*webtransportgo.Server)
		require.True(t, ok)
		require.NotNil(t, wtsImpl.Config)
		assert.Equal(t, int64(42), wtsImpl.Config.MaxIncomingStreams)
		assert.Equal(t, int64(84), wtsImpl.Config.MaxIncomingUniStreams)
	})

	t.Run("WebTransportConfig overrides QUICConfig", func(t *testing.T) {
		s := &Server{
			QUICConfig: &quic.Config{
				MaxIncomingStreams:    42,
				MaxIncomingUniStreams: 84,
			},
			WebTransportConfig: &WebTransportConfig{
				MaxIncomingStreams: 123,
			},
		}
		s.init()
		wtsImpl, ok := s.WebTransportServer.(*webtransportgo.Server)
		require.True(t, ok)
		require.NotNil(t, wtsImpl.Config)
		assert.Equal(t, int64(123), wtsImpl.Config.MaxIncomingStreams)
		assert.Equal(t, int64(84), wtsImpl.Config.MaxIncomingUniStreams)
	})
}

func TestWebTransportHandler_ServeHTTP_ProtocolMismatchFallsBack(t *testing.T) {
	var fallbackCalled bool
	h := &WebTransportHandler{
		Handler: HandleFunc(func(sess *Session) {}),
		FallbackHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackCalled = true
			w.WriteHeader(http.StatusBadRequest)
		}),
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest("CONNECT", "https://example.com/moq", nil)
	r.Header.Set("WT-Available-Protocols", `"moq-lite-04"`)

	h.ServeHTTP(w, r)
	assert.True(t, fallbackCalled, "unmatched application protocol should trigger fallback")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
