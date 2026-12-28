package msf

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackaging_StringAndKnown(t *testing.T) {
	tests := map[string]struct {
		packaging Packaging
		expected  string
		known     bool
	}{
		"loc":            {packaging: PackagingLOC, expected: "loc", known: true},
		"media timeline": {packaging: PackagingMediaTimeline, expected: "mediatimeline", known: true},
		"event timeline": {packaging: PackagingEventTimeline, expected: "eventtimeline", known: true},
		"moqlog":         {packaging: PackagingMoqLog, expected: "moqlog", known: true},
		"moqmetrics":     {packaging: PackagingMoqMetrics, expected: "moqmetrics", known: true},
		"catalog":        {packaging: PackagingCatalog, expected: "catalog", known: true},
		"cmaf":           {packaging: PackagingCMAF, expected: "cmaf", known: true},
		"legacy":         {packaging: PackagingLegacy, expected: "legacy", known: true},
		"custom":         {packaging: Packaging("custom"), expected: "custom", known: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.packaging.String())
			assert.Equal(t, tt.known, tt.packaging.IsKnown())
		})
	}
}

func TestRole_StringAndKnown(t *testing.T) {
	tests := map[string]struct {
		role     Role
		expected string
		known    bool
	}{
		"video":            {role: RoleVideo, expected: "video", known: true},
		"audio":            {role: RoleAudio, expected: "audio", known: true},
		"audiodescription": {role: RoleAudioDescription, expected: "audiodescription", known: true},
		"caption":          {role: RoleCaption, expected: "caption", known: true},
		"subtitle":         {role: RoleSubtitle, expected: "subtitle", known: true},
		"signlanguage":     {role: RoleSignLanguage, expected: "signlanguage", known: true},
		"mediatimeline":    {role: RoleMediaTimeline, expected: "mediatimeline", known: true},
		"eventtimeline":    {role: RoleEventTimeline, expected: "eventtimeline", known: true},
		"log":              {role: RoleLog, expected: "log", known: true},
		"metrics":          {role: RoleMetrics, expected: "metrics", known: true},
		"data":             {role: RoleData, expected: "data", known: true},
		"custom":           {role: Role("custom"), expected: "custom", known: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.role.String())
			assert.Equal(t, tt.known, tt.role.IsKnown())
		})
	}
}

func TestCatalogValidate_Errors(t *testing.T) {
	tests := map[string]struct {
		catalog      Catalog
		errorMessage string
	}{
		"duplicate identity across tracks and publishTracks": {
			catalog: Catalog{
				Version:          CurrentVersion,
				DefaultNamespace: "live/demo",
				Tracks:           []Track{{Name: "0", Packaging: PackagingLOC, IsLive: new(true)}},
				PublishTracks:    []Track{{Name: "0", Packaging: PackagingMoqLog, Role: RoleLog, IsLive: new(true)}},
			},
			errorMessage: "publishTracks[0]: duplicate track identity",
		},
		"every track requires isLive": {
			catalog: Catalog{
				Version: CurrentVersion,
				Tracks:  []Track{{Name: "events", Packaging: PackagingEventTimeline, EventType: "com.example.e"}},
			},
			errorMessage: "isLive is required",
		},
		"live track rejects duration": {
			catalog: Catalog{
				Version: CurrentVersion,
				Tracks: []Track{{
					Name:          "video",
					Packaging:     PackagingLOC,
					IsLive:        new(true),
					TrackDuration: new(int64(1)),
				}},
			},
			errorMessage: "trackDuration must not be present when isLive is true",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := tt.catalog.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errorMessage)
		})
	}
}

func TestCatalogValidate_TimelineRequirements(t *testing.T) {
	catalog := Catalog{
		Version: CurrentVersion,
		Tracks: []Track{
			{Name: "timeline", Packaging: PackagingMediaTimeline, IsLive: new(true)},
			{Name: "events", Packaging: PackagingEventTimeline, IsLive: new(true)},
		},
	}

	err := catalog.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mediatimeline tracks must declare depends")
	assert.Contains(t, err.Error(), "eventType is required for eventtimeline tracks")
	assert.NotContains(t, err.Error(), "mimeType")
}

func TestCatalogRoundTrip_PreservesCustomFields(t *testing.T) {
	input := []byte(`{
		"version": "draft-02",
		"generatedAt": 1234,
		"com.example.catalog": "premium",
		"tracks": [
			{
				"name": "video",
				"packaging": "loc",
				"isLive": true,
				"com.example.track": 7
			}
		]
	}`)

	var catalog Catalog
	require.NoError(t, json.Unmarshal(input, &catalog))
	require.Contains(t, catalog.ExtraFields, "com.example.catalog")
	require.Contains(t, catalog.Tracks[0].ExtraFields, "com.example.track")

	output, err := json.Marshal(catalog)
	require.NoError(t, err)
	assert.Contains(t, string(output), `"com.example.catalog":"premium"`)
	assert.Contains(t, string(output), `"com.example.track":7`)
}

