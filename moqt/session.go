package moqt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
)

const (
	moqtVersion = "moq-lite-06"
)

// sessionSetup carries the binding-specific SETUP state that a Session cannot
// derive itself. Every field is optional; the zero value is a session with an
// unknown path that sends no Path parameter and reads the peer SETUP itself.
type sessionSetup struct {
	// path is the session's request path, resolved by the binding before the
	// Session exists: from r.URL for WebTransport, from the SETUP Path
	// parameter for native QUIC, and from the dialed URL on either client.
	// It carries "?" and the query after the path when the request has one,
	// and backs Session.RequestURI.
	path string
	// sendPath reports whether this endpoint must convey path in its own
	// outgoing SETUP. True only for the native-QUIC client, whose binding has
	// no handshake-time request URI; every other role is prohibited from
	// sending the parameter, so path is carried but not transmitted.
	sendPath bool
	// server reports whether the session was accepted rather than dialed.
	server bool
	// checkRedirect is the Dialer's or Server's CheckRedirect.
	checkRedirect CheckRedirectFunc
	// peerSetup is the peer's SETUP message, pre-decoded by the native-QUIC
	// router on the server side. The router consumes the client's Setup Stream
	// to learn the request path (above Session), then hands the decoded message
	// here so Session can seed its peer-probe state without re-reading the
	// stream. Nil means Session reads the peer SETUP itself (all other bindings).
	peerSetup *message.SetupMessage
	// ctx, when set, is the parent of the session's context: on the server,
	// the context Server.ConnContext returned (native QUIC) or the upgrade
	// request's context, which carries it (WebTransport). Nil means
	// conn.Context() alone (clients).
	ctx context.Context
	// lifetime, when set, replaces ctx's cancellation: the session's context
	// takes only ctx's values, and ends when the transport or lifetime ends.
	// A WebTransport session sets it. The upgrade request's context ends
	// together with the session, with no cause, and could win over the
	// transport's close reason. lifetime is instead the connection's context
	// from Server.ConnContext, so an application cancelling that still ends
	// the session.
	lifetime context.Context
}

// Session represents an active MOQ session over a QUIC connection.
// It manages bidirectional and unidirectional streams, subscriptions, and
// announcements for a single peer connection.
type Session struct {
	ctx    context.Context // Context for the session
	config *Config

	wg sync.WaitGroup // WaitGroup for session cleanup

	conn StreamConn

	mux *TrackMux

	subscribeIDCounter atomic.Uint64

	// askInfo is TrackInfo, replaced in tests whose connection answers no TRACK.
	askInfo func(ctx context.Context, path BroadcastPath, name TrackName) (*PublishInfo, error)

	trackReaders         map[SubscribeID]*TrackReader
	trackReaderMapLocker sync.RWMutex

	trackWriters         map[SubscribeID]*TrackWriter
	trackWriterMapLocker sync.RWMutex

	fetchHandler FetchHandler
	onGoaway     func(newSessionURI string)
	logger       *slog.Logger

	// closed is set once, by the CloseWithError call that closes the
	// connection. A GOAWAY from the peer does not set it: GOAWAY is a hint
	// passed to onGoaway, and the session works until it is closed.
	closed atomic.Bool

	connManager *connManager

	// path is the session's request path, resolved by the binding (see
	// sessionSetup.path). sendPath reports whether it must also be conveyed in
	// our outgoing SETUP, which only the native-QUIC client does.
	path     string
	sendPath bool

	// server reports whether this endpoint accepted the session. Only a
	// server may redirect a subscriber to another URI.
	server bool

	// checkRedirect decides which redirects Subscribe follows; nil follows
	// defaultMaxRedirects.
	checkRedirect CheckRedirectFunc

	// localProbeLevel is the Probe capability advertised in our SETUP.
	localProbeLevel uint64

	// peerSetupReceived guards against duplicate Setup Streams.
	peerSetupReceived atomic.Bool
	// peerSetupCh is closed once the peer's SETUP message has been processed.
	// peerProbeLevel is written before the close and must only be read after it.
	peerSetupCh    chan struct{}
	peerProbeLevel uint64
	// peerFollowsRedirect is whether the peer advertised the Redirect
	// parameter. Written and read like peerProbeLevel.
	peerFollowsRedirect bool
	// peerHopID and peerCost are the Hop ID and Cost the peer declared in
	// its SETUP (0 and message.DefaultCost when absent). Written and read
	// like peerProbeLevel.
	peerHopID uint64
	peerCost  uint64

	// goawayReceived guards against a second GOAWAY, a protocol violation.
	goawayReceived atomic.Bool

	// probe stream state (subscriber side, lazily initialized)
	outgoingProbeMu     sync.Mutex
	outgoingProbeStream transport.Stream
	probeResponseCh     chan ProbeResult
	probeChannelsMu     sync.Mutex

	// incoming probe stream state (publisher side)
	incomingProbeMu     sync.Mutex
	incomingProbeStream transport.Stream
	probeTargetsCh      chan ProbeResult

	// counters optionally points to the Server accept pipeline counters.
	counters *ServerCounters

	bitrateTracker bitrateTracker

	probeMonitorOnce sync.Once // starts the bitrate monitor lazily (only when a probe stream arrives)

	// authHandler verifies the peer's tokens, and scope is the union of what
	// they grant; both are nil when the session enforces nothing.
	authHandler AuthHandler
	scope       *authScope

	// rescopeCh wakes the loop that applies scope changes one at a time.
	rescopeCh chan struct{}
}

func newSession(
	conn StreamConn,
	mux *TrackMux,
	manager *connManager,
	config *Config,
	fetchHandler FetchHandler,
	authHandler AuthHandler,
	onGoaway func(newSessionURI string),
	logger *slog.Logger,
	setup sessionSetup,
	counters *ServerCounters,
) *Session {
	if mux == nil {
		mux = DefaultMux
	}

	connCtx := conn.Context()
	if setup.ctx != nil {
		// As net/http derives a connection's context from ConnContext's and
		// cancels it when the connection ends: a child of the parent, ended
		// with the connection's cause when the connection closes.
		parent := setup.ctx
		if setup.lifetime != nil {
			parent = context.WithoutCancel(parent)
		}
		ctx, cancel := context.WithCancelCause(parent)
		transportCtx := connCtx
		context.AfterFunc(transportCtx, func() { cancel(context.Cause(transportCtx)) })
		if lifetime := setup.lifetime; lifetime != nil {
			context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
		}
		connCtx = ctx
	}
	sess := &Session{
		ctx:             connCtx,
		config:          config.Clone(),
		conn:            conn,
		mux:             mux,
		fetchHandler:    fetchHandler,
		onGoaway:        onGoaway,
		logger:          logger,
		path:            setup.path,
		sendPath:        setup.sendPath,
		server:          setup.server,
		checkRedirect:   setup.checkRedirect,
		trackReaders:    make(map[SubscribeID]*TrackReader),
		trackWriters:    make(map[SubscribeID]*TrackWriter),
		connManager:     manager,
		peerSetupCh:     make(chan struct{}),
		peerCost:        message.DefaultCost,
		probeResponseCh: make(chan ProbeResult, 1), // latest-value semantics
		probeTargetsCh:  make(chan ProbeResult, 1), // latest-value semantics
		counters:        counters,
		authHandler:     authHandler,
		rescopeCh:       make(chan struct{}, 1),
	}
	sess.askInfo = sess.TrackInfo

	// When the native-QUIC router has already consumed the peer's Setup Stream
	// (to learn the request path above Session), seed the peer-probe state from
	// the decoded message and mark setup received. Done before any goroutine is
	// launched so handleSetupStream's duplicate-guard sees it, and Probe() does
	// not block on waitPeerSetup.
	if setup.peerSetup != nil {
		sess.applyPeerSetup(*setup.peerSetup)
		sess.peerSetupReceived.Store(true)
		close(sess.peerSetupCh)
	}

	if manager != nil {
		manager.addConn(conn)
	}

	provider, _ := conn.(probeStatsProvider)
	sess.bitrateTracker = newBitrateTracker(config, provider)
	if provider != nil {
		// The bitrate tracker can measure and report the current sending
		// rate, so advertise the Report capability in SETUP.
		sess.localProbeLevel = message.ProbeLevelReport
	}

	if sess.authHandler != nil {
		// The connection's own credential is answered first, so the requests
		// that arrive before it are judged against its grant.
		sess.scope = newAuthScope(sess.requestRescope)
		sess.wg.Go(sess.rescopeLoop)
		conn := sess.scope.conn
		sess.wg.Go(func() {
			r := &AuthRequest{RequestURI: sess.path, ctx: sess.ctx}
			if err := safeServeAuth(sess.authHandler, conn, r); err != nil {
				sess.logError("auth handler error", err)
			}
		})
	}

	// Advertise capabilities on the mandatory Setup Stream.
	sess.wg.Go(func() {
		sess.openSetupStream()
	})

	// Listen bidirectional streams
	sess.wg.Go(func() {
		sess.handleBiStreams()
	})

	// Listen unidirectional streams
	sess.wg.Go(func() {
		sess.handleUniStreams()
	})

	return sess
}

