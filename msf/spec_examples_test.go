package msf

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// specExampleDir holds the catalog examples of draft-ietf-moq-msf-02 §5.6,
// extracted verbatim from the draft text, one JSON object per file named
// after its section (5.6.14 has the template and its resolved form).
const specExampleDir = "testdata/draft02"

// readSpecExamples returns the spec example files keyed by file name.
func readSpecExamples(tb testing.TB) map[string][]byte {
	tb.Helper()
	paths, err := filepath.Glob(filepath.Join(specExampleDir, "*.json"))
	require.NoError(tb, err)
	require.NotEmpty(tb, paths)
	examples := make(map[string][]byte, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		require.NoError(tb, err)
		examples[filepath.Base(path)] = data
	}
	return examples
}

// isDeltaJSON reports whether data is a delta update rather than an
// independent catalog.
func isDeltaJSON(data []byte) bool {
	return bytes.Contains(data, []byte(`"deltaUpdate"`))
}

// TestSpecExamples_ParseAndValidate runs every catalog example of the draft
// through the parser and Validate, and checks that ParseCatalog rejects the
// delta updates. Every catalog example of draft-02 validates as written; an
// example the draft gets wrong would be recorded here with the rule it breaks
// rather than relaxing Validate.
func TestSpecExamples_ParseAndValidate(t *testing.T) {
	examples := readSpecExamples(t)
	assert.Len(t, examples, 18, "the draft has 17 catalog examples; 5.6.14 has two documents")

	for name, data := range examples {
		t.Run(name, func(t *testing.T) {
			if isDeltaJSON(data) {
				_, err := ParseCatalog(data)
				assert.Error(t, err, "a delta update is not an independent catalog")
				return
			}
			catalog, err := ParseCatalog(data)
			require.NoError(t, err)
			assert.NoError(t, catalog.Validate())
		})
	}
}

// TestSpecExamples_RoundTrip checks that every catalog example re-encodes to
// a document that parses and validates to the same encoding.
func TestSpecExamples_RoundTrip(t *testing.T) {
	for name, data := range readSpecExamples(t) {
		t.Run(name, func(t *testing.T) {
			assertCatalogRoundTrip(t, data)
		})
	}
}
