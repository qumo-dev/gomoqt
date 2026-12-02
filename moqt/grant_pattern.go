package moqt

import (
	"fmt"
	"strings"
)

// GrantPattern is a parsed Publish or Subscribe route pattern of a Grant,
// joined to its Root. The zero GrantPattern matches nothing.
//
// Each pattern names a route beneath the Grant's Root: a pattern without a
// trailing "/" matches that path and every path beneath it, matched per
// segment; a pattern ending in "/" matches only paths beneath it; and a
// "{name}" segment, written as in a PathPattern, matches any one non-empty
// segment. The name only documents the segment. A grant has no "{name...}"
// or "{$}": a trailing "/" already covers a subtree, and a grant always
// covers the paths beneath its route.
type GrantPattern struct {
	raw string
	// segs holds the pattern's segments when it has a wildcard, and is nil
	// for literal patterns.
	segs []grantSegment
	// trailing is whether a wildcard pattern ends in "/".
	trailing bool
}

// grantSegment is one segment of a GrantPattern: a literal, or a "{name}"
// wildcard matching any one non-empty segment.
type grantSegment struct {
	literal  string
	wildcard bool
}

// matches reports whether got, one segment of a path, matches seg.
func (seg grantSegment) matches(got string) bool {
	if seg.wildcard {
		return got != ""
	}
	return got == seg.literal
}

// ParseGrantPattern parses pattern relative to root, as a Grant's Publish and
// Subscribe patterns are read: with root "/room/1/", "/alice" is
// "/room/1/alice". root must be a prefix ending in "/" without braces, and
// pattern must start with "/" with any brace in a whole "{name}" segment.
func ParseGrantPattern(root, pattern string) (GrantPattern, error) {
	if !isValidGrantRoot(root) {
		return GrantPattern{}, fmt.Errorf("%w: root %q", ErrInvalidGrant, root)
	}
	return joinGrantPattern(root, pattern)
}

// isValidGrantRoot reports whether root may be a Grant's root: a prefix with
// no wildcard.
func isValidGrantRoot(root string) bool {
	return isValidPrefix(root) && !strings.ContainsAny(root, "{}")
}

// joinGrantPattern parses pattern relative to root, which the caller has
// checked.
func joinGrantPattern(root, pattern string) (GrantPattern, error) {
	if !strings.HasPrefix(pattern, "/") {
		return GrantPattern{}, fmt.Errorf("%w: %q", ErrInvalidGrant, pattern)
	}
	s := strings.TrimSuffix(root, "/") + pattern
	if !strings.ContainsAny(s, "{}") {
		return GrantPattern{raw: s}, nil
	}

	var segs []grantSegment
	for rest := strings.TrimSuffix(s[1:], "/"); ; {
		seg, next, more := strings.Cut(rest, "/")
		switch _, kind := parseWildcard(seg); kind {
		case segLiteral:
			segs = append(segs, grantSegment{literal: seg})
		case segWildcard:
			segs = append(segs, grantSegment{wildcard: true})
		case segRest, segAnchor:
			return GrantPattern{}, fmt.Errorf("%w: %q: a grant has no {name...} or {$}; a trailing \"/\" covers a subtree", ErrInvalidGrant, s)
		default:
			return GrantPattern{}, fmt.Errorf("%w: %q", ErrInvalidGrant, s)
		}
		if !more {
			return GrantPattern{
				raw:      s,
				segs:     segs,
				trailing: strings.HasSuffix(s, "/"),
			}, nil
		}
		rest = next
	}
}

// String returns the joined pattern.
func (p GrantPattern) String() string {
	return p.raw
}

// Match reports whether path is covered by the pattern, comparing segments as
// written.
func (p GrantPattern) Match(path BroadcastPath) bool {
	if p.raw == "" || !isValidPath(path) {
		return false
	}
	if p.segs == nil {
		if strings.HasSuffix(p.raw, "/") {
			return path.HasPrefix(p.raw)
		}
		s := string(path)
		return s == p.raw || (len(s) > len(p.raw) && strings.HasPrefix(s, p.raw) && s[len(p.raw)] == '/')
	}

	rest := string(path[1:])
	for i, seg := range p.segs {
		got, after, more := strings.Cut(rest, "/")
		if !seg.matches(got) {
			return false
		}
		if i == len(p.segs)-1 {
			return !p.trailing || more
		}
		if !more {
			return false
		}
		rest = after
	}
	return false
}

// intersectsPrefix reports whether pfx and the pattern can share at least one
// path. Caller MUST pass a valid prefix ending in "/".
func (p GrantPattern) intersectsPrefix(pfx prefix) bool {
	if p.raw == "" {
		return false
	}
	if p.segs == nil {
		base := p.raw
		if !strings.HasSuffix(base, "/") {
			base += "/"
		}
		return strings.HasPrefix(pfx, base) || strings.HasPrefix(base, pfx)
	}
	if pfx == "/" {
		return true
	}

	rest := pfx[1 : len(pfx)-1]
	for _, seg := range p.segs {
		got, after, more := strings.Cut(rest, "/")
		if !seg.matches(got) {
			return false
		}
		if !more {
			return true
		}
		rest = after
	}
	return true
}