// RequestURI returns the session's request URI as received, like
// http.Request.RequestURI: the path, followed by "?" and the query when there
// is one. It is "/live/alice" for a client that dialed "moqt://host/live/alice"
// or "https://host/live/alice", and "/live/alice?jwt=x" when the URL carried
// "?jwt=x". It has no scheme or host. Split path and query with url.Parse. A
// query commonly carries a credential, so avoid logging the whole value.
//
// It selects a server-side endpoint, and is unrelated to BroadcastPath, which
// identifies a broadcast within an established session.
//
// It is resolved by the transport binding before the session exists —
// from the HTTP request's URL for WebTransport, and from the client's SETUP
// Path parameter for native QUIC — so it is available immediately and is
// identical on both bindings and on both sides of a session. Every Dialer and
// Server entry point supplies a path rooted at "/", defaulting to "/" when the
// dialed URL carries none; RequestURI is empty only for a session constructed
// without a binding-supplied path.
func (sess *Session) RequestURI() string {
	return sess.path
}

// openSetupStream sends this endpoint's SETUP message on a unidirectional
// Setup Stream and closes it (FIN), per moq-lite-06. A client on a binding
// without a request URI (native QUIC) includes the Path parameter.
//
// An endpoint with a Hop ID (TrackMux.HopID) declares it with the Hop
// parameter. No Cost is declared: an absent Cost is the default of 1, the
// neutral choice for an endpoint (route costs are relay policy).
func (sess *Session) openSetupStream() {
	stream, err := sess.conn.OpenUniStreamSync(sess.ctx)
	if err != nil {
		return
	}

	if err := message.StreamTypeSetup.Encode(stream); err != nil {
		stream.CancelWrite(streamInternalError)
		return
	}

	var sm message.SetupMessage
	if sess.localProbeLevel != message.ProbeLevelNone {
		sm.AddProbe(sess.localProbeLevel)
	}
	// Session.Subscribe follows SUBSCRIBE_REDIRECT on every binding.
	sm.AddRedirect()
	if hop := sess.mux.hopID; hop != 0 {
		sm.AddHop(hop)
	}
	// Only the native-QUIC client conveys a request path via SETUP; its
	// binding has no handshake-time request URI. Every other role (WebTransport
	// both directions; native-QUIC server) knows its path but must not send it.
	// No emptiness guard: every producer of sendPath roots the path first, and
	// omitting a parameter that is mandatory on this binding should fail at
	// the peer rather than pass silently.
	if sess.sendPath {
		sm.AddPath(sess.path)
	}

	if err := sm.Encode(stream); err != nil {
		stream.CancelWrite(streamInternalError)
		return
	}

	_ = stream.Close()
}

// handleSetupStream processes the peer's SETUP message. A second Setup
// Stream, a malformed message, or a Path parameter is a protocol violation
// that terminates the session.
//
// This handler runs only for sessions whose peer MUST NOT send a Path
// parameter (WebTransport in both roles, and the native-QUIC client receiving
// the server's SETUP). The native-QUIC server peer does send a Path, but that
// Setup Stream is consumed by the router above Session before this handler is
// ever reached — so a single uniform rule applies here: any Path parameter is
// a violation.
func (sess *Session) handleSetupStream(stream transport.ReceiveStream) {
	if !sess.peerSetupReceived.CompareAndSwap(false, true) {
		sess.terminateProtocolViolation("duplicate setup stream")
		return
	}

	var sm message.SetupMessage
	if err := sm.Decode(stream); err != nil {
		sess.logError("failed to decode SETUP message", err)
		sess.terminateProtocolViolation("malformed SETUP message")
		return
	}

	// For every binding that reaches this handler the peer is prohibited from
	// sending a Path parameter (the native-QUIC server case is handled by the
	// router, which never lets the stream reach here).
	if _, hasPath := sm.Path(); hasPath {
		sess.terminateProtocolViolation("unexpected Path parameter")
		return
	}
	// Only a client sends the Role parameter (moq-lite-06 §7.3.3). A server
	// takes it as a hint and enforces authorization per request anyway.
	if !sess.server && sm.Has(message.SetupParamRole) {
		sess.terminateProtocolViolation("unexpected Role parameter")
		return
	}

	sess.applyPeerSetup(sm)
	close(sess.peerSetupCh)
}

// applyPeerSetup records the capabilities the peer's SETUP advertises. It runs
// once, before peerSetupCh is closed.
func (sess *Session) applyPeerSetup(sm message.SetupMessage) {
	sess.peerProbeLevel = sm.ProbeLevel()
	sess.peerFollowsRedirect = sm.FollowsRedirect()
	sess.peerHopID = sm.HopID()
	sess.peerCost = sm.Cost()
}

// peerHop returns the Hop ID the peer declared in its SETUP, and whether its
// SETUP has arrived. It does not wait.
func (sess *Session) peerHop() (uint64, bool) {
	select {
	case <-sess.peerSetupCh:
		return sess.peerHopID, true
	default:
		return 0, false
	}
}

// waitPeerHop returns the Hop ID the peer declared in its SETUP, waiting for
// the SETUP like waitPeerSetup. A peer whose SETUP does not arrive in time has
// declared none.
func (sess *Session) waitPeerHop() (uint64, error) {
	if err := sess.waitPeerSetup(); err != nil {
		if errors.Is(err, errPeerSetupTimeout) {
			return 0, nil
		}
		return 0, err
	}
	return sess.peerHopID, nil
}

// waitPeerCost returns the Cost the peer declared in its SETUP, waiting for the
// SETUP like waitPeerSetup; without one it is the default.
func (sess *Session) waitPeerCost() uint64 {
	if err := sess.waitPeerSetup(); err != nil {
		return message.DefaultCost
	}
	return sess.peerCost
}

// terminateProtocolViolation closes the session with PROTOCOL_VIOLATION.
// It must be called from stream handlers, which run on the session WaitGroup;
// CloseWithError joins that WaitGroup, so it is invoked on a fresh goroutine.
func (sess *Session) terminateProtocolViolation(msg string) {
	go func() {
		_ = sess.CloseWithError(ProtocolViolationErrorCode, msg)
	}()
}

// errPeerSetupTimeout is returned when the peer's SETUP does not arrive within
// the setup timeout.
var errPeerSetupTimeout = errors.New("timed out waiting for peer SETUP")

// waitPeerSetup blocks until the peer's SETUP has been received, the
// session terminates, or the setup timeout elapses.
func (sess *Session) waitPeerSetup() error {
	return sess.waitPeerSetupContext(sess.ctx)
}

