package moqt

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// ErrInvalidPathPattern is returned for a path pattern that does not follow
// the syntax documented on Grant: one that is not a broadcast path or a prefix
// of them, or whose wildcard is malformed, misplaced or named twice. Received
// on an Auth Stream, it is a protocol violation.
var ErrInvalidPathPattern = errors.New("moqt: invalid path pattern")

// PathPattern is a parsed path pattern, a set of broadcast paths; Grant
// documents the syntax. An application that grants by the same rules as a
// session enforces, such as for requests outside MoQ, matches with it.
type PathPattern struct {
	raw string
	// segs holds the segments of a pattern with a wildcard, and is nil for
	// one without.
	segs []patternSeg
	// trailing is whether a pattern with a wildcard ends in "/".
	trailing bool
}

// patternSeg is a segment of a pattern: a literal segment, a "{name}"
// wildcard, a "{name...}" rest, or a "{$}" anchor.
type patternSeg struct {
	kind segKind
	// lit is the text of a literal segment, and empty for a wildcard.
	lit string
	// name is the name of a "{name}" or "{name...}" wildcard.
	name string
}

// ParsePathPattern parses s, an absolute pattern: a path starting with "/"
// whose wildcards are whole segments. An empty segment, as in "/room//x", is
// a literal one. ParseGrantPattern reads one relative to a root, as a Grant's
// are.
func ParsePathPattern(s string) (PathPattern, error) {
	if !isValidPath(BroadcastPath(s)) {
		return PathPattern{}, fmt.Errorf("%w: %q", ErrInvalidPathPattern, s)
	}
	if !strings.ContainsAny(s, "{}") {
		return PathPattern{raw: s}, nil
	}

	p := PathPattern{raw: s, trailing: strings.HasSuffix(s, "/")}
	var names []string
	for segs := strings.TrimSuffix(s[1:], "/"); ; {
		seg, next, more := strings.Cut(segs, "/")
		name, kind := parseWildcard(seg)
		last := !more && !p.trailing
		switch {
		case kind == segInvalid,
			kind == segAnchor && !last,
			kind == segRest && !last,
			name != "" && slices.Contains(names, name):
			return PathPattern{}, fmt.Errorf("%w: %q", ErrInvalidPathPattern, s)
		}
		if name != "" {
			names = append(names, name)
		}
		ps := patternSeg{kind: kind, name: name}
		if kind == segLiteral {
			ps.lit = seg
		}
		p.segs = append(p.segs, ps)
		if !more {
			return p, nil
		}
		segs = next
	}
}

// segKind is the kind of a pattern segment.
type segKind int

const (
	segInvalid  segKind = iota
	segLiteral          // a literal segment
	segWildcard         // "{name}"
	segRest             // "{name...}"
	segAnchor           // "{$}"
)

// parseWildcard reads a segment: its kind, and the wildcard's name.
func parseWildcard(seg string) (name string, kind segKind) {
	inner, ok := strings.CutPrefix(seg, "{")
	if !ok {
		if strings.ContainsAny(seg, "{}") {
			return "", segInvalid
		}
		return "", segLiteral
	}
	if inner, ok = strings.CutSuffix(inner, "}"); !ok {
		return "", segInvalid
	}
	if inner == "$" {
		return "", segAnchor
	}
	kind = segWildcard
	if name, ok = strings.CutSuffix(inner, "..."); ok {
		kind = segRest
	} else {
		name = inner
	}
	if !isWildcardName(name) {
		return "", segInvalid
	}
	return name, kind
}

// isWildcardName reports whether s is a wildcard name as net/http reads it:
// letters, digits and "_", not starting with a digit.
func isWildcardName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !unicode.IsLetter(c) && c != '_' && (i == 0 || !unicode.IsDigit(c)) {
			return false
		}
	}
	return true
}

// Match reports whether path is in the pattern's set, comparing segments as
// written, as a session does: "/room/1/../2" is a path beneath "/room/1/",
// not "/room/2". A caller matching a path from elsewhere, such as a URL,
// passes it as the broadcast path it names, with no "." or ".." segment for
// anything downstream to resolve. The zero PathPattern matches nothing.
func (p PathPattern) Match(path BroadcastPath) bool {
	_, ok := p.match(path, false)
	return ok
}

// match reports whether path is in the pattern's set and, when withValues is
// set, what each named wildcard matched: a "{name}" its segment, a
// "{name...}" the rest of the path, with no leading "/". The values are nil
// for a pattern without a named wildcard, and for a caller that does not ask
// for them.
func (p PathPattern) match(path BroadcastPath, withValues bool) (map[string]string, bool) {
	if p.segs == nil {
		if isValidPrefix(p.raw) {
			return nil, path.HasPrefix(p.raw)
		}
		return nil, p.raw != "" && string(path) == p.raw
	}
	if !isValidPath(path) {
		return nil, false
	}
	var vals map[string]string
	rest := string(path[1:])
	for i, seg := range p.segs {
		if seg.kind == segAnchor {
			if rest != "" {
				return nil, false
			}
			return vals, true
		}
		if seg.kind == segRest {
			if withValues && seg.name != "" {
				if vals == nil {
					vals = make(map[string]string, len(p.segs))
				}
				vals[seg.name] = rest
			}
			return vals, true
		}
		got, after, more := strings.Cut(rest, "/")
		if seg.kind == segWildcard {
			if got == "" {
				return nil, false
			}
		} else if got != seg.lit {
			return nil, false
		}
		last := i == len(p.segs)-1
		if last && more != p.trailing {
			return nil, false
		}
		if withValues && seg.name != "" {
			if vals == nil {
				vals = make(map[string]string, len(p.segs))
			}
			vals[seg.name] = got
		}
		if last {
			return vals, true
		}
		if !more {
			return nil, false
		}
		rest = after
	}
	return nil, false
}