func TestParseCatalog_RejectsDeltaJSON(t *testing.T) {
	_, err := ParseCatalog([]byte(`{"generatedAt": 1, "deltaUpdate": [{"op":"add","tracks":[{"name": "video", "packaging": "loc", "isLive": true}]}]}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delta catalog fields are not allowed")
}

func TestParseCatalog_RejectsTrailingJSON(t *testing.T) {
	_, err := ParseCatalog([]byte(`{"version": "draft-02"} {"extra":2}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "after top-level value")
}

func TestValidationError_EmptyProblems(t *testing.T) {
	err := &ValidationError{}
	assert.Equal(t, "msf: validation failed", err.Error())
}

func TestTrackID_String(t *testing.T) {
	tests := map[string]struct {
		id       TrackID
		expected string
	}{
		"with namespace": {
			id:       TrackID{Namespace: "live/demo", Name: "video"},
			expected: "live/demo/video",
		},
		"empty namespace": {
			id:       TrackID{Namespace: "", Name: "video"},
			expected: "video",
		},
		"inherited namespace sentinel": {
			id:       TrackID{Namespace: inheritedNamespaceSentinel, Name: "video"},
			expected: "video",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.id.String())
		})
	}
}

func TestTrackRoundTrip_AllFields(t *testing.T) {
	track := Track{
		Namespace:     "live/demo",
		Name:          "video",
		Packaging:     PackagingLOC,
		EventType:     "",
		Role:          RoleVideo,
		IsLive:        new(true),
		TargetLatency: new(int64(500)),
		Label:         "HD",
		RenderGroup:   new(int64(1)),
		AltGroup:      new(int64(2)),
		InitRef:       "init1",
		Depends:       []Dependency{{TrackName: "audio"}},
		TemporalID:    new(int64(3)),
		SpatialID:     new(int64(1)),
		Codec:         "av01",
		MimeType:      "video/mp4",
		Framerate:     new(int64(30)),
		Timescale:     new(int64(90000)),
		Bitrate:       new(int64(5000000)),
		Width:         new(int64(1920)),
		Height:        new(int64(1080)),
		SampleRate:    new(int64(48000)),
		ChannelConfig: "stereo",
		DisplayWidth:  new(int64(1920)),
		DisplayHeight: new(int64(1080)),
		Language:      "en",
		TrackDuration: nil,
	}

	data, err := json.Marshal(track)
	require.NoError(t, err)

	var decoded Track
	require.NoError(t, json.Unmarshal(data, &decoded))

	assert.Equal(t, track.Namespace, decoded.Namespace)
	assert.Equal(t, track.Name, decoded.Name)
	assert.Equal(t, track.Packaging, decoded.Packaging)
	assert.Equal(t, track.Role, decoded.Role)
	require.NotNil(t, decoded.IsLive)
	assert.True(t, *decoded.IsLive)
	assert.Equal(t, int64(500), *decoded.TargetLatency)
	assert.Equal(t, "HD", decoded.Label)
	assert.Equal(t, int64(1), *decoded.RenderGroup)
	assert.Equal(t, int64(2), *decoded.AltGroup)
	assert.Equal(t, "init1", decoded.InitRef)
	assert.Equal(t, []Dependency{{TrackName: "audio"}}, decoded.Depends)
	assert.Equal(t, int64(3), *decoded.TemporalID)
	assert.Equal(t, int64(1), *decoded.SpatialID)
	assert.Equal(t, "av01", decoded.Codec)
	assert.Equal(t, "video/mp4", decoded.MimeType)
	assert.Equal(t, int64(30), *decoded.Framerate)
	assert.Equal(t, int64(90000), *decoded.Timescale)
	assert.Equal(t, int64(5000000), *decoded.Bitrate)
	assert.Equal(t, int64(1920), *decoded.Width)
	assert.Equal(t, int64(1080), *decoded.Height)
	assert.Equal(t, int64(48000), *decoded.SampleRate)
	assert.Equal(t, "stereo", decoded.ChannelConfig)
	assert.Equal(t, int64(1920), *decoded.DisplayWidth)
	assert.Equal(t, int64(1080), *decoded.DisplayHeight)
	assert.Equal(t, "en", decoded.Language)
}

func TestTrackValidate_Errors(t *testing.T) {
	tests := map[string]struct {
		track        Track
		errorMessage string
	}{
		"eventtimeline missing eventType": {
			track: Track{
				Name:      "events",
				Packaging: PackagingEventTimeline,
				IsLive:    new(true),
			},
			errorMessage: "eventType is required for eventtimeline tracks",
		},
		"eventType on another packaging": {
			track: Track{
				Name:      "video",
				Packaging: PackagingLOC,
				EventType: "invalid",
				IsLive:    new(true),
			},
			errorMessage: "eventType must only be set for eventtimeline tracks",
		},
		"track missing name": {
			track: Track{
				Packaging: PackagingLOC,
				IsLive:    new(true),
			},
			errorMessage: "name is required",
		},
		"track missing packaging": {
			track: Track{
				Name:   "video",
				IsLive: new(true),
			},
			errorMessage: "packaging is required",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			problems := tt.track.validate(trackListTracks)
			require.NotEmpty(t, problems)
			assert.Contains(t, problems[0], tt.errorMessage)
		})
	}
}

func TestTrackValidate_EventTimelineNeedsNoDependsOrMimeType(t *testing.T) {
	track := Track{Name: "events", Packaging: PackagingEventTimeline, EventType: "com.example.score", IsLive: new(true)}
	assert.Empty(t, track.validate(trackListTracks))
}

func TestCatalogUnmarshalJSON_IsComplete(t *testing.T) {
	input := `{"version": "draft-02","isComplete":true}`
	catalog, err := ParseCatalogString(input)
	require.NoError(t, err)
	assert.True(t, catalog.IsComplete)
}

