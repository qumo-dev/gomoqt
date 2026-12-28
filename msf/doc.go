// Package msf implements the MOQT Streaming Format (MSF) draft-ietf-moq-msf-02.
//
// The package provides a self-contained representation of independent MSF
// catalog objects, modeled by Catalog, along with their validation. Catalog
// deltas, variable substitution and timeline records are not implemented;
// ParseCatalog rejects a delta update.
//
// Naming fields map to MOQT bytes as their UTF-8 encoding, compared byte for
// byte with no normalization (draft-ietf-moq-msf-02 §11.2). Terminology
// follows draft-ietf-moq-transport-23: object properties (formerly header
// extensions) and PUBLISH_DONE (formerly SUBSCRIBE_DONE). The MSF properties
// of §12 (MSF_COMPRESSION, VIDEO_CONFIG, AUDIO_CONFIG,
// MSF_EVENT_TIMELINE_HEADER) are transport-layer concerns and are not
// modeled here.
//
// Most of the package is transport-agnostic and can be used in pure
// data-processing tools or tests. The optional Broadcast helper integrates an
// MSF catalog with moqt.TrackHandler routing for publishers that want a small
// in-memory track registry, and sends each catalog change to its subscribers.
//
// Most optional catalog fields use pointer types so that the distinction
// between "field absent" and "field present with zero value" is preserved
// after decoding, so a catalog round-trips without gaining or losing fields.
//
// Example:
//
//	catalog, err := msf.ParseCatalog(raw)
//	if err != nil {
//	    // handle parse error
//	}
//	if err := catalog.Validate(); err != nil {
//	    // input was syntactically correct but violated MSF rules
//	}
//
// Networking primitives themselves still live in the
// github.com/qumo-dev/gomoqt/moqt package.
package msf
