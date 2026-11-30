package moqt

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// DefaultMux is the package-level TrackMux used by convenience top-level functions such as
// Publish and Announce. It provides a global multiplexer suitable for simple server
// implementations.
var DefaultMux *TrackMux = defaultMux

var defaultMux = NewTrackMux(0)

// HopID returns the hop identifier configured for this TrackMux.
func (mux *TrackMux) HopID() uint64 {
	return mux.hopID
}

// NewHopID generates a cryptographically random non-zero hop identifier.
// Relay nodes SHOULD call this to obtain a unique ID for NewTrackMux.
func NewHopID() uint64 {
	var b [8]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			panic(fmt.Errorf("moqt: crypto/rand unavailable: %w", err))
		}
		// Mask to 62 bits to avoid overuint62
		id := binary.BigEndian.Uint64(b[:]) & 0x3FFFFFFFFFFFFFFF
		if id != 0 {
			return id
		}
	}
}

// NewTrackMux creates a new TrackMux with the given hop identifier.
// Pass id = 0 for edge nodes (origin publishers or pure subscribers);
// per the moq-lite spec, 0 indicates an unknown or bridged hop.
// Relay nodes MUST pass a unique non-zero id — use NewHopID() to generate one.
func NewTrackMux(id uint64) *TrackMux {
	return &TrackMux{
		hopID: id,
		announcementTree: announcingNode{
			children:      make(map[prefixSegment]*announcingNode),
			subscriptions: make(map[*AnnouncementWriter](chan *Announcement)),
			announcements: make(map[*Announcement]struct{}),
		},
		// Pre-allocate with reasonable capacity to reduce map growth
		trackHandlerIndex: make(map[BroadcastPath]*announcedTrackHandler, 16),
		routeLens:         make(map[int]int),
	}
}

// Publish registers the handler for the given track path in the DefaultMux.
// The handler remains active until the provided context is canceled.
// This is a convenience wrapper around DefaultMux.Publish.
func Publish(ctx context.Context, path BroadcastPath, handler TrackHandler) {
	DefaultMux.Publish(ctx, path, handler)
}

// PublishFunc is a convenience wrapper that registers a simple handler
// function for the given track path on the DefaultMux.
func PublishFunc(ctx context.Context, path BroadcastPath, f func(tw *TrackWriter)) {
	DefaultMux.PublishFunc(ctx, path, f)
}

// Announce registers an Announcement and associated handler in the
// DefaultMux. It is used to publish an Announcement object alongside
// a TrackHandler that will serve any subscribers of the announced path.
func Announce(announcement *Announcement, handler TrackHandler) {
	DefaultMux.Announce(announcement, handler)
}

// TrackMux routes announcements and track subscriptions to the correct TrackHandler.
// It keeps an index of broadcast paths to handlers and an announcement tree that
// notifies listeners matching a broadcast-path prefix.
type TrackMux struct {
	// hopID is a unique identifier for this node in the relay path.
	// Each relay MUST set a non-zero hopID. A value of 0 means this node
	// does not participate in hop tracking (e.g. an endpoint, not a relay).
	hopID uint64

	mu                sync.RWMutex
	trackHandlerIndex map[BroadcastPath]*announcedTrackHandler
	patternHandlers   []*patternHandler
	// routeLens counts the paths in trackHandlerIndex by length.
	// coveringAnnouncements tries only prefixes of those lengths, so its cost
	// does not grow with the prefix, which is peer input and may hold
	// thousands of segments.
	routeLens map[int]int

	announcementTree announcingNode
}

// PublishFunc registers a simple function handler for the provided path on
// the TrackMux. It wraps the function into a TrackHandlerFunc.
func (mux *TrackMux) PublishFunc(ctx context.Context, path BroadcastPath, f func(tw *TrackWriter)) {
	mux.Publish(ctx, path, TrackHandlerFunc(f))
}

// Publish registers the handler for the given track path on the TrackMux.
// The handler remains active until the provided context is canceled.
//
// The path is announced as a route (moq-lite-06 §5.1.1), but the handler
// serves only that path: a subscription to a path beneath it is refused with
// SubscribeErrorCodeNotFound unless a pattern registered with Handle serves it.
func (mux *TrackMux) Publish(ctx context.Context, path BroadcastPath, handler TrackHandler) {
	if ctx == nil {
		panic("[TrackMux] nil context")
	}

	if !isValidPath(path) {
		panic("[TrackMux] invalid track path: " + path)
	}
	ann, _ := NewAnnouncement(ctx, path)
	mux.Announce(ann, handler)
}

