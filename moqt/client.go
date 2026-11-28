package moqt

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultGoawayGrace  = 2 * time.Second
	maxGoawayMigrations = 10
	maxAcquireAttempts  = 16
)

func alwaysStopRedirect(Redirect, []Redirect) error {
	return ErrStopRedirect
}

type resolvedTarget struct {
	uri  string
	path BroadcastPath
	name TrackName
}

// Client is a content-oriented MOQ client that pools sessions across relay
// URIs, follows same-session and cross-session redirects under one policy hook,
// drains sessions across GOAWAY migrations, publishes broadcasts via per-session
// TrackMuxes, and surfaces discovered broadcasts as RemoteBroadcast handles.
//
// The zero value is ready to use. Calls on a closed Client return
// ErrClientClosed.
type Client struct {
	// Dialer establishes new sessions. If nil, a zero-value Dialer is used.
	// Client copies Dialer per dial, replacing CheckRedirect and OnGoaway and
	// passing an isolated TrackMux created per session so local DefaultMux
	// tracks and tracks published on other sessions are never exposed over
	// redirected sessions.
	Dialer *Dialer

	// CheckRedirect decides whether Subscribe follows a redirect (either within
	// the same session when to.URI == "" or to another session when to.URI !=
	// ""). via[0] holds the initial request {URI, BroadcastPath, TrackName},
	// followed by each redirect already followed, oldest first, as a copy.
	// Returning ErrStopRedirect makes Subscribe return *RedirectError; any
	// other non-nil error is joined with one.
	//
	// If nil, Client follows up to two same-session redirects (returning
	// ErrTooManyRedirects on the third) and stops on any cross-session redirect
	// with a *RedirectError without dialing the target URI. Whatever
	// CheckRedirect returns, Client stops after ten redirects.
	CheckRedirect CheckRedirectFunc

	// OnSession is called once after a new session is dialed before any request
	// uses it, for instance to present credentials via Session.Auth. Returning an
	// error closes the session and fails the dial.
	OnSession func(ctx context.Context, uri string, sess *Session) error

	// OnGoaway is called after a pooled session receives a GOAWAY message and
	// has been moved into draining state.
	OnGoaway func(uri, newSessionURI string)

	// IdleTimeout bounds how long a pooled session with no active streams stays
	// open before being closed. Zero keeps idle sessions open until Close,
	// CloseIdleSessions, or peer close.
	IdleTimeout time.Duration

	mu          sync.Mutex
	closed      bool
	closeCtx    context.Context
	closeCancel context.CancelFunc
	sessions    map[string]*pooledSession
	draining    map[*pooledSession]struct{}
	dialing     map[string]*dialCall
	migrations  map[string]string
	goawayGrace time.Duration // 0 uses defaultGoawayGrace; overridden in tests
}

type pooledSession struct {
	key        string
	sess       *Session
	mux        *TrackMux
	refs       int
	draining   bool
	closed     bool
	idleTimer  *time.Timer
	stopEvict  func() bool
	goawayOnce sync.Once
	goawayCh   chan struct{}
	goawayURI  string
}

type dialCall struct {
	done chan struct{}
	ps   *pooledSession
	err  error
}

func (c *Client) initLocked() {
	if c.closeCtx == nil {
		c.closeCtx, c.closeCancel = context.WithCancel(context.Background())
	}
	if c.sessions == nil {
		c.sessions = make(map[string]*pooledSession)
		c.draining = make(map[*pooledSession]struct{})
		c.dialing = make(map[string]*dialCall)
		c.migrations = make(map[string]string)
	}
}

func (c *Client) gracePeriod() time.Duration {
	if c.goawayGrace > 0 {
		return c.goawayGrace
	}
	return defaultGoawayGrace
}

func (c *Client) baseDialer() Dialer {
	if c.Dialer != nil {
		return *c.Dialer
	}
	return Dialer{}
}

func (c *Client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *Client) resolveMigrationLocked(key string) string {
	cur := key
	var seen map[string]struct{}
	for range maxGoawayMigrations {
		next, ok := c.migrations[cur]
		if !ok || next == "" || next == cur {
			return cur
		}
		if seen == nil {
			seen = map[string]struct{}{key: {}}
		}
		if _, visited := seen[next]; visited {
			return cur
		}
		seen[next] = struct{}{}
		cur = next
	}
	return cur
}