// waitPeerSetupContext is waitPeerSetup that also returns when ctx ends.
func (sess *Session) waitPeerSetupContext(ctx context.Context) error {
	select {
	case <-sess.peerSetupCh:
		return nil
	default:
	}

	timer := time.NewTimer(sess.config.setupTimeout())
	defer timer.Stop()

	select {
	case <-sess.peerSetupCh:
		return nil
	case <-timer.C:
		return errPeerSetupTimeout
	case <-sess.ctx.Done():
		return Cause(sess.ctx)
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (sess *Session) logError(msg string, err error, args ...any) {
	if sess == nil || err == nil {
		return
	}

	if sess.logger != nil {
		sess.logger.Error(msg, append(args, "error", err)...)
	}
}

// Context returns the session's context which is canceled when the session
// terminates. Use it to observe session lifecycle and cancellation.
func (sess *Session) Context() context.Context {
	return sess.ctx
}

// ConnectionState returns connection metadata for the session.
func (sess *Session) ConnectionState() ConnectionState {
	return ConnectionState{
		Version: moqtVersion,
		TLS:     sess.conn.TLS(),
	}
}

// LocalAddr returns the local network address.
func (sess *Session) LocalAddr() net.Addr {
	if sess == nil || sess.conn == nil {
		return nil
	}
	return sess.conn.LocalAddr()
}

// RemoteAddr returns the remote network address of the peer.
func (sess *Session) RemoteAddr() net.Addr {
	if sess == nil || sess.conn == nil {
		return nil
	}
	return sess.conn.RemoteAddr()
}

// Stats returns a point-in-time snapshot of the session's operational metrics.
// It never returns an error; fields that cannot be measured on the current
// transport (e.g. RTT on a WebTransport/Browser session) are zero.
func (sess *Session) Stats() SessionStats {
	var stats SessionStats
	stats.EstimatedBitrate = sess.bitrateTracker.getEstimatedBitrate()

	if provider, ok := sess.conn.(probeStatsProvider); ok {
		cs := provider.ConnectionStats()
		stats.RTT = cs.SmoothedRTT
		stats.BytesSent = cs.BytesSent
		stats.BytesReceived = cs.BytesReceived
	}

	return stats
}

// CloseWithError closes the session with an error code and message.
func (sess *Session) CloseWithError(code SessionErrorCode, msg string) error {
	// Only the first call closes. A swap, not a load then a store, so two
	// concurrent callers cannot both get through.
	if !sess.closed.CompareAndSwap(false, true) {
		return nil
	}

	// Always remove the conn from the manager exactly once, even if the
	// underlying conn.CloseWithError fails (e.g. the peer already closed it).
	// Without this, a peer-closed session leaks in the connManager and
	// Server.Close()/Shutdown() hang on <-connManager.Done().
	if sess.connManager != nil {
		connManager := sess.connManager
		sess.connManager = nil
		defer connManager.removeConn(sess.conn)
	}

	err := sess.conn.CloseWithError(transport.ConnErrorCode(code), msg)
	if err != nil {
		if appErr, ok := errors.AsType[*transport.ApplicationError](err); ok {
			reason := &SessionError{
				ApplicationError: appErr,
			}
			return reason
		}
		return fmt.Errorf("session termination failed: %w", err)
	}

	// Wait for finishing handling streams
	sess.wg.Wait()

	sess.probeChannelsMu.Lock()
	close(sess.probeResponseCh)
	close(sess.probeTargetsCh)
	sess.probeChannelsMu.Unlock()

	return nil
}

// Subscribe sends SUBSCRIBE and waits for SUBSCRIBE_OK.
// ctx is used while opening the stream, sending SUBSCRIBE, and waiting for the response.
// If config is nil, a zero-value SubscribeConfig is used.
//
// A publisher may answer with a redirect instead. Subscribe follows one to
// another track on this session by itself, as the Dialer's or Server's CheckRedirect allows
// (by default up to two in a row), and returns the reader of the track it
// ended at, whose BroadcastPath and TrackName say which. A redirect to
// another session, which the caller must dial, or one CheckRedirect stopped
// with ErrStopRedirect, returns a *RedirectError; any other refusal returns
// CheckRedirect's error, or ErrTooManyRedirects, joined with one.
func (sess *Session) Subscribe(ctx context.Context, path BroadcastPath, name TrackName, config *SubscribeConfig) (*TrackReader, error) {
	return sess.subscribe(ctx, path, name, config, nil)
}

// subscribe is Subscribe after following the redirects in via.
func (sess *Session) subscribe(ctx context.Context, path BroadcastPath, name TrackName, config *SubscribeConfig, via []Redirect) (*TrackReader, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}

	if sess.closed.Load() {
		return nil, ErrClosedSession
	}

	if !isValidPath(path) {
		return nil, fmt.Errorf("invalid broadcast path: %q", path)
	}

	if config == nil {
		config = &SubscribeConfig{}
	}
	if err := config.validate(); err != nil {
		return nil, err
	}

	id := sess.nextSubscribeID()

	stream, err := sess.openStream(ctx, "subscribe")
	if err != nil {
		return nil, err
	}

	err = message.StreamTypeSubscribe.Encode(stream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok && strErr.Remote {
			stream.CancelRead(strErr.ErrorCode)
			return nil, &SubscribeError{
				StreamError: strErr,
			}
		}
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return nil, fmt.Errorf("failed to encode stream type message: %w", err)
	}

	groupStart, groupEnd := subscribeRangeToWire(config)
	err = message.SubscribeMessage{
		SubscribeID:        uint64(id),
		BroadcastPath:      string(path),
		TrackName:          string(name),
		SubscriberPriority: uint8(config.Priority),
		SubscriberMaxAge:   maxAgeToWire(config.MaxAge),
		GroupStart:         groupStart,
		GroupEnd:           groupEnd,
	}.Encode(stream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok && strErr.Remote {
			stream.CancelRead(strErr.ErrorCode)
			return nil, &SubscribeError{
				StreamError: strErr,
			}
		}

		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))

		return nil, fmt.Errorf("failed to encode SUBSCRIBE message: %w", err)
	}

	substr := newSendSubscribeStream(id, stream, config)
	substr.onProtocolViolation = sess.terminateProtocolViolation

	track := newTrackReader(path, name, substr, func() { sess.removeTrackReader(id) })
	// A missing group is waited for a few round trips beyond the minimum
	// after the publisher closes the stream: enough for a loss recovery.
	track.endGrace = func() time.Duration { return subscribeEndGrace + subscribeEndGraceRTTs*sess.Stats().RTT }
	// TRACK_INFO is asked for at the same time as the subscription, so that it
	// adds no round trip. It answers for this track alone: a redirect asks
	// again.
	info := sess.requestInfo(path, name)
	track.info = info
	track.onCloseFunc = func() {
		info.cancel()
		sess.removeTrackReader(id)
	}
	// Registered before the response is read, because a group stream can
	// arrive before SUBSCRIBE_OK. Every failure below closes the reader, which
	// unregisters it and cancels any group stream it already queued.
	sess.addTrackReader(id, track)
	subscribed := false
	defer func() {
		if !subscribed {
			track.CloseWithError(SubscribeErrorCodeInternal)
		}
	}()
	// The wait for the publisher's answer has no limit of its own. A publisher
	// of a live track may withhold SUBSCRIBE_OK until it has a group to start
	// at, so a subscription that is not answered yet is pending, not failed; a
	// publisher that refuses one resets the stream. Only the subscriber gives
	// up on it: the wait ends with the stream or the session, or when ctx is
	// cancelled or reaches its deadline, which resets the stream.
	abandoned := abandonOnDone(ctx, stream)
	resp, err := readSubscribeResponse(stream)
	if abandoned() {
		return nil, abandonedErr("subscription", ctx)
	}
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
			return nil, &SubscribeError{StreamError: strErr}
		}
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return nil, fmt.Errorf("failed to read SUBSCRIBE response: %w", err)
	}

	switch {
	case resp.ok != nil:
		// SUBSCRIBE_OK resolves the absolute start group.
		substr.setResolvedStart(GroupSequence(resp.ok.Group))
	case resp.end != nil:
		// SUBSCRIBE_END without a preceding SUBSCRIBE_OK: the track has
		// already ended with no matching groups.
		substr.setEnd(GroupSequence(resp.end.Group))
	case resp.redirect != nil:
		// The publisher answered and ended the stream; the reader is closed
		// without an error.
		subscribed = true
		// Nothing follows the redirect: stop reading, so the stream completes.
		stream.CancelRead(transport.StreamErrorCode(SubscribeErrorCodeInternal))
		_ = track.Close() // not actionable: the stream is already over
		return sess.followRedirect(ctx, redirectFromMessage(resp.redirect), config, via)
	default:
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return nil, fmt.Errorf("moqt: unexpected SUBSCRIBE_DROP message before SUBSCRIBE_OK")
	}
	go substr.readSubscribeResponses()
	go func() {
		<-info.done
		if info.err != nil && track.Context().Err() == nil && !errors.Is(info.err, context.Canceled) {
			track.CloseWithError(SubscribeErrorCodeInternal)
		}
	}()

	subscribed = true
	return track, nil
}