// HandleFunc registers f to serve tracks of every broadcast path that pattern
// matches. It wraps f into a TrackHandlerFunc; see Handle.
func (mux *TrackMux) HandleFunc(ctx context.Context, pattern string, f func(tw *TrackWriter)) {
	mux.Handle(ctx, pattern, TrackHandlerFunc(f))
}

// Handle registers handler to serve tracks of every broadcast path that
// pattern matches, until ctx is canceled. The pattern is read as a
// PathPattern, and Handle panics if it is invalid, the way
// http.ServeMux.Handle does.
//
// A pattern announces nothing: it serves subscriptions to paths no handler is
// published at, such as broadcasts made on demand, including paths beneath a
// published one. A path published through Publish or Announce is served by
// its own handler (see TrackHandler). Since a pattern announces nothing, the
// Hop ID check that keeps an announced route from serving a subscriber on its
// own path does not apply: a handler that pulls from other relays guards
// against loops itself. Among the patterns that match a path, the most
// specific serves it, as in
// http.ServeMux: the one matching a strict subset of the paths the others
// match, so the order of registration never decides. Handle panics if pattern
// conflicts with a registered one, matching the same paths or sharing some
// with neither more specific, such as "/{a}/host" and "/room/{b}".
// Registering the same pattern again replaces it, as Publish replaces a path,
// where http.ServeMux would panic: the tracks the old handler serves end with
// SubscribeErrorCodeNotFound, as they do when ctx ends. A ctx already ended
// registers nothing. Unlike http.ServeMux, a TrackMux neither cleans paths nor
// redirects "/tree" to "/tree/": a path is matched as it is, and one nothing
// serves is refused with SubscribeErrorCodeNotFound.
//
// The handler reads the values the pattern's wildcards matched with
// TrackWriter.PathValue.
func (mux *TrackMux) Handle(ctx context.Context, pattern string, handler TrackHandler) {
	if ctx == nil {
		panic("[TrackMux] nil context")
	}
	if err := validateTrackHandler(handler); err != nil {
		panic("[TrackMux] " + err.Error())
	}
	p, err := ParsePathPattern(pattern)
	if err != nil {
		panic("[TrackMux] " + err.Error())
	}
	if ctx.Err() != nil {
		return
	}

	hctx, end := context.WithCancel(ctx)
	ph := &patternHandler{ctx: hctx, end: end, pattern: p, handler: handler}

	mux.mu.Lock()
	var replaced *patternHandler
	for _, h := range mux.patternHandlers {
		if h.ctx.Err() != nil {
			continue
		}
		if h.pattern.raw == p.raw {
			replaced = h
			continue
		}
		if rel := p.compare(h.pattern); rel == relEquivalent || rel == relOverlaps {
			mux.mu.Unlock()
			end()
			panic(fmt.Sprintf("[TrackMux] pattern %q conflicts with pattern %q", pattern, h.pattern.raw))
		}
	}
	handlers := slices.DeleteFunc(mux.patternHandlers, func(h *patternHandler) bool {
		return h == replaced || h.ctx.Err() != nil
	})
	// Kept with each pattern before every pattern more general than it, so the
	// first that matches a path is the most specific.
	at := slices.IndexFunc(handlers, func(h *patternHandler) bool {
		return p.compare(h.pattern) == relMoreSpecific
	})
	if at < 0 {
		at = len(handlers)
	}
	mux.patternHandlers = slices.Insert(handlers, at, ph)
	mux.mu.Unlock()

	if replaced != nil {
		replaced.end()
	}
	context.AfterFunc(hctx, func() {
		mux.mu.Lock()
		defer mux.mu.Unlock()
		mux.patternHandlers = slices.DeleteFunc(mux.patternHandlers, func(h *patternHandler) bool {
			return h == ph
		})
	})
}

// patternHandler is a handler registered for a path pattern. Its ctx ends
// when the registration ends, ending the tracks it serves.
type patternHandler struct {
	ctx     context.Context
	end     context.CancelFunc
	pattern PathPattern
	handler TrackHandler
}