func (c *Client) acquireSession(ctx context.Context, rawURL string) (*pooledSession, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u, err := normalizeDialURL(rawURL)
	if err != nil {
		return nil, err
	}
	key := u.String()

	for range maxAcquireAttempts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		c.mu.Lock()
		c.initLocked()
		if c.closed {
			c.mu.Unlock()
			return nil, ErrClientClosed
		}

		targetKey := c.resolveMigrationLocked(key)
		if ps := c.sessions[targetKey]; ps != nil && !ps.draining && !ps.closed && ps.sess != nil && ps.sess.Context().Err() == nil {
			ps.refs++
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			c.mu.Unlock()
			return ps, nil
		}

		call := c.dialing[targetKey]
		var isLeader bool
		if call == nil {
			call = &dialCall{done: make(chan struct{})}
			c.dialing[targetKey] = call
			isLeader = true
		}
		c.mu.Unlock()

		if isLeader {
			go func() {
				ps, dialErr := c.dialAndInstall(targetKey)
				c.mu.Lock()
				if dialErr != nil && targetKey != key && c.migrations[key] == targetKey {
					delete(c.migrations, key)
				}
				if c.dialing[targetKey] == call {
					delete(c.dialing, targetKey)
				}
				c.mu.Unlock()
				call.ps = ps
				call.err = dialErr
				close(call.done)
			}()
		}

		select {
		case <-call.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}

		if call.err != nil {
			return nil, call.err
		}

		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, ErrClientClosed
		}
		ps := call.ps
		if ps != nil && !ps.closed && !ps.draining && ps.sess != nil && ps.sess.Context().Err() == nil {
			ps.refs++
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			c.mu.Unlock()
			return ps, nil
		}
		c.mu.Unlock()
	}

	return nil, errors.New("moqt: session migrated or closed before becoming ready")
}

func (c *Client) dialAndInstall(targetKey string) (*pooledSession, error) {
	mux := NewTrackMux(0)
	ps := &pooledSession{
		key:      targetKey,
		mux:      mux,
		goawayCh: make(chan struct{}),
	}

	d := c.baseDialer()
	origOnGoaway := d.OnGoaway
	d.CheckRedirect = alwaysStopRedirect
	d.OnGoaway = func(newURI string) {
		if origOnGoaway != nil {
			origOnGoaway(newURI)
		}
		c.handleGoaway(ps, newURI)
	}

	c.mu.Lock()
	dialCtx := c.closeCtx
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, ErrClientClosed
	}

	// Never pass nil TrackMux: newSession substitutes DefaultMux when nil, which
	// would expose local publications to any redirected relay.
	sess, err := d.Dial(dialCtx, targetKey, mux)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	ps.sess = sess
	if c.closed || ps.draining {
		wasClosed := c.closed
		ps.closed = true
		c.mu.Unlock()
		_ = sess.CloseWithError(NoError, "") // not actionable: best-effort cleanup of abandoned dial session
		if wasClosed {
			return nil, ErrClientClosed
		}
		return ps, nil
	}
	c.mu.Unlock()

	if c.OnSession != nil {
		if err := c.OnSession(dialCtx, targetKey, sess); err != nil {
			_ = sess.CloseWithError(NoError, "") // not actionable: best-effort cleanup of abandoned dial session
			return nil, err
		}
	}

	c.mu.Lock()
	if c.closed || ps.draining || sess.Context().Err() != nil {
		wasClosed := c.closed
		ps.closed = true
		c.mu.Unlock()
		_ = sess.CloseWithError(NoError, "") // not actionable: best-effort cleanup of abandoned dial session
		if wasClosed {
			return nil, ErrClientClosed
		}
		return ps, nil
	}

	c.sessions[targetKey] = ps
	ps.stopEvict = context.AfterFunc(sess.Context(), func() {
		c.evictSession(ps)
	})
	if c.IdleTimeout > 0 {
		idleTimeout := c.IdleTimeout
		ps.idleTimer = time.AfterFunc(idleTimeout, func() {
			c.closeIfIdle(ps)
		})
	}
	c.mu.Unlock()
	return ps, nil
}

func closePooledSession(ps *pooledSession) {
	if ps == nil || ps.sess == nil {
		return
	}
	if ps.stopEvict != nil {
		ps.stopEvict()
	}
	_ = ps.sess.CloseWithError(NoError, "") // not actionable: best-effort teardown of pooled session
}

func (c *Client) releaseSession(ps *pooledSession) {
	if ps == nil {
		return
	}

	var toClose *pooledSession

	c.mu.Lock()
	if ps.refs > 0 {
		ps.refs--
	}
	if ps.refs == 0 && !ps.closed {
		if ps.draining {
			delete(c.draining, ps)
			ps.closed = true
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			toClose = ps
		} else if c.IdleTimeout > 0 && c.sessions[ps.key] == ps && !c.closed {
			idleTimeout := c.IdleTimeout
			ps.idleTimer = time.AfterFunc(idleTimeout, func() {
				c.closeIfIdle(ps)
			})
		}
	}
	c.mu.Unlock()

	closePooledSession(toClose)
}

func (c *Client) closeIfIdle(ps *pooledSession) {
	var toClose *pooledSession

	c.mu.Lock()
	if ps.refs == 0 && !ps.closed {
		if c.sessions[ps.key] == ps {
			delete(c.sessions, ps.key)
		}
		delete(c.draining, ps)
		ps.closed = true
		ps.idleTimer = nil
		toClose = ps
	}
	c.mu.Unlock()

	closePooledSession(toClose)
}

