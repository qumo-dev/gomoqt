package moqt

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGrantPattern(t *testing.T) {
	tests := map[string]struct {
		root, pattern string
		want          string
		wantErr       bool
	}{
		"a path beneath the root":  {root: "/room/1/", pattern: "/alice", want: "/room/1/alice"},
		"everything beneath":       {root: "/room/1/", pattern: "/", want: "/room/1/"},
		"a wildcard":               {root: "/room/", pattern: "/{id}/audio", want: "/room/{id}/audio"},
		"the root /":               {root: "/", pattern: "/x", want: "/x"},
		"a root not ending in /":   {root: "/room/1", pattern: "/alice", wantErr: true},
		"a root with a wildcard":   {root: "/room/{id}/", pattern: "/alice", wantErr: true},
		"a pattern not starting /": {root: "/room/1/", pattern: "alice", wantErr: true},
		"an empty root":            {root: "", pattern: "/alice", wantErr: true},
		"a star is literal":        {root: "/room/", pattern: "/a*", want: "/room/a*"},
		"a wildcard in a segment":  {root: "/room/", pattern: "/a{id}", wantErr: true},
		"an unclosed brace":        {root: "/room/", pattern: "/{id", wantErr: true},
		"an invalid name":          {root: "/room/", pattern: "/{1d}", wantErr: true},
		"an empty name":            {root: "/room/", pattern: "/{}", wantErr: true},
		"a name with a dash":       {root: "/room/", pattern: "/{a-b}", wantErr: true},
		"a non-ASCII name":         {root: "/room/", pattern: "/{ユーザー}", want: "/room/{ユーザー}"},
		"a name with a digit":      {root: "/room/", pattern: "/{_id2}", want: "/room/{_id2}"},
		"a rest wildcard":          {root: "/room/", pattern: "/live/{rest...}", wantErr: true},
		"an anchor":                {root: "/room/", pattern: "/live/{$}", wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p, err := ParseGrantPattern(tt.root, tt.pattern)

			if tt.wantErr {
				assert.ErrorIs(t, err, ErrInvalidGrant)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, p.String())
		})
	}
}

func TestGrantPattern_Match(t *testing.T) {
	tests := map[string]struct {
		pattern string
		path    BroadcastPath
		want    bool
	}{
		"route matches itself":                  {pattern: "/room/1/alice", path: "/room/1/alice", want: true},
		"route matches trailing slash":          {pattern: "/room/1/alice", path: "/room/1/alice/", want: true},
		"route matches beneath":                 {pattern: "/room/1/alice", path: "/room/1/alice/hd", want: true},
		"route does not match shared prefix":    {pattern: "/room/1/alice", path: "/room/1/alice2", want: false},
		"trailing prefix matches beneath":       {pattern: "/room/1/", path: "/room/1/alice", want: true},
		"trailing prefix matches trailing":      {pattern: "/room/1/", path: "/room/1/", want: true},
		"trailing prefix does not match stem":   {pattern: "/room/1/", path: "/room/1", want: false},
		"root matches any path":                 {pattern: "/", path: "/anything/at/all", want: true},
		"wildcard matches route and beneath":    {pattern: "/{id}/audio", path: "/alice/audio/hd", want: true},
		"wildcard matches exact route":          {pattern: "/{id}/audio", path: "/alice/audio", want: true},
		"wildcard requires non-empty segment":   {pattern: "/{id}/audio", path: "//audio", want: false},
		"wildcard prefix needs a child segment": {pattern: "/room/{id}/", path: "/room/1", want: false},
		"wildcard prefix matches child segment": {pattern: "/room/{id}/", path: "/room/1/alice", want: true},
		"a wildcard matches any segment":        {pattern: "/room/{id}", path: "/room/1", want: true},
		"a wildcard matches beneath":            {pattern: "/room/{id}", path: "/room/1/hd", want: true},
		"a star is a literal character":         {pattern: "/room/*", path: "/room/1", want: false},
		"invalid path matches nothing":          {pattern: "/", path: "", want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p, err := ParseGrantPattern("/", tt.pattern)
			require.NoError(t, err)

			assert.Equal(t, tt.want, p.Match(tt.path))
		})
	}
}

func TestGrantPattern_Match_ZeroValue(t *testing.T) {
	var p GrantPattern

	assert.False(t, p.Match("/"))
	assert.False(t, p.Match("/room"))
}

