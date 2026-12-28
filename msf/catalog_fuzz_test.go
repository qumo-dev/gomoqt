package msf

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fuzzCatalogSeeds are hand-written catalogs covering edge cases the spec
// examples do not.
var fuzzCatalogSeeds = []string{
	`{"version":"draft-02","tracks":[]}`,
	`{"version":"draft-02","tracks":[{"name":"v","namespace":null,"packaging":"loc","isLive":null}]}`,
	`{"version":"draft-02","tracks":[{"name":"café","packaging":"loc","isLive":true,"depends":["x",1]}]}`,
	`{"version":"draft-02","tracks":[{"name":"😀","packaging":"loc","isLive":true}]}`,
	`{"version":"draft-02","tracks":[{"name":"v","namespace":"a//b","packaging":"loc","isLive":true}]}`,
	`{"version":"draft-02","tracks":[{"name":"v","packaging":"loc","isLive":true,"packagingMetadata":"streamMapping=object;"}]}`,
	`{"version":"draft-02","tracks":[{"name":"v","packaging":"loc","isLive":true}],"tracks":[]}`,
	`{"version":"draft-02","publishTracks":[{"name":"6","namespace":"logs/r1","packaging":"moqlog","role":"log","isLive":true}],"tracks":[]}`,
	`{"version":"draft-02","initDataList":[{"id":"i","type":"track-property","data":"0x0D"}],"tracks":[{"name":"v","packaging":"loc","isLive":true,"initRef":"i"}]}`,
	`{"version":2}`,
	`[]`,
	"\xEF\xBB\xBF{}",
}

// assertCatalogRoundTrip checks, for data that parses as a catalog, that its
// encoding parses again, validates exactly as the original does, and
// re-encodes to the same bytes.
func assertCatalogRoundTrip(tb testing.TB, data []byte) {
	tb.Helper()
	catalog, err := ParseCatalog(data)
	if err != nil {
		return
	}
	encoded, err := json.Marshal(catalog)
	require.NoError(tb, err)
	again, err := ParseCatalog(encoded)
	require.NoError(tb, err, "the encoding of a parsed catalog must parse: %s", encoded)
	assert.Equal(tb, errorString(catalog.Validate()), errorString(again.Validate()), "validation must survive a round trip")
	reencoded, err := json.Marshal(again)
	require.NoError(tb, err)
	assert.Equal(tb, string(encoded), string(reencoded), "encoding must be stable")
}

// errorString returns err's message, or "" for nil.
func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func FuzzParseCatalog(f *testing.F) {
	for _, data := range readSpecExamples(f) {
		if !isDeltaJSON(data) {
			f.Add(data)
		}
	}
	for _, seed := range fuzzCatalogSeeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		assertCatalogRoundTrip(t, data)
	})
}