// followRedirect subscribes where a publisher redirected a subscription,
// when it is on this session and allowRedirect allows it.
func (sess *Session) followRedirect(ctx context.Context, to Redirect, config *SubscribeConfig, via []Redirect) (*TrackReader, error) {
	if to.URI != "" {
		if sess.server {
			sess.terminateProtocolViolation("SUBSCRIBE_REDIRECT to another URI sent to a server")
			return nil, ErrClientRedirectURI
		}
		return nil, &RedirectError{Redirect: to}
	}
	if err := sess.allowRedirect(to, via); err != nil {
		if errors.Is(err, ErrStopRedirect) {
			return nil, &RedirectError{Redirect: to}
		}
		return nil, fmt.Errorf("%w: %w", err, &RedirectError{Redirect: to})
	}
	if err := to.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", err, &RedirectError{Redirect: to})
	}
	return sess.subscribe(ctx, to.BroadcastPath, to.TrackName, config, append(slices.Clip(via), to))
}

// allowRedirect reports whether Subscribe follows to after via: up to
// maxRedirects, as checkRedirect decides, or defaultMaxRedirects without it.
func (sess *Session) allowRedirect(to Redirect, via []Redirect) error {
	if len(via) >= maxRedirects {
		return ErrTooManyRedirects
	}
	if sess.checkRedirect != nil {
		// A copy, so checkRedirect cannot change the history it is judged by.
		return sess.checkRedirect(to, slices.Clone(via))
	}
	if len(via) >= defaultMaxRedirects {
		return ErrTooManyRedirects
	}
	return nil
}

// redirectAllowed reports whether a subscriber on this session may be
// redirected to uri: the peer advertised that it follows redirects, and only
// a server sends one to another URI.
func (sess *Session) redirectAllowed(ctx context.Context, uri string) error {
	if uri != "" && !sess.server {
		return ErrClientRedirectURI
	}
	if err := sess.waitPeerSetupContext(ctx); err != nil {
		if errors.Is(err, errPeerSetupTimeout) {
			// A peer that sent no SETUP has not said it follows redirects.
			return fmt.Errorf("%w: %w", ErrRedirectNotSupported, err)
		}
		return err
	}
	if !sess.peerFollowsRedirect {
		return ErrRedirectNotSupported
	}
	return nil
}

// nextSubscribeID atomically increments and returns the next SubscribeID for new subscriptions.
func (sess *Session) nextSubscribeID() SubscribeID {
	// Increment and return the previous value atomically
	return SubscribeID(sess.subscribeIDCounter.Add(1))
}

// Fetch requests one group of a track and returns its reader. The answer is
// the group itself: a publisher that refuses the fetch resets it, so the
// refusal is a *GroupError from GroupReader.ReadFrame, such as
// UnauthorizedGroupErrorCode outside the session's scope.
func (sess *Session) Fetch(req *FetchRequest) (*GroupReader, error) {
	if sess.closed.Load() {
		return nil, ErrClosedSession
	}

	stream, err := sess.openStream(sess.ctx, "fetch")
	if err != nil {
		return nil, err
	}

	stream.SetPriority(urgencyFor(req.Priority))

	err = message.StreamTypeFetch.Encode(stream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok && strErr.Remote {
			stream.CancelRead(strErr.ErrorCode)
			return nil, &FetchError{
				StreamError: strErr,
			}
		}
		cancelStreamWithError(stream, transport.StreamErrorCode(FetchErrorCodeInternal))
		return nil, fmt.Errorf("failed to encode stream type message: %w", err)
	}

	err = message.FetchMessage{
		BroadcastPath: string(req.BroadcastPath),
		TrackName:     string(req.TrackName),
		Priority:      uint8(req.Priority),
		// The whole group, even for a request taken from a peer's FETCH (as a
		// relay forwarding one upstream passes it): gomoqt asks for whole
		// groups, as Subscribe does.
		GroupSequence: uint64(req.GroupSequence),
	}.Encode(stream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok && strErr.Remote {
			stream.CancelRead(strErr.ErrorCode)
			return nil, &FetchError{
				StreamError: strErr,
			}
		}

		cancelStreamWithError(stream, transport.StreamErrorCode(FetchErrorCodeInternal))

		return nil, fmt.Errorf("failed to encode FETCH message: %w", err)
	}

	group := newGroupReader(req.GroupSequence, stream, nil)

	info := sess.requestInfo(req.BroadcastPath, req.TrackName)
	group.info = info

	// Cancel the stream when the request's context ends first. Once the group
	// has ended, stop watching, so a long-lived context does not keep every
	// finished fetch reachable until it ends. The callback cancels the stream
	// itself rather than through the reader: it may run before stop is set.
	stop := context.AfterFunc(req.Context(), func() {
		info.cancel()
		stream.CancelRead(streamCancelled)
	})
	group.stop = func() bool {
		info.cancel()
		return stop()
	}

	return group, nil
}

// AcceptAnnounce requests announcements from the remote peer that match the
// specified prefix. It opens an announce stream and returns an
// AnnouncementReader that yields Announcement objects for active tracks.
func (sess *Session) AcceptAnnounce(prefix string) (*AnnouncementReader, error) {
	if sess.closed.Load() {
		return nil, ErrClosedSession
	}

	// Announcements are judged against the connection's own grant from the
	// start.
	if !sess.scope.wait(sess.ctx) {
		return nil, Cause(sess.ctx)
	}

	stream, err := sess.openStream(sess.ctx, "announce")
	if err != nil {
		return nil, err
	}

	err = message.StreamTypeAnnounce.Encode(stream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
			strErrCode := transport.StreamErrorCode(AnnounceErrorCodeInternal)
			stream.CancelRead(strErrCode)

			return nil, &AnnounceError{
				StreamError: strErr,
			}
		}

		return nil, fmt.Errorf("failed to encode stream type message: %w", err)
	}

	err = message.AnnounceRequestMessage{
		BroadcastPathPrefix: prefix,
	}.Encode(stream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
			cancelStreamWithError(stream, transport.StreamErrorCode(AnnounceErrorCodeInternal))
			return nil, &AnnounceError{
				StreamError: strErr,
			}
		}

		cancelStreamWithError(stream, transport.StreamErrorCode(AnnounceErrorCodeInternal))

		return nil, fmt.Errorf("failed to send ANNOUNCE_REQUEST message: %w", err)
	}

	return newAnnouncementReader(stream, prefix, sess.scope, announceReaderConfig{
		localHopID:          sess.mux.hopID,
		peerCost:            sess.waitPeerCost,
		onProtocolViolation: sess.terminateProtocolViolation,
	}), nil
}

// SessionStats is a point-in-time snapshot of a Session's operational metrics.
// It is safe to copy by value and never returns an error.
//
// The design follows the NATS [nats.Statistics] pattern: a single flat struct
// containing all observable values, with zero as the canonical "not available"
// sentinel (e.g. RTT and byte counters are zero on WebTransport/Browser sessions
// where the underlying transport does not expose them).
type SessionStats struct {
	// EstimatedBitrate is the most recently measured outbound bitrate in bits
	// per second, derived from the Probe mechanism. Zero until the first
	// measurement is available.
	EstimatedBitrate uint64

	// RTT is the smoothed round-trip time as reported by the QUIC congestion
	// controller (RFC 9002 §5.3). Zero when the underlying transport does not
	// expose RTT (e.g. WebTransport browser sessions).
	RTT time.Duration
	// BytesSent is the cumulative number of bytes sent on the underlying
	// connection, excluding UDP framing. Zero when unavailable.
	BytesSent uint64
	// BytesReceived is the cumulative number of bytes received on the
	// underlying connection, excluding UDP framing. Zero when unavailable.
	BytesReceived uint64
}