func (c *Client) evictSession(ps *pooledSession) {
	c.mu.Lock()
	if c.sessions[ps.key] == ps {
		delete(c.sessions, ps.key)
	}
	delete(c.draining, ps)
	if ps.idleTimer != nil {
		ps.idleTimer.Stop()
		ps.idleTimer = nil
	}
	ps.closed = true
	c.mu.Unlock()
}

func (c *Client) handleGoaway(ps *pooledSession, newSessionURI string) {
	normURI := ""
	if newSessionURI != "" {
		if u, err := normalizeDialURL(newSessionURI); err == nil {
			normURI = u.String()
		}
	}

	var toClose *pooledSession

	c.mu.Lock()
	if ps.draining {
		c.mu.Unlock()
		return
	}
	ps.draining = true
	if ps.idleTimer != nil {
		ps.idleTimer.Stop()
		ps.idleTimer = nil
	}
	if c.sessions[ps.key] == ps {
		delete(c.sessions, ps.key)
	}
	if normURI != "" && normURI != ps.key {
		c.migrations[ps.key] = normURI
	}
	if !ps.closed && ps.sess != nil {
		if ps.refs == 0 {
			ps.closed = true
			toClose = ps
		} else {
			c.draining[ps] = struct{}{}
		}
	}
	c.mu.Unlock()

	ps.goawayOnce.Do(func() {
		ps.goawayURI = normURI
		close(ps.goawayCh)
	})

	if c.OnGoaway != nil {
		c.OnGoaway(ps.key, normURI)
	}

	closePooledSession(toClose)
}

