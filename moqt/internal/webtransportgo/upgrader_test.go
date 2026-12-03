package webtransportgo

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpgrader_Upgrade_NonWebTransportRequest(t *testing.T) {
	u := &Upgrader{}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "https://example.com/moq", nil)

	conn, err := u.Upgrade(w, r)

	require.Error(t, err)
	assert.Nil(t, conn)
}

func TestWrapSession_NilSession(t *testing.T) {
	conn := wrapSession(nil)
	assert.Nil(t, conn)
}

func TestUpgrader_Upgrade_ProtocolMismatch(t *testing.T) {
	u := &Upgrader{
		ApplicationProtocols: []string{"moq-lite-06"},
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("CONNECT", "https://example.com/moq", nil)
	r.Header.Set("WT-Available-Protocols", `"moq-lite-04"`)

	conn, err := u.Upgrade(w, r)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no supported application protocol")
	assert.Nil(t, conn)
}

func TestUpgrader_hasMatchingProtocol(t *testing.T) {
	tests := map[string]struct {
		supported []string
		header    string
		expected  bool
	}{
		"empty application protocols":      {supported: nil, header: `"moq-lite-06"`},
		"invalid structured header syntax": {supported: []string{"moq-lite-06"}, header: `invalid,,,///`},
		"non-string items in list":         {supported: []string{"moq-lite-06"}, header: `12345`},
		"matching protocol found": {
			supported: []string{"moq-lite-06"},
			header:    `"moq-lite-04", "moq-lite-06"`,
			expected:  true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			u := &Upgrader{ApplicationProtocols: tt.supported}
			assert.Equal(t, tt.expected, u.hasMatchingProtocol([]string{tt.header}))
		})
	}
}
