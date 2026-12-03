package moqt

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/moqt/internal/quicgo"
	"github.com/qumo-dev/gomoqt/moqt/internal/webtransportgo"
	"github.com/qumo-dev/gomoqt/transport"
)

// ServerCounters holds per-stage accept counters for diagnosing connection
// pipeline bottlenecks (e.g. P>=3 scaling investigations). Each field is an
// atomic counter incremented at the corresponding stage of the accept path.
// A nil *ServerCounters is safe to use (increments are no-ops).
type ServerCounters struct {
	// QUICAccepts counts successful ln.Accept calls (QUIC handshake complete).
	QUICAccepts atomic.Int64
	// NativeSessions counts MoQ sessions created via handleNativeQUIC.
	NativeSessions atomic.Int64
	// BiStreamAccepts counts bidirectional streams accepted by handleBiStreams.
	BiStreamAccepts atomic.Int64
	// SubscribesReceived counts SUBSCRIBE messages decoded.
	SubscribesReceived atomic.Int64
	// SubscribesServed counts mux.serveTrack invocations.
	SubscribesServed atomic.Int64
	// AcceptErrors counts ln.Accept errors.
	AcceptErrors atomic.Int64
	// SubscribeErrors counts SUBSCRIBE decode failures.
	SubscribeErrors atomic.Int64
}

// ListenAndServe starts a new Server bound to the specified address and TLS
// configuration. It is a convenience helper that constructs a Server with the
// provided settings and calls its ListenAndServe method.
func ListenAndServe(addr string, tlsConfig *tls.Config) error {
	server := &Server{
		Addr:      addr,
		TLSConfig: tlsConfig,
	}
	return server.ListenAndServe()
}

const (
	// DefaultWebTransportMaxStreams is the default maximum number of concurrent
	// bidirectional streams the peer may open in a WebTransport session.
	DefaultWebTransportMaxStreams = 100
	// DefaultWebTransportMaxUniStreams is the default maximum number of concurrent
	// unidirectional streams the peer may open in a WebTransport session.
	// Providing a non-zero initial stream limit is required for browsers such as
	// Safari (WebKit), which treat absence of this setting as a stream limit of zero.
	DefaultWebTransportMaxUniStreams = 100
	// DefaultWebTransportMaxData is the default initial data limit (10MB) for WebTransport streams.
	DefaultWebTransportMaxData = 10 * 1024 * 1024
)

// WebTransportConfig contains configuration parameters for WebTransport sessions.
type WebTransportConfig struct {
	// MaxIncomingStreams is the maximum number of concurrent bidirectional streams
	// that the peer is allowed to open in a WebTransport session.
	// If zero, the value from Server.QUICConfig.MaxIncomingStreams is used if positive,
	// otherwise DefaultWebTransportMaxStreams (100) is used.
	MaxIncomingStreams int64

	// MaxIncomingUniStreams is the maximum number of concurrent unidirectional streams
	// that the peer is allowed to open in a WebTransport session.
	// If zero, the value from Server.QUICConfig.MaxIncomingUniStreams is used if positive,
	// otherwise DefaultWebTransportMaxUniStreams (100) is used.
	MaxIncomingUniStreams int64

	// MaxIncomingData is the initial maximum number of bytes that the peer is allowed
	// to send in WebTransport streams.
	// If zero, DefaultWebTransportMaxData (10MB) is used.
	MaxIncomingData int64
}

// webTransportQUICConfig returns the QUIC configuration an endpoint that
// carries WebTransport runs on: a copy of c, or an empty one for nil, with
// datagrams, stream reset with partial delivery, and stream credit release on.
// WebTransport needs all three, so a caller's configuration need not set them,
// and it is left as it was.
func webTransportQUICConfig(c *quic.Config) *quic.Config {
	if c == nil {
		c = &quic.Config{}
	} else {
		c = c.Clone()
	}
	c.EnableDatagrams = true
	c.EnableStreamResetPartialDelivery = true
	c.RequireStreamCreditRelease = true
	return c
}