// Session returns a pooled active Session for rawURL, dialing one if needed.
// It is an escape hatch to the low-level Session API; streams opened directly
// on the returned Session are not reference-counted by Client.
func (c *Client) Session(ctx context.Context, rawURL string) (*Session, error) {
	ps, err := c.acquireSession(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	sess := ps.sess
	c.releaseSession(ps)
	return sess, nil
}

// CloseIdleSessions closes all pooled and draining sessions that currently have
// zero active Client subscriptions, fetches, discoveries, or publications.
func (c *Client) CloseIdleSessions() {
	var toClose []*pooledSession

	c.mu.Lock()
	for k, ps := range c.sessions {
		if ps.refs == 0 && !ps.closed {
			delete(c.sessions, k)
			ps.closed = true
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			if ps.sess != nil {
				toClose = append(toClose, ps)
			}
		}
	}
	for ps := range c.draining {
		if ps.refs == 0 && !ps.closed {
			delete(c.draining, ps)
			ps.closed = true
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			if ps.sess != nil {
				toClose = append(toClose, ps)
			}
		}
	}
	c.mu.Unlock()

	for _, ps := range toClose {
		closePooledSession(ps)
	}
}

// Close closes the Client and every pooled or draining session. Further calls to
// Client methods return ErrClientClosed.
func (c *Client) Close() error {
	var toClose []*pooledSession

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.initLocked()
	c.closed = true
	c.closeCancel()
	for k, ps := range c.sessions {
		delete(c.sessions, k)
		if !ps.closed {
			ps.closed = true
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			if ps.sess != nil {
				toClose = append(toClose, ps)
			}
		}
	}
	for ps := range c.draining {
		delete(c.draining, ps)
		if !ps.closed {
			ps.closed = true
			if ps.idleTimer != nil {
				ps.idleTimer.Stop()
				ps.idleTimer = nil
			}
			if ps.sess != nil {
				toClose = append(toClose, ps)
			}
		}
	}
	c.mu.Unlock()

	var errs []error
	for _, ps := range toClose {
		if ps.stopEvict != nil {
			ps.stopEvict()
		}
		if err := ps.sess.CloseWithError(NoError, ""); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Client) allowRedirect(to Redirect, via []Redirect) error {
	followed := max(len(via)-1, 0)
	if followed >= maxRedirects {
		return ErrTooManyRedirects
	}
	if c.CheckRedirect != nil {
		return c.CheckRedirect(to, slices.Clone(via))
	}
	if to.URI != "" {
		return ErrStopRedirect
	}
	if followed >= defaultMaxRedirects {
		return ErrTooManyRedirects
	}
	return nil
}

// Subscribe subscribes to a track using a pooled session for rawURL, following
// same-session and cross-session redirects as Client.CheckRedirect permits.
func (c *Client) Subscribe(ctx context.Context, rawURL string, path BroadcastPath, name TrackName, config *SubscribeConfig) (*TrackReader, error) {
	tr, _, err := c.subscribe(ctx, rawURL, path, name, config)
	return tr, err
}

func (c *Client) subscribe(ctx context.Context, rawURL string, path BroadcastPath, name TrackName, config *SubscribeConfig) (*TrackReader, resolvedTarget, error) {
	if ctx == nil {
		return nil, resolvedTarget{}, errors.New("nil context")
	}
	if !isValidPath(path) {
		return nil, resolvedTarget{}, fmt.Errorf("invalid broadcast path: %q", path)
	}
	if _, err := normalizeDialURL(rawURL); err != nil {
		return nil, resolvedTarget{}, err
	}

	curURL := rawURL
	curPath := path
	curName := name
	var via []Redirect

	for {
		ps, err := c.acquireSession(ctx, curURL)
		if err != nil {
			return nil, resolvedTarget{}, err
		}

		tr, err := ps.sess.Subscribe(ctx, curPath, curName, config)
		if err == nil {
			releaseOnce := sync.OnceFunc(func() { c.releaseSession(ps) })
			stopCtx := context.AfterFunc(tr.Context(), releaseOnce)
			tr.trackMu.Lock()
			prevOnClose := tr.onCloseFunc
			tr.onCloseFunc = func() {
				if prevOnClose != nil {
					prevOnClose()
				}
				stopCtx()
				releaseOnce()
			}
			tr.trackMu.Unlock()
			return tr, resolvedTarget{uri: ps.key, path: tr.BroadcastPath, name: tr.TrackName}, nil
		}
		c.releaseSession(ps)

		re, ok := errors.AsType[*RedirectError](err)
		if !ok {
			return nil, resolvedTarget{}, err
		}

		if len(via) == 0 {
			via = []Redirect{{URI: ps.key, BroadcastPath: curPath, TrackName: curName}}
		}
		to := re.Redirect
		if err := c.allowRedirect(to, via); err != nil {
			if errors.Is(err, ErrStopRedirect) {
				return nil, resolvedTarget{}, &RedirectError{Redirect: to}
			}
			return nil, resolvedTarget{}, fmt.Errorf("%w: %w", err, &RedirectError{Redirect: to})
		}
		if err := to.validate(); err != nil {
			return nil, resolvedTarget{}, fmt.Errorf("%w: %w", err, &RedirectError{Redirect: to})
		}
		if to.URI != "" {
			if _, err := normalizeDialURL(to.URI); err != nil {
				return nil, resolvedTarget{}, fmt.Errorf("%w: %w", err, &RedirectError{Redirect: to})
			}
			curURL = to.URI
		}

		via = append(slices.Clip(via), to)
		curPath = to.BroadcastPath
		curName = to.TrackName
	}
}

// Fetch requests a single group of a track using a pooled session for rawURL.
func (c *Client) Fetch(ctx context.Context, rawURL string, req *FetchRequest) (*GroupReader, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if req == nil {
		return nil, errors.New("moqt: nil fetch request")
	}
	if !isValidPath(req.BroadcastPath) {
		return nil, fmt.Errorf("invalid broadcast path: %q", req.BroadcastPath)
	}

	ps, err := c.acquireSession(ctx, rawURL)
	if err != nil {
		return nil, err
	}

	gr, err := ps.sess.Fetch(req.WithContext(ctx))
	if err != nil {
		c.releaseSession(ps)
		return nil, err
	}

	var stopOnce sync.Once
	var stopCtx, stopSess func() bool
	ready := make(chan struct{})
	release := func() {
		stopOnce.Do(func() {
			<-ready
			stopCtx()
			stopSess()
			c.releaseSession(ps)
		})
	}
	stopCtx = context.AfterFunc(ctx, release)
	stopSess = context.AfterFunc(ps.sess.Context(), release)
	close(ready)
	gr.onDone = release
	return gr, nil
}

// TrackInfo queries immutable publisher properties for a track using a pooled
// session for rawURL.
func (c *Client) TrackInfo(ctx context.Context, rawURL string, path BroadcastPath, name TrackName) (*PublishInfo, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if !isValidPath(path) {
		return nil, fmt.Errorf("invalid broadcast path: %q", path)
	}
	ps, err := c.acquireSession(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	defer c.releaseSession(ps)

	return ps.sess.TrackInfo(ctx, path, name)
}

// Broadcast returns a RemoteBroadcast handle bound to (rawURL, path) without
// waiting for an announcement. It panics if path is not a valid broadcast path.
func (c *Client) Broadcast(rawURL string, path BroadcastPath) *RemoteBroadcast {
	if !isValidPath(path) {
		panic(fmt.Sprintf("moqt: invalid broadcast path: %q", path))
	}
	u, err := normalizeDialURL(rawURL)
	uri := rawURL
	if err == nil {
		uri = u.String()
	}

	c.mu.Lock()
	c.initLocked()
	closeCtx := c.closeCtx
	closed := c.closed
	c.mu.Unlock()

	rb := newRemoteBroadcast(c, uri, path)
	if closed {
		rb.end()
		return rb
	}
	rb.stopClient = context.AfterFunc(closeCtx, rb.end)
	return rb
}

type annResult struct {
	ann *Announcement
	err error
}

// Discover subscribes to announcements matching prefix at rawURL and yields each
// newly active broadcast as a RemoteBroadcast handle. When the session receives
// GOAWAY, Discover migrates to the new session and rebinds active handles
// seamlessly without yielding duplicate entries.
func (c *Client) Discover(ctx context.Context, rawURL string, prefix string) iter.Seq2[*RemoteBroadcast, error] {
	return func(yield func(*RemoteBroadcast, error) bool) {
		if ctx == nil {
			yield(nil, errors.New("nil context"))
			return
		}
		if !isValidPrefix(prefix) {
			yield(nil, fmt.Errorf("moqt: invalid prefix: %q", prefix))
			return
		}
		u, err := normalizeDialURL(rawURL)
		if err != nil {
			yield(nil, err)
			return
		}

		c.mu.Lock()
		c.initLocked()
		closeCtx := c.closeCtx
		closed := c.closed
		grace := c.gracePeriod()
		c.mu.Unlock()
		if closed {
			yield(nil, ErrClientClosed)
			return
		}

		curURI := u.String()
		curPS, err := c.acquireSession(ctx, curURI)
		if err != nil {
			yield(nil, err)
			return
		}
		curAR, err := curPS.sess.AcceptAnnounce(prefix)
		if err != nil {
			c.releaseSession(curPS)
			yield(nil, err)
			return
		}

		var activeMu sync.Mutex
		active := make(map[BroadcastPath]*RemoteBroadcast)

		startPump := func(ar *AnnouncementReader) (<-chan annResult, func()) {
			pumpCtx, pumpCancel := context.WithCancel(closeCtx)
			ch := make(chan annResult, 1)
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					ann, rErr := ar.ReceiveAnnouncement(pumpCtx)
					if rErr != nil {
						select {
						case ch <- annResult{err: rErr}:
						case <-pumpCtx.Done():
						}
						return
					}
					select {
					case ch <- annResult{ann: ann}:
					case <-pumpCtx.Done():
						return
					}
				}
			}()
			stop := func() {
				pumpCancel()
				_ = ar.Close() // not actionable: closing reader to unblock ReceiveAnnouncement on shutdown
				<-done
			}
			return ch, stop
		}

		annCh, stopPump := startPump(curAR)
		var graceTimer *time.Timer
		var graceCh <-chan time.Time
		stopGrace := func() {
			if graceTimer != nil {
				graceTimer.Stop()
				graceTimer = nil
				graceCh = nil
			}
		}

		defer func() {
			stopGrace()
			stopPump()
			c.releaseSession(curPS)
			activeMu.Lock()
			remaining := make([]*RemoteBroadcast, 0, len(active))
			for path, rb := range active {
				delete(active, path)
				remaining = append(remaining, rb)
			}
			activeMu.Unlock()
			for _, rb := range remaining {
				rb.end()
			}
		}()

		bindAnnouncement := func(rb *RemoteBroadcast, ann *Announcement) {
			rb.bind(ann, func() {
				activeMu.Lock()
				cur := active[ann.BroadcastPath()]
				if cur == rb && rb.isBoundTo(ann) {
					delete(active, ann.BroadcastPath())
					activeMu.Unlock()
					rb.end()
					return
				}
				activeMu.Unlock()
			})
		}

		migrate := func() error {
			activeMu.Lock()
			for _, rb := range active {
				rb.markMigrating()
			}
			activeMu.Unlock()

			stopPump()
			nextURI := curPS.goawayURI
			if nextURI == "" {
				nextURI = curURI
			}
			nextPS, mErr := c.acquireSession(ctx, nextURI)
			if mErr != nil {
				return mErr
			}
			nextAR, mErr := nextPS.sess.AcceptAnnounce(prefix)
			if mErr != nil {
				c.releaseSession(nextPS)
				return mErr
			}

			c.releaseSession(curPS)
			curPS = nextPS
			curAR = nextAR
			curURI = nextPS.key
			annCh, stopPump = startPump(curAR)

			stopGrace()
			graceTimer = time.NewTimer(grace)
			graceCh = graceTimer.C
			return nil
		}

		yieldMigrateErr := func(mErr error) {
			if ctx.Err() != nil {
				return
			}
			if closeCtx.Err() != nil {
				yield(nil, ErrClientClosed)
				return
			}
			yield(nil, mErr)
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-closeCtx.Done():
				yield(nil, ErrClientClosed)
				return
			case <-curPS.goawayCh:
				if err := migrate(); err != nil {
					yieldMigrateErr(err)
					return
				}
			case <-graceCh:
				stopGrace()
				activeMu.Lock()
				var expired []*RemoteBroadcast
				for path, rb := range active {
					if rb.isMigrating() {
						delete(active, path)
						expired = append(expired, rb)
					}
				}
				activeMu.Unlock()
				for _, rb := range expired {
					rb.end()
				}
			case res := <-annCh:
				if res.err != nil {
					if ctx.Err() != nil {
						return
					}
					if closeCtx.Err() != nil {
						yield(nil, ErrClientClosed)
						return
					}
					select {
					case <-curPS.goawayCh:
						if err := migrate(); err != nil {
							yieldMigrateErr(err)
							return
						}
						continue
					default:
					}
					yield(nil, res.err)
					return
				}

				ann := res.ann
				path := ann.BroadcastPath()

				activeMu.Lock()
				if existing := active[path]; existing != nil && existing.IsActive() {
					existing.setOriginURI(curPS.key)
					bindAnnouncement(existing, ann)
					activeMu.Unlock()
					continue
				}

				rb := newRemoteBroadcast(c, curPS.key, path)
				rb.stopClient = context.AfterFunc(closeCtx, rb.end)
				bindAnnouncement(rb, ann)
				active[path] = rb
				activeMu.Unlock()

				if !yield(rb, nil) {
					return
				}
			}
		}
	}
}