// ProbeResult holds the result of a Probe request.
type ProbeResult struct {
	// Bitrate is the measured bitrate in bits per second. A value of 0 means unknown.
	Bitrate uint64
}

// Probe sends a target bitrate hint to the publisher and returns a channel
// that receives the measured bitrate reported by the publisher.
// Calling Probe again on the same session updates the target bitrate.
// The channel is closed when the probe stream ends or the session terminates.
func (sess *Session) Probe(targetBitrate uint64) (<-chan ProbeResult, error) {
	if sess.closed.Load() {
		return nil, ErrClosedSession
	}

	// The publisher advertises its Probe capability in SETUP; a subscriber
	// MUST consult it before relying on a Probe Stream.
	if err := sess.waitPeerSetup(); err != nil {
		return nil, err
	}
	if sess.peerProbeLevel == message.ProbeLevelNone {
		return nil, ErrProbeNotSupported
	}

	sess.outgoingProbeMu.Lock()
	defer sess.outgoingProbeMu.Unlock()

	probeStream := sess.outgoingProbeStream
	// Lazily open the probe stream.
	if probeStream == nil || probeStream.Context().Err() != nil {
		stream, err := sess.openStream(sess.ctx, "probe")
		if err != nil {
			return nil, err
		}

		if err := message.StreamTypeProbe.Encode(stream); err != nil {
			if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
				stream.CancelRead(strErr.ErrorCode)
				return nil, err
			}
			cancelStreamWithError(stream, transport.StreamErrorCode(ProbeErrorCodeInternal))
			return nil, fmt.Errorf("failed to encode stream type message: %w", err)
		}

		sess.wg.Go(func() {
			// Read PROBE responses until the stream is closed or an error occurs.
			streamCtx := stream.Context()
			for {
				var pm message.ProbeMessage
				if err := pm.Decode(stream); err != nil {
					if !errors.Is(err, io.EOF) {
						sess.logError("failed to decode PROBE message", err)
						cancelStreamWithError(stream, transport.StreamErrorCode(ProbeErrorCodeInternal))
					}
					return
				}
				sess.bitrateTracker.record(pm.Bitrate, time.Now())

				sess.notifyProbe(sess.probeResponseCh, ProbeResult{Bitrate: pm.Bitrate})

				select {
				case <-streamCtx.Done():
					return
				default:
				}
			}
		})

		probeStream = stream
	}

	// Send PROBE with the new target bitrate. Per moq-lite-06 the subscriber MAY send
	// additional PROBE messages on the same stream to update the target.
	err := message.ProbeMessage{
		Bitrate: targetBitrate,
		RTT:     0,
	}.Encode(probeStream)
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
			probeStream.CancelRead(strErr.ErrorCode)
			return nil, err
		}
		cancelStreamWithError(probeStream, transport.StreamErrorCode(ProbeErrorCodeInternal))

		return nil, fmt.Errorf("failed to send probe message: %w", err)
	}

	sess.outgoingProbeStream = probeStream

	return sess.probeResponseCh, nil
}

// ProbeTargets returns a channel that receives the latest target bitrate (bits
// per second) sent by the subscriber via PROBE messages. The channel has a
// buffer of 1 and uses latest-value semantics: if the previous value has not
// been consumed, it is replaced by the newer one.
//
// This is the publisher-side counterpart of [Session.Probe].
func (sess *Session) ProbeTargets() <-chan ProbeResult {
	return sess.probeTargetsCh
}

// listenBiStreams accepts bidirectional streams and handles them based on their type.
// It listens for incoming streams and processes them in separate goroutines.
// The function handles announce, subscribe, and info streams, and terminates the session
// if an unknown stream type is encountered.
func (sess *Session) handleBiStreams() {
	for { // Accept a bidirectional stream
		stream, err := sess.conn.AcceptStream(sess.ctx)
		if err != nil {
			return
		}

		if sess.counters != nil {
			sess.counters.BiStreamAccepts.Add(1)
		}

		// Handle the stream. Tracked on sess.wg so CloseWithError joins in-flight
		// stream handlers before closing the probe channels (avoids send-on-close races).
		sess.wg.Go(func() {
			sess.processBiStream(stream)
		})
	}
}

func (sess *Session) processBiStream(stream transport.Stream) {
	defer stream.Close()
	var streamType message.StreamType
	err := streamType.Decode(stream)
	if err != nil {
		sess.logError("failed to decode stream type", err)
		return
	}

	switch streamType {
	case message.StreamTypeAnnounce:
		sess.handleAnnounceStream(stream)
	case message.StreamTypeSubscribe:
		sess.handleSubscribeStream(stream)
	case message.StreamTypeFetch:
		sess.handleFetchStream(stream)
	case message.StreamTypeTrack:
		sess.handleTrackStream(stream)
	case message.StreamTypeAuth:
		sess.handleAuthStream(stream)
	case message.StreamTypeProbe:
		if sess.localProbeLevel == message.ProbeLevelNone {
			// We did not advertise the Probe capability; the spec requires
			// resetting a Probe Stream we cannot serve.
			cancelStreamWithError(stream, transport.StreamErrorCode(ProbeErrorCodeNotSupported))
			return
		}
		err := sess.handleProbeStream(stream)
		if err != nil {
			sess.logError("probe stream error", err)
			cancelStreamWithError(stream, transport.StreamErrorCode(ProbeErrorCodeInternal))
			return
		}
	case message.StreamTypeGoaway:
		if err := sess.handleGoawayStream(stream); err != nil {
			sess.logError("goaway stream error", err)
			cancelStreamWithError(stream, streamInternalError)
			return
		}
	default:
		// An unknown stream type is reset, never fatal: it is how an
		// extension stream fails against a peer that did not negotiate it.
		sess.logError("unknown stream type", fmt.Errorf("stream type %d", streamType))
		cancelStreamWithError(stream, streamNotSupported)
		return
	}
}

// handleAnnounceStream decodes an ANNOUNCE_REQUEST and serves announcements on a
// new announcement writer backed by the stream.
func (sess *Session) handleAnnounceStream(stream transport.Stream) {
	var aim message.AnnounceRequestMessage
	err := aim.Decode(stream)
	if err != nil {
		sess.logError("failed to decode ANNOUNCE_REQUEST message", err)
		cancelStreamWithError(stream, transport.StreamErrorCode(AnnounceErrorCodeInternal))
		return
	}

	prefix := aim.BroadcastPathPrefix

	if !sess.scope.wait(sess.ctx) {
		cancelStreamWithError(stream, transport.StreamErrorCode(AnnounceErrorCodeInternal))
		return
	}
	// A path through the Hop ID the peer declared in its SETUP is never
	// advertised to it (moq-lite-06 §5.1.1.1), so the SETUP is waited for.
	excludeHop, err := sess.waitPeerHop()
	if err != nil {
		cancelStreamWithError(stream, transport.StreamErrorCode(AnnounceErrorCodeInternal))
		return
	}
	annstr := newAnnouncementWriter(stream, prefix, sess.mux.hopID, excludeHop, sess.logger, sess.scope)
	// The peer lists only prefixes within the root of a grant. The writer
	// watches the scope from its making, so the check follows it.
	if !sess.scope.canList(prefix) {
		_ = annstr.CloseWithError(AnnounceErrorCodeUnauthorized) // not actionable: it only resets the stream
		return
	}

	sess.mux.serveAnnouncements(annstr)

	// Ensure the announcement writer is closed when done
	annstr.Close()
}

