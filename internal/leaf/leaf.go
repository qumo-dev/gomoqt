// Package leaf marks a track handler that serves only the path it is
// published at, as a file does in an HTTP file tree: a TrackMux never routes a
// path beneath that path to it. moqt.Broadcast and msf.Broadcast, which hold
// the tracks of one broadcast and do not read the requested path, are leaves.
package leaf

// Handler is implemented by a handler that embeds Marker.
type Handler interface{ leaf() }

// Marker, embedded in a handler type, makes it a Handler.
type Marker struct{}

func (Marker) leaf() {}