// findPatternHandler returns the handler of the most specific pattern that
// matches path, or nil. It returns what the pattern's wildcards matched only
// when withValues is set: serving a track needs those, and asking which
// handler serves a path does not.
func (mux *TrackMux) findPatternHandler(path BroadcastPath, withValues bool) (*patternHandler, map[string]string) {
	mux.mu.RLock()
	defer mux.mu.RUnlock()

	for _, ph := range mux.patternHandlers {
		if ph.ctx.Err() != nil {
			continue
		}
		if vals, ok := ph.pattern.match(path, withValues); ok {
			return ph, vals
		}
	}
	return nil, nil
}

func (mux *TrackMux) registerHandler(ann *Announcement, handler TrackHandler) *announcedTrackHandler {
	path := ann.BroadcastPath()

	// Allocate new handler outside lock to reduce lock hold time
	newHandler := &announcedTrackHandler{
		Announcement: ann,
		TrackHandler: handler,
	}

	mux.mu.Lock()
	announced, ok := mux.trackHandlerIndex[path]
	mux.trackHandlerIndex[path] = newHandler
	if !ok {
		mux.routeLens[len(path)]++
	}
	mux.mu.Unlock()

	// Cleanup old handler outside lock
	if ok {
		announced.end()
	}

	return newHandler
}

func (mux *TrackMux) removeHandler(handler *announcedTrackHandler) {
	path := handler.BroadcastPath()
	mux.mu.Lock()
	defer mux.mu.Unlock()
	if ath, ok := mux.trackHandlerIndex[path]; ok && ath == handler {
		delete(mux.trackHandlerIndex, path)
		if mux.routeLens[len(path)]--; mux.routeLens[len(path)] == 0 {
			delete(mux.routeLens, len(path))
		}
	}
}

func (mux *TrackMux) Announce(announcement *Announcement, handler TrackHandler) {
	if announcement == nil {
		panic("[TrackMux] nil announcement")
	}

	if !announcement.IsActive() {
		return
	}

	// Add the handler to the mux if it is not already registered
	announced := mux.registerHandler(announcement, handler)

	prefixSegments, last := pathSegments(announcement.BroadcastPath())

	// Add announcement to the announcement tree so that init captures it
	current := &mux.announcementTree

	// Build a list of nodes from root to leaf and add the announcement to each node
	// Use fixed-size array for typical depths to avoid heap allocation
	var nodesArray [8]*announcingNode
	var nodes []*announcingNode
	if len(prefixSegments)+1 <= len(nodesArray) {
		nodes = nodesArray[:0]
	} else {
		nodes = make([]*announcingNode, 0, len(prefixSegments)+1)
	}
	nodes = append(nodes, current)
	// root is never pruned.
	_ = current.addAnnouncement(announcement)
walk:
	for _, seg := range prefixSegments {
		for {
			child := current.getChild(seg)
			if child == nil {
				break walk
			}
			if child.addAnnouncement(announcement) {
				current = child
				nodes = append(nodes, current)
				break
			}
		}
	}

	// Reserve a subscription slice to reuse across nodes and avoid allocations
	var subsArray [8]awChan
	subs := subsArray[:0]

	for _, node := range nodes {
		subs = node.notify(announcement, subs)
	}

	lastNode := current

	// The announcement is a route covering every path beneath it, so a
	// request for a prefix below it sees it too, clamped to that prefix
	// (moq-lite-06 §5.1.1). Those requests sit in the subtree under the
	// announced path: below the node named by its last segment, or, for a
	// path ending in "/", below the node the loop above ended at, whose own
	// requests it has already notified. A broadcast path rarely has a
	// subtree, so this is usually a single map miss.
	dir := current
	if last != "" {
		current.mu.RLock()
		dir = current.children[last]
		current.mu.RUnlock()
	}
	if dir != nil {
		dir.walkDescendants(func(node *announcingNode) {
			subs = node.notify(announcement, subs)
		}, last != "")
	}

	// Ensure the announcement is removed when it ends
	announcement.AfterFunc(func() {
		// Remove the announcement from the tree unconditionally
		lastNode.removeAnnouncement(announcement)

		mux.removeHandler(announced)
	})
}

// TrackHandler returns the Announcement and TrackHandler that serve path: the
// handler published at path itself, or else the handler of the most specific
// pattern registered with Handle that matches it, returned with a nil
// Announcement. A published handler serves only its own path, never a path
// beneath it, although the announcement is a route on the wire. If neither
// serves path, it returns nil and
// NotFoundTrackHandler.
func (mux *TrackMux) TrackHandler(path BroadcastPath) (*Announcement, TrackHandler) {
	ann, handler, ok := mux.handler(path)
	if !ok {
		return nil, NotFoundTrackHandler
	}
	return ann, handler
}