// streamContext returns the context for the handler of a peer-initiated
// stream, derived the way net/http derives a request's context from its
// connection's: a child of the session's context, so it carries what
// Server.ConnContext stored and ends with the session. It also ends when the
// stream does, with the stream's cause, so Cause reports the stream's error.
// The returned cancel ends it after the handler returns.
func (sess *Session) streamContext(stream transport.Stream) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(sess.ctx)
	streamCtx := stream.Context()
	stop := context.AfterFunc(streamCtx, func() { cancel(context.Cause(streamCtx)) })
	return ctx, func() {
		stop()
		cancel(context.Canceled)
	}
}

// handleSubscribeStream decodes a SUBSCRIBE and registers a track writer for the
// incoming track. Group streams are opened via OpenUniStreamSync so the publisher
// backpressures on the peer's uni-stream limit instead of aborting (see #211).
func (sess *Session) handleSubscribeStream(stream transport.Stream) {
	var sm message.SubscribeMessage
	err := sm.Decode(stream)
	if err != nil {
		if sess.counters != nil {
			sess.counters.SubscribeErrors.Add(1)
		}
		sess.logError("failed to decode SUBSCRIBE message", err)
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return
	}

	if sess.counters != nil {
		sess.counters.SubscribesReceived.Add(1)
	}

	if !sess.mayServe(BroadcastPath(sm.BroadcastPath)) {
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeUnauthorized))
		return
	}

	config := subscribeConfigFromWire(sm.SubscriberPriority, sm.SubscriberMaxAge,
		sm.GroupStart, sm.GroupEnd, sm.FrameStart, sm.FrameEnd)
	if err := config.validate(); err != nil {
		// moq-lite-06 §3.6: a protocol violation that resets the stream.
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInvalidRange))
		return
	}

	// A subscription is served by the same Hop ID exclusion as the
	// announcements (moq-lite-06 §5.1.1.1): a broadcast whose path runs
	// through the subscriber is unroutable to it. The check uses the peer's
	// SETUP only if it has arrived, so it never delays a subscription.
	ann, handler := sess.mux.TrackHandler(BroadcastPath(sm.BroadcastPath))
	if peerHop, ok := sess.peerHop(); ok && ann != nil && pathThroughHop(ann, sess.mux.hopID, peerHop) {
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeUnroutable))
		return
	}

	substr := newReceiveSubscribeStream(SubscribeID(sm.SubscribeID), stream, config)

	track := newTrackWriter(
		BroadcastPath(sm.BroadcastPath),
		TrackName(sm.TrackName),
		substr,
		// Backpressure: OpenUniStreamSync blocks until the peer grants a uni
		// stream (MAX_STREAMS) instead of returning a stream-limit error.
		// Without this, a publisher opening groups faster than the peer
		// recycles streams hit StreamLimitReachedError and aborted the whole
		// track, idling the connection (payload-1K/fpg-1 stream-churn repro).
		// The ctx handed to OpenGroup/OpenGroupAt flows through for cancellation.
		sess.conn.OpenUniStreamSync,
		func() { sess.removeTrackWriter(SubscribeID(sm.SubscribeID)) },
	)
	track.redirectAllowed = sess.redirectAllowed
	scale, err := sess.publishScale(handler, TrackName(sm.TrackName))
	if err != nil {
		sess.logError("subscribe", fmt.Errorf("track %q: %w", sm.TrackName, err))
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return
	}
	track.scale = scale
	trackCtx, cancelTrack := sess.streamContext(stream)
	track.ctx = context.WithValue(trackCtx, biStreamTypeCtxKey, message.StreamTypeSubscribe)
	sess.addTrackWriter(SubscribeID(sm.SubscribeID), track)

	// A scope change between mayServe and addTrackWriter missed the writer.
	if sess.scope != nil && !sess.scope.canSubscribe(track.BroadcastPath) {
		track.CloseWithError(SubscribeErrorCodeUnauthorized)
		cancelTrack()
		return
	}

	if sess.counters != nil {
		sess.counters.SubscribesServed.Add(1)
	}

	sess.mux.serveTrack(track)

	// Ensure the track writer is closed when done
	track.Close()
	cancelTrack()
}

// publishScale is the timescale a track's frames are sent in: the one TRACK_INFO
// answers, which its handler decides. It fails for a track whose TRACK_INFO is
// refused for its values, which is then not served either.
func (sess *Session) publishScale(handler TrackHandler, name TrackName) (timescale, error) {
	if provider, ok := handler.(TrackInfoProvider); ok {
		if info, found := provider.TrackInfo(name); found {
			return timescale(info.Timescale), info.validate()
		}
	}
	return 0, nil
}

// handleTrackStream decodes a TRACK message and responds with the track's
// immutable publisher properties in a single TRACK_INFO message, then FINs
// the stream (via the deferred Close in processBiStream). Unknown tracks
// reset the stream.
func (sess *Session) handleTrackStream(stream transport.Stream) {
	var tm message.TrackMessage
	if err := tm.Decode(stream); err != nil {
		sess.logError("failed to decode TRACK message", err)
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return
	}

	if !sess.mayServe(BroadcastPath(tm.BroadcastPath)) {
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeUnauthorized))
		return
	}

	ann, handler := sess.mux.TrackHandler(BroadcastPath(tm.BroadcastPath))
	if ann == nil {
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeNotFound))
		return
	}

	var info PublishInfo
	if provider, ok := handler.(TrackInfoProvider); ok {
		i, found := provider.TrackInfo(TrackName(tm.TrackName))
		if !found {
			cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeNotFound))
			return
		}
		info = i
	}

	if err := info.validate(); err != nil {
		sess.logError("track info", fmt.Errorf("track %q: %w", tm.TrackName, err))
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return
	}

	err := message.TrackInfoMessage{
		PublisherPriority: uint8(info.Priority),
		PublisherMaxAge:   maxAgeToWire(info.MaxAge),
		Timescale:         timescale(info.Timescale).orDefault(),
	}.Encode(stream)
	if err != nil {
		sess.logError("failed to encode TRACK_INFO message", err)
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return
	}
}

// TrackInfo opens a Track Stream and requests the immutable publisher
// properties of a track (TRACK_INFO), including the Timescale needed to
// interpret frame timestamps. The returned properties are fixed for the
// lifetime of the track and SHOULD be cached by the caller.
func (sess *Session) TrackInfo(ctx context.Context, path BroadcastPath, name TrackName) (*PublishInfo, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}

	if sess.closed.Load() {
		return nil, ErrClosedSession
	}

	if !isValidPath(path) {
		return nil, fmt.Errorf("invalid broadcast path: %q", path)
	}

	stream, err := sess.openStream(ctx, "track info")
	if err != nil {
		return nil, err
	}

	err = message.StreamTypeTrack.Encode(stream)
	if err != nil {
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return nil, fmt.Errorf("failed to encode stream type message: %w", err)
	}

	err = message.TrackMessage{
		BroadcastPath: string(path),
		TrackName:     string(name),
	}.Encode(stream)
	if err != nil {
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return nil, fmt.Errorf("failed to encode TRACK message: %w", err)
	}

	// As for SUBSCRIBE, only the caller gives up on the answer.
	abandoned := abandonOnDone(ctx, stream)
	var tim message.TrackInfoMessage
	err = tim.Decode(stream)
	if abandoned() {
		return nil, abandonedErr("track info request", ctx)
	}
	if err != nil {
		if strErr, ok := errors.AsType[*transport.StreamError](err); ok {
			return nil, &SubscribeError{StreamError: strErr}
		}
		cancelStreamWithError(stream, transport.StreamErrorCode(SubscribeErrorCodeInternal))
		return nil, fmt.Errorf("failed to read TRACK_INFO message: %w", err)
	}

	_ = stream.Close()

	if tim.Timescale == 0 {
		// moq-lite-06 §7.12: reset the stream with a protocol violation.
		cancelStreamWithError(stream, streamProtocolViolation)
		return nil, errors.New("moqt: received TRACK_INFO with zero Timescale")
	}

	if tim.Timescale > maxTimescale {
		return nil, fmt.Errorf("moqt: timescale %d is finer than a nanosecond", tim.Timescale)
	}

	return &PublishInfo{
		Priority:  TrackPriority(tim.PublisherPriority),
		MaxAge:    maxAgeFromWire(tim.PublisherMaxAge),
		Timescale: tim.Timescale,
	}, nil
}

