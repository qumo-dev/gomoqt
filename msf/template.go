package msf

import (
	"encoding/json"
	"fmt"
)

// Location identifies the precise position of an object within an MSF
// broadcast.  It consists of the group sequence number and the object ID
// inside that group.  The JSON representation is a two-element array
// [groupID, objectID].
type Location struct {
	GroupID  uint64
	ObjectID uint64
}

// MarshalJSON encodes the location as [groupID, objectID].  It is used by
// the default json package when a Location is serialized.  The reverse
// operation is implemented by UnmarshalJSON.
func (l Location) MarshalJSON() ([]byte, error) {
	return json.Marshal([2]uint64{l.GroupID, l.ObjectID})
}

// UnmarshalJSON decodes the location from [groupID, objectID].  This
// method ensures that the compact array format in the MSF specification is
// accepted when reading JSON.
func (l *Location) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 2 {
		return fmt.Errorf("msf: location must contain exactly 2 items")
	}
	if err := json.Unmarshal(raw[0], &l.GroupID); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[1], &l.ObjectID); err != nil {
		return err
	}
	return nil
}

// Template describes a media-timeline template for tracks with fixed-duration
// segments (draft-ietf-moq-msf-02 §5.2.16 / §7.4). The JSON form is a
// six-element array:
//
//	[startMediaTime, deltaMediaTime, [groupID, objectID], [deltaGroup, deltaObject], startWallclock, deltaWallclock]
//
// where deltaMediaTime and deltaWallclock are expressed in milliseconds.
type Template struct {
	// StartMediaTime is the media presentation timestamp of the first entry.
	StartMediaTime int64
	// DeltaMediaTime is the constant interval between media timestamps (ms).
	DeltaMediaTime int64
	// StartLocation is the MOQT Location of the first entry.
	StartLocation Location
	// DeltaLocation is the constant interval between MOQT Locations.
	DeltaLocation Location
	// StartWallclock is the wallclock time of the first entry; 0 for VOD.
	StartWallclock int64
	// DeltaWallclock is the constant interval between wallclock times (ms).
	DeltaWallclock int64
}

// MarshalJSON encodes the template as the draft-02 six-element array form.
func (t Template) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{
		t.StartMediaTime,
		t.DeltaMediaTime,
		t.StartLocation,
		t.DeltaLocation,
		t.StartWallclock,
		t.DeltaWallclock,
	})
}

// UnmarshalJSON decodes the template from the draft-02 six-element array form.
func (t *Template) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) != 6 {
		return fmt.Errorf("msf: media timeline template must contain exactly 6 items")
	}
	if err := json.Unmarshal(raw[0], &t.StartMediaTime); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[1], &t.DeltaMediaTime); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[2], &t.StartLocation); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[3], &t.DeltaLocation); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[4], &t.StartWallclock); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[5], &t.DeltaWallclock); err != nil {
		return err
	}
	return nil
}

// Clone returns a deep copy of the template. Safe on a nil receiver.
func (t *Template) Clone() *Template {
	if t == nil {
		return nil
	}
	clone := *t
	return &clone
}

var (
	_ json.Marshaler   = Template{}
	_ json.Unmarshaler = (*Template)(nil)
)
