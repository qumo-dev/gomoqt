package moqt

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBroadcastPath_String(t *testing.T) {
	assert.Equal(t, "/test/path", BroadcastPath("/test/path").String())
}

func TestBroadcastPath_HasPrefix(t *testing.T) {
	tests := map[string]struct {
		path     BroadcastPath
		prefix   string
		expected bool
	}{
		"empty path with root prefix": {
			path:     BroadcastPath(""),
			prefix:   "/",
			expected: false,
		},
		"matching prefix with trailing slash": {
			path:     BroadcastPath("/test/path/segment"),
			prefix:   "/test/",
			expected: true,
		},
		"non-matching prefix": {
			path:     BroadcastPath("/test/path"),
			prefix:   "/other/",
			expected: false,
		},
		"root prefix matches all": {
			path:     BroadcastPath("/test/path"),
			prefix:   "/",
			expected: true,
		},
		"exact match with trailing slash": {
			path:     BroadcastPath("/test/path"),
			prefix:   "/test/path/",
			expected: false,
		},
		"partial segment should not match": {
			path:     BroadcastPath("/testroom/alice"),
			prefix:   "/test/",
			expected: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := tt.path.HasPrefix(tt.prefix)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestBroadcastPath_Equal(t *testing.T) {
	tests := map[string]struct {
		path     BroadcastPath
		target   BroadcastPath
		expected bool
	}{
		"identical paths": {
			path:     BroadcastPath("/test/path"),
			target:   BroadcastPath("/test/path"),
			expected: true,
		},
		"different paths": {
			path:     BroadcastPath("/test/path1"),
			target:   BroadcastPath("/test/path2"),
			expected: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := tt.path.Equal(tt.target)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestBroadcastPath_Extension(t *testing.T) {
	tests := map[string]struct {
		path     BroadcastPath
		expected string
	}{
		"no extension": {
			path:     BroadcastPath("/test/path"),
			expected: "",
		},
		"with extension": {
			path:     BroadcastPath("/test/path.mp4"),
			expected: ".mp4",
		},
		"multiple dots": {
			path:     BroadcastPath("/test/path.backup.mp4"),
			expected: ".mp4",
		},
		"path ending with dot": {
			path:     BroadcastPath("/test/path."),
			expected: ".",
		},
		"empty path": {
			path:     BroadcastPath(""),
			expected: "",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := tt.path.Extension()
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestBroadcastPath_GetSuffix(t *testing.T) {
	tests := map[string]struct {
		path           BroadcastPath
		prefix         string
		expectedSuffix string
		expectedOk     bool
	}{
		"valid prefix match": {
			path:           BroadcastPath("/root/path/to/file"),
			prefix:         "/root/path/",
			expectedSuffix: "to/file",
			expectedOk:     true,
		},
		"prefix not found": {
			path:           BroadcastPath("/root/path/to/file"),
			prefix:         "/other/path/",
			expectedSuffix: "",
			expectedOk:     false,
		},
		"exact match with trailing slash": {
			path:           BroadcastPath("/root/path"),
			prefix:         "/root/path/",
			expectedSuffix: "",
			expectedOk:     false,
		},
		"root prefix": {
			path:           BroadcastPath("/test/file"),
			prefix:         "/",
			expectedSuffix: "test/file",
			expectedOk:     true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			suffix, ok := tt.path.GetSuffix(tt.prefix)
			assert.Equal(t, tt.expectedOk, ok)
			assert.Equal(t, tt.expectedSuffix, suffix)
		})
	}
}