// checkKeepAlive refuses a negative KeepAlivePeriod. Zero is the way to send
// no keep-alives, on every transport; a negative period has no meaning, and
// quic-go, given one, pings after every probe timeout.
func checkKeepAlive(c *quic.Config) error {
	if c != nil && c.KeepAlivePeriod < 0 {
		return fmt.Errorf("moqt: QUICConfig.KeepAlivePeriod is %s: use zero for no keep-alives", c.KeepAlivePeriod)
	}
	return nil
}

func resolveWebTransportConfig(wtCfg *WebTransportConfig, quicCfg *quic.Config) *webtransportgo.Config {
	out := &webtransportgo.Config{
		MaxIncomingStreams:    DefaultWebTransportMaxStreams,
		MaxIncomingUniStreams: DefaultWebTransportMaxUniStreams,
		MaxIncomingData:       DefaultWebTransportMaxData,
	}

	if quicCfg != nil {
		if quicCfg.MaxIncomingStreams > 0 {
			out.MaxIncomingStreams = quicCfg.MaxIncomingStreams
		}
		if quicCfg.MaxIncomingUniStreams > 0 {
			out.MaxIncomingUniStreams = quicCfg.MaxIncomingUniStreams
		}
	}

	if wtCfg != nil {
		if wtCfg.MaxIncomingStreams != 0 {
			out.MaxIncomingStreams = wtCfg.MaxIncomingStreams
		}
		if wtCfg.MaxIncomingUniStreams != 0 {
			out.MaxIncomingUniStreams = wtCfg.MaxIncomingUniStreams
		}
		if wtCfg.MaxIncomingData != 0 {
			out.MaxIncomingData = wtCfg.MaxIncomingData
		}
	}

	return out
}

type WebTransportServer interface {
	ServeQUICConn(conn StreamConn) error
	Close() error
}

// NewWebTransportServer creates a new WebTransportServer instance utilizing the optional HTTP handler
// and default WebTransport stream limits.
// By default, if the handler is nil, http.DefaultServeMux is used.
func NewWebTransportServer(handler http.Handler) WebTransportServer {
	return NewWebTransportServerWithConfig(handler, nil)
}

// NewWebTransportServerWithConfig creates a new WebTransportServer instance utilizing the optional HTTP handler
// and specified WebTransport configuration. If config is nil, default WebTransport stream limits are used.
func NewWebTransportServerWithConfig(handler http.Handler, config *WebTransportConfig) WebTransportServer {
	wtConfig := resolveWebTransportConfig(config, nil)
	return &webtransportgo.Server{
		Handler: handler,
		Config:  wtConfig,
	}
}

// Server is a MOQ server that accepts both WebTransport and native QUIC
// connections. It handles session setup, track announcements, and subscriptions
// according to the MOQ Lite specification.
//
// The server maintains active sessions and listeners and provides graceful
// shutdown capabilities.
type Server struct {
	// Counters tracks per-stage accept pipeline counters. Nil is safe.
	Counters *ServerCounters

	// Address to listen on, in the form "host:port".
	Addr string

	// TLS configuration
	TLSConfig *tls.Config

	// QUIC configuration
	QUICConfig *quic.Config

	// WebTransport configuration.
	// If nil, stream limits are derived from QUICConfig and built-in defaults.
	WebTransportConfig *WebTransportConfig

	// MoQ configuration
	Config *Config

	// ListenFunc is a function that creates a new QUIC listener
	// If nil, the server will use quic.ListenAddrEarly from the quic-go library.
	ListenFunc func(addr string, tlsConfig *tls.Config, quicConfig *quic.Config) (QUICListener, error)

	// WebTransport server for handling WebTransport sessions.
	// If nil, the server will use a default implementation.
	WebTransportServer WebTransportServer

	// TrackMux is used for routing announcements and track subscriptions.
	// If nil, the server should use a global default mux or initialize a new one.
	TrackMux *TrackMux

	// Handler serves accepted sessions for both native QUIC (NextProtoMOQ) and
	// the default WebTransport path. If nil, sessions are not handled (native
	// QUIC connections are rejected; WebTransport requests fall back).
	//
	// The default WebTransport handler captures Handler when the Server is
	// initialized (init runs once, on the first Serve* call), so Handler must
	// be set before the server starts serving to take effect for WebTransport.
	// The native-QUIC path reads Handler live at connection time.
	Handler Handler

	// FetchHandler serves incoming FETCH requests on native QUIC sessions.
	// If nil, FETCH requests are rejected with an internal stream error.
	FetchHandler FetchHandler

	// CheckRedirect decides which redirects Session.Subscribe follows on the
	// sessions this server accepts; see CheckRedirectFunc. If nil, it follows
	// two in a row.
	CheckRedirect CheckRedirectFunc

	// AuthHandler, when set, verifies the tokens peers present on Auth
	// Streams and the credential their connections carry, and makes each
	// session enforce the union of what they grant. If nil, sessions refuse
	// tokens with NOT_SUPPORTED and enforce nothing.
	AuthHandler AuthHandler

	// Logger for server events and errors. Optional; if nil, logging is disabled.
	Logger *slog.Logger

	// NextSessionURI is the URI sent to clients during Shutdown, allowing them
	// to reconnect to a different server. If empty, no redirect URI is provided.
	NextSessionURI string

	ConnContext func(ctx context.Context, conn StreamConn) context.Context

	listenerMu    sync.RWMutex
	listeners     map[QUICListener]struct{}
	listenerGroup sync.WaitGroup

	// connManager is nil once Close or Shutdown has taken it. Guarded by
	// connManagerMu: a handler may read it while the server shuts down.
	connManagerMu sync.Mutex
	connManager   *connManager

	initOnce sync.Once

	inShutdown atomic.Bool

	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc
}