// handler returns the handler serving path: its announced handler, with the
// Announcement, or else the handler of the most specific pattern matching it.
func (mux *TrackMux) handler(path BroadcastPath) (*Announcement, TrackHandler, bool) {
	if ath := mux.findTrackHandler(path); ath != nil {
		return ath.Announcement, ath.TrackHandler, true
	}
	if ph, _ := mux.findPatternHandler(path, false); ph != nil {
		return nil, ph.handler, true
	}
	return nil, nil, false
}

// findTrackHandler returns the handler published at path, or nil when it
// cannot serve: without an active announcement, without a handler, or a
// typed-nil handler function or mux.
func (mux *TrackMux) findTrackHandler(path BroadcastPath) *announcedTrackHandler {
	mux.mu.RLock()
	ath := mux.trackHandlerIndex[path]
	mux.mu.RUnlock()

	if ath == nil || ath.Announcement == nil || !ath.IsActive() || ath.TrackHandler == nil {
		return nil
	}
	if hf, ok := ath.TrackHandler.(TrackHandlerFunc); ok && hf == nil {
		return nil
	}
	if m, ok := ath.TrackHandler.(*TrackMux); ok && m == nil {
		return nil
	}
	return ath
}

var _ TrackHandler = (*TrackMux)(nil)

// ServeTrack routes tw by its BroadcastPath, as an http.ServeMux nested in
// another handler routes a request: a handler that rewrites tw.BroadcastPath
// to proxy it hands tw to a TrackMux to route it again. Routing sets what
// TrackWriter.PathValue returns anew, empty when an announced path serves tw.
// What the TrackMux announces reaches a peer only when it is the session's
// own TrackMux. As with an http.Request, a handler hands tw on within its own
// call: the track ends when the outermost handler returns, and two goroutines
// must not route the same TrackWriter at once.
func (mux *TrackMux) ServeTrack(tw *TrackWriter) {
	mux.serveTrack(tw)
}

// maxRouteDepth bounds how many TrackMuxes may route one track in turn, so a
// TrackMux that reaches itself through its handlers ends the track instead
// of routing it forever.
const maxRouteDepth = 8

// trackInfo answers TRACK_INFO for path by routing it as serveTrack does: it
// asks the handler serving path, through any TrackMux nested as a handler, and
// gives a published handler that does not implement TrackInfoProvider the
// default properties. A path a pattern serves is described only by a handler
// that implements it.
func (mux *TrackMux) trackInfo(path BroadcastPath, name TrackName) (PublishInfo, bool) {
	ann, handler, ok := mux.handler(path)
	if !ok {
		return PublishInfo{}, false
	}
	return handlerTrackInfo(ann, handler, path, name)
}

// handlerTrackInfo is trackInfo for the Announcement and handler a TrackMux
// resolved path to, so a caller that already resolved it does not again.
func handlerTrackInfo(ann *Announcement, handler TrackHandler, path BroadcastPath, name TrackName) (PublishInfo, bool) {
	// The path is announced if any TrackMux on the way publishes it, even
	// when a nested one serves it through a pattern.
	announced := ann != nil
	for range maxRouteDepth {
		switch h := handler.(type) {
		case *TrackMux:
			var ok bool
			if ann, handler, ok = h.handler(path); !ok {
				return PublishInfo{}, false
			}
			announced = announced || ann != nil
			continue
		case TrackInfoProvider:
			return h.TrackInfo(path, name)
		}
		return PublishInfo{}, announced
	}
	return PublishInfo{}, false
}