// RemoteBroadcast represents a discovered or directly addressed remote broadcast.
// It remembers redirect resolutions across Subscribe calls so subsequent
// FetchGroup and TrackInfo calls reach the resolved relay and path without the
// caller tracking redirects manually.
type RemoteBroadcast struct {
	client *Client
	path   BroadcastPath

	mu             sync.Mutex
	originURI      string
	resolvedURI    string
	resolvedPath   BroadcastPath
	resolvedTracks map[TrackName]resolvedTarget

	boundAnn   *Announcement
	migrating  bool
	stopAnn    func() bool
	stopClient func() bool

	active  atomic.Bool
	endOnce sync.Once
	doneCh  chan struct{}
}

func newRemoteBroadcast(client *Client, uri string, path BroadcastPath) *RemoteBroadcast {
	rb := &RemoteBroadcast{
		client:       client,
		path:         path,
		originURI:    uri,
		resolvedURI:  uri,
		resolvedPath: path,
		doneCh:       make(chan struct{}),
	}
	rb.active.Store(true)
	return rb
}

// URI returns the current origin session URI for this broadcast.
func (b *RemoteBroadcast) URI() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.originURI
}

// BroadcastPath returns the origin broadcast path of this broadcast.
func (b *RemoteBroadcast) BroadcastPath() BroadcastPath {
	return b.path
}