func (s *Server) init() {
	s.initOnce.Do(func() {
		if s.Counters == nil {
			s.Counters = new(ServerCounters)
		}
		s.shutdownCtx, s.shutdownCancel = context.WithCancel(context.Background())
		s.listeners = make(map[QUICListener]struct{})
		s.connManager = newConnManager()
		if s.WebTransportServer == nil {
			// Wire a WebTransportHandler built from the Server's fields so that,
			// out of the box, incoming WebTransport requests upgrade to MOQ
			// sessions and dispatch to s.Handler. Passing nil here previously
			// fell back to http.DefaultServeMux (via webtransportgo.Server),
			// which serves no MOQ route, so every WebTransport request 404'd.
			wtConfig := resolveWebTransportConfig(s.WebTransportConfig, s.QUICConfig)
			s.WebTransportServer = &webtransportgo.Server{
				Handler: s.defaultWebTransportHandler(),
				Config:  wtConfig,
			}
		}
	})
}

// defaultWebTransportHandler builds the http.Handler used by the default
// WebTransportServer to upgrade incoming WebTransport requests to MOQ sessions.
// It is wired with the Server's Config, TrackMux, Handler, FetchHandler, and
// Logger. If Handler is nil, the returned handler falls back for every request
// (no session is created), matching the native-QUIC "no handler configured"
// behavior.
//
// The Server's fields are snapshotted here at init time (init runs once, on the
// first Serve* call), unlike the native-QUIC path which reads Handler live.
// Set Handler (and the other fields) before the server starts serving.
func (s *Server) defaultWebTransportHandler() http.Handler {
	return &WebTransportHandler{
		Config:        s.Config,
		TrackMux:      s.TrackMux,
		Handler:       s.Handler,
		FetchHandler:  s.FetchHandler,
		AuthHandler:   s.AuthHandler,
		CheckRedirect: s.CheckRedirect,
		Logger:        s.Logger,
	}
}

type serverContextKeyType struct{}

var serverContextKey = serverContextKeyType{}

// connLifetimeKey holds a WebTransport connection's own context (the one
// Server.ConnContext returned) in the contexts derived from it, so that
// WebTransportHandler can end a session with the connection rather than with
// its upgrade request (see sessionSetup.lifetime).
type connLifetimeKey struct{}