func TestGrantPattern_intersectsPrefix(t *testing.T) {
	tests := map[string]struct {
		pattern string
		pfx     prefix
		want    bool
	}{
		"exact pattern within prefix":            {pattern: "/room/1/alice", pfx: "/room/1/", want: true},
		"exact pattern equal prefix":             {pattern: "/room/1/alice", pfx: "/room/1/alice/", want: true},
		"exact pattern above prefix":             {pattern: "/room/1", pfx: "/room/1/alice/", want: true},
		"disjoint sibling":                       {pattern: "/room/1/alice", pfx: "/room/1/bob/", want: false},
		"disjoint partial segment":               {pattern: "/room/1", pfx: "/room/10/", want: false},
		"root intersects any prefix":             {pattern: "/", pfx: "/room/1/", want: true},
		"wildcard above prefix":                  {pattern: "/room/{id}", pfx: "/room/1/alice/", want: true},
		"wildcard beneath prefix":                {pattern: "/room/{id}/audio", pfx: "/room/", want: true},
		"wildcard skips empty segment":           {pattern: "/room/{id}/audio", pfx: "/room//", want: false},
		"wildcard literal mismatch":              {pattern: "/room/{id}/audio", pfx: "/room/1/video/", want: false},
		"wildcard prefix matches deeper request": {pattern: "/room/{id}/", pfx: "/room/1/alice/", want: true},
		"wildcard with root /":                   {pattern: "/{id}/audio", pfx: "/", want: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p, err := ParseGrantPattern("/", tt.pattern)
			require.NoError(t, err)

			assert.Equal(t, tt.want, p.intersectsPrefix(tt.pfx))
		})
	}
}

func TestGrant_Validate(t *testing.T) {
	tests := map[string]struct {
		grant   Grant
		wantErr bool
	}{
		"a root with patterns":     {grant: Grant{Root: "/room/1/", Publish: []string{"/7"}, Subscribe: []string{"/"}}},
		"nothing":                  {grant: Grant{}},
		"patterns without root":    {grant: Grant{Subscribe: []string{"/"}}, wantErr: true},
		"a root that is no prefix": {grant: Grant{Root: "/room"}, wantErr: true},
		"a malformed pattern":      {grant: Grant{Root: "/", Publish: []string{"x"}}, wantErr: true},
		"a malformed wildcard":     {grant: Grant{Root: "/", Subscribe: []string{"/a{id}"}}, wantErr: true},
		"a negative max age":       {grant: Grant{MaxAge: -1}, wantErr: true},
		"a max age":                {grant: Grant{Root: "/", Subscribe: []string{"/"}, MaxAge: time.Minute}},
		"too large for AUTH_OK":    {grant: Grant{Root: "/", Subscribe: manyPatterns(20000)}, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := tt.grant.Validate()

			if tt.wantErr {
				assert.ErrorIs(t, err, ErrInvalidGrant)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// manyPatterns returns n distinct patterns.
func manyPatterns(n int) []string {
	patterns := make([]string, n)
	for i := range patterns {
		patterns[i] = fmt.Sprintf("/broadcast-%d", i)
	}
	return patterns
}

// FuzzGrantPattern_Match checks GrantPattern against PathPattern, which reads
// the same "{name}" segments: a grant pattern p covers what PathPattern p and
// p + "/" match together, a route and every path beneath it, and one ending in
// "/" what PathPattern p matches. A path it matches also intersects every
// prefix leading to it, so a listing never hides a route it grants.
func FuzzGrantPattern_Match(f *testing.F) {
	for _, seed := range [][2]string{
		{"/alice", "/alice"}, {"/alice", "/alice/hd"}, {"/alice", "/alicex"},
		{"/alice/", "/alice"}, {"/alice/", "/alice/hd"},
		{"/{user}/audio", "/a/audio"}, {"/{user}/audio", "/a/audio/hd"}, {"/{user}/audio", "//audio"},
		{"/room/{id}/", "/room/1"}, {"/room/{id}/", "/room/1/x"}, {"/", "/x/y"},
		{"/a//b", "/a//b/c"}, {"/a*", "/a*"}, {"/{x}", "/"},
	} {
		f.Add(seed[0], seed[1])
	}

	f.Fuzz(func(t *testing.T, pattern, path string) {
		g, err := ParseGrantPattern("/", pattern)
		if err != nil {
			return
		}
		want, ok := pathPatternCovers(pattern, BroadcastPath(path))
		if !ok {
			return
		}

		got := g.Match(BroadcastPath(path))

		if got != want {
			t.Fatalf("GrantPattern %q Match(%q) = %v, PathPattern says %v", pattern, path, got, want)
		}
		if !got {
			return
		}
		for i := range len(path) {
			if path[i] == '/' && !g.intersectsPrefix(path[:i+1]) {
				t.Fatalf("GrantPattern %q matches %q but not prefix %q", pattern, path, path[:i+1])
			}
		}
		if !g.intersectsPrefix(path + "/") {
			t.Fatalf("GrantPattern %q matches %q but not prefix %q", pattern, path, path+"/")
		}
	})
}

// pathPatternCovers reports what the grant pattern covers by PathPattern, or
// false when PathPattern cannot read it.
func pathPatternCovers(pattern string, path BroadcastPath) (covers, ok bool) {
	route, err := ParsePathPattern(pattern)
	if err != nil {
		return false, false
	}
	if strings.HasSuffix(pattern, "/") {
		return route.Match(path), true
	}
	beneath, err := ParsePathPattern(pattern + "/")
	if err != nil {
		return false, false
	}
	return route.Match(path) || beneath.Match(path), true
}

func TestGrantPattern_ZeroMatchesNothing(t *testing.T) {
	var p GrantPattern

	assert.False(t, p.Match("/"))
	assert.False(t, p.Match("/room/1"))
	assert.False(t, p.intersectsPrefix("/"))
	assert.False(t, p.intersectsPrefix("/room/"))
}