// String returns the pattern as it was parsed.
func (p PathPattern) String() string {
	return p.raw
}

// ParseGrantPattern parses pattern relative to root, as a Grant's patterns
// are read: with root "/room/1/", "/alice" is "/room/1/alice". root must be a
// prefix, ending in "/", and pattern start with "/".
func ParseGrantPattern(root, pattern string) (PathPattern, error) {
	if !isValidGrantRoot(root) {
		return PathPattern{}, fmt.Errorf("%w: root %q", ErrInvalidPathPattern, root)
	}
	return joinPattern(root, pattern)
}

// isValidGrantRoot reports whether root may be a Grant's root: a prefix with
// no wildcard.
func isValidGrantRoot(root string) bool {
	return isValidPrefix(root) && !strings.ContainsAny(root, "{}")
}

// joinPattern parses pattern relative to root, which the caller has checked.
func joinPattern(root, pattern string) (PathPattern, error) {
	if !strings.HasPrefix(pattern, "/") {
		return PathPattern{}, fmt.Errorf("%w: %q", ErrInvalidPathPattern, pattern)
	}
	return ParsePathPattern(strings.TrimSuffix(root, "/") + pattern)
}

// patternRelation is how the sets of paths two patterns match relate, as
// http.ServeMux relates its patterns.
type patternRelation int

const (
	relEquivalent   patternRelation = iota // the same set
	relMoreSpecific                        // a strict subset
	relMoreGeneral                         // a strict superset
	relOverlaps                            // neither, but they share a path
	relDisjoint                            // they share no path
)

// compare relates the set of paths p matches to the set q matches.
func (p PathPattern) compare(q PathPattern) patternRelation {
	a, b := p.segments(), q.segments()
	rel := relEquivalent
	for i := 0; ; i++ {
		if i == len(a) || i == len(b) {
			if len(a) == len(b) {
				return rel
			}
			return relDisjoint
		}
		ea, eb := a[i], b[i]
		switch {
		case ea.kind == segRest && eb.kind == segRest:
			return rel
		case ea.kind == segRest:
			return combineRelations(rel, relMoreGeneral)
		case eb.kind == segRest:
			return combineRelations(rel, relMoreSpecific)
		}
		if rel = combineRelations(rel, compareSegs(ea, eb)); rel == relDisjoint {
			return rel
		}
	}
}

// combineRelations relates two patterns from how two consecutive parts of
// them relate.
func combineRelations(r1, r2 patternRelation) patternRelation {
	switch {
	case r1 == relDisjoint || r2 == relDisjoint:
		return relDisjoint
	case r1 == relEquivalent:
		return r2
	case r2 == relEquivalent || r1 == r2:
		return r1
	default:
		return relOverlaps
	}
}

// compareSegs relates the one segment ea matches to the one eb matches.
func compareSegs(ea, eb patternSeg) patternRelation {
	switch {
	case ea.kind == segWildcard && eb.kind == segWildcard:
		return relEquivalent
	case ea.kind == segWildcard:
		// "{name}" matches no empty segment.
		if eb.lit == "" {
			return relDisjoint
		}
		return relMoreGeneral
	case eb.kind == segWildcard:
		if ea.lit == "" {
			return relDisjoint
		}
		return relMoreSpecific
	case ea.lit == eb.lit:
		return relEquivalent
	default:
		return relDisjoint
	}
}

// segments returns the segments of p as compare reads them: a literal segment,
// a "{name}" wildcard or a "{$}" anchor as it is, and a "{name...}" or what a
// trailing "/" leaves as a segRest. compareSegs reads an anchor by its empty
// lit, as the empty last segment it matches.
func (p PathPattern) segments() []patternSeg {
	if p.segs != nil {
		if !p.trailing || p.segs[len(p.segs)-1].kind == segRest {
			return p.segs
		}
		return append(slices.Clip(p.segs), patternSeg{kind: segRest})
	}
	if p.raw == "" {
		return nil
	}
	if p.raw == "/" {
		return []patternSeg{{kind: segRest}}
	}
	var segs []patternSeg
	for _, lit := range strings.Split(strings.TrimSuffix(p.raw[1:], "/"), "/") {
		segs = append(segs, patternSeg{kind: segLiteral, lit: lit})
	}
	if strings.HasSuffix(p.raw, "/") {
		segs = append(segs, patternSeg{kind: segRest})
	}
	return segs
}