// ServeQUICListener accepts connections on the provided QUIC listener and handles them using the Server's configuration.
// This runs until the listener is closed or the server shuts down.
func (s *Server) ServeQUICListener(ln QUICListener) error {
	if s.shuttingDown() {
		return ErrServerClosed
	}

	s.init()

	s.addListener(ln)
	defer s.removeListener(ln)

	// Create context for listener's Accept operation
	// This context will be canceled when the server is shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Watch for shutdown and cancel context when shutting down
	go func() {
		select {
		case <-s.shutdownCtx.Done():
		case <-ctx.Done(): // cancel if accept loop exits
		}
		cancel()
	}()

	for {
		// Listen for new QUIC connections
		conn, err := ln.Accept(ctx)
		if err != nil {
			// Check if this is due to shutdown
			if s.shuttingDown() {
				return ErrServerClosed
			}
			// Check if context was cancelled
			if errors.Is(err, context.Canceled) {
				return ErrServerClosed
			}
			if s.Counters != nil {
				s.Counters.AcceptErrors.Add(1)
			}
			return fmt.Errorf("failed to accept QUIC connection: %w", err)
		}

		if s.Counters != nil {
			s.Counters.QUICAccepts.Add(1)
		}

		// Handle connection in a goroutine
		go func(conn StreamConn) {
			_ = s.ServeQUICConn(conn)
		}(conn)
	}
}

// ServeQUICConn serves a single QUIC connection.
// It detects whether the connection uses WebTransport or the native MOQ ALPN and dispatches to the appropriate handling logic for the session.
func (s *Server) ServeQUICConn(conn StreamConn) error {
	if s.shuttingDown() {
		return ErrServerClosed
	}

	s.init()

	tlsInfo := conn.TLS()
	if tlsInfo == nil {
		return fmt.Errorf("connection does not have TLS information; cannot determine protocol")
	}
	switch protocol := tlsInfo.NegotiatedProtocol; protocol {
	case NextProtoH3:
		ctx := s.connContext(conn.Context(), conn)
		ctx = context.WithValue(ctx, connLifetimeKey{}, ctx)
		wrapped := &streamConnContext{StreamConn: conn, ctx: ctx}
		return s.WebTransportServer.ServeQUICConn(wrapped)
	case NextProtoMOQ:
		return s.handleNativeQUIC(conn)
	default:
		return fmt.Errorf("unsupported protocol: %s", protocol)
	}
}

// currentConnManager returns the manager that tracks the server's sessions,
// or nil once the server has shut down.
func (s *Server) currentConnManager() *connManager {
	s.connManagerMu.Lock()
	defer s.connManagerMu.Unlock()
	return s.connManager
}

// takeConnManager hands the manager to Close or Shutdown: sessions that
// start afterwards find none.
func (s *Server) takeConnManager() *connManager {
	s.connManagerMu.Lock()
	defer s.connManagerMu.Unlock()
	m := s.connManager
	s.connManager = nil
	return m
}

func (s *Server) connContext(ctx context.Context, conn StreamConn) context.Context {
	ctx = context.WithValue(ctx, serverContextKey, s.currentConnManager())

	if s.ConnContext != nil {
		custom := s.ConnContext(ctx, conn)
		if custom == nil {
			panic("ConnContext returned nil")
		}
		return custom
	}
	return ctx
}

// streamConnContext wraps a StreamConn to override its Context.
// It also delegates QUICConn() to the inner connection so that
// webtransportgo.Server can extract the raw *quic.Conn.
type streamConnContext struct {
	StreamConn
	ctx context.Context
}

func (w *streamConnContext) Context() context.Context {
	return w.ctx
}

func (w *streamConnContext) QUICConn() *quic.Conn {
	type quicConnProvider interface {
		QUICConn() *quic.Conn
	}
	if p, ok := w.StreamConn.(quicConnProvider); ok {
		return p.QUICConn()
	}
	return nil
}