// ResolvedURI returns the session URI most recently resolved by Subscribe, or
// the origin URI before any Subscribe completes.
func (b *RemoteBroadcast) ResolvedURI() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.resolvedURI
}

// ResolvedBroadcastPath returns the broadcast path most recently resolved by
// Subscribe, or the origin broadcast path before any Subscribe completes.
func (b *RemoteBroadcast) ResolvedBroadcastPath() BroadcastPath {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.resolvedPath
}

// Done returns a channel that is closed when the broadcast's announcement ends
// or its Client closes.
func (b *RemoteBroadcast) Done() <-chan struct{} {
	return b.doneCh
}

// IsActive reports whether the broadcast is still considered active.
func (b *RemoteBroadcast) IsActive() bool {
	return b.active.Load()
}

func (b *RemoteBroadcast) setOriginURI(uri string) {
	b.mu.Lock()
	if b.resolvedURI == b.originURI {
		b.resolvedURI = uri
	}
	b.originURI = uri
	b.mu.Unlock()
}

func (b *RemoteBroadcast) markMigrating() {
	b.mu.Lock()
	b.migrating = true
	if b.stopAnn != nil {
		b.stopAnn()
		b.stopAnn = nil
	}
	b.mu.Unlock()
}

func (b *RemoteBroadcast) isMigrating() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.migrating
}

func (b *RemoteBroadcast) isBoundTo(ann *Announcement) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.boundAnn == ann && !b.migrating
}

func (b *RemoteBroadcast) bind(ann *Announcement, onEnd func()) {
	b.mu.Lock()
	if b.stopAnn != nil {
		b.stopAnn()
	}
	b.boundAnn = ann
	b.migrating = false
	b.stopAnn = ann.AfterFunc(onEnd)
	b.mu.Unlock()
}

func (b *RemoteBroadcast) end() {
	b.endOnce.Do(func() {
		b.active.Store(false)
		b.mu.Lock()
		if b.stopAnn != nil {
			b.stopAnn()
			b.stopAnn = nil
		}
		if b.stopClient != nil {
			b.stopClient()
			b.stopClient = nil
		}
		b.mu.Unlock()
		close(b.doneCh)
	})
}

func (b *RemoteBroadcast) resolveForTrack(name TrackName) (string, BroadcastPath, TrackName) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if target, ok := b.resolvedTracks[name]; ok {
		return target.uri, target.path, target.name
	}
	return b.resolvedURI, b.resolvedPath, name
}

// Subscribe subscribes to the named track on this broadcast, following
// redirects and remembering the resolved target for subsequent FetchGroup and
// TrackInfo calls.
func (b *RemoteBroadcast) Subscribe(ctx context.Context, name TrackName, config *SubscribeConfig) (*TrackReader, error) {
	uri := b.URI()
	tr, target, err := b.client.subscribe(ctx, uri, b.path, name, config)
	if err != nil {
		return nil, err
	}

	b.mu.Lock()
	b.resolvedURI = target.uri
	b.resolvedPath = target.path
	if b.resolvedTracks == nil {
		b.resolvedTracks = make(map[TrackName]resolvedTarget)
	}
	b.resolvedTracks[name] = target
	b.mu.Unlock()

	return tr, nil
}