func TestDecodeOrderedObject_InvalidJSON(t *testing.T) {
	tests := map[string]struct {
		input        string
		errorMessage string
	}{
		"not an object": {
			input:        `[1,2,3]`,
			errorMessage: "expected JSON object",
		},
		"empty input": {
			input:        ``,
			errorMessage: "",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := decodeOrderedObject([]byte(tt.input))
			require.Error(t, err)
			if tt.errorMessage != "" {
				assert.Contains(t, err.Error(), tt.errorMessage)
			}
		})
	}
}

func TestCatalogMarshalJSON_EmptyCatalog(t *testing.T) {
	catalog := Catalog{}
	data, err := json.Marshal(catalog)
	require.NoError(t, err)
	assert.Equal(t, `{"tracks":[]}`, string(data))
}

func TestTrack_hasField_UnknownField(t *testing.T) {
	track := Track{}
	assert.False(t, track.hasField("unknownField"))
}

func TestTrack_hasField_MateriallySet(t *testing.T) {
	track := Track{
		Namespace:     "live",
		Name:          "video",
		Packaging:     PackagingLOC,
		EventType:     "test",
		Role:          RoleVideo,
		IsLive:        new(true),
		TargetLatency: new(int64(100)),
		Label:         "HD",
		RenderGroup:   new(int64(1)),
		AltGroup:      new(int64(1)),
		InitRef:       "init1",
		Depends:       []Dependency{{TrackName: "a"}},
		TemporalID:    new(int64(0)),
		SpatialID:     new(int64(0)),
		Codec:         "av01",
		MimeType:      "video/mp4",
		Framerate:     new(int64(30)),
		Timescale:     new(int64(90000)),
		Bitrate:       new(int64(5000)),
		Width:         new(int64(1920)),
		Height:        new(int64(1080)),
		SampleRate:    new(int64(48000)),
		ChannelConfig: "stereo",
		DisplayWidth:  new(int64(1920)),
		DisplayHeight: new(int64(1080)),
		Language:      "en",
		TrackDuration: new(int64(60000)),
	}

	fields := []string{
		"namespace", "name", "packaging", "eventType", "role", "isLive",
		"targetLatency", "label", "renderGroup", "altGroup", "initRef",
		"depends", "temporalId", "spatialId", "codec", "mimeType",
		"framerate", "timescale", "bitrate", "width", "height",
		"samplerate", "channelConfig", "displayWidth", "displayHeight",
		"lang", "trackDuration",
	}

	for _, field := range fields {
		assert.True(t, track.hasField(field), "hasField(%q) should be true", field)
	}
}