type WebTransportHandler struct {
	Config   *Config
	TrackMux *TrackMux

	// CheckOrigin validates the Origin of an upgrade request. Browsers apply
	// no CORS to WebTransport, so it is what decides which web pages may open
	// sessions: a func that accepts every Origin lets any site do so from its
	// visitors' browsers.
	//
	// If nil, a request with no Origin, as a non-browser client sends, is
	// accepted, and one with an Origin only when the Origin's host, with its
	// port as written, equals the request's Host, ignoring case. A page served
	// from another origin than the server, such as an app on one host and its
	// relay on another, therefore needs CheckOrigin set. With Server, set it on
	// a WebTransportHandler passed through Server.WebTransportServer
	// (NewWebTransportServer). It is not called when UpgradeFunc is set.
	CheckOrigin func(r *http.Request) bool

	// ApplicationProtocols lists ALPN tokens supported for WebTransport upgrades.
	// If empty, MOQ's default protocol (NextProtoMOQ) is used.
	ApplicationProtocols []string

	// ReorderingTimeout sets the maximum wait time for out-of-order packets in WebTransport streams.
	// Zero means default behavior for the underlying transport stack.
	ReorderingTimeout time.Duration

	// Handler handles the accepted WebTransport session after successful handshake.
	Handler Handler

	// FetchHandler handles incoming fetch requests on WebTransport sessions. Optional; when nil, fetch requests are not handled.
	FetchHandler FetchHandler

	// CheckRedirect decides which redirects Session.Subscribe follows on the
	// sessions this handler accepts (see Server.CheckRedirect). Optional.
	CheckRedirect CheckRedirectFunc

	// AuthHandler verifies the tokens of WebTransport sessions (see
	// Server.AuthHandler). Optional.
	AuthHandler AuthHandler

	// UpgradeFunc performs a custom upgrade from HTTP request to QUIC StreamConn.
	// If nil, the default WebTransport upgrader is used.
	UpgradeFunc func(w http.ResponseWriter, r *http.Request) (WebTransportSession, error)

	// FallbackHandler handles non-WebTransport requests (e.g., plain HTTP on the same endpoint).
	// Optional; when nil, behavior is determined by the server’s default request handling.
	FallbackHandler http.Handler

	// Logger for WebTransport events and errors. Optional; if nil, logging is disabled.
	Logger *slog.Logger
}

func (u *WebTransportHandler) upgradeWebTransport(w http.ResponseWriter, r *http.Request) (WebTransportSession, error) {
	if u.UpgradeFunc != nil {
		return u.UpgradeFunc(w, r)
	}
	protocols := u.ApplicationProtocols
	if len(protocols) == 0 {
		protocols = []string{NextProtoMOQ}
	}
	// Fallback to default upgrader if custom upgrader is not set
	defaultUpgrader := webtransportgo.Upgrader{
		CheckOrigin:          u.CheckOrigin,
		ApplicationProtocols: protocols,
		ReorderingTimeout:    u.ReorderingTimeout,
	}
	return defaultUpgrader.Upgrade(w, r)
}

// requestPath returns the WebTransport request's path and query as received
// (r.URL.RequestURI), rooted at "/" like a native-QUIC SETUP Path.
func requestPath(r *http.Request) string {
	if r.URL == nil {
		return "/"
	}
	return r.URL.RequestURI()
}

// ServeHTTP upgrades an incoming HTTP request to a WebTransport session and
// dispatches it to the configured handler. If the upgrade fails, it falls back
// to FallbackHandler or returns a 400 response.
func (u *WebTransportHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if u.Handler == nil {
		// No MOQ handler configured; do not upgrade a session we cannot serve.
		u.fallback(w, r)
		return
	}

	conn, err := u.upgradeWebTransport(w, r)
	if err != nil {
		u.fallback(w, r)
		return
	}

	// When WebTransportHandler is used standalone (not via Server),
	// the context does not contain a connManager.
	var manager *connManager
	if v := r.Context().Value(serverContextKey); v != nil {
		manager = v.(*connManager)
	}

	// WebTransport resolves the request path in the HTTP handshake, so hand it
	// to the Session (which exposes it as Session.RequestURI, the same way the
	// native-QUIC router does with the path from SETUP). A WebTransport
	// endpoint must not send a SETUP Path parameter, so sendPath stays false.
	// The session takes its values from the upgrade request, which carries
	// what Server.ConnContext stored. It ends with the transport, which
	// carries the close reason, or with the connection's own context, so
	// that an application cancelling ConnContext's context ends it. Used
	// without a Server, there is no such context, and the transport alone
	// ends it.
	lifetime, ok := r.Context().Value(connLifetimeKey{}).(context.Context)
	if !ok {
		lifetime = context.Background()
	}
	sess := newSession(conn, u.TrackMux, manager, u.Config, u.FetchHandler, u.AuthHandler, nil, u.Logger,
		sessionSetup{path: requestPath(r), server: true, checkRedirect: u.CheckRedirect, ctx: r.Context(), lifetime: lifetime}, nil)
	// Ensure the session is cleaned up (conn removed from the manager) when
	// the Handler returns, even if it did not call CloseWithError itself (e.g.
	// the peer closed the connection). Idempotent.
	defer sess.CloseWithError(NoError, "session ended")

	u.Handler.ServeMOQ(sess)
}