// FetchGroup fetches a single group of the named track, targeting the relay and
// path resolved by Subscribe when available.
func (b *RemoteBroadcast) FetchGroup(ctx context.Context, name TrackName, seq GroupSequence) (*GroupReader, error) {
	uri, path, trackName := b.resolveForTrack(name)
	return b.client.Fetch(ctx, uri, &FetchRequest{
		BroadcastPath: path,
		TrackName:     trackName,
		GroupSequence: seq,
	})
}

// TrackInfo queries publisher properties for the named track, targeting the
// relay and path resolved by Subscribe when available.
func (b *RemoteBroadcast) TrackInfo(ctx context.Context, name TrackName) (*PublishInfo, error) {
	uri, path, trackName := b.resolveForTrack(name)
	return b.client.TrackInfo(ctx, uri, path, trackName)
}

// Publish announces path on a pooled session for rawURL and serves incoming
// track subscriptions with handler. The publication stays active across GOAWAY
// migrations until Publication.Close, supersession by another publication at
// the same (url, path), session termination, or Client.Close.
func (c *Client) Publish(ctx context.Context, rawURL string, path BroadcastPath, handler TrackHandler) (*Publication, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if !isValidPath(path) {
		return nil, fmt.Errorf("invalid broadcast path: %q", path)
	}
	if err := validateTrackHandler(handler); err != nil {
		return nil, err
	}
	if _, err := normalizeDialURL(rawURL); err != nil {
		return nil, err
	}

	ps, err := c.acquireSession(ctx, rawURL)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.initLocked()
	closed := c.closed
	closeCtx := c.closeCtx
	c.mu.Unlock()
	if closed {
		c.releaseSession(ps)
		return nil, ErrClientClosed
	}

	pubCtx, pubCancel := context.WithCancel(closeCtx)
	pub := &Publication{
		client:       c,
		path:         path,
		handler:      handler,
		pubCtx:       pubCtx,
		pubCancel:    pubCancel,
		uri:          ps.key,
		curPS:        ps,
		doneCh:       make(chan struct{}),
		monitorDone:  make(chan struct{}),
		supersededCh: make(chan struct{}),
	}
	pub.active.Store(true)

	ann, endAnn := NewAnnouncement(pubCtx, path)
	stopAnn := ann.AfterFunc(func() { pub.onAnnouncementEnded(ann) })

	pub.mu.Lock()
	pub.curAnn = ann
	pub.endAnn = endAnn
	pub.stopAnn = stopAnn
	pub.mu.Unlock()

	ps.mux.Announce(ann, handler)

	go pub.monitor()
	return pub, nil
}

// PublishFunc registers a handler function to serve path on a pooled session
// for rawURL. It is a convenience wrapper around Publish.
func (c *Client) PublishFunc(ctx context.Context, rawURL string, path BroadcastPath, f func(*TrackWriter)) (*Publication, error) {
	return c.Publish(ctx, rawURL, path, TrackHandlerFunc(f))
}

// Publication represents an active broadcast publication managed by Client.
type Publication struct {
	client    *Client
	path      BroadcastPath
	handler   TrackHandler
	pubCtx    context.Context
	pubCancel context.CancelFunc

	opMu sync.Mutex // serializes Reannounce, migrate, and finish
	mu   sync.Mutex // guards state fields; never held across I/O or waits

	uri     string
	curPS   *pooledSession
	curAnn  *Announcement
	endAnn  EndAnnouncementFunc
	stopAnn func() bool
	err     error
	closed  bool

	active         atomic.Bool
	closeByUser    atomic.Bool
	endOnce        sync.Once
	doneCh         chan struct{}
	monitorDone    chan struct{}
	supersededCh   chan struct{}
	supersededOnce sync.Once
}

// URI returns the current origin session URI for this publication.
func (p *Publication) URI() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.uri
}

// BroadcastPath returns the broadcast path this publication serves.
func (p *Publication) BroadcastPath() BroadcastPath {
	return p.path
}

// IsActive reports whether the publication is still active.
func (p *Publication) IsActive() bool {
	return p.active.Load()
}

// Done returns a channel that is closed when the publication ends.
func (p *Publication) Done() <-chan struct{} {
	return p.doneCh
}

// Err returns the error that ended the publication, if any. It returns nil when
// closed via Close or superseded by another publication for the same path.
func (p *Publication) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Close ends the publication, withdrawing its announcement and releasing the
// underlying pooled session reference.
func (p *Publication) Close() error {
	p.closeByUser.Store(true)
	// Cancel pubCtx before awaiting monitorDone or locking opMu so any in-flight
	// migrate dialing a new session aborts without deadlocking.
	p.pubCancel()
	<-p.monitorDone
	p.finish(nil)
	return nil
}

