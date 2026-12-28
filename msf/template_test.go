package msf

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocationJSON(t *testing.T) {
	location := Location{GroupID: 12, ObjectID: 3}

	data, err := json.Marshal(location)
	require.NoError(t, err)
	assert.JSONEq(t, `[12,3]`, string(data))

	var decoded Location
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, location, decoded)
}

func TestLocationJSON_InvalidEntryLength(t *testing.T) {
	tests := []string{
		`[1]`,
		`[1,2,3]`,
	}

	for _, input := range tests {
		t.Run(input, func(t *testing.T) {
			var location Location
			err := json.Unmarshal([]byte(input), &location)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "exactly 2 items")
		})
	}
}

func TestLocation_UnmarshalJSON_InvalidElementTypes(t *testing.T) {
	tests := map[string]struct {
		input string
	}{
		"not an array":              {`"not an array"`},
		"first element not number":  {`["not-uint", 3]`},
		"second element not number": {`[5, "not-uint"]`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var loc Location
			err := json.Unmarshal([]byte(tt.input), &loc)
			require.Error(t, err)
		})
	}
}

func TestTemplate_RoundTrip(t *testing.T) {
	tmpl := Template{
		StartMediaTime: 0,
		DeltaMediaTime: 2002,
		StartLocation:  Location{GroupID: 0, ObjectID: 0},
		DeltaLocation:  Location{GroupID: 1, ObjectID: 0},
		StartWallclock: 1759924158381,
		DeltaWallclock: 2002,
	}

	data, err := json.Marshal(tmpl)
	require.NoError(t, err)
	assert.JSONEq(t, `[0,2002,[0,0],[1,0],1759924158381,2002]`, string(data))

	var decoded Template
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, tmpl, decoded)
}

func TestTemplate_UnmarshalJSON_InvalidLength(t *testing.T) {
	tests := map[string]string{
		"too few":  `[0,2002,[0,0],[1,0],1759924158381]`,
		"too many": `[0,2002,[0,0],[1,0],1759924158381,2002,1]`,
		"empty":    `[]`,
	}

	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			var tmpl Template
			err := json.Unmarshal([]byte(input), &tmpl)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "exactly 6 items")
		})
	}
}

func TestTemplate_Clone_Nil(t *testing.T) {
	var tmpl *Template
	assert.Nil(t, tmpl.Clone())
}

func TestTemplate_Clone_RoundTrip(t *testing.T) {
	tmpl := &Template{
		StartMediaTime: 1,
		DeltaMediaTime: 2,
		StartLocation:  Location{GroupID: 3, ObjectID: 4},
		DeltaLocation:  Location{GroupID: 5, ObjectID: 6},
		StartWallclock: 7,
		DeltaWallclock: 8,
	}
	clone := tmpl.Clone()
	require.NotNil(t, clone)
	assert.Equal(t, *tmpl, *clone)
	clone.DeltaMediaTime = 999
	assert.Equal(t, int64(2), tmpl.DeltaMediaTime, "original must not be mutated")
}
