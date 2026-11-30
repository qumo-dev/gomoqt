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
// segment; a pattern ending in "/" matches only paths beneath it; and a "*"
// segment matches any one non-empty segment.
type GrantPattern struct {
	raw string
	// segs holds the pattern's segments when it contains "*", and is nil for
	// literal patterns.
	segs []string
	// trailing is whether a wildcard pattern ends in "/".
	trailing bool
}

// ParseGrantPattern parses pattern relative to root, as a Grant's Publish and
// Subscribe patterns are read: with root "/room/1/", "/alice" is
// "/room/1/alice". root must be a prefix ending in "/" without "*", and pattern
// must start with "/" with any "*" occupying an entire segment.
func ParseGrantPattern(root, pattern string) (GrantPattern, error) {
	if !isValidGrantRoot(root) {
		return GrantPattern{}, fmt.Errorf("%w: root %q", ErrInvalidGrant, root)
	}
	return joinGrantPattern(root, pattern)
}

// isValidGrantRoot reports whether root may be a Grant's root: a prefix with
// no wildcard.
func isValidGrantRoot(root string) bool {
	return isValidPrefix(root) && !strings.Contains(root, "*")
}

// joinGrantPattern parses pattern relative to root, which the caller has
// checked.
func joinGrantPattern(root, pattern string) (GrantPattern, error) {
	if !strings.HasPrefix(pattern, "/") {
		return GrantPattern{}, fmt.Errorf("%w: %q", ErrInvalidGrant, pattern)
	}
	return parseGrantPattern(strings.TrimSuffix(root, "/") + pattern)
}

func parseGrantPattern(s string) (GrantPattern, error) {
	if !isValidPath(BroadcastPath(s)) {
		return GrantPattern{}, fmt.Errorf("%w: %q", ErrInvalidGrant, s)
	}
	if !strings.Contains(s, "*") {
		return GrantPattern{raw: s}, nil
	}

	var segs []string
	for rest := strings.TrimSuffix(s[1:], "/"); ; {
		seg, next, more := strings.Cut(rest, "/")
		if seg != "*" && strings.Contains(seg, "*") {
			return GrantPattern{}, fmt.Errorf("%w: %q", ErrInvalidGrant, s)
		}
		segs = append(segs, seg)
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
		if seg == "*" {
			if got == "" {
				return false
			}
		} else if got != seg {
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
		if seg == "*" {
			if got == "" {
				return false
			}
		} else if got != seg {
			return false
		}
		if !more {
			return true
		}
		rest = after
	}
	return true
}