// serveTrack serves the track at the specified path using the registered handler.
func (mux *TrackMux) serveTrack(tw *TrackWriter) {
	if tw == nil {
		return
	}

	// A TrackMux reached again through its own handlers, directly or through
	// other TrackMuxes, would route the track forever.
	if tw.routeDepth >= maxRouteDepth {
		tw.CloseWithError(SubscribeErrorCodeInternal)
		return
	}
	tw.routeDepth++
	defer func() { tw.routeDepth-- }()

	path := tw.BroadcastPath

	// Routing sets the path values anew, whichever way it goes.
	tw.pathValues = nil

	// A published path serves first; a pattern serves what none is published at.
	ath := mux.findTrackHandler(path)
	if ath == nil {
		ph, vals := mux.findPatternHandler(path, true)
		if ph == nil {
			tw.CloseWithError(SubscribeErrorCodeNotFound)
			return
		}
		tw.pathValues = vals
		// A path whose registration ended is served by nothing: the track
		// ends as one would be refused now.
		stop := context.AfterFunc(ph.ctx, func() {
			tw.CloseWithError(SubscribeErrorCodeNotFound)
		})
		defer stop()
		ph.handler.ServeTrack(tw)
		return
	}

	// Ensure track is closed when announcement ends
	stop := ath.Announcement.AfterFunc(func() {
		tw.Close()
	})
	defer stop()

	ath.TrackHandler.ServeTrack(tw)
}

// serveAnnouncements serves the announcements under the writer's prefix.
// It registers the AnnouncementWriter and sends the matching announcements.
func (mux *TrackMux) serveAnnouncements(aw *AnnouncementWriter) {
	if aw == nil {
		return
	}

	if !isValidPrefix(aw.prefix) {
		_ = aw.CloseWithError(AnnounceErrorCodeInvalidPrefix)
		return
	}

	// The AnnouncementWriter lifecycle is managed by the session/creator;
	// Do not close the writer here to avoid double-close semantics and to let
	// the caller (e.g. session) decide when to close the stream.

	// Register the handler on the routing tree (protect children with per-leafNode lock)
	var leafNode *announcingNode
	var actives map[*Announcement]struct{}
	var ch chan *Announcement
	for {
		// A node pruned on the way, or the leaf pruned before it is locked, is
		// created again.
		leafNode = mux.announcementTree.createNode(prefixSegments(aw.prefix))
		if leafNode == nil {
			continue
		}
		leafNode.mu.Lock()
		if leafNode.removed {
			leafNode.mu.Unlock()
			continue
		}

		// Snapshot current active announcements
		actives = make(map[*Announcement]struct{})
		for ann := range leafNode.announcements {
			actives[ann] = struct{}{}
		}

		// Channel to receive announcements
		ch = make(chan *Announcement, 8) // TODO: configurable buffer size
		if leafNode.subscriptions == nil {
			leafNode.subscriptions = make(map[*AnnouncementWriter](chan *Announcement))
		}
		leafNode.subscriptions[aw] = ch
		leafNode.mu.Unlock()
		break
	}

	defer func() {
		leafNode.mu.Lock()
		delete(leafNode.subscriptions, aw)
		leafNode.mu.Unlock()
		leafNode.prune()
	}()

	// Routes at or above the prefix cover it too, and present clamped to it
	// (moq-lite-06 §5.1.1). They are found by exact path, one lookup per
	// published path length. Taken after subscribing, so one announced in
	// between arrives on ch as well, which the writer ignores as a repeat.
	mux.coveringAnnouncements(aw.prefix, actives)

	err := aw.init(actives)
	if err != nil {
		_ = aw.CloseWithError(AnnounceErrorCodeInternal)
		return
	}

	// Process announcements and exit when writer context is cancelled
	for {
		select {
		case ann, ok := <-ch:
			if !ok {
				return
			}
			if err := aw.SendAnnouncement(ann); err != nil {
				_ = aw.CloseWithError(AnnounceErrorCodeInternal)
				return
			}
		case <-aw.Context().Done():
			return
		}
	}
}

// coveringAnnouncements adds to dst the active announcements whose path is
// pfx or a route above it ("/a/b", "/a/", "/a", "/" for "/a/b/"). It tries
// only lengths a published path has so its cost does not grow with pfx.
func (mux *TrackMux) coveringAnnouncements(pfx prefix, dst map[*Announcement]struct{}) {
	mux.mu.RLock()
	defer mux.mu.RUnlock()
	for n := range mux.routeLens {
		// pfx[:n] is pfx itself, which ends in "/", or a route above it when
		// it ends a segment there.
		if n > len(pfx) || (pfx[n-1] != '/' && pfx[n] != '/') {
			continue
		}
		if ath := mux.trackHandlerIndex[BroadcastPath(pfx[:n])]; ath != nil && ath.IsActive() {
			dst[ath.Announcement] = struct{}{}
		}
	}
}

type prefixSegment = string

// awChan is one announcement subscription of a node.
type awChan struct {
	aw *AnnouncementWriter
	ch chan *Announcement
}