func (h *WebTransportHandler) fallback(w http.ResponseWriter, r *http.Request) {
	if h.FallbackHandler != nil {
		h.FallbackHandler.ServeHTTP(w, r)
	} else {
		http.Error(w, "fallback handler not configured", http.StatusBadRequest)
	}
}

type Handler interface {
	ServeMOQ(sess *Session)
}

type HandleFunc func(sess *Session)

func (f HandleFunc) ServeMOQ(sess *Session) {
	f(sess)
}

// handleNativeQUIC serves a native-QUIC connection. A connection it cannot
// turn into a session is closed with an error code before it returns: no
// Session owns it yet, so nothing else would close it, and the client would
// otherwise hold it open without ever learning why.
func (s *Server) handleNativeQUIC(conn StreamConn) error {
	if s.Handler == nil {
		_ = conn.CloseWithError(transport.ConnErrorCode(InternalSessionErrorCode), "no handler") // not actionable: the connection is being refused
		return fmt.Errorf("no native QUIC handler configured")
	}

	// Router: native QUIC has no handshake-time request URI, so the request
	// path arrives inside the client's SETUP message. Read it here, above
	// Session — the same place WebTransport resolves r.URL.RequestURI() — so Session
	// itself stays path/role-agnostic.
	sm, err := readClientSetup(conn, s.Config.setupTimeout())
	if err != nil {
		_ = conn.CloseWithError(transport.ConnErrorCode(ProtocolViolationErrorCode), "setup failed") // not actionable: the connection is being refused
		return fmt.Errorf("native QUIC setup: %w", err)
	}
	// The Path parameter carries the query too, after "?", when the client
	// dialed one (see Dialer.Dial); RequestURI reports it as received.
	path, ok := setupRequestURI(sm)
	if !ok {
		_ = conn.CloseWithError(transport.ConnErrorCode(ProtocolViolationErrorCode), "invalid Path parameter") // not actionable: the connection is being refused
		return fmt.Errorf("native QUIC setup: invalid Path parameter")
	}

	// Hand the Session the learned path (exposed as Session.RequestURI, mirroring
	// WebTransport's r.URL.RequestURI()) along with the decoded SETUP, so it seeds
	// peer-probe state without re-reading the consumed stream.
	sess := newSession(conn, s.TrackMux, s.currentConnManager(), s.Config, s.FetchHandler, s.AuthHandler, nil, s.Logger,
		sessionSetup{path: path, server: true, checkRedirect: s.CheckRedirect, peerSetup: &sm, ctx: s.connContext(conn.Context(), conn)}, s.Counters)
	if s.Counters != nil {
		s.Counters.NativeSessions.Add(1)
	}
	// Clean up the session when the Handler returns (idempotent if the
	// Handler already closed it), so the conn is removed from the manager.
	defer sess.CloseWithError(NoError, "session ended")
	s.Handler.ServeMOQ(sess)
	return nil
}

// setupRequestURI returns the request URI a native-QUIC client's SETUP Path
// parameter names (moq-lite-06 §7.3.2): the path-abempty component of the URI,
// then "?" and the query when there is one. An omitted or empty value asks for
// the server's default path, "/", as does a value that is only a query
// ("?jwt=x" is "/?jwt=x"). Anything else not rooted at "/" is invalid, which
// is a protocol violation.
func setupRequestURI(sm message.SetupMessage) (string, bool) {
	path, _ := sm.Path()
	switch {
	case path == "":
		return "/", true
	case path[0] == '?':
		return "/" + path, true
	case path[0] == '/':
		return path, true
	default:
		return "", false
	}
}

