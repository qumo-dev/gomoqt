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

func TestMediaTimelineEntryJSON(t *testing.T) {
	entry := MediaTimelineEntry{
		MediaTime: 2002,
		Location:  Location{GroupID: 1, ObjectID: 0},
		Wallclock: 1759924160383,
	}

	data, err := json.Marshal(entry)
	require.NoError(t, err)
	assert.JSONEq(t, `[2002,[1,0],1759924160383]`, string(data))

	var decoded MediaTimelineEntry
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, entry, decoded)
}

func TestMediaTimelineEntryJSON_InvalidEntryLength(t *testing.T) {
	var entry MediaTimelineEntry

	err := json.Unmarshal([]byte(`[1,[2,3]]`), &entry)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exactly 3 items")
}

func TestEventTimelineRecordValidate_Errors(t *testing.T) {
	tests := map[string]struct {
		record       EventTimelineRecord
		errorMessage string
	}{
		"missing selector": {
			record:       EventTimelineRecord{Data: json.RawMessage(`{}`)},
			errorMessage: "exactly one of T, L, or M",
		},
		"two selectors": {
			record:       EventTimelineRecord{Wallclock: new(int64(1)), MediaTime: new(int64(2)), Data: json.RawMessage(`{}`)},
			errorMessage: "exactly one of T, L, or M",
		},
		"missing data": {
			record:       EventTimelineRecord{Wallclock: new(int64(1))},
			errorMessage: "must contain data",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := tt.record.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errorMessage)
		})
	}
}

func TestEventTimelineRecord_UnmarshalJSON_FieldErrors(t *testing.T) {
	tests := map[string]struct {
		input string
	}{
		"not an object": {`"not an object"`},
		"bad t":         {`{"T": "not-a-number", "data": {}}`},
		"bad l":         {`{"L": "not-an-array", "data": {}}`},
		"bad m":         {`{"M": "not-a-number", "data": {}}`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var record EventTimelineRecord
			err := json.Unmarshal([]byte(tt.input), &record)
			require.Error(t, err)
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

func TestMediaTimelineEntry_UnmarshalJSON_FieldErrors(t *testing.T) {
	tests := map[string]struct {
		input string
	}{
		"not an array":  {`"not an array"`},
		"bad mediaTime": {`["not-a-number", [1,0], 12345]`},
		"bad location":  {`[2002, "not-an-array", 12345]`},
		"bad wallclock": {`[2002, [1,0], "not-a-number"]`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var entry MediaTimelineEntry
			err := json.Unmarshal([]byte(tt.input), &entry)
			require.Error(t, err)
		})
	}
}

func TestEventTimelineRecord_MarshalJSON_OmitsAbsentData(t *testing.T) {
	record := EventTimelineRecord{Wallclock: new(int64(100))}

	data, err := json.Marshal(record)
	require.NoError(t, err)
	assert.JSONEq(t, `{"T":100}`, string(data))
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

func TestTemplate_Entry(t *testing.T) {
	tmpl := Template{
		StartMediaTime: 100,
		DeltaMediaTime: 1000,
		StartLocation:  Location{GroupID: 5, ObjectID: 2},
		DeltaLocation:  Location{GroupID: 1, ObjectID: 1},
		StartWallclock: 1000000,
		DeltaWallclock: 1000,
	}

	// n=0 returns the start values unchanged.
	zero := tmpl.Entry(0)
	assert.Equal(t, int64(100), zero.MediaTime)
	assert.Equal(t, uint64(5), zero.Location.GroupID)
	assert.Equal(t, uint64(2), zero.Location.ObjectID)
	assert.Equal(t, int64(1000000), zero.Wallclock)

	// n=1 increments by exactly one delta step.
	one := tmpl.Entry(1)
	assert.Equal(t, int64(1100), one.MediaTime)
	assert.Equal(t, uint64(6), one.Location.GroupID)
	assert.Equal(t, uint64(3), one.Location.ObjectID)
	assert.Equal(t, int64(1001000), one.Wallclock)

	// n=3 scales linearly.
	three := tmpl.Entry(3)
	assert.Equal(t, int64(3100), three.MediaTime)
	assert.Equal(t, uint64(8), three.Location.GroupID)
	assert.Equal(t, uint64(5), three.Location.ObjectID)
	assert.Equal(t, int64(1003000), three.Wallclock)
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

func TestValidateMediaTimeline(t *testing.T) {
	entry := func(mediaTime int64, group uint64) MediaTimelineEntry {
		return MediaTimelineEntry{MediaTime: mediaTime, Location: Location{GroupID: group}}
	}

	tests := map[string]struct {
		entries []MediaTimelineEntry
		wantErr bool
	}{
		"empty":                        {},
		"ordered":                      {entries: []MediaTimelineEntry{entry(0, 0), entry(2002, 1), entry(4004, 2)}},
		"sparse non-sequential groups": {entries: []MediaTimelineEntry{entry(0, 7), entry(2002, 3), entry(9000, 40)}},
		"equal media times":            {entries: []MediaTimelineEntry{entry(0, 0), entry(0, 1)}},
		"out of order":                 {entries: []MediaTimelineEntry{entry(2002, 1), entry(0, 0)}, wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := ValidateMediaTimeline(tt.entries)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestEventTimelineRecord_Draft02Keys(t *testing.T) {
	tests := map[string]struct {
		input   string
		wantErr bool
	}{
		"wallclock index":         {input: `{"T":1756885678361,"data":{"homeScore":2}}`},
		"location index":          {input: `{"L":[1,0],"data":[47.1662,8.5155]}`},
		"media time index":        {input: `{"M":23051,"data":"text"}`},
		"null data":               {input: `{"M":1,"data":null}`},
		"number data":             {input: `{"M":1,"data":42}`},
		"unknown member is kept":  {input: `{"T":1,"data":{},"com.example":42}`},
		"lowercase key is legacy": {input: `{"t":1,"data":{}}`, wantErr: true},
		"missing data":            {input: `{"T":1}`, wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var record EventTimelineRecord
			require.NoError(t, json.Unmarshal([]byte(tt.input), &record))
			err := record.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)

			data, err := json.Marshal(record)
			require.NoError(t, err)
			assert.JSONEq(t, tt.input, string(data))
		})
	}
}