// handleFetchStream decodes a FETCH and dispatches it to the configured fetch handler.
func (sess *Session) handleFetchStream(stream transport.Stream) {
	var fm message.FetchMessage
	err := fm.Decode(stream)
	if err != nil {
		sess.logError("failed to decode FETCH message", err)
		// The answer to a fetch is its group, so it is reset with a group code.
		cancelStreamWithError(stream, transport.StreamErrorCode(InternalGroupErrorCode))
		return
	}

	if !sess.mayServe(BroadcastPath(fm.BroadcastPath)) {
		cancelStreamWithError(stream, transport.StreamErrorCode(UnauthorizedGroupErrorCode))
		return
	}

	handler := sess.fetchHandler

	reqCtx, cancelReq := sess.streamContext(stream)
	// Registered before stop below, so it runs after it: ending the context
	// once the handler has returned must not abort the group it wrote.
	defer cancelReq()
	req := &FetchRequest{
		BroadcastPath: BroadcastPath(fm.BroadcastPath),
		TrackName:     TrackName(fm.TrackName),
		Priority:      TrackPriority(fm.Priority),
		GroupSequence: GroupSequence(fm.GroupSequence),
		frameStart:    fm.FrameStart,
		frameEnd:      fm.FrameEnd,
		ctx:           reqCtx,
	}
	if err := req.validate(); err != nil {
		// moq-lite-06 §7.16: a Frame End below Frame Start is a protocol
		// violation.
		cancelStreamWithError(stream, transport.StreamErrorCode(InvalidRangeGroupErrorCode))
		return
	}

	// Priority is per-endpoint and not negotiated, so the requester's call on
	// its own end does not cover the response data written from this side.
	stream.SetPriority(urgencyFor(req.Priority))

	group := newGroupWriter(stream, req.GroupSequence, nil)
	group.frameStart, group.frameEnd = req.frameStart, req.frameEnd
	_, trackHandler := sess.mux.TrackHandler(req.BroadcastPath)
	scale, err := sess.publishScale(trackHandler, req.TrackName)
	if err != nil {
		sess.logError("fetch", fmt.Errorf("track %q: %w", req.TrackName, err))
		cancelStreamWithError(stream, transport.StreamErrorCode(InternalGroupErrorCode))
		return
	}
	group.codec.scale = scale

	stop := context.AfterFunc(req.Context(), func() {
		// Cancel the stream when the context is done
		group.CancelWrite(SubscribeCanceledErrorCode)
	})
	defer stop()

	err = safeServeFetch(handler, group, req)
	if err != nil {
		sess.logError("fetch handler error", err)
		cancelStreamWithError(stream, transport.StreamErrorCode(InternalGroupErrorCode))
		return
	}
}

func (sess *Session) handleUniStreams() {
	for {
		stream, err := sess.conn.AcceptUniStream(sess.ctx)
		if err != nil {
			return
		}

		sess.wg.Go(func() {
			sess.processUniStream(stream)
		})
	}
}

func (sess *Session) processUniStream(stream transport.ReceiveStream) {
	var streamType message.StreamType
	err := streamType.Decode(stream)
	if err != nil {
		sess.logError("failed to decode uni stream type", err)
		return
	}

	switch streamType {
	case message.StreamTypeSetup:
		sess.handleSetupStream(stream)
	case message.StreamTypeGroup:
		var gm message.GroupMessage
		err := gm.Decode(stream)
		if err != nil {
			sess.logError("failed to decode GROUP message", err)
			return
		}

		sess.trackReaderMapLocker.RLock()
		track, ok := sess.trackReaders[SubscribeID(gm.SubscribeID)]
		sess.trackReaderMapLocker.RUnlock()
		if !ok {
			// Most often a subscription this side has already ended: the
			// group is no longer wanted.
			stream.CancelRead(streamCancelled)
			return
		}

		// Enqueue the receiver — ownership of the stream transfers to the TrackReader.
		track.enqueueGroup(GroupSequence(gm.GroupSequence), stream)
	default:
		// Unknown stream types are stream-local and non-fatal for extension probing.
		sess.logError("unknown uni stream type", fmt.Errorf("stream type %d", streamType))
		stream.CancelRead(streamNotSupported)
		return
	}
}

func (sess *Session) addTrackWriter(id SubscribeID, writer *TrackWriter) {
	sess.trackWriterMapLocker.Lock()
	defer sess.trackWriterMapLocker.Unlock()

	sess.trackWriters[id] = writer
}

func (sess *Session) removeTrackWriter(id SubscribeID) {
	sess.trackWriterMapLocker.Lock()
	defer sess.trackWriterMapLocker.Unlock()

	delete(sess.trackWriters, id)
}

func (sess *Session) addTrackReader(id SubscribeID, reader *TrackReader) {
	sess.trackReaderMapLocker.Lock()
	defer sess.trackReaderMapLocker.Unlock()

	sess.trackReaders[id] = reader
}

func (sess *Session) removeTrackReader(id SubscribeID) {
	sess.trackReaderMapLocker.Lock()
	defer sess.trackReaderMapLocker.Unlock()

	delete(sess.trackReaders, id)
}

// abandonOnDone resets stream when ctx ends (the caller cancelled it or its
// deadline passed) while a response is awaited on it, which ends the read. The
// returned function stops watching and reports whether the stream was reset,
// in which case the caller has given up and the response, if any, is void.
func abandonOnDone(ctx context.Context, stream transport.Stream) func() bool {
	stop := context.AfterFunc(ctx, func() {
		code := SubscribeErrorCodeCanceled
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = SubscribeErrorCodeTimeout
		}
		cancelStreamWithError(stream, transport.StreamErrorCode(code))
	})
	return func() bool { return !stop() }
}

// abandonedErr is the error for a request the caller gave up on.
func abandonedErr(what string, ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%s timed out: %w", what, ctx.Err())
	}
	return fmt.Errorf("%s canceled: %w", what, ctx.Err())
}

// openStream opens a bidirectional stream for what, returning a
// *SessionError when the session has closed.
func (sess *Session) openStream(ctx context.Context, what string) (transport.Stream, error) {
	stream, err := sess.conn.OpenStreamSync(ctx)
	if err != nil {
		if appErr, ok := errors.AsType[*transport.ApplicationError](err); ok {
			return nil, &SessionError{ApplicationError: appErr}
		}
		return nil, fmt.Errorf("failed to open stream for %s: %w", what, err)
	}
	return stream, nil
}

func cancelStreamWithError(stream transport.Stream, code transport.StreamErrorCode) {
	stream.CancelRead(code)
	stream.CancelWrite(code)
}

func (sess *Session) handleProbeStream(stream transport.Stream) error {
	sess.incomingProbeMu.Lock()
	if sess.incomingProbeStream != nil {
		cancelStreamWithError(sess.incomingProbeStream, transport.StreamErrorCode(ProbeErrorCodeInternal))
	}
	sess.incomingProbeStream = stream
	sess.incomingProbeMu.Unlock()

	// Lazily start the bitrate monitor the first time a peer opens a probe stream.
	sess.startProbeMonitorOnce()

	defer func() {
		sess.incomingProbeMu.Lock()
		if sess.incomingProbeStream == stream {
			sess.incomingProbeStream = nil
		}
		sess.incomingProbeMu.Unlock()
	}()

	for {
		var pm message.ProbeMessage
		if err := pm.Decode(stream); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		sess.notifyProbe(sess.probeTargetsCh, ProbeResult{Bitrate: pm.Bitrate})
	}
}

func (sess *Session) notifyResults(bitrate uint64) {
	sess.notifyProbe(sess.probeResponseCh, ProbeResult{Bitrate: bitrate})
}

func (sess *Session) notifyProbe(ch chan ProbeResult, result ProbeResult) {
	sess.probeChannelsMu.Lock()
	defer sess.probeChannelsMu.Unlock()
	// CloseWithError closes the channels after setting closed.
	if sess.closed.Load() {
		return
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- result:
	default:
	}
}