func TestTrackDuration_VODRoundTrip(t *testing.T) {
	input := `{
		"version": "draft-02",
		"tracks": [{
			"name": "video",
			"packaging": "loc",
			"isLive": false,
			"trackDuration": 120000
		}]
	}`

	catalog, err := ParseCatalogString(input)
	require.NoError(t, err)
	require.Len(t, catalog.Tracks, 1)
	require.NotNil(t, catalog.Tracks[0].TrackDuration)
	assert.Equal(t, int64(120000), *catalog.Tracks[0].TrackDuration)

	data, err := json.Marshal(catalog)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"trackDuration":120000`)
}

func TestTrack_Clone_NilBoolPtr(t *testing.T) {
	track := Track{Name: "video", Packaging: PackagingLOC} // IsLive nil
	clone := track.Clone()
	assert.Nil(t, clone.IsLive)
}

func TestTrackUnmarshalJSON_InvalidJSON(t *testing.T) {
	var track Track
	err := json.Unmarshal([]byte(`"not-an-object"`), &track)
	require.Error(t, err)
}

func TestTrack_UnmarshalJSON_FieldErrors(t *testing.T) {
	tests := map[string]string{
		"namespace":     `{"namespace": 123}`,
		"name":          `{"name": 123}`,
		"packaging":     `{"packaging": 123}`,
		"eventType":     `{"eventType": 123}`,
		"role":          `{"role": 123}`,
		"isLive":        `{"isLive": "notbool"}`,
		"targetLatency": `{"targetLatency": "notnum"}`,
		"label":         `{"label": 123}`,
		"renderGroup":   `{"renderGroup": "notnum"}`,
		"altGroup":      `{"altGroup": "notnum"}`,
		"initRef":       `{"initRef": 123}`,
		"depends":       `{"depends": "notarray"}`,
		"temporalId":    `{"temporalId": "notnum"}`,
		"spatialId":     `{"spatialId": "notnum"}`,
		"codec":         `{"codec": 123}`,
		"mimeType":      `{"mimeType": 123}`,
		"framerate":     `{"framerate": "notnum"}`,
		"timescale":     `{"timescale": "notnum"}`,
		"bitrate":       `{"bitrate": "notnum"}`,
		"width":         `{"width": "notnum"}`,
		"height":        `{"height": "notnum"}`,
		"samplerate":    `{"samplerate": "notnum"}`,
		"channelConfig": `{"channelConfig": 123}`,
		"displayWidth":  `{"displayWidth": "notnum"}`,
		"displayHeight": `{"displayHeight": "notnum"}`,
		"lang":          `{"lang": 123}`,
		"trackDuration": `{"trackDuration": "notnum"}`,
	}

	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			var track Track
			err := json.Unmarshal([]byte(input), &track)
			require.Error(t, err, "field %q with invalid type should fail", name)
		})
	}
}

func TestCatalogUnmarshalJSON_FieldErrors(t *testing.T) {
	tests := map[string]struct {
		input string
	}{
		"bad version":     {`{"version": 2}`},
		"bad generatedAt": {`{"version": "draft-02", "generatedAt": "not-a-number"}`},
		"bad isComplete":  {`{"version": "draft-02", "isComplete": "not-a-bool"}`},
		"bad tracks":      {`{"version": "draft-02", "tracks": "not-an-array"}`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ParseCatalogString(tt.input)
			require.Error(t, err)
		})
	}
}

func TestDecodeOrderedObject_TruncatedAfterKey(t *testing.T) {
	// Decode fails when the value is missing after the colon.
	_, err := decodeOrderedObject([]byte(`{"key":`))
	require.Error(t, err)
}

func TestDecodeOrderedObject_TruncatedBeforeClosingBrace(t *testing.T) {
	// Token() for closing brace fails when `}` is absent.
	_, err := decodeOrderedObject([]byte(`{"key": 1`))
	require.Error(t, err)
}

func TestDecodeOrderedObject_TrailingGarbage(t *testing.T) {
	// Non-JSON trailing bytes cause a non-EOF error on the second token read.
	_, err := decodeOrderedObject([]byte(`{"version": "draft-02"}abc`))
	require.Error(t, err)
}

func TestCatalog_PublishTracksAndInitDataList_RoundTrip(t *testing.T) {
	target := int64(100)
	catalog := Catalog{
		Version: CurrentVersion,
		PublishTracks: []Track{{
			Namespace:     "moq-syslog.arpa/logs-v1/r1",
			Name:          "6",
			Packaging:     PackagingMoqLog,
			Role:          RoleLog,
			IsLive:        new(true),
			ConnectionURI: "moqt://example.com/log",
		}},
		InitDataList: []InitDataRef{
			{ID: "init1", Type: "inline", Data: "AAAA"},
		},
		Tracks: []Track{{
			Name:      "video",
			Packaging: PackagingLOC,
			IsLive:    new(true),
			InitRef:   "init1",
			Buffers:   &Buffers{Target: &target},
		}},
	}

	data, err := json.Marshal(catalog)
	require.NoError(t, err)

	var decoded Catalog
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.Len(t, decoded.PublishTracks, 1)
	assert.Equal(t, "6", decoded.PublishTracks[0].Name)
	// initDataList is encoded after tracks (§5.1.7).
	assert.Greater(t, strings.Index(string(data), `"initDataList"`), strings.Index(string(data), `"tracks"`))
	assert.Equal(t, PackagingMoqLog, decoded.PublishTracks[0].Packaging)
	require.Len(t, decoded.InitDataList, 1)
	assert.Equal(t, "init1", decoded.InitDataList[0].ID)
	assert.Equal(t, "inline", decoded.InitDataList[0].Type)
	assert.Equal(t, "AAAA", decoded.InitDataList[0].Data)

	require.NoError(t, decoded.Validate())
}

func TestCatalogValidate_CipherSuiteRequiredForMoQSecureObjects(t *testing.T) {
	tests := map[string]struct {
		scheme      string
		cipherSuite string
		wantErr     bool
	}{
		"moq-secure-objects without cipherSuite": {scheme: EncryptionSchemeMoQSecureObjects, wantErr: true},
		"moq-secure-objects with cipherSuite":    {scheme: EncryptionSchemeMoQSecureObjects, cipherSuite: "AES_256_GCM"},
		"custom scheme without cipherSuite":      {scheme: "com.example.custom-encryption"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			catalog := Catalog{
				Version: CurrentVersion,
				Tracks: []Track{{
					Name:             "video",
					Packaging:        PackagingLOC,
					IsLive:           new(true),
					EncryptionScheme: tt.scheme,
					CipherSuite:      tt.cipherSuite,
				}},
			}

			err := catalog.Validate()
			if !tt.wantErr {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cipherSuite is required when encryptionScheme is moq-secure-objects")
		})
	}
}

func TestCatalogValidate_DanglingInitRef(t *testing.T) {
	catalog := Catalog{
		Version: CurrentVersion,
		InitDataList: []InitDataRef{
			{ID: "init1", Type: "inline", Data: "AAAA"},
		},
		Tracks: []Track{{
			Name:      "video",
			Packaging: PackagingLOC,
			IsLive:    new(true),
			InitRef:   "nonexistent",
		}},
	}

	err := catalog.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initRef")
	assert.Contains(t, err.Error(), "does not match any initDataList id")
}

// TestCatalogValidate_DanglingInitRefWithoutInitDataList checks that an
// initRef must resolve even when the catalog declares no initDataList.
func TestCatalogValidate_DanglingInitRefWithoutInitDataList(t *testing.T) {
	catalog := Catalog{
		Version: CurrentVersion,
		Tracks:  []Track{{Name: "video", Packaging: PackagingLOC, IsLive: new(true), InitRef: "init1"}},
	}

	err := catalog.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `initRef "init1" does not match any initDataList id`)
}

func TestCatalogValidate_DuplicateInitDataListIDs(t *testing.T) {
	catalog := Catalog{
		Version: CurrentVersion,
		InitDataList: []InitDataRef{
			{ID: "init1", Type: "inline", Data: "AAAA"},
			{ID: "init1", Type: "inline", Data: "BBBB"},
		},
		Tracks: []Track{{
			Name:      "video",
			Packaging: PackagingLOC,
			IsLive:    new(true),
			InitRef:   "init1",
		}},
	}

	err := catalog.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate init id")
}

func TestCatalogValidate_InitDataListMissingID(t *testing.T) {
	catalog := Catalog{
		Version: CurrentVersion,
		InitDataList: []InitDataRef{
			{Type: "inline", Data: "x"},
		},
	}

	err := catalog.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id is required")
}

func TestInitDataRef_RoundTrip(t *testing.T) {
	ref := InitDataRef{
		ID:   "init1",
		Type: "inline",
		Data: "AAAA",
		ExtraFields: map[string]json.RawMessage{
			"custom": json.RawMessage(`42`),
		},
	}

	data, err := json.Marshal(ref)
	require.NoError(t, err)

	var decoded InitDataRef
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, "init1", decoded.ID)
	assert.Equal(t, "inline", decoded.Type)
	assert.Equal(t, "AAAA", decoded.Data)
	assert.Contains(t, decoded.ExtraFields, "custom")
}

func TestBuffers_RoundTrip(t *testing.T) {
	target := int64(500)
	min := int64(100)
	max := int64(2000)
	b := Buffers{
		Target: &target,
		Min:    &min,
		Max:    &max,
		ExtraFields: map[string]json.RawMessage{
			"unknown": json.RawMessage(`"x"`),
		},
	}

	data, err := json.Marshal(b)
	require.NoError(t, err)

	var decoded Buffers
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.NotNil(t, decoded.Target)
	assert.Equal(t, target, *decoded.Target)
	require.NotNil(t, decoded.Min)
	assert.Equal(t, min, *decoded.Min)
	require.NotNil(t, decoded.Max)
	assert.Equal(t, max, *decoded.Max)
	assert.Contains(t, decoded.ExtraFields, "unknown")
}

func TestBuffers_Clone_Nil(t *testing.T) {
	var b *Buffers
	assert.Nil(t, b.Clone())
}

func TestAccessibilityDescriptor_RoundTrip(t *testing.T) {
	desc := AccessibilityDescriptor{
		Scheme: "cea",
		Value:  "708",
		ExtraFields: map[string]json.RawMessage{
			"channel": json.RawMessage(`3`),
		},
	}

	data, err := json.Marshal(desc)
	require.NoError(t, err)

	var decoded AccessibilityDescriptor
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, "cea", decoded.Scheme)
	assert.Equal(t, "708", decoded.Value)
	assert.Contains(t, decoded.ExtraFields, "channel")
}

func TestCatalogValidate_Version(t *testing.T) {
	tests := map[string]struct {
		version  string
		errMatch string
	}{
		"current":        {version: CurrentVersion},
		"missing":        {version: "", errMatch: "catalog version is required"},
		"previous draft": {version: "draft-01", errMatch: `unsupported catalog version "draft-01"`},
		"numeric":        {version: "1", errMatch: "unsupported catalog version"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := Catalog{Version: tt.version}.Validate()
			if tt.errMatch == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMatch)
		})
	}
}

func TestCatalogValidate_RequiredFieldsPerPackagingAndRole(t *testing.T) {
	tests := map[string]struct {
		track   Track
		missing []string
	}{
		"loc audio":            {track: Track{Packaging: PackagingLOC, Role: RoleAudio}, missing: []string{"codec", "bitrate", "samplerate", "channelConfig"}},
		"loc video":            {track: Track{Packaging: PackagingLOC, Role: RoleVideo}, missing: []string{"codec", "bitrate", "framerate"}},
		"loc audiodescription": {track: Track{Packaging: PackagingLOC, Role: RoleAudioDescription}, missing: []string{"codec", "samplerate", "channelConfig", "lang"}},
		"loc signlanguage":     {track: Track{Packaging: PackagingLOC, Role: RoleSignLanguage}, missing: []string{"codec", "framerate"}},
		"loc without role":     {track: Track{Packaging: PackagingLOC}},
		"loc caption":          {track: Track{Packaging: PackagingLOC, Role: RoleCaption}},
		"loc data":             {track: Track{Packaging: PackagingLOC, Role: RoleData}},
		"complete loc audio": {
			track: Track{Packaging: PackagingLOC, Role: RoleAudio, Codec: "opus", Bitrate: new(int64(32000)), SampleRate: new(int64(48000)), ChannelConfig: "2"},
		},
		"catalog reference": {track: Track{Packaging: PackagingCatalog}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			track := tt.track
			track.Name = "track"
			track.IsLive = new(true)

			var want []string
			for _, field := range tt.missing {
				want = append(want, field+" is required for loc tracks with role "+string(track.Role))
			}
			assert.Equal(t, want, track.validate(trackListTracks))
		})
	}
}

func TestTrackValidate_Draft02Rules(t *testing.T) {
	tests := map[string]struct {
		track    Track
		list     trackList
		errMatch string
	}{
		"empty namespace field": {
			track:    Track{Namespace: "live//demo", Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
			errMatch: "contains an empty field",
		},
		"NUL in name": {
			track:    Track{Name: "vi\x00deo", Packaging: PackagingLOC, IsLive: new(true)},
			errMatch: "contains a NUL character",
		},
		"targetLatency with buffers": {
			track:    Track{Name: "video", Packaging: PackagingLOC, IsLive: new(true), TargetLatency: new(int64(1)), Buffers: &Buffers{}},
			errMatch: "targetLatency and buffers must not both be present",
		},
		"bad packagingMetadata": {
			track:    Track{Name: "video", Packaging: PackagingLOC, IsLive: new(true), PackagingMetadata: "streamMapping=frame"},
			errMatch: "streamMapping",
		},
		"empty depends entry": {
			track:    Track{Name: "timeline", Packaging: PackagingMediaTimeline, IsLive: new(true), Depends: []Dependency{{}}},
			errMatch: "depends[0]: depends entry must not be an empty track name",
		},
		"mediatimeline with template": {
			track:    Track{Name: "timeline", Packaging: PackagingMediaTimeline, IsLive: new(true), Depends: []Dependency{{TrackName: "v"}}, Template: &Template{}},
			errMatch: "mediatimeline tracks must not also carry a template",
		},
		"moqlog in tracks": {
			track:    Track{Name: "6", Packaging: PackagingMoqLog, Role: RoleLog, IsLive: new(true)},
			list:     trackListTracks,
			errMatch: "moqlog tracks must be declared in publishTracks",
		},
		"moqlog without role": {
			track:    Track{Name: "6", Packaging: PackagingMoqLog, IsLive: new(true)},
			list:     trackListPublishTracks,
			errMatch: "moqlog tracks must have role log",
		},
		"moqmetrics binary level name": {
			track:    Track{Name: "\x04", Packaging: PackagingMoqMetrics, Role: RoleMetrics, IsLive: new(true)},
			list:     trackListPublishTracks,
			errMatch: `moqmetrics track name must be a level from "0" to "7"`,
		},
		"moqmetrics level out of range": {
			track:    Track{Name: "8", Packaging: PackagingMoqMetrics, Role: RoleMetrics, IsLive: new(true)},
			list:     trackListPublishTracks,
			errMatch: "moqmetrics track name must be a level",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			problems := tt.track.validate(tt.list)
			require.NotEmpty(t, problems)
			assert.Contains(t, strings.Join(problems, "; "), tt.errMatch)
		})
	}
}

// TestTrackValidate_PresenceComesFromValues checks that whether a field is
// present is read from its value alone: a JSON null is absent, and a decoded
// field that code clears is absent too.
func TestTrackValidate_PresenceComesFromValues(t *testing.T) {
	const video = `{"name":"video","namespace":"live/demo","packaging":"loc","role":"video","isLive":true,` +
		`"codec":"av01","bitrate":1000,"framerate":30,"packagingMetadata":"streamMapping=object"}`

	tests := map[string]struct {
		input  string
		mutate func(*Track)
		want   []string
	}{
		"decoded track is valid": {input: video},
		"null namespace inherits": {
			input: `{"name":"v","namespace":null,"packaging":"loc","isLive":true}`,
		},
		"null required isLive is absent": {
			input: `{"name":"v","packaging":"loc","isLive":null}`,
			want:  []string{"isLive is required"},
		},
		"null required bitrate is absent": {
			input: `{"name":"v","packaging":"loc","role":"video","isLive":true,"codec":"av01","bitrate":null,"framerate":30}`,
			want:  []string{"bitrate is required for loc tracks with role video"},
		},
		"null buffers is absent": {
			input: `{"name":"v","packaging":"loc","isLive":true,"targetLatency":100,"buffers":null}`,
		},
		"cleared namespace inherits": {
			input:  video,
			mutate: func(t *Track) { t.Namespace = "" },
		},
		"cleared packagingMetadata is absent": {
			input:  video,
			mutate: func(t *Track) { t.PackagingMetadata = "" },
		},
		"cleared required bitrate is missing": {
			input:  video,
			mutate: func(t *Track) { t.Bitrate = nil },
			want:   []string{"bitrate is required for loc tracks with role video"},
		},
		"cleared required codec is missing": {
			input:  video,
			mutate: func(t *Track) { t.Codec = "" },
			want:   []string{"codec is required for loc tracks with role video"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var track Track
			require.NoError(t, json.Unmarshal([]byte(tt.input), &track))
			if tt.mutate != nil {
				tt.mutate(&track)
			}
			assert.Equal(t, tt.want, track.validate(trackListTracks))
		})
	}
}

func TestTrackUnmarshalJSON_NullUnknownFieldRoundTrips(t *testing.T) {
	var track Track
	require.NoError(t, json.Unmarshal([]byte(`{"name":"v","com.example":null}`), &track))
	assert.JSONEq(t, `null`, string(track.ExtraFields["com.example"]))
}

func TestTrackValidate_ParentFieldsOnlyInCloneOrUpdate(t *testing.T) {
	catalog, err := ParseCatalogString(`{"version":"draft-02","tracks":[
		{"name":"video","packaging":"loc","isLive":true,"parentName":"x","parentNamespace":"y"}]}`)
	require.NoError(t, err)

	err = catalog.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parentName must only appear in a clone or update operation")
	assert.Contains(t, err.Error(), "parentNamespace must only appear in a clone or update operation")
}

// TestCatalogValidate_PublishTracksSpecExample uses the catalog of
// draft-ietf-moq-msf-02 §5.6.17, after variable substitution.
func TestCatalogValidate_PublishTracksSpecExample(t *testing.T) {
	catalog, err := ParseCatalogString(`{
		"version": "draft-02",
		"generatedAt": 1746104606044,
		"tracks": [{
			"name": "video", "namespace": "broadcast.example.com/live/stream1", "packaging": "loc",
			"isLive": true, "targetLatency": 2000, "role": "video", "renderGroup": 1,
			"codec": "av01.0.08M.10.0.110.09", "width": 1920, "height": 1080, "framerate": 30, "bitrate": 1500000
		}],
		"publishTracks": [
			{"namespace": "metrics.moq.arpa/metrics-v1/r1", "name": "4", "isLive": true,
			 "packaging": "moqmetrics", "role": "metrics", "authInfo": {"cat": "eyJ"}},
			{"namespace": "moq-syslog.arpa/logs-v1/r1", "name": "6", "isLive": true, "packaging": "moqlog",
			 "role": "log", "connectionURI": "moqt://logs.example.com:4443", "authInfo": {"cat": "eyJ"}}
		]
	}`)
	require.NoError(t, err)
	require.NoError(t, catalog.Validate())
	assert.Equal(t, "moqt://logs.example.com:4443", catalog.PublishTracks[1].ConnectionURI)
	assert.Contains(t, catalog.PublishTracks[0].AuthInfo, "cat")
}

func TestCatalogValidate_Dependencies(t *testing.T) {
	video := Track{Name: "video", Packaging: PackagingLOC, IsLive: new(true), RenderGroup: new(int64(1))}
	timeline := func(deps ...Dependency) Track {
		return Track{Name: "timeline", Packaging: PackagingMediaTimeline, IsLive: new(true), Depends: deps}
	}

	tests := map[string]struct {
		tracks        []Track
		publishTracks []Track
		errMatch      string
	}{
		"track name resolves":   {tracks: []Track{video, timeline(Dependency{TrackName: "video"})}},
		"render group resolves": {tracks: []Track{video, timeline(Dependency{RenderGroup: new(int64(1))})}},
		"publish track depends on a media track": {
			tracks:        []Track{video},
			publishTracks: []Track{{Name: "events", Packaging: PackagingEventTimeline, EventType: "com.example.e", IsLive: new(true), Depends: []Dependency{{TrackName: "video"}}}},
		},
		"unknown track name": {
			tracks:   []Track{video, timeline(Dependency{TrackName: "audio"})},
			errMatch: `tracks[1]: depends[0]: track name "audio" does not match any other track`,
		},
		"self reference": {
			tracks:   []Track{video, timeline(Dependency{TrackName: "timeline"})},
			errMatch: `track name "timeline" does not match any other track`,
		},
		"ambiguous track name": {
			tracks: []Track{
				video,
				{Namespace: "other/ns", Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
				timeline(Dependency{TrackName: "video"}),
			},
			errMatch: `track name "video" matches 2 tracks; it must match exactly one`,
		},
		"unknown render group": {
			tracks:   []Track{video, timeline(Dependency{RenderGroup: new(int64(2))})},
			errMatch: "tracks[1]: depends[0]: renderGroup 2 does not match any track",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := Catalog{Version: CurrentVersion, Tracks: tt.tracks, PublishTracks: tt.publishTracks}.Validate()
			if tt.errMatch == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMatch)
		})
	}
}

func TestCatalogValidate_AccessibleWindowTimeMatchesAcrossAltGroup(t *testing.T) {
	track := func(name string, altGroup int64, window *int64) Track {
		return Track{Name: name, Packaging: PackagingLOC, IsLive: new(true), AltGroup: new(altGroup), AccessibleWindowTime: window}
	}

	tests := map[string]struct {
		tracks  []Track
		wantErr bool
	}{
		"same window":              {tracks: []Track{track("a", 1, new(int64(30000))), track("b", 1, new(int64(30000)))}},
		"different alt groups":     {tracks: []Track{track("a", 1, new(int64(30000))), track("b", 2, new(int64(60000)))}},
		"both absent":              {tracks: []Track{track("a", 1, nil), track("b", 1, nil)}},
		"different windows":        {tracks: []Track{track("a", 1, new(int64(30000))), track("b", 1, new(int64(60000)))}, wantErr: true},
		"one absent and one set":   {tracks: []Track{track("a", 1, nil), track("b", 1, new(int64(60000)))}, wantErr: true},
		"third track of the group": {tracks: []Track{track("a", 1, new(int64(1))), track("b", 1, new(int64(1))), track("c", 1, new(int64(2)))}, wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := Catalog{Version: CurrentVersion, Tracks: tt.tracks}.Validate()
			if !tt.wantErr {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "accessibleWindowTime must match the other tracks of altGroup 1")
		})
	}
}

func TestCatalogValidate_InitDataListTypes(t *testing.T) {
	tests := map[string]struct {
		ref      InitDataRef
		errMatch string
	}{
		"inline":                    {ref: InitDataRef{ID: "i", Type: InitDataTypeInline, Data: "AAAA"}},
		"track property":            {ref: InitDataRef{ID: "i", Type: InitDataTypeTrackProperty, Data: "0x0D"}},
		"object property":           {ref: InitDataRef{ID: "i", Type: InitDataTypeObjectProperty, Data: "0F"}},
		"property type not hex":     {ref: InitDataRef{ID: "i", Type: InitDataTypeTrackProperty, Data: "video"}, errMatch: `initDataList[0]: data "video" must be a property type in hex notation`},
		"unknown type":              {ref: InitDataRef{ID: "i", Type: "url", Data: "x"}, errMatch: `initDataList[0]: type "url" must be`},
		"empty type stays accepted": {ref: InitDataRef{ID: "i", Data: "AAAA"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			catalog := Catalog{
				Version:      CurrentVersion,
				Tracks:       []Track{{Name: "video", Packaging: PackagingLOC, IsLive: new(true), InitRef: "i"}},
				InitDataList: []InitDataRef{tt.ref},
			}
			err := catalog.Validate()
			if tt.errMatch == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMatch)
		})
	}
}

func TestCatalogValidate_FullTrackNameUniqueness(t *testing.T) {
	tests := map[string]struct {
		tracks  []Track
		wantErr bool
	}{
		"same name in different namespaces": {
			tracks: []Track{
				{Namespace: "a/b", Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
				{Namespace: "a/c", Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
			},
		},
		"declared namespace replaces the inherited one": {
			tracks: []Track{
				{Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
				{Namespace: "live", Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
			},
		},
		"declared namespace equal to the inherited one": {
			tracks: []Track{
				{Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
				{Namespace: "catalog-ns", Name: "video", Packaging: PackagingLOC, IsLive: new(true)},
			},
			wantErr: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := Catalog{Version: CurrentVersion, DefaultNamespace: "catalog-ns", Tracks: tt.tracks}.Validate()
			if !tt.wantErr {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "duplicate track identity")
		})
	}
}

// TestCatalogMarshalJSON_EmptyTracksIsAnArray uses the terminating catalog of
// draft-ietf-moq-msf-02 §5.6.13.
func TestCatalogMarshalJSON_EmptyTracksIsAnArray(t *testing.T) {
	generatedAt := int64(1746104606044)
	catalog := Catalog{Version: CurrentVersion, GeneratedAt: &generatedAt, IsComplete: true}

	data, err := json.Marshal(catalog)
	require.NoError(t, err)
	assert.JSONEq(t, `{"version":"draft-02","generatedAt":1746104606044,"isComplete":true,"tracks":[]}`, string(data))
}

func TestTrackRoundTrip_NewFields(t *testing.T) {
	target := int64(500)
	min := int64(100)
	max := int64(2000)
	track := Track{
		Namespace:        "live/demo",
		Name:             "video",
		Packaging:        PackagingLOC,
		IsLive:           new(true),
		InitRef:          "init1",
		Buffers:          &Buffers{Target: &target, Min: &min, Max: &max},
		AvgBitrate:       new(int64(2500000)),
		MaxGopDuration:   new(int64(1000)),
		MaxGroupDuration: new(int64(2000)),
		ConnectionURI:    "moqt://example.com/live",
		EncryptionScheme: "cenc",
		CipherSuite:      "AES_256_GCM",
		KeyID:            "k1",
		TrackBaseKey:     "base64key",
		AuthInfo:         map[string]json.RawMessage{"bearer": json.RawMessage(`"xyz"`)},
		Accessibility:    []AccessibilityDescriptor{{Scheme: "cea", Value: "608"}},

		PackagingMetadata:    "streamMapping=object",
		AccessibleWindowTime: new(int64(30000)),
		KeyframeSpacing:      new(int64(60)),
	}

	data, err := json.Marshal(track)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"connectionURI":"moqt://example.com/live"`)
	assert.Contains(t, string(data), `"packagingMetadata":"streamMapping=object"`)
	assert.Contains(t, string(data), `"accessibleWindowTime":30000`)
	assert.Contains(t, string(data), `"keyframeSpacing":60`)

	var decoded Track
	require.NoError(t, json.Unmarshal(data, &decoded))

	assert.Equal(t, "init1", decoded.InitRef)
	require.NotNil(t, decoded.Buffers)
	require.NotNil(t, decoded.Buffers.Target)
	assert.Equal(t, target, *decoded.Buffers.Target)
	assert.Equal(t, "cenc", decoded.EncryptionScheme)
	assert.Equal(t, "AES_256_GCM", decoded.CipherSuite)
	assert.Equal(t, "k1", decoded.KeyID)
	assert.Equal(t, "base64key", decoded.TrackBaseKey)
	assert.Equal(t, "moqt://example.com/live", decoded.ConnectionURI)
	assert.Equal(t, "streamMapping=object", decoded.PackagingMetadata)
	require.NotNil(t, decoded.AccessibleWindowTime)
	assert.Equal(t, int64(30000), *decoded.AccessibleWindowTime)
	require.NotNil(t, decoded.KeyframeSpacing)
	assert.Equal(t, int64(60), *decoded.KeyframeSpacing)
	require.Len(t, decoded.Accessibility, 1)
	assert.Equal(t, "cea", decoded.Accessibility[0].Scheme)
	assert.Equal(t, "608", decoded.Accessibility[0].Value)
	assert.Contains(t, decoded.AuthInfo, "bearer")
}

func TestTrackUnmarshalJSON_ExplicitEmptyNamespaceIsInvalid(t *testing.T) {
	var track Track
	err := json.Unmarshal([]byte(`{"namespace":"","name":"video","packaging":"loc","isLive":true}`), &track)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")
}

func TestParseCatalog_NullGeneratedAtIsAbsent(t *testing.T) {
	catalog, err := ParseCatalogString(`{"version":"draft-02","generatedAt":null,"tracks":[]}`)
	require.NoError(t, err)
	assert.Nil(t, catalog.GeneratedAt)
}
