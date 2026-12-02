package moqt

import (
	"fmt"
	"time"
)

// PublishInfo holds the immutable publisher properties of a track, as
// carried by the TRACK_INFO message. Every field is fixed for the lifetime
// of the track.
//
// moq-lite-06 removed the publisher's group-order preference: group order
// within a track is always newest first.
type PublishInfo struct {
	// Priority is the publisher's delivery priority for this track, used
	// only to resolve ties between subscriptions of equal subscriber priority.
	Priority TrackPriority
	// MaxAge is the maximum age that the publisher caches
	// a non-latest group past the arrival of a newer group (Publisher Max
	// Age). Zero means only the latest group is cached.
	//
	// The wire carries whole milliseconds: a finer value is truncated. A
	// track with a negative one is refused.
	MaxAge time.Duration
	// Timescale is the precision frame timestamps are sent at, in units per
	// second: 1000 for milliseconds, 90000 for an RTP video clock, or the
	// sample rate of audio. Zero is DefaultTimescale. The API carries timestamps
	// as a time.Duration whatever it is, and the finest is 1e9 (a nanosecond):
	// a track with a larger one, or a received 0, is refused.
	Timescale uint64
}

// validate reports why a track's properties cannot be sent in TRACK_INFO.
func (pi PublishInfo) validate() error {
	if pi.MaxAge < 0 {
		return errNegativeMaxAge
	}
	if pi.Timescale > maxTimescale {
		return fmt.Errorf("moqt: timescale %d is finer than a nanosecond", pi.Timescale)
	}
	return nil
}

func (pi PublishInfo) String() string {
	return fmt.Sprintf("{ priority: %d, max_age: %s, timescale: %d }", pi.Priority, pi.MaxAge, pi.Timescale)
}