func (sess *Session) notifyTargets(bitrate uint64) {
	sess.notifyProbe(sess.probeTargetsCh, ProbeResult{Bitrate: bitrate})
}

// startProbeMonitorOnce starts the bitrate monitor goroutine the first time a
// peer opens a probe stream to this session. Sessions that are never probed
// (the common subscriber case in high-fan-out) never start it — one fewer
// goroutine per session, preserving EstimatedBitrate via lazy Stats() sampling.
func (sess *Session) startProbeMonitorOnce() {
	sess.probeMonitorOnce.Do(func() {
		if sess.bitrateTracker.provider != nil {
			sess.bitrateTracker.monitorRunning.Store(true)
			sess.wg.Go(func() { sess.detectBitrateChanges(sess.bitrateTracker.provider) })
		}
	})
}

func (sess *Session) detectBitrateChanges(provider probeStatsProvider) {
	sess.bitrateTracker.monitor(sess.ctx, sess.config.probeInterval(), provider, func(bitrate, rtt uint64) {
		sess.incomingProbeMu.Lock()
		stream := sess.incomingProbeStream
		sess.incomingProbeMu.Unlock()
		if stream == nil {
			return
		}

		err := message.ProbeMessage{
			Bitrate: bitrate,
			RTT:     rtt,
		}.Encode(stream)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				sess.logError("failed to send periodic probe", err)
			}
		}
	})
}

type probeStatsProvider interface {
	ConnectionStats() quic.ConnectionStats
}

type bitrateTracker struct {
	maxAge   time.Duration
	maxDelta float64

	// bitrate measurement state
	initialized bool
	bytesSent   uint64
	sampleTime  time.Time

	// throttle state
	estimatedBitrate atomic.Uint64
	lastSentBitrate  atomic.Uint64
	lastSentAt       time.Time

	mu       sync.Mutex         // guards non-atomic fields (initialized, bytesSent, sampleTime, lastSentAt)
	provider probeStatsProvider // connection-stats source; nil if the conn exposes none

	// monitorRunning is set once the background monitor goroutine starts (a
	// probe stream arrived). While set, the monitor owns the sampling baseline
	// and keeps estimatedBitrate fresh, so getEstimatedBitrate reads it
	// passively instead of sampling — otherwise a Stats() call would consume the
	// monitor's byte-delta window and understate its next writeback to the prober.
	monitorRunning atomic.Bool
}

// newBitrateTracker builds a tracker for a session. provider is nil when the
// connection exposes no stats (some WebTransport conns, test fakes); such a
// tracker stays inert — EstimatedBitrate stays zero and the monitor never runs.
func newBitrateTracker(config *Config, provider probeStatsProvider) bitrateTracker {
	return bitrateTracker{
		maxAge:   config.probeMaxAge(),
		maxDelta: config.probeMaxDelta(),
		provider: provider,
	}
}

func (t *bitrateTracker) monitor(ctx context.Context, interval time.Duration, provider probeStatsProvider, onProbe func(bitrate, rtt uint64)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			stats := provider.ConnectionStats()
			bitrate, ok := t.next(stats, now)
			if !ok {
				continue
			}

			if onProbe != nil {
				onProbe(bitrate, uint64(stats.SmoothedRTT.Milliseconds()))
			}
		}
	}
}

// next takes one bitrate sample. It returns the measured bitrate and whether
// to notify the prober (first sample, maxAge elapsed, or a large-enough
// delta). measureBitrate already stored estimatedBitrate, so notifying only
// advances the throttle bookkeeping that gates how often we write back to the
// prober.
func (t *bitrateTracker) next(stats quic.ConnectionStats, now time.Time) (uint64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	bitrate := t.measureBitrate(stats, now)

	notify := t.lastSentAt.IsZero() ||
		now.Sub(t.lastSentAt) >= t.maxAge ||
		hasDelta(t.lastSentBitrate.Load(), bitrate, t.maxDelta)
	if notify {
		t.lastSentBitrate.Store(bitrate)
		t.lastSentAt = now
	}
	return bitrate, notify
}

// record stores a bitrate sample from outside the monitor loop (e.g. a
// peer-reported PROBE result) and locks t.mu itself, so callers need not.
func (t *bitrateTracker) record(bitrate uint64, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.estimatedBitrate.Store(bitrate)
	t.lastSentBitrate.Store(bitrate)
	t.lastSentAt = now
}

func (t *bitrateTracker) measureBitrate(stats quic.ConnectionStats, now time.Time) uint64 {
	if !t.initialized {
		t.initialized = true
		t.bytesSent = stats.BytesSent
		t.sampleTime = now
		return t.estimatedBitrate.Load()
	}

	elapsed := now.Sub(t.sampleTime)
	if elapsed <= 0 {
		return t.estimatedBitrate.Load()
	}

	bytesSent := stats.BytesSent
	var bytesDelta uint64
	if bytesSent >= t.bytesSent {
		bytesDelta = bytesSent - t.bytesSent
	}
	t.bytesSent = bytesSent
	t.sampleTime = now

	bitrate := uint64(float64(bytesDelta) * 8 / elapsed.Seconds())
	t.estimatedBitrate.Store(bitrate)
	return bitrate
}

func (t *bitrateTracker) getEstimatedBitrate() uint64 {
	// When the monitor goroutine is running it owns the sampling baseline and
	// keeps estimatedBitrate fresh; read it passively so Stats() does not consume
	// the monitor's byte-delta window. This also covers the nil-provider case
	// (no monitor, no lazy sampling — estimatedBitrate stays whatever it was).
	if t.provider == nil || t.monitorRunning.Load() {
		return t.estimatedBitrate.Load()
	}
	// Lazy sampling: no monitor is running (a never-probed session), so compute
	// EstimatedBitrate on demand from local connection stats — this replaces the
	// eager background monitor for subscribers. Stats() is intended to be called
	// at monitoring cadence, not per-frame: each call samples over the window
	// elapsed since the last call, so very frequent polling yields noisy values.
	now := time.Now()
	stats := t.provider.ConnectionStats()
	t.mu.Lock()
	defer t.mu.Unlock()
	// measureBitrate updates estimatedBitrate directly. We deliberately do NOT
	// call record() here: that would also mutate the monitor's probe-writeback
	// throttle (lastSentAt/lastSentBitrate) and suppress responses to probers,
	// which Stats() has no business touching.
	return t.measureBitrate(stats, now)
}

func hasDelta(oldVal, newVal uint64, maxDelta float64) bool {
	if oldVal == 0 {
		return newVal != 0
	}
	var diff float64
	if newVal >= oldVal {
		diff = float64(newVal - oldVal)
	} else {
		diff = float64(oldVal - newVal)
	}
	return diff/float64(oldVal) >= maxDelta
}

func (sess *Session) handleGoawayStream(stream transport.Stream) error {
	var gm message.GoawayMessage
	err := gm.Decode(stream)
	if err != nil {
		if errors.Is(err, message.ErrNewSessionURITooLong) {
			sess.terminateProtocolViolation("GOAWAY new session URI too long")
		}
		return err
	}
	// moq-lite-06 §7.18: more than one GOAWAY is a protocol violation. Only a
	// GOAWAY that decoded counts, so a stream reset mid-message does not use
	// up the one the peer may send.
	if !sess.goawayReceived.CompareAndSwap(false, true) {
		sess.terminateProtocolViolation("duplicate GOAWAY")
		return nil
	}
	// Only a server may redirect: a client cannot tell a server where to
	// connect.
	if sess.server && gm.NewSessionURI != "" {
		sess.terminateProtocolViolation("GOAWAY with a new session URI sent to a server")
		return nil
	}

	if sess.onGoaway != nil {
		sess.onGoaway(gm.NewSessionURI)
	}

	// Wait for the sender to FIN (close the send direction) indicating
	// the sender is ready to terminate the session.
	_, _ = io.Copy(io.Discard, stream)

	return nil
}