// notify hands announcement to every subscription of node without blocking,
// reusing buf for the snapshot, and returns buf. A subscription that is not
// keeping up is removed and its writer closed.
func (node *announcingNode) notify(announcement *Announcement, buf []awChan) []awChan {
	// Snapshot subscriptions under RLock and send without holding the lock
	node.mu.RLock()
	buf = buf[:0]
	for aw, ch := range node.subscriptions {
		buf = append(buf, awChan{aw: aw, ch: ch})
	}
	node.mu.RUnlock()

	for _, ac := range buf {
		// Non-blocking send to avoid deadlocks; drop if buffer is full
		select {
		case ac.ch <- announcement:
		case <-announcement.Done():
		default:
			// Drop the message if the subscriber is not keeping up. Remove subscription
			// from the node and close the channel safely to signal the writer side.
			node.mu.Lock()
			delete(node.subscriptions, ac.aw)
			node.mu.Unlock()
			node.prune()
			// Close the AW to signal the writer to cleanup and close its channel.
			go func(a *AnnouncementWriter) {
				_ = a.CloseWithError(AnnounceErrorCodeInternal)
			}(ac.aw)
		}
	}
	return buf
}

// walkDescendants calls fn for node's descendants, and for node itself when
// self is set.
func (node *announcingNode) walkDescendants(fn func(*announcingNode), self bool) {
	if self {
		fn(node)
	}
	node.mu.RLock()
	children := make([]*announcingNode, 0, len(node.children))
	for _, child := range node.children {
		children = append(children, child)
	}
	node.mu.RUnlock()
	for _, child := range children {
		child.walkDescendants(fn, true)
	}
}

type announcingNode struct {
	mu sync.RWMutex

	parent *announcingNode

	prefixSegment prefixSegment

	children map[prefixSegment]*announcingNode

	subscriptions map[*AnnouncementWriter](chan *Announcement)

	announcements map[*Announcement]struct{}

	removed bool
}

func (node *announcingNode) getChild(seg prefixSegment) *announcingNode {
	// Fast path: check with read lock first
	node.mu.RLock()
	child := node.children[seg]
	node.mu.RUnlock()

	if child != nil {
		return child
	}

	// Slow path: create new child with write lock
	node.mu.Lock()
	defer node.mu.Unlock()
	if node.removed {
		return nil
	}
	// Double-check after acquiring write lock (another goroutine might have created it)
	if child = node.children[seg]; child == nil {
		child = &announcingNode{
			parent:        node,
			prefixSegment: seg,
			children:      make(map[prefixSegment]*announcingNode),
			subscriptions: make(map[*AnnouncementWriter](chan *Announcement)),
			announcements: make(map[*Announcement]struct{}),
		}
		node.children[seg] = child
	}
	return child
}

// addAnnouncement adds an announcement to node unless node has already been
// pruned from its parent.
func (node *announcingNode) addAnnouncement(announcement *Announcement) bool {
	node.mu.Lock()
	defer node.mu.Unlock()
	if node.removed {
		return false
	}
	node.announcements[announcement] = struct{}{}
	return true
}

// prune walks upward from node, removing empty nodes that have no remaining
// announcements, children, or subscribers. Parent locks are always acquired
// before child locks.
//
// A node already removed is passed over, not a reason to stop: the prune that
// removed it may have stopped at an ancestor that held an announcement this
// caller has since removed, and which is now empty.
func (node *announcingNode) prune() {
	for cur := node; cur != nil && cur.parent != nil; {
		parent := cur.parent
		parent.mu.Lock()
		cur.mu.Lock()
		removed := cur.removed
		empty := !removed &&
			len(cur.announcements) == 0 &&
			len(cur.children) == 0 &&
			len(cur.subscriptions) == 0
		if empty {
			cur.removed = true
			delete(parent.children, cur.prefixSegment)
		}
		cur.mu.Unlock()
		parent.mu.Unlock()
		if !empty && !removed {
			return
		}
		cur = parent
	}
}

// removeAnnouncement removes announcement from node and every ancestor node,
// then prunes any now-empty nodes that also have no active subscribers.
func (node *announcingNode) removeAnnouncement(announcement *Announcement) {
	for cur := node; cur != nil; cur = cur.parent {
		cur.mu.Lock()
		delete(cur.announcements, announcement)
		cur.mu.Unlock()
	}
	node.prune()
}

