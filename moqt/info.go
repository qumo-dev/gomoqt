package moqt

import "fmt"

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
	// MaxAge is the maximum age, in milliseconds, that the publisher caches
	// a non-latest group past the arrival of a newer group (Publisher Max
	// Age). Zero means only the latest group is cached.
	MaxAge uint64
	// Timescale is the number of timestamp units per second for frame
	// timestamps on this track. Zero is treated as DefaultTimescale when
	// publishing; a received Timescale of zero is a protocol violation.
	Timescale Timescale
}

func (pi PublishInfo) String() string {
	return fmt.Sprintf("{ priority: %d, max_age_ms: %d, timescale: %d }", pi.Priority, pi.MaxAge, pi.Timescale)
}