// Reannounce ends the current announcement, waits for it to finish clearing on
// the session's TrackMux, and announces the broadcast again on the active
// session (useful after a session grant expands to allow publishing).
func (p *Publication) Reannounce(ctx context.Context) error {
	if ctx == nil {
		return errors.New("nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	p.opMu.Lock()
	defer p.opMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	p.mu.Lock()
	if p.closed || p.pubCtx.Err() != nil || p.curPS == nil {
		p.mu.Unlock()
		return ErrPublicationClosed
	}
	ps := p.curPS
	oldAnn := p.curAnn
	oldEnd := p.endAnn
	oldStop := p.stopAnn
	p.curAnn = nil
	p.endAnn = nil
	p.stopAnn = nil
	p.mu.Unlock()

	if oldStop != nil {
		oldStop()
	}
	if oldEnd != nil {
		oldEnd()
	}
	if oldAnn != nil {
		<-oldAnn.Done()
	}

	p.mu.Lock()
	if p.closed || p.pubCtx.Err() != nil {
		p.mu.Unlock()
		return ErrPublicationClosed
	}
	newAnn, newEnd := NewAnnouncement(p.pubCtx, p.path)
	newStop := newAnn.AfterFunc(func() { p.onAnnouncementEnded(newAnn) })
	p.curAnn = newAnn
	p.endAnn = newEnd
	p.stopAnn = newStop
	p.mu.Unlock()

	ps.mux.Announce(newAnn, p.handler)
	return nil
}

func (p *Publication) onAnnouncementEnded(ann *Announcement) {
	p.mu.Lock()
	superseded := !p.closed && p.curAnn == ann
	p.mu.Unlock()
	if superseded {
		p.supersededOnce.Do(func() {
			close(p.supersededCh)
		})
	}
}

func (p *Publication) monitor() {
	defer close(p.monitorDone)

	for {
		p.mu.Lock()
		closed := p.closed
		ps := p.curPS
		p.mu.Unlock()
		if closed || ps == nil {
			return
		}

		select {
		case <-p.pubCtx.Done():
			if p.closeByUser.Load() {
				p.finish(nil)
			} else {
				p.finish(ErrClientClosed)
			}
			return
		case <-p.supersededCh:
			p.finish(nil)
			return
		case <-ps.goawayCh:
			if err := p.migrate(ps); err != nil {
				p.finishMigrateErr(err)
				return
			}
		case <-ps.sess.Context().Done():
			if p.closeByUser.Load() {
				p.finish(nil)
				return
			}
			if p.client.isClosed() {
				p.finish(ErrClientClosed)
				return
			}
			select {
			case <-ps.goawayCh:
				if err := p.migrate(ps); err != nil {
					p.finishMigrateErr(err)
					return
				}
			default:
				cause := Cause(ps.sess.Context())
				if cause == nil {
					cause = ErrClosedSession
				}
				p.finish(cause)
				return
			}
		}
	}
}

func (p *Publication) finishMigrateErr(err error) {
	if p.closeByUser.Load() {
		p.finish(nil)
		return
	}
	if p.client.isClosed() {
		p.finish(ErrClientClosed)
		return
	}
	p.finish(err)
}

func (p *Publication) migrate(oldPS *pooledSession) error {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.Lock()
	if p.closed || p.curPS != oldPS {
		p.mu.Unlock()
		return nil
	}
	nextURI := oldPS.goawayURI
	if nextURI == "" {
		nextURI = oldPS.key
	}
	p.mu.Unlock()

	nextPS, err := p.client.acquireSession(p.pubCtx, nextURI)
	if err != nil {
		return err
	}

	p.mu.Lock()
	if p.closed || p.curPS != oldPS || p.pubCtx.Err() != nil {
		pubErr := p.pubCtx.Err()
		p.mu.Unlock()
		p.client.releaseSession(nextPS)
		return pubErr
	}
	oldEnd := p.endAnn
	oldStop := p.stopAnn
	newAnn, newEnd := NewAnnouncement(p.pubCtx, p.path)
	newStop := newAnn.AfterFunc(func() { p.onAnnouncementEnded(newAnn) })
	p.curPS = nextPS
	p.uri = nextPS.key
	p.curAnn = newAnn
	p.endAnn = newEnd
	p.stopAnn = newStop
	p.mu.Unlock()

	nextPS.mux.Announce(newAnn, p.handler)
	if oldStop != nil {
		oldStop()
	}
	if oldEnd != nil {
		oldEnd()
	}
	p.client.releaseSession(oldPS)
	return nil
}

func (p *Publication) finish(endErr error) {
	p.opMu.Lock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.opMu.Unlock()
		return
	}
	p.closed = true
	p.err = endErr
	ps := p.curPS
	endAnn := p.endAnn
	stopAnn := p.stopAnn
	p.curPS = nil
	p.curAnn = nil
	p.endAnn = nil
	p.stopAnn = nil
	p.mu.Unlock()
	p.opMu.Unlock()

	if stopAnn != nil {
		stopAnn()
	}
	if endAnn != nil {
		endAnn()
	}
	p.client.releaseSession(ps)
	p.pubCancel()
	p.endOnce.Do(func() {
		p.active.Store(false)
		close(p.doneCh)
	})
}