// createNode returns the node at segments beneath node, creating the missing
// ones, or nil if one on the way was pruned meanwhile.
func (node *announcingNode) createNode(segments []prefixSegment) *announcingNode {
	cur := node
	for _, seg := range segments {
		if cur = cur.getChild(seg); cur == nil {
			return nil
		}
	}
	return cur
}

func isValidPath(path BroadcastPath) bool {
	// Optimize common case: check length and first char in one go
	return len(path) > 0 && path[0] == '/'
}

func isValidPrefix(prefix string) bool {
	if len(prefix) == 0 {
		return false
	}
	// Special case: "/" is valid as root prefix
	return prefix[0] == '/' && (len(prefix) == 1 || prefix[len(prefix)-1] == '/')
}

// TrackHandler handles a published track.
// Implementations will be invoked when a subscriber requests a track and are provided with a
// TrackWriter to send group frames for that track.
type TrackHandler interface {
	ServeTrack(*TrackWriter)
}

// TrackInfoProvider is optionally implemented by TrackHandlers that can
// answer TRACK_INFO requests with a track's immutable publisher properties.
// Handlers that do not implement it are served with default properties
// (zero priority, a zero Max Age, DefaultTimescale).
type TrackInfoProvider interface {
	// TrackInfo returns the publisher properties for the named track of the
	// broadcast at path and whether the track exists.
	TrackInfo(path BroadcastPath, name TrackName) (PublishInfo, bool)
}

// NotFound is a default convenience handler function which responds to
// subscribers by closing the track writer with a TrackNotFound error.
var NotFound = func(tw *TrackWriter) {
	if tw == nil {
		return
	}

	tw.CloseWithError(SubscribeErrorCodeNotFound)
}

// NotFoundTrackHandler is a TrackHandler that implements a not-found
// behavior by calling NotFound handler.
var NotFoundTrackHandler TrackHandler = TrackHandlerFunc(NotFound)

// TrackHandlerFunc is an adapter to allow ordinary functions to act as a
// TrackHandler. It implements the TrackHandler interface.
type TrackHandlerFunc func(*TrackWriter)

func (f TrackHandlerFunc) ServeTrack(tw *TrackWriter) {
	f(tw)
}

var _ TrackHandler = (*announcedTrackHandler)(nil)

type announcedTrackHandler struct {
	TrackHandler
	*Announcement
}

func prefixSegments(prefix string) []prefixSegment {
	// For typical paths like "/a/b/c/", skip first and last empty segments
	if len(prefix) <= 2 {
		if prefix == "/" {
			return []prefixSegment{} // Return empty slice, not nil
		}
		return nil
	}

	str := prefix[1 : len(prefix)-1] // Skip leading and trailing slashes

	n := strings.Count(str, "/")
	if n == 0 {
		return []prefixSegment{str}
	}
	if n == 1 {
		idx := strings.IndexByte(str, '/')
		return []prefixSegment{str[:idx], str[idx+1:]}
	}

	segments := make([]prefixSegment, 0, n+1) // Pre-allocate with exact depth
	start := 0
	for i := 0; i < len(str); i++ {
		if str[i] == '/' {
			segments = append(segments, str[start:i]) // Include empty strings
			start = i + 1
		}
	}
	// Add last segment (always, even if empty)
	segments = append(segments, str[start:])
	return segments
}

func pathSegments(path BroadcastPath) ([]prefixSegment, string) {
	p := string(path)
	if len(p) <= 1 {
		if p == "/" {
			return []prefixSegment{}, "" // Root case: empty slice and empty string
		}
		return nil, p
	}

	lastSlashIdx := strings.LastIndexByte(p, '/')
	if lastSlashIdx <= 0 {
		return nil, p[1:]
	}

	prefix := p[1:lastSlashIdx]
	last := p[lastSlashIdx+1:]

	n := strings.Count(prefix, "/")
	if n == 0 {
		return []prefixSegment{prefix}, last
	} else if n == 1 {
		idx := strings.IndexByte(prefix, '/')
		return []prefixSegment{prefix[:idx], prefix[idx+1:]}, last
	}

	segments := make([]prefixSegment, 0, n+1)
	start := 0
	for i := 0; i < len(prefix); i++ {
		if prefix[i] == '/' {
			segments = append(segments, prefix[start:i])
			start = i + 1
		}
	}
	segments = append(segments, prefix[start:])

	return segments, last
}