// readClientSetup reads the client's mandatory Setup Stream (the first uni
// stream on a native-QUIC connection) and returns the decoded SETUP message.
// It must run before the Session is constructed so Session's handleUniStreams
// deterministically sees only post-setup streams.
func readClientSetup(conn StreamConn, timeout time.Duration) (message.SetupMessage, error) {
	ctx, cancel := context.WithTimeout(conn.Context(), timeout)
	defer cancel()

	stream, err := conn.AcceptUniStream(ctx)
	if err != nil {
		return message.SetupMessage{}, fmt.Errorf("accept setup stream: %w", err)
	}

	var st message.StreamType
	if err := st.Decode(stream); err != nil {
		return message.SetupMessage{}, fmt.Errorf("decode setup stream type: %w", err)
	}
	if st != message.StreamTypeSetup {
		return message.SetupMessage{}, fmt.Errorf("expected setup stream, got stream type %d", st)
	}

	var sm message.SetupMessage
	if err := sm.Decode(stream); err != nil {
		return message.SetupMessage{}, fmt.Errorf("decode SETUP message: %w", err)
	}
	return sm, nil
}

// ListenAndServe starts the server by listening on the server's Address and serving QUIC connections.
// TLS configuration must be provided on the Server for ListenAndServe to function properly.
func (s *Server) ListenAndServe() error {
	s.init()

	// Configure TLS for QUIC
	if s.TLSConfig == nil {
		return fmt.Errorf("configuration for TLS is required for QUIC")
	}

	// Clone the TLS config to avoid modifying the original
	tlsConfig := s.TLSConfig.Clone()

	// Make sure we have NextProtos set for ALPN negotiation
	if len(tlsConfig.NextProtos) == 0 {
		tlsConfig.NextProtos = []string{NextProtoH3, NextProtoMOQ}
	}

	if err := checkKeepAlive(s.QUICConfig); err != nil {
		return err
	}
	quicConf := webTransportQUICConfig(s.QUICConfig)

	listenFunc := s.ListenFunc
	if listenFunc == nil {
		listenFunc = quicgo.ListenAddrEarly
	}
	ln, err := listenFunc(s.Addr, tlsConfig, quicConf)
	if err != nil {
		return fmt.Errorf("failed to start QUIC listener at %s: %w", s.Addr, err)
	}

	return s.ServeQUICListener(ln)
}

// ListenAndServeTLS starts the listener over QUIC/TLS using the provided
// certificate files. It wraps ListenAndServe by creating a TLS config from
// the provided cert/key files.
func (s *Server) ListenAndServeTLS(certFile, keyFile string) error {
	if s.shuttingDown() {
		return ErrServerClosed
	}
	s.init()

	var err error
	// Generate TLS configuration
	certs := make([]tls.Certificate, 1)
	certs[0], err = tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("failed to load X509 key pair (cert=%s, key=%s): %w", certFile, keyFile, err)
	}

	// Create TLS config with certificates
	tlsConfig := &tls.Config{
		Certificates: certs,
		NextProtos:   []string{NextProtoH3, NextProtoMOQ},
	}

	if err := checkKeepAlive(s.QUICConfig); err != nil {
		return err
	}
	quicConf := webTransportQUICConfig(s.QUICConfig)

	listenFunc := s.ListenFunc
	if listenFunc == nil {
		listenFunc = quicgo.ListenAddrEarly
	}

	ln, err := listenFunc(s.Addr, tlsConfig.Clone(), quicConf)
	if err != nil {
		return err
	}

	return s.ServeQUICListener(ln)
}

// Close gracefully shuts down the server by closing all listeners and
// sessions, waiting until all sessions have been terminated.
func (s *Server) Close() error {
	if s.shuttingDown() {
		return ErrServerClosed
	}

	// Ensure that the server is initialized
	s.init()

	// Set the shutdown flag
	s.inShutdown.Store(true)
	s.shutdownCancel()

	// Close all listeners first to stop accepting new connections
	s.listenerMu.Lock()
	for ln := range s.listeners {
		ln.Close()
	}
	s.listenerMu.Unlock()

	connectionManager := s.takeConnManager()

	// Terminate all active connections so their sessions unblock and run their
	// cleanup (ServeHTTP/handleNativeQUIC defer CloseWithError -> removeConn),
	// draining the connManager. Previously this goroutine body was empty, so
	// active connections were never closed and <-Done() hung forever (#181).
	for _, conn := range connectionManager.drain() {
		go func(conn StreamConn) {
			_ = conn.CloseWithError(transport.ConnErrorCode(NoError), "server shutdown")
		}(conn)
	}

	// Wait for all sessions to close
	<-connectionManager.Done()

	// Close WebTransport server (guard against panics from underlying implementations)
	if s.WebTransportServer != nil {
		done := make(chan struct{})
		go func() {
			defer func() { recover() }()
			_ = s.WebTransportServer.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
			// timed out waiting for Close; proceed
		}
	}

	// Wait for listener goroutines to exit so removeListener can call Done().
	s.listenerGroup.Wait()

	// Clear listeners map
	s.listenerMu.Lock()
	s.listeners = nil
	s.listenerMu.Unlock()

	return nil
}

// Shutdown gracefully shuts down the server.
// It stops accepting new connections, asks active connections to go away,
// and waits for all tracked connections to close.
//
// If ctx ends first, the connections still open are closed with
// GoAwayTimeoutErrorCode and Shutdown returns ctx's error once the listeners
// are closed, as http.Server.Shutdown does, without waiting further for
// sessions whose handlers have not returned.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.shuttingDown() {
		return ErrServerClosed
	}

	s.init()

	// Set the shutdown flag
	s.inShutdown.Store(true)
	s.shutdownCancel()

	// Close all listeners first to stop accepting new connections
	s.listenerMu.Lock()
	for ln := range s.listeners {
		ln.Close()
	}
	s.listenerMu.Unlock()

	connManager := s.takeConnManager()

	for _, conn := range connManager.drain() {
		// Send goaway to sessions concurrently; log potential errors.
		go func(conn StreamConn) {
			err := s.goAway(ctx, conn)
			if logger := s.Logger; logger != nil && err != nil {
				logger.Error("error sending GOAWAY to connection during shutdown", "error", err)
			}
		}(conn)
	}

	// Wait for all sessions to close, or for ctx to end.
	var err error
	select {
	case <-connManager.Done():
	case <-ctx.Done():
		err = ctx.Err()
	}

	// Close WebTransport server (guard against panics from underlying implementations)
	if s.WebTransportServer != nil {
		done := make(chan struct{})
		go func() {
			defer func() { recover() }()
			_ = s.WebTransportServer.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
			// timed out waiting for Close; proceed
		}
	}

	// Wait for listener goroutines to exit so removeListener can call Done().
	s.listenerGroup.Wait()

	// Clear listeners map
	s.listenerMu.Lock()
	s.listeners = nil
	s.listenerMu.Unlock()

	return err
}

// goAway sends a GOAWAY message on a new bidirectional stream and then waits
// for the connection to close. The connection is closed with
// GoAwayTimeoutErrorCode once ctx ends, which also ends a GOAWAY that cannot
// be opened or written, as to a client that stopped reading, and at once if
// the GOAWAY cannot be sent.
func (s *Server) goAway(ctx context.Context, conn StreamConn) error {
	timeout := func() {
		// not actionable: the connection is being abandoned either way.
		_ = conn.CloseWithError(transport.ConnErrorCode(GoAwayTimeoutErrorCode), GoAwayTimeoutErrorCode.String())
	}
	stop := context.AfterFunc(ctx, timeout)
	defer stop()

	if err := s.sendGoAway(ctx, conn); err != nil {
		timeout()
		return err
	}
	<-conn.Context().Done()
	return nil
}

// sendGoAway writes GOAWAY on a new bidirectional stream of conn.
func (s *Server) sendGoAway(ctx context.Context, conn StreamConn) error {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()

	if err := message.StreamTypeGoaway.Encode(stream); err != nil {
		return err
	}
	return message.GoawayMessage{NewSessionURI: s.NextSessionURI}.Encode(stream)
}

func (s *Server) addListener(ln QUICListener) {
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()

	if s.listeners == nil {
		s.listeners = make(map[QUICListener]struct{})
	}
	s.listeners[ln] = struct{}{}
	s.listenerGroup.Add(1)
}

func (s *Server) removeListener(ln QUICListener) {
	s.listenerMu.Lock()

	_, ok := s.listeners[ln]
	if ok {
		delete(s.listeners, ln)
	}

	s.listenerMu.Unlock()

	if ok {
		s.listenerGroup.Done()
	}
}

func (s *Server) shuttingDown() bool {
	return s.inShutdown.Load()
}
