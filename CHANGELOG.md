# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **`ProtocolMismatchError` (`moq-web`).** `connect` and `connectAny` now fail a session whose server picked a MOQ version the client did not offer, or picked none while several were offered, instead of running a session the two ends speak differently. The error is the `cause` of the connect error and names the versions offered (`offered`) and the one picked (`negotiated`). A server that names no version while one was offered is still taken to speak it. The versions offered come from one list, `OFFERED_PROTOCOLS` in `transport.ts` (moq-lite-06 today), which WebTransport and the WebSocket subprotocol both use, so a later version is offered by adding its codec to that list.
- **README: moving on GOAWAY (`moq-web`).** How to leave a relay that sends GOAWAY and connect where its URI, or the application's own discovery, says.

### Removed

- **BREAKING: MSF catalog deltas, catalog references, variable substitution and timeline records (`msf`, `moq-web`).** Nothing in gomoqt or the projects that use it called them; the package now models independent catalogs, their validation, and `Broadcast`. `ParseCatalog`/`parseCatalog` still reject a document carrying `deltaUpdate`, and a track's `template` is still parsed, validated and written.
  - Go: `CatalogDelta`, `TrackRef`, `TrackClone`, `TrackUpdate`, `ParseCatalogDelta`, `ParseCatalogDeltaString`, `Catalog.ApplyDelta`, `ErrCatalogComplete`; `Catalog.CatalogRefs`, `WalkCatalogRefs`, `CatalogWalkLimits` and its errors and defaults; `ParseFragmentVariables`, `ResolveVariables`, `Catalog.ResolveVariables`, `ValidateVariableSyntax`; `MediaTimelineEntry`, `ValidateMediaTimeline`, `EventTimelineRecord`, `Template.Entry`; `SplitNamespace`; `DependsOnTrack` and `DependsOnRenderGroup` (write `msf.Dependency{TrackName: "video"}` or `msf.Dependency{RenderGroup: new(int64(1))}`); `Track.PackagingMetadataValue`, `Track.StreamMapping`, `StreamMapping` and its constants. `Template` and `Location` stay, as the type of `Track.Template`.
  - TypeScript (`@qumo/moq/msf`): `parseCatalogDelta`, `stringifyCatalogDelta`, `validateCatalogDelta`, `applyCatalogDelta`, `CatalogCompleteError` and the delta types; `catalogRefs`, `walkCatalogRefs`, `CatalogWalkError` and its limits; `parseFragmentVariables`, `resolveVariables`, `resolveCatalogVariables`, `validateVariableSyntax`; the timeline encoders and decoders, `templateEntry` and their types; `splitNamespace`; `packagingMetadataValue`, `streamMapping` and `StreamMapping`.
  - docs: the Catalog Delta and Timeline pages.

### Fixed

- **`Session.protocol` was always empty on WebTransport (`moq-web`).** It was read when the session was made, before the handshake that sets it. It is now read from the transport, so it gives the version the server picked once `ready` resolves, as documented.

### Changed

- **docs:** The documentation site moves from Mintlify to [Starlight](https://starlight.astro.build) on Cloudflare Pages, from `https://gomoqt.mintlify.site/` to `https://gomoqt.pages.dev/`. The 27 pages move to `docs/src/content/docs/` with the Mintlify components converted to Starlight's (`<Columns>`/`<Card>` → `<CardGrid>`/`<Card>`/`<LinkCard>`, `<Tab>` → `<TabItem>`, `<Accordion>` → `<details>`, `<Steps>` keeps its numbered list, `<Note>`/`<Tip>` → asides); the sidebar moves from `docs.json` to `docs/astro.config.mjs`. The build fails on a broken internal link or anchor, and Cloudflare Pages builds a preview for every pull request (`.github/workflows/docs.yml` checks the build). Search is built in (Pagefind). The two in-repo references (`.github/ISSUE_TEMPLATE/config.yml`, `moqt/README.md`) follow.

## [v0.31.0] - 2026-12-03

> **Dual release.** `v0.31.0` ships the Go module and `@qumo/moq` on JSR at the same version. `@qumo/moq` goes from `0.30.0` to `0.31.0`, since `v0.30.1` was Go only. In `@qumo/moq`, an incoming stream that ends early or never sends its type no longer stops the session from serving the streams after it. Breaking: `BroadcastPath.Extension` and `extension` are removed.

### Removed

- **BREAKING: `BroadcastPath.Extension` (`moqt`) and `extension` (`moq-web`).** A broadcast path names a broadcast, not a file, and nothing in gomoqt used either function. The Go version also returned a dot from an earlier segment (`/a.b/c` gave `.b/c`). If you need it, call `path.Ext(string(p))` in Go, or take the text after the last `.` of the last segment in TypeScript.

### Fixed

- **One bad incoming stream no longer stops the others (`moq-web`).** If a unidirectional stream ended before its stream type could be read, the session stopped accepting unidirectional streams, so no group streams arrived after it. That stream is now skipped. Each incoming stream, unidirectional or bidirectional, now also reads its type on its own, as in `moqt`. A stream that stays open without sending its type used to hold up every stream accepted after it; it no longer does.

## [v0.30.1] - 2026-12-03

### Fixed

- **WebTransport session close hang (`moqt`):** Updated `github.com/okdaichi/webtransport-go` to `v0.13.0-okdaichi.7`, which aborts the `WT_SESSION_GONE` wait on `CancelRead`/`CancelWrite` (`quic-go/webtransport-go#374`) so closing a WebTransport session no longer hangs when streams are canceled right before teardown. Enabled `RequireStreamCreditRelease` on WebTransport QUIC configs as required by `webtransport-go` `#385`.

## [v0.30.0] - 2026-12-03

> **Breaking: moq-lite-06 (`moqt` and `moq-web`).** Both packages now speak [draft-lcurley-moq-lite-06](https://www.ietf.org/archive/id/draft-lcurley-moq-lite-06.html) and nothing earlier: the ALPN token and WebTransport protocol are `moq-lite-06`, so a peer still on `moq-lite-05` fails to negotiate. Several messages changed shape on the wire, every error code was renumbered, and the subscription API loses its ordering flag. Also breaking: `Grant` patterns are routes with `{name}` segments, `TrackInfoProvider.TrackInfo` takes the broadcast path, and `CheckRedirect`'s `via` starts with the initial subscription; `TrackMux.Handle` adds path patterns, and `Server.Shutdown` now returns when its context ends.

### Changed

- **BREAKING: `Grant` patterns are routes, and announcement listings follow `Subscribe` (`moqt`, `moq-web`).** `ParseGrantPattern` now returns a `GrantPattern`, and every grant error wraps `ErrInvalidGrant` instead of `ErrInvalidPathPattern`. A pattern without a trailing `/` matches that route and every path beneath it, as a moq-lite-06 route does; a trailing `/` matches strictly beneath; and a whole `{name}` segment, written as in `TrackMux.Handle`, matches any one non-empty segment. `AcceptAnnounce` requires a grant whose `Root` contains the requested prefix and whose `Subscribe` patterns intersect it, and the listing shows only routes `Subscribe` intersects, applied again whenever the scope changes.
  - **Grants widen.** `Publish: ["/alice"]` used to allow only `/alice` and now also allows `/alice/hd`, and `/{user}/audio` now also covers `/x/audio/hd`. A grant can no longer be limited to one exact path, so give each broadcast its own route and grant the narrowest one.
  - **Migration.** `{name}` keeps its meaning. Replace `{name...}` with a trailing `/` (`/live/{rest...}` becomes `/live/`); `{$}` has no equivalent, and its closest replacement, a trailing `/`, grants the whole subtree. Both are now rejected in a grant, as is a brace outside a whole `{name}` segment or in `Root`. A `*` is a literal character.
- **BREAKING: `TrackInfoProvider.TrackInfo` takes the broadcast path (`moqt`, `moq-web`).** It is now `TrackInfo(path BroadcastPath, name TrackName)` / `trackInfo(path, name)`, so a handler serving many paths, such as one registered with `TrackMux.Handle`, can describe each broadcast. `Broadcast` ignores the path.
- **BREAKING: `CheckRedirect` / `checkRedirect` `via` now starts with the initial subscription (`moqt`, `moq-web`).** As `http.Client.CheckRedirect` does for HTTP, `via[0]` now holds the original subscription (`BroadcastPath` and `TrackName`, empty `URI`), followed by each redirect already followed. A session-level hook can now inspect where a subscription began (for instance, to validate prefix-scoped redirects). Hop limits are unchanged (2 by default, 10 hard max); callers inspecting `len(via)` / `via.length` must account for `via[0]`.
- **Protocol version `moq-lite-06` (`moqt`, `moq-web`).** `moqt.NextProtoMOQ` and the TS transport token are `moq-lite-06`; `ConnectionState.Version` reports it. There is no fallback to `-05`.
- **Announcements are typed messages with Announce IDs.** `ANNOUNCE_BROADCAST` is replaced by `ANNOUNCE_START` / `ANNOUNCE_END` / `ANNOUNCE_UPDATE`. Each `ANNOUNCE_START` takes the next per-stream Announce ID; `END` and `UPDATE` refer to it. Announcing a path that is already advertised now sends `ANNOUNCE_UPDATE` (the old duplicate-active restart is gone), and an `UPDATE` changes `Announcement.HopIDs()` in place without ending the announcement. A second `START` for an advertised route, an unknown or retired ID, a repeated non-zero Hop ID, a malformed announcement, or one before `ANNOUNCE_OK` now closes the session with `PROTOCOL_VIOLATION` instead of resetting the stream. `ANNOUNCE_REQUEST` no longer carries Exclude Hop.
- **An announced path is a route.** It claims the paths beneath it; matching is per path segment. A route above the requested prefix is delivered clamped to it, as an announcement whose path is the prefix itself (e.g. a request for `/live/alice/` sees a `/live` route as `/live/alice/`). A `TrackMux` still serves exact broadcast paths and refuses other covered paths with `NOT_FOUND`, unless a `TrackMux.Handle` pattern serves them.
- **Relay routing on the wire.** `ANNOUNCE_START`/`UPDATE` carry Warm and Cold Route Cost (a local announcement advertises 0; a received one is stored with the peer's SETUP Cost added and forwarded). SETUP carries Hop (sent when the `TrackMux` has a Hop ID) and Cost (never sent; the default of 1 applies). A received `ANNOUNCE_OK` Hop ID of 0 is now kept in `HopIDs()` as a 0 entry. A publisher never advertises, or serves a subscription from, a path containing the subscriber's declared Hop ID (`SubscribeErrorCodeUnroutable`); an announcement looping back through this endpoint's Hop ID is discarded.
- **`SubscribeConfig` / `TrackConfig` (breaking).** `Ordered` / `ordered` is removed: group order is always newest first. `MaxLatency` / `maxLatency` is renamed `MaxAge` / `maxAge`. `StartGroup` is now an absolute floor sent as-is (0 means no floor) rather than `sequence + 1` with 0 meaning the latest group; where the subscription starts follows from `MaxAge`, so a zero Max Age starts at the latest group.
- **`PublishInfo` / `Info` (breaking).** `Ordered` is removed and `MaxLatency` is renamed `MaxAge` (Publisher Max Age).
- **Max Age expires groups by timestamps.** A track writer resets a non-latest group with `ExpiredGroupErrorCode` (DELIVERY_TIMEOUT) once the newest frame of the latest group is at least Max Age past the group's reach: the first frame timestamp of the next group. A group whose successor has presented no frame never expires, and no wall clock is involved. Because a zero Max Age keeps only the latest group, a publisher that writes several groups at once to a default subscriber now sees the older ones reset.
- **Group ranges are enforced on the publisher.** `TrackWriter.OpenGroup` / `OpenGroupAt` (and the TS `openGroup` / `openGroupAt`) return `ErrGroupOutOfRange` / `GroupOutOfRangeError` for a group below `StartGroup` or above `EndGroup`.
- **Frame positions are handled internally.** moq-lite-06 adds Frame Start / Frame End to SUBSCRIBE, SUBSCRIBE_UPDATE and FETCH, and Frame Start to GROUP, so a request can start or end partway through a group. gomoqt exposes no API for them: it always asks for whole groups (it sends both as 0, even when re-subscribing with a config taken from a peer's subscription). When a peer asks for part of a group, the publisher serves it: write the group whole and the writer sends only the requested frames, with GROUP's Frame Start set. A peer's Frame End without a Group End is refused with `SubscribeErrorCodeInvalidRange`, and a FETCH whose Frame End is not above its Frame Start with `InvalidRangeGroupErrorCode`.
- **SUBSCRIBE_END is exclusive.** It names the first group that will never be delivered, 0 when the track produced none. `TrackWriter.Close` sends the sequence after the last one used, and `AcceptGroup` reaches `io.EOF` accordingly.
- **Error codes follow moq-lite-06's two code spaces (breaking).** Stream codes: `INTERNAL_ERROR` 0x0, `CANCELLED` 0x1 (a reset of 0x0 is no longer a cancellation), `DELIVERY_TIMEOUT` 0x2, `SESSION_CLOSED` 0x3, and moq-lite's 0x30–0x39 (`NO_CAPACITY` … `TIMESTAMP_MISMATCH`). Session codes: 0x0–0x3, `KEY_VALUE_FORMATTING_ERROR` 0x6, `GOAWAY_TIMEOUT` 0x10, `CONTROL_MESSAGE_TIMEOUT` 0x11, `VERSION_NEGOTIATION_FAILED` 0x15. Codes gomoqt needs that moq-lite lacks are in the application range: 0x40 unauthorized, 0x41 invalid range / stream protocol violation, 0x42 duplicate ID, 0x43 invalid prefix, 0x44 banned prefix, 0x45 not supported; the Auth Stream's `NotSupportedErrorCode` is 0x40. Removed: `AnnounceErrorCodeDuplicated`, `AnnounceErrorCodeInvalidStatus`, `ParameterLengthMismatchErrorCode`, `TooManySubscribeErrorCode`, `UnsupportedVersionErrorCode`, `SetupFailedErrorCode`, `OutOfRangeErrorCode`, `PublishAbortedErrorCode`, `InvalidSubscribeIDErrorCode` (and their TS counterparts). Added: `SubscribeErrorCodeCanceled`, `SubscribeErrorCodeUnroutable`, `KeyValueFormattingErrorCode`, `ControlMessageTimeoutErrorCode`, `VersionNegotiationFailedErrorCode`, `GroupTooLargeErrorCode`, `NotFoundGroupErrorCode`, `OldGroupErrorCode`, `EvictedGroupErrorCode`, `FrameTooLargeErrorCode`, `InvalidRangeGroupErrorCode`. A subscriber that gives up on an unanswered request now resets with `CANCELLED` (or `CONTROL_TIMEOUT` on a deadline), a fetch whose context ends with `CANCELLED`, and a track writer closed with an error aborts its groups with `INTERNAL_ERROR`.
- **A wider scope shows the routes it allows.** An announcement the peer advertised while the session's scope refused it, or one a narrowed scope ended, is now shown as soon as a grant allows it, while the peer still advertises it. It used to stay hidden until the peer announced it again, which moq-lite-06 no longer allows on the same stream.
- **SETUP Path (native QUIC).** An omitted or empty Path, or one that is only a query (`?jwt=…`), now asks for the default path `/` instead of being refused. A client that receives a Role parameter closes the session.
- **GOAWAY.** The New Session URI is limited to 8192 bytes; a second GOAWAY, an over-long URI, or a URI sent to a server closes the session with `PROTOCOL_VIOLATION`.
- **Stream scheduling.** Group and fetch streams are always incremental (round-robin within an urgency), the closest QUIC scheduling to newest-first.
- **BREAKING: `msf` follows draft-ietf-moq-msf-02 instead of -01.** Catalogs written for -01 do not validate, and the Go API changes:
  - `Catalog.Version` is a `string`; this package writes and accepts `"draft-02"` (`msf.CurrentVersion`), and `Validate` rejects any other version.
  - `Track.Depends` is `[]msf.Dependency`: an entry names a track (a JSON string, `DependsOnTrack`) or a render group (a JSON number, `DependsOnRenderGroup`). `Validate` now requires every entry to resolve: a name to exactly one other track, a number to a track's `renderGroup`.
  - `Track.Token` is removed (publish tracks use `authInfo`), and so is `Track.ParentNamespace`, which only clone entries carry (`TrackClone.ParentNamespace`). A `parentName` or `parentNamespace` on a plain track fails `Validate`.
  - The connection URI is encoded under `"connectionURI"` (was `"connectionUri"`).
  - `CatalogDelta.IsComplete` is removed: a delta must carry `generatedAt` (`Validate` requires `CatalogDelta.GeneratedAt`) and no other root field, so decoding a delta with `version`, `isComplete`, `tracks`, `publishTracks` or `initDataList` fails.
  - Event timeline records use the index keys `"T"`, `"L"` and `"M"` (were lowercase); `data` may be any JSON value.
  - Variable names may contain any character but `%`, and values may also contain `+`, `/`, `=` and `.`. `Catalog.ResolveVariables` now substitutes every string in the catalog, including `authInfo` and extension fields, validates the result, returns the zero `Catalog` on error, and refuses to substitute into `connectionURI`.
  - `Broadcast.RemoveTrack` returns an `error` instead of a `bool`. It refuses a removal that would leave a `depends` entry dangling, returning the `*ValidationError` and changing neither the catalog nor the handler, so the broadcast's catalog stays valid and tracks register in dependency order. A name it does not hold gives `ErrTrackNotFound` (formerly `false`), as do an empty name and the catalog track's name with their own errors.
  - Whether a track field is present is read from its value alone: a non-nil pointer, slice or map, or a non-empty string. A JSON `null` for a known field is absent, so `"isLive": null` no longer decodes as `false`. Clearing a decoded field in code makes it absent for `Validate`, encoding, and clone and update overrides alike; in turn an override cannot set a field to empty. An explicitly empty `namespace` or `parentNamespace` is a decoding error.
  - `ApplyDelta` rejects every delta to a catalog with `isComplete` set (`ErrCatalogComplete`), and refuses to change `DefaultNamespace` while a publish track inherits it, as it already did for tracks.
  - A repeated `deltaUpdate` key: the last one wins, as encoding/json does, instead of the operations accumulating.
  - `packagingMetadata` of `""` is a list of no pairs; an empty item (a leading, trailing or doubled `;`) and Unicode whitespace are rejected.
  - `WalkCatalogRefs` is new; see Added. It rejects a root `TrackID`, and stops at a catalog reference, without a usable namespace or name.
  - `Validate` requires every `initRef` to match an `initDataList` id even when the catalog has no `initDataList`; such a dangling `initRef` used to pass.
- **`msf` validation follows draft-02.** `isLive` is required on every track; loc tracks with role `audio`, `video`, `audiodescription` or `signlanguage` must carry the fields of the §5.2.4.1 table; mediatimeline tracks need `depends` and must not carry a `template`; event and media timelines no longer need `mimeType`, and event timelines no longer need `depends`; `moqlog` and `moqmetrics` tracks must be in `publishTracks`, with role `log` or `metrics` and an ASCII level `"0"` to `"7"` as name; `cipherSuite` is required only when `encryptionScheme` is `"moq-secure-objects"`; `targetLatency` and `buffers` are exclusive; tracks of an alternate group share `accessibleWindowTime`. A namespace is a `/`-separated string of 1 to 32 non-empty fields, and names must be UTF-8 without NUL. `ParseCatalog` and `ParseCatalogDelta` reject a leading byte order mark, invalid UTF-8 and unpaired `\u` surrogates. A declared namespace replaces the inherited one, and uniqueness is per Full Track Name.
- **`msf` catalogs always encode `tracks`** (as `[]` when empty), since it is required, and put `initDataList` last.
- **BREAKING: `@qumo/moq/msf` (moq-web) follows draft-ietf-moq-msf-02 too, matching the Go `msf` package.** Validation, parsing and encoding behave as in Go (above), and the TypeScript API changes:
  - `Catalog.version` is a `string` (`CurrentVersion`, `"draft-02"`), was a `number`; `validateCatalog` rejects any other version.
  - `Track.depends` is `(string | number)[]` (`Dependency`). `Track.initData`, the payload resolved from `initRef`, is removed with the logic that wrote it back as an `initDataList` entry: tracks carry `initRef` only and every `initRef` must match an `initDataList` id. `stringifyCatalogDelta` no longer throws for `initData`.
  - `CatalogDelta` gains a required `updateTracks: TrackUpdate[]`; `deltaOpOrder` is replaced by `deltaOps: DeltaOp[]` (`{kind, count}` per wire operation), so interleaved operations apply and re-encode in order; `isComplete` is removed. `DeltaOperationKind` adds `"updateTracks"`.
  - `defaultNamespace` is no longer read from or written to catalog or delta JSON (it is supplied by the receiver, as in Go); a `defaultNamespace` key in JSON is an extra field.
  - `EventTimelineRecord` fields are `wallclock`, `location` and `mediaTime` (wire keys `T`, `L`, `M`), were `t`, `l`, `m`.
  - Fields absent in the parsed result are omitted rather than set to `undefined`; a JSON `null` is absent; numeric track fields must be integers.
  - `applyCatalogDelta` throws `CatalogCompleteError` for any delta to an `isComplete` catalog.
  - `Broadcast.removeTrack` throws the `ValidationError` and changes nothing when another track still depends on the track.
  - `validateTrack`, `asRecord`, `decodeText` and `zodSchemaError` are no longer exported; `mod.ts` lists its exports explicitly.
- **`Frame.Reset` also clears `Timestamp` (breaking).** It returns the frame to the state `NewFrame` made it in; set `Timestamp` after `Reset`. `Clone` copies it; `Write` and `WriteTo` concern the payload alone, now documented.
- **quic-go `v0.66.0`, with `github.com/okdaichi/webtransport-go` `v0.13.0-okdaichi.6` (`moqt`).** quic-go changed `http3.HTTPStreamer.HTTPStream` again, so the two go together: a consumer that raises quic-go alone does not build.
- **`SubscribeConfig.MaxAge` and `PublishInfo.MaxAge` are a `time.Duration` (`moqt`, breaking)**, were milliseconds in a `uint64`. The wire carries whole milliseconds: a finer value is truncated. A negative one makes `Subscribe` and `TrackReader.Update` fail, and `Broadcast.RegisterWithInfo` refuses a `PublishInfo` with one (a `TrackInfoProvider` that returns one is refused TRACK_INFO).
  - **An untyped number still compiles, and now counts nanoseconds.** `MaxAge: 2000` was 2 s and is 2 µs, sent as 0 (the latest group alone). Write `2 * time.Second`; this includes a `MaxLatency: 2000` renamed to `MaxAge`.
  - `PublishInfo.String` and `SubscribeConfig.String` print `max_age: 2s`, was `max_age_ms: 2000`: a log query on `max_age_ms` no longer matches.

### Added

- **`moqt.MediaTime`**, a timestamp with its timescale (a frame timestamp at the track's timescale, a sample number, an RTP timestamp): `NewMediaTime`, `MediaTimeOf` (from a `time.Duration`), `Duration`, `In` (another timescale), `Add` (a `time.Duration`) and `Sub` (a `time.Duration` between two, across timescales), computed in 128 bits and rounded once, so a timeline computed from them neither drifts nor overflows. A timescale of 0 is `DefaultTimescale`.
- **`moqt.MediaTime` and `moqt.MediaTicks`** convert between ticks of a clock (a frame timestamp at the track's timescale, a sample number, an RTP timestamp) and `time.Duration`, rounded to the nearest, so a timeline computed from them does not drift. A rate of 0 is `DefaultTimescale`.
- **`moqt.RedirectHandler` and `moq-web`'s `redirectHandler`.** Like `http.RedirectHandler`, they return a `TrackHandler` that answers every subscription with a redirect to the configured target (keeping the subscriber's track name when omitted or empty) and closes with `NOT_FOUND` (`SubscribeErrorCodeNotFound` / `SubscribeErrorCode.TrackNotFound`) when redirecting fails. An invalid target path panics (Go) or throws `InvalidBroadcastPathError` (TS) when the handler is built.
- **`msf`: the draft-02 `"update"` delta operation, as `CatalogDelta.UpdateTracks` and `TrackUpdate`.** An update names an existing track by `parentName` (and `parentNamespace`) and overrides the fields it declares. `ApplyDelta` rejects an update of an unknown track, one that renames onto another track, and one that sets `isLive` back to `true`. Operations built in code apply in add, remove, clone, update order.
- **`msf`: draft-02 track fields and values.** `Track.PackagingMetadata` with `PackagingMetadataValue` and `StreamMapping` (`StreamMappingGroup`, the default, and `StreamMappingObject`), `Track.AccessibleWindowTime`, `Track.KeyframeSpacing`, `RoleData`, `RoleMediaTimeline`, `RoleEventTimeline`, `PackagingCatalog`, `EncryptionSchemeMoQSecureObjects`, and the init data types `InitDataTypeInline`, `InitDataTypeTrackProperty` and `InitDataTypeObjectProperty` with `InitDataRef.PropertyType`.
- **`msf`: catalog references.** `Catalog.CatalogRefs` lists the packaging `catalog` tracks, and `WalkCatalogRefs` loads and visits a catalog and every catalog it references, each once, stopping with `ErrCatalogCycle` on a cycle and with `ErrCatalogDepth`, `ErrTooManyCatalogs` or `ErrTooManyCatalogRefs` past the `CatalogWalkLimits` (8 levels, 64 catalogs, 32 references per catalog by default).
- **`msf`: `SplitNamespace`, `ParseFragmentVariables` and `ValidateMediaTimeline`.** They split a catalog namespace into its MOQT Track Namespace Fields, read the variables of a catalog URI fragment (each pair split at its first `=`), and check that a media timeline is ordered by media time.
- **`@qumo/moq/msf`: the draft-02 additions of the Go package.** The `update` delta operation (`TrackUpdate`); the draft-01/-02 track fields (`packagingMetadata`, `buffers`, `template`, `avgBitrate`, `maxGopDuration`, `maxGroupDuration`, `connectionURI`, `encryptionScheme`, `cipherSuite`, `keyId`, `trackBaseKey`, `authInfo`, `accessibility`, `accessibleWindowTime`, `keyframeSpacing`) and `Catalog.publishTracks`; `packagingMetadataValue`, `streamMapping`, `splitNamespace`, `initDataPropertyType`; variable substitution (`parseFragmentVariables`, `resolveVariables`, `resolveCatalogVariables`, `validateVariableSyntax`); catalog references (`catalogRefs`, `walkCatalogRefs` with `CatalogWalkLimits` and `CatalogWalkError`); `templateEntry`, `validateMediaTimeline` and `encodeEventTimelineRecord`. The `Packaging`, `Role` and new `InitDataType` unions now accept any string, as documented.
- **moqt: `TrackMux.Handle` and `HandleFunc` serve broadcast paths by pattern, with `TrackWriter.PathValue`, as `http.ServeMux` serves URL paths.** A pattern such as `/live/{user}/{track...}` serves paths no handler is published at, including paths beneath a published one, and announces nothing. `TrackMux.TrackHandler` returns a pattern's handler with a nil `Announcement`. `TrackMux` is a `TrackHandler` (`TrackMux.ServeTrack`), so muxes nest; a `TrackMux` that reaches itself through its handlers ends the track with `SubscribeErrorCodeInternal`, in Go and moq-web.

### Fixed

- **`Server.Shutdown(ctx)` returns when `ctx` ends (`moqt`).** It waited for every connection to close, without selecting on `ctx`, so a client that stopped reading its GOAWAY, a connection whose GOAWAY stream could not be opened, or a session whose handlers never returned kept it running: a relay could need SIGKILL after SIGTERM. Now the connections still open when `ctx` ends, or whose GOAWAY cannot be sent, are closed with `GoAwayTimeoutErrorCode`, and `Shutdown` returns `ctx`'s error, as `http.Server.Shutdown` does. (#513)
- **`Frame.WriteTo` reports the bytes written by a write that failed partway**, as `io.WriterTo` asks, instead of 0.
- **One `Frame` can be written to several groups at once (`moqt`).** The wire prefix was built in the frame's own buffer, so a frame shared by subscribers whose timestamp deltas differ (a group started partway) could reach one of them with the other's prefix.
- **`GroupWriter.WriteFrame` refuses a `Timestamp` above the largest int64** with `ErrTimestampOutOfRange`; it was sent as a negative one, which the receiver rejects.
- **`golang.org/x/net` is raised past GO-2026-5026**, which `moqt` reaches. This repository builds with Go 1.27.4 (`toolchain`), for the fixes in the standard library; the `go` directive stays at 1.27.0, so build your application with a fixed Go.
- **`AnnouncementWriter` no longer crashes with a concurrent map write when an announcement ends while its initial ANNOUNCE_STARTs are still being sent (`moqt`).**
- **`TrackMux` keeps announcement subscribers attached and clears ended announcements from ancestor nodes (`moqt`).** Ending the last announcement beneath a subscribed prefix used to detach the node from the announcement tree while subscribers were still active, dropping subsequent announcements; ending an announcement when siblings remained also left ended entries in ancestor nodes.
- **moq-web: a truncated SUBSCRIBE, SUBSCRIBE_UPDATE, FETCH or GROUP field is a decode error.** It used to decode as `NaN`, which a Max Age check could turn into a thrown `RangeError` on the publisher. These messages also reject trailing bytes now.

## [v0.29.1] - 2026-11-17

> **Go module only.** `@qumo/moq` is unchanged from `0.29.0` and goes to `0.29.1`, so both stay on the same version. A stream whose type byte arrives in the same read as the stream's end is now decoded instead of dropped.

### Fixed

- **A stream's type byte is read however the transport delivers it (`moqt`).** Decoding the type at the start of a stream used a single `Read`, so a stream whose type byte arrived in the same read as its end (`n == 1` with `io.EOF`, which the `io.Reader` contract allows) was dropped as empty, and a read that returned no bytes and no error was decoded as type `0`. It now reads with `io.ReadFull`.

## [v0.29.0] - 2026-11-15

> **`@qumo/moq` only.** The Go module is unchanged from `v0.28.4` and goes to `v0.29.0`, so both stay on the same version. `connectAny` opens a session to the first of several relays that takes it, so a client goes on to the next relay when one is full.

### Added

- **moq-web: `connectAny` opens a session to the first of several URLs that takes it, with `ConnectAnyInit`, `ConnectedSession` and `DEFAULT_ATTEMPT_TIMEOUT`.** For a list of relays in preference order, such as a placement service's answer: a relay that is full refuses new sessions, and the client goes on to the next instead of failing. The URLs are tried one at a time, in order, each as `connect` would with the same init; one that fails, or is not ready within `attemptTimeout` (5 s by default), has its transport closed and the next is tried. A browser does not say why a WebTransport or WebSocket connection was refused, so every failure moves on. It returns the session with the URL and index it was opened to, rejects with an `AggregateError` of each URL's error when none takes the session, and with `signal`'s reason when it aborts. `webSocketURL` is a function of the URL being tried, so each relay's WebSocket can be dialed at its own address; unset, each is dialed at its URL. A `webSocketURL` that throws, or an unknown `transport`, rejects with its own error before any URL is dialed.

### Fixed

- **moq-web: `connect` closes the session and its transport when the connection fails.** A handshake that failed after the transport was opened left it, and the WebSocket transport's timers, running. The error now also carries the transport's error as `cause`.

## [v0.28.4] - 2026-11-13

> **Dependency updates only.** No gomoqt or `@qumo/moq` code changes. `@qumo/moq` moves to newer `@moq/qmux` and `zod`, and the Go module to `golang.org/x/sys` `v0.50.0`.

### Changed

- **`@moq/qmux` `0.3.4` and `zod` `4.6.7` (`moq-web`).** `@qumo/moq` now requires these releases or later.
- **`golang.org/x/sys` `v0.50.0` (`moqt`).**

## [v0.28.3] - 2026-11-12

> **Go module only.** `@qumo/moq` is unchanged from `0.28.2` and goes to `0.28.3`, so both stay on the same version. gomoqt now builds with quic-go `v0.65.0`.

### Changed

- **quic-go `v0.65.0`, with `github.com/okdaichi/webtransport-go` `v0.13.0-okdaichi.5` (`moqt`).** quic-go v0.65.0 changed `http3.HTTPStreamer.HTTPStream` to return `(*Stream, error)` and stopped sending an implicit 200 response, so the previous fork no longer compiled against it. The new fork release writes the 200 before taking over the stream, and a second WebTransport session on a connection without flow control is still refused with `H3_REQUEST_REJECTED` and no response. An application that requires quic-go itself must move to v0.65.0 with this release. quic-go v0.65.0 also fixes connection migration across repeated NAT rebindings and stops DATAGRAM frames from starving ACKs and retransmissions.

## [v0.28.2] - 2026-11-06

> **Go module only.** `@qumo/moq` is unchanged from `0.28.1` and goes to `0.28.2`, so both stay on the same version. Over WebTransport, a group stream the peer ended now reports its MoQ error code.

### Fixed

- **Over WebTransport, a group stream the peer ended reports its MoQ error code (`moqt`).** `github.com/okdaichi/webtransport-go` goes to `v0.13.0-okdaichi.4`, whose send-stream context now ends with the cause `Write` would return: the peer's WebTransport error code when it cancelled the stream, or the session's close error when the session ended, instead of the raw QUIC stream error. A `GroupWriter`'s `Context` and the error from `Close` therefore carry the same `GroupError` code over WebTransport as over native QUIC.

## [v0.28.1] - 2026-10-31

> **`@qumo/moq` only.** The Go module is unchanged from `v0.28.0`; `@qumo/moq` goes to `0.28.1`, so both stay on the same version. A publisher in `@qumo/moq` can now redirect a subscription, as Go's could in `v0.28.0`.

### Added

- **moq-web: a publisher can redirect a subscription: `TrackWriter.redirect`, `RedirectTarget`, `RedirectNotSupportedError`, `SubscriptionAnsweredError`, `InvalidBroadcastPathError`.** As Go's `TrackWriter.Redirect` does, a track handler answers a subscription with SUBSCRIBE_REDIRECT, sending the subscriber to another track on the same session; an omitted or empty `trackName` keeps the subscriber's, so one call redirects a whole broadcast. It must come before the first group: it and SUBSCRIBE_OK claim the one answer a subscription gets, so they never interleave, and after a redirect no group opens. It waits for the subscriber's SETUP, up to 5 s, until the subscription ends, or until `options.signal` aborts, and returns a `RedirectNotSupportedError`, leaving the subscription to be served or refused, when the subscriber did not advertise that it follows redirects; a `SubscriptionAnsweredError` once the subscription was answered; and the session's or signal's error when either ends the wait.

## [v0.28.0] - 2026-10-30

> **Dual release.** `v0.28.0` ships the Go module and `@qumo/moq` on JSR at the same version: `@qumo/moq` goes from `0.26.0` to `0.28.0`. A publisher can now redirect a subscription to another track or relay with SUBSCRIBE_REDIRECT, a gomoqt extension that both implementations follow, and a stream reset over WebTransport keeps its error code.

### Added

- **A publisher can redirect a subscription: `TrackWriter.Redirect`, `Redirect`, `RedirectError`, `CheckRedirectFunc` with `Dialer.CheckRedirect` and `Server.CheckRedirect`, `ErrRedirectNotSupported`, `ErrTooManyRedirects`, `ErrStopRedirect`, `ErrClientRedirectURI` (`moqt`).** Instead of serving or refusing a subscription, a publisher answers it with the new SUBSCRIBE_REDIRECT message, which names the track to subscribe to instead (a broadcast path and track name), optionally on another session (a URI, which only a server may send). It replaces SUBSCRIBE_OK, so it must come before the first group; after it the writer opens no group and sends nothing more. `TrackWriter.Redirect` takes a `ctx` that bounds its wait for the subscriber's SETUP, and a client that sets a URI gets `ErrClientRedirectURI`. A SUBSCRIBE_REDIRECT after SUBSCRIBE_OK closes the session with PROTOCOL_VIOLATION. `Session.Subscribe` follows a redirect within the session by itself and returns the reader of the track it ended at; a redirect to another session returns a `*RedirectError` for the caller to dial. `CheckRedirect` on `Dialer`, `Server`, `WebTransportHandler` or `WebSocketHandler`, a hook like `http.Client.CheckRedirect` and set where `OnGoaway` and `FetchHandler` are, decides each redirect from its target and the ones already followed: `ErrStopRedirect` returns it as a `*RedirectError`, and any other error is returned joined with one. Without it, `Subscribe` follows two in a row and returns `ErrTooManyRedirects` on the third; with it, `Subscribe` still stops after ten. A handler on a `TrackMux` calls `TrackWriter.Redirect`, so an alias is a handler that redirects; an empty `TrackName` keeps the subscriber's, so one call redirects a whole broadcast. SUBSCRIBE_REDIRECT is a gomoqt extension of moq-lite-05, modelled on moq-transport's REDIRECT: every session advertises that it follows one with a new Setup Parameter (`0x7d01`, whose value is the message's version, empty for now), and `TrackWriter.Redirect` returns `ErrRedirectNotSupported` for a peer that did not, such as an older `@qumo/moq`, leaving the subscription to be served or refused. See SPECIFICATION.md.
- **moq-web: `Session.subscribe` follows a redirect,** as Go's `Session.Subscribe` does. A session advertises that it follows SUBSCRIBE_REDIRECT. `subscribe` follows a redirect to another track on the same session and returns the reader of the track it ended at, whose `broadcastPath` and `trackName` say which. A redirect to another session returns a `RedirectError` whose `redirect` names it, for the application to `connect` to. `checkRedirect`, set next to `onGoaway` when connecting, as Go's `Dialer.CheckRedirect`, decides each redirect: `StopRedirect` returns it as a `RedirectError`, and any other error is returned as that error's cause; `subscribe` still stops after ten. Without it, `subscribe` follows two in a row and the third returns a `RedirectError` caused by `TooManyRedirectsError`. A SUBSCRIBE_REDIRECT after SUBSCRIBE_OK closes the session with PROTOCOL_VIOLATION.

### Changed

- **A merged release PR now publishes itself (CI).** `tag-release.yml` tags the commit that added the newest `## [vX.Y.Z]` CHANGELOG heading, and the one that set `moq-web/deno.json`'s version as `moq-web-vX.Y.Z`, then runs `release.yml` and `jsr-publish.yml`; an existing tag is left alone, so tagging by hand still works.

### Fixed

- **A stream reset over WebTransport keeps its error code (`moqt`).** webtransport-go reports a reset as its own error type, which `moqt` did not recognize, so a `Session.Subscribe` to a missing broadcast over WebTransport returned a plain error rather than a `*SubscribeError` with `SubscribeErrorCodeNotFound`; announce, fetch, probe and group streams lost their codes the same way. It now comes out as over native QUIC.

## [v0.27.0] - 2026-10-28

> **Go only.** `@qumo/moq` stays at `0.26.0`: nothing on the wire changes. A dialed native QUIC or WebTransport session now keeps through a network change, and an application can move it to another network on request with `Session.AddPath`. quic-go goes to `v0.64.1`.

### Added

- **A dialed session can move to another network: `Session.AddPath`, `Dialer.Transport`, `ErrMigrationUnsupported` (`moqt`).** `AddPath` adds a path over an app-owned `*quic.Transport` to the session's QUIC connection, as `quic.Conn.AddPath` does; the app probes, switches and closes it with quic-go's `*quic.Path`, and the session stays the same. `Dialer.Transport` dials native QUIC and WebTransport over the app's transport, so the session can move back onto it. Use zero-length connection IDs on every transport, and set `KeepAlivePeriod` for a session that only receives. WebSocket, server WebTransport and custom-dial sessions return `ErrMigrationUnsupported`.

### Changed

- **quic-go goes to `v0.64.1` and webtransport-go to `v0.13.0-okdaichi.3` (`moqt`).** A quic-go server now retries its challenge to a client's new address, with backoff, ([quic-go#5930](https://github.com/quic-go/quic-go/pull/5930)), so a relay on gomoqt follows a client that moves off a network already gone. An application that requires quic-go itself moves to `v0.64.1` with gomoqt.

### Fixed

- **A truncated frame no longer reads as the end of a group (`moqt`).** `GroupReader.ReadFrame` returned `io.EOF`, the clean end, for a group cut off inside a frame's varints or before its payload's first byte; it now returns `io.ErrUnexpectedEOF`. A frame whose timestamp delta goes below zero returns `ErrTimestampOutOfRange` instead of wrapping.
- **A native QUIC or WebTransport session dialed by `Dialer` keeps through a network change (`moqt`).** Once the handshake is done, a send the OS refuses while the network changes (network or host unreachable, network down: Wi-Fi off, moving to cellular) counts as a lost packet that QUIC retransmits on the next network, instead of closing the connection ([quic-go#5589](https://github.com/quic-go/quic-go/issues/5589)); during the handshake it still fails the dial at once, and a network that does not come back ends the connection by the idle timeout. The client keeps zero-length connection IDs, so a quic-go server follows it through any number of address changes ([quic-go#5965](https://github.com/quic-go/quic-go/issues/5965)).

## [v0.26.0] - 2026-10-17

> **Dual release.** `v0.26.0` ships the Go module and `@qumo/moq` on JSR at the same version (`@qumo/moq` 0.25.0 → 0.26.0). An MSF catalog subscription now stays open and gets each change; a subscriber that waits for the catalog track to end now waits for the broadcast to end.

### Added

- **`msf.Broadcast.Close` ends a broadcast (`msf`).** It ends every catalog subscription after sending any pending change and closes the registered tracks; a catalog subscription made after `Close` gets the catalog once and ends. `close()` on `@qumo/moq/msf`'s `Broadcast` now does the same.

### Fixed

- **Catalog subscribers receive each change to the catalog (`msf`, `@qumo/moq/msf`).** The catalog track sent one snapshot and closed, so a player that subscribed before a publisher's tracks were registered never learned of them; now each change by `SetCatalog`/`RegisterTrack`/`RemoveTrack` (`setCatalog`/`registerTrack`/`removeTrack` in TypeScript) sends a new group with the whole catalog, until the subscriber leaves, the announcement ends or the broadcast is closed. Subscribers that read one group and close are unaffected; ones that wait for the track to end now wait for the broadcast to end.

## [v0.25.1] - 2026-10-16

> **Go only.** `@qumo/moq` stays at `0.25.0`: nothing on the wire changes. It exports the path patterns a `Grant` is read with, for an application that grants by the same rules outside MoQ, and documents what `WebTransportHandler.CheckOrigin` decides.

### Added

- **Path patterns are exported (`moqt`).** `ParsePathPattern` parses an absolute pattern and `ParseGrantPattern` one relative to a root, as a `Grant` reads them; `PathPattern.Match` reports whether a broadcast path is in it. `Grant.Validate` makes the one check `AuthWriter.Grant` makes, its size for one AUTH_OK included; its error wraps `ErrInvalidPathPattern` for the root or a pattern, and the new `ErrInvalidGrant` otherwise. `Match` compares segments as written, so a caller matching a path from a URL passes one with no `.` or `..` segment. An application that grants by the same rules elsewhere, such as an HTTP endpoint beside a relay, matches with these instead of a copy of the syntax.

### Changed

- **`WebTransportHandler.CheckOrigin` says what it decides (`moqt`, docs).** Browsers apply no CORS to WebTransport, so it decides which pages may open sessions. Nil accepts a request with no Origin, and one whose Origin host, port as written, equals the request's Host; it is not called when `UpgradeFunc` is set; with `Server`, set it on a handler passed through `Server.WebTransportServer`.

## [v0.25.0] - 2026-10-16

> **Dual release.** `v0.25.0` ships the Go module and `@qumo/moq` on JSR at the same version: `@qumo/moq` goes from `0.23.0` to `0.25.0`. It adds the Auth Stream, which grants and withdraws access per stream on one long-lived session, and makes the error types pointer-only.
> - **Go:** `Session.Auth`, `Credential`, `AuthHandler` and `Grant` (a root with publish and subscribe path patterns beneath it); the session enforces the union of the grants in force on SUBSCRIBE, TRACK, FETCH and announcements. `AnnouncementWriter.Close` no longer sends ENDED for each announcement.
> - **JSR:** `Session.auth` presents a token and returns a `Credential`, as in Go, checked end to end in Chrome against a Go server. A stream reset reads with its application code, and `AnnouncementReader.receive` and `TrackReader.acceptGroup` return when their signal settles.

### Added

- **moqt: the Auth Stream (stream type 0x7) grants and withdraws access on a long-lived session.** A client presents one token per stream with `Session.Auth`, for example one ticket per room, and gets a `Credential` that follows the server's later answers: `Credential.Grant` returns the latest grant, `Credential.Context` ends when the grant does, with an `*AuthError` as its cause when the server revoked it, and `Close` withdraws the token. A server verifies each token in an `AuthHandler` set on `Server`, `WebTransportHandler` or `WebSocketHandler`: `AuthWriter.Grant` sends what the token allows: a `Grant.Root`, the directory of broadcast paths it applies to, and beneath it the paths the token may publish and subscribe to, as path patterns relative to the root in `Grant.Publish` and `Grant.Subscribe`; and `AuthWriter.Refuse` refuses or revokes it. The handler is also called once with an empty token for the credential the connection itself carried. The session's scope is the union of every grant in force, and the session enforces it: SUBSCRIBE and TRACK outside it are refused with `SubscribeErrorCodeUnauthorized`, FETCH by resetting its group with the new `UnauthorizedGroupErrorCode`, an ANNOUNCE_REQUEST for a prefix outside every root with the new `AnnounceErrorCodeUnauthorized`, as a directory is listed only by one who may read it, and the announcements the peer publishes outside its publish patterns are dropped. When the scope shrinks, the subscriptions and announce streams it no longer covers end with UNAUTHORIZED, a fetch already being served, one group judged when requested, runs to its end, and the peer's announcements it no longer covers end, while the session stays up. When it grows, an announcement dropped earlier stays dropped until the peer announces it again, so no refused announcement is held waiting for a grant. A grant lapses after its `MaxAge` unless granted again. A server without an `AuthHandler` answers every token with AUTH_ERROR `NotSupportedErrorCode` (0x30) and enforces nothing, as before.
- **moqt: a grant's path patterns match broadcast paths beneath its root the way `Session.AcceptAnnounce` reads paths and prefixes,** and are written as strings, as `http.ServeMux` patterns are: with root `/room/1/`, `/alice` matches `/room/1/alice`, and a pattern ending in `/` matches every path beneath it. Like an `http.ServeMux` pattern, a segment may be a wildcard: `{name}` matches one non-empty segment, `{name...}` the rest of the path, and `{$}` only a trailing `/`, so one pattern such as `/{user}/audio` reaches every user's audio in the room. An empty segment, as in `/room//x`, is a literal one. `AuthWriter.Grant` returns `ErrInvalidPathPattern` for a root that is not a prefix of broadcast paths, or a pattern that is not one.
- **moq-web: `Session.auth` presents a token on the Auth Stream,** as Go's `Session.Auth` does, and returns a `Credential`: `grant()` returns the latest `Grant` (a root, publish and subscribe patterns beneath it, and a max age), `context` ends when the grant does, with an `AuthError` when the peer revoked it, and `close()` withdraws the token. A refused token returns an `AuthError`, and a peer without the Auth Stream an `AuthNotSupportedError`. A session answers a token presented to it with AUTH_ERROR NOT_SUPPORTED, as a Go session with no `AuthHandler` does.
- **moq-web: the Auth Stream's error codes have names,** as in Go: `SessionErrorCode.NotSupported` (0x30), `AnnounceErrorCode.Unauthorized` (0x06) and `GroupErrorCode.Unauthorized` (0x08).

### Changed

- **Breaking: moqt: the error types `AnnounceError`, `SubscribeError`, `FetchError`, `ProbeError`, `SessionError` and `GroupError` implement `error` only as pointers,** like `AuthError`. The library has always returned them as pointers, but their value receivers let a value also satisfy `error`, so `var e moqt.SubscribeError; errors.As(err, &e)` compiled and never matched. Now `go vet` reports that call, and a value target `go vet` cannot see, such as one passed as `any`, makes `errors.As` panic. **Callers holding these errors as values** take their address or match `*moqt.SubscribeError`.

### Fixed

- **moqt: `AnnouncementWriter.Close` finishes the announce stream without sending ANNOUNCE_BROADCAST ENDED for each active announcement.** moq-lite-05 §5.1.1 has the subscriber treat every broadcast as ended when the stream is closed, so the messages were redundant; and when the session had closed, they were written onto the dead stream, so every normal session close logged `failed to encode ANNOUNCE end message` at ERROR. `CloseWithError` sends none either. An announcement that ends while the stream is open still gets its ENDED, unless the stream has ended by then. **The moq-web `AnnouncementReader` in `@qumo/moq` 0.23.0 and earlier does not end its announcements at the end of the stream**: against it, an announce stream a Go peer closes or resets while the session stays up leaves its announcements active.
- **moq-web: an `AnnouncementReader` ends its announcements when the announce stream ends.** When the publisher closed the stream, the reader stopped reading but kept every announcement it had received active and left `receive()` waiting; when the publisher reset it, the error was thrown inside a promise chain that discarded it, with the same result. Only an ANNOUNCE_BROADCAST ENDED for each path, or the session closing, ended them, although moq-lite-05 §5.1.1 has the subscriber treat every broadcast as ended when the stream is closed. The reader now fails as the Go `AnnouncementReader` does: its context is cancelled with the cause, which ends every active announcement and makes `receive()` return that error. `close()` and `closeWithError()` on a reader that failed this way still close its own side of the stream.
- **moq-web: a stream reset reads as a `WebTransportStreamError` with its application code from the first read.** The first read after a reset returned the runtime's raw error, and in Deno the code was the HTTP/3 one (such as 91141958510815 for UNAUTHORIZED 0x04); it is now mapped back, as browsers report it.
- **moq-web: `AnnouncementReader.receive` and `TrackReader.acceptGroup` return when their signal settles while they wait,** and a stopped wait takes nothing from the queue. `receive` ignored its signal until an announcement arrived.
- **moq-web: a transport that closes without close info no longer throws** in the session's close handler.
- **moq-web: a stream read no longer reports an empty chunk as the end of the stream.** `ReceiveStream.read` returned 0 bytes with no error for an empty chunk, which `readFull`, and so every message decoder, took for the end of the stream. It now reads on to the next chunk.

## [v0.24.2] - 2026-10-14

> **Go only.** `v0.24.2` ships the Go module. `@qumo/moq` on JSR is unchanged and stays at `0.23.0`: nothing under `moq-web` changed, and the MOQ wire protocol is the same, so the two interoperate.

### Fixed

- **moqt: a caller that cancels its context ends a pending `Session.Subscribe` or `Session.TrackInfo`.** Both waited for the publisher's answer with a read bounded only by the context's deadline, so cancelling a context without one (a relay draining a route, a process shutting down) did not end the wait; before v0.24.1 the wait's own 30-second limit hid this. The request stream is now reset as soon as the context ends, with `SubscribeErrorCodeTimeout` for a deadline and `SubscribeErrorCodeInternal` for a cancellation, and the call returns an error wrapping the context's error. Ending a pending subscription stays the subscriber's decision: the library still sets no limit of its own.

## [v0.24.1] - 2026-10-13

> **Go only.** `v0.24.1` ships the Go module. `@qumo/moq` on JSR is unchanged and stays at `0.23.0`: nothing under `moq-web` changed, and the MOQ wire protocol is the same, so the two interoperate.

### Changed

- **moqt: `Session.Subscribe` waits for the publisher's answer as long as its context allows.** It used to give up after 30 seconds of its own, cancelling the subscribe stream with `SubscribeErrorCodeTimeout`. A publisher of a live track may withhold SUBSCRIBE_OK until it has a group to start at (moq-lite-05 §5.1.2), so a track that is quiet for the moment, such as a muted speaker's audio or an event track with no event yet, could not be subscribed to for longer than that: the subscription failed on a session that was fine, and a relay dropped its subscribers with it. A subscription that is not answered is now pending; a refusal is the publisher resetting the stream. The wait ends with the subscribe stream or the session, or at the context's deadline when it has one, as before. **Callers that relied on the limit pass a context with a deadline.**

## [v0.24.0] - 2026-10-12

> **Go only.** `v0.24.0` ships the Go module. `@qumo/moq` on JSR is unchanged and stays at `0.23.0`: nothing under `moq-web` changed, and the MOQ wire protocol is the same, so the two interoperate.
>
> **Breaking for callers that set `Dialer.DialWebTransportFunc` or `Dialer.DialWebSocketFunc`**, which take a fifth argument, **and for WebSocket sessions that relied on the default keep-alive**: a zero `KeepAlivePeriod` now sends no pings over WebSocket, as in QUIC, where it used to be 10 seconds. See **Changed** below.

### Changed

- **moqt: `Dialer.DialWebTransportFunc` and `Dialer.DialWebSocketFunc` take the dialer's QUIC configuration.** Each signature gains `quicConfig *quic.Config` after `tlsConfig`, as `DialQUICFunc` has had: `func(ctx, addr, header, tlsConfig, quicConfig)`. They were handed the dialer's TLS configuration but not its QUIC one, so a dial through either dropped `Dialer.QUICConfig` without a sign. All three functions receive the dialer's own value, unchanged and possibly nil. What the default dials do with it is left to the function: turning on datagrams and stream reset with partial delivery for WebTransport, which the WebTransport library requires of any configuration it is given, and refusing a negative keep-alive for QUIC and WebTransport. To migrate, add the parameter, and use it or ignore it.

- **moqt: a zero `KeepAlivePeriod` sends no keep-alives on every transport, and a negative one is refused.** Over WebSocket zero used to be 10 seconds and a negative period the way to send none, the one setting that did not mean what it means in QUIC. Zero now sends no QX_PING frames, as QMux itself and QUIC both read it.
  - **Set a keep-alive where you relied on the default.** A WebSocket session without pings has no round-trip time, which QMux measures from them alone, and a proxy on the way may close it while idle. A `Dialer` that dials `wss://`, and a `WebSocketHandler` or `Server` that takes WebSocket sessions, should set `QUICConfig.KeepAlivePeriod`, for example to the 10 seconds that was the default.
  - **A negative period is an error.** `Dial` returns it for all three transports before dialing, and `Server.ListenAndServe` and `ListenAndServeTLS` before listening, naming the field. A function that replaces a dial is not checked.

### Fixed

- **moqt: a WebTransport dial uses `Dialer.QUICConfig`.** `Dial` to an `https://` URL opened its QUIC connection with the library's defaults, whatever the dialer's QUIC configuration said, while a `moqt://` dial used all of it and a WebSocket dial the settings QMux shares with QUIC. `InitialPacketSize` and path MTU discovery now reach a WebTransport session as they do a raw QUIC one, and `MaxIdleTimeout` and `KeepAlivePeriod` reach all three.
  - **What WebTransport needs is turned on.** Datagrams and stream reset with partial delivery are on for the connection whatever the configuration says, as for a server's, since the library refuses a configuration without them. The dialer's own configuration is not modified.
  - **A configuration set for `moqt://` now also governs `https://`.** Before, every setting was inert there. One that suits a raw QUIC session only, such as `MaxIncomingUniStreams` below the three streams HTTP/3 opens for itself, now breaks a WebTransport dial that worked.

## [v0.23.0] - 2026-10-10

> **Dual release.** `v0.23.0` ships the Go module and `@qumo/moq` on JSR at the same version: `@qumo/moq` goes from `0.22.1` to `0.23.0`. It adds MOQ over QMux on WebSocket, for browsers whose WebTransport does not work (every browser on WebKit). It also fixes stream creation over WebTransport on Safari. Three behaviour changes are visible to callers:
> - **Go:** `Server.Shutdown` and `Server.Close` now take their connections atomically. A session that joins once a shutdown has begun is no longer tracked by it: the shutdown neither sends it a GOAWAY nor waits for it. Before, it could be tracked and then missed.
> - **Go:** a WebTransport server now grants initial stream limits (100 bidirectional, 100 unidirectional, 10 MB), or those of `Server.QUICConfig`, and refuses with 400 a session whose offered protocols match none of its own. Before, it granted none, which Safari took as zero, and accepted a mismatch silently.
> - **JS:** `connect` is unchanged by default. WebSocket is opted into with `transport: "websocket"`; the library neither picks by browser nor falls back.
>
> **Dependencies:** adds `github.com/okdaichi/qmux-go` v0.3.0 and `github.com/coder/websocket` v1.8.15 (Go), and `npm:@moq/qmux` ^0.3.3 (`@qumo/moq`). The MOQ wire protocol is unchanged, so this interoperates with `v0.22` peers over WebTransport and native QUIC.

### Added

- **moqt: MOQ over QMux on WebSocket, for clients that cannot use
  WebTransport.** WebKit's WebTransport never raises the stream and data
  limits it grants, so a session stalls after about 7,600 streams or 16 MB
  ([WebKit bug 319818](https://bugs.webkit.org/show_bug.cgi?id=319818)), and
  every browser on iOS is WebKit. QMux
  ([draft-ietf-quic-qmux-02](https://www.ietf.org/archive/id/draft-ietf-quic-qmux-02.html))
  carries QUIC's streams over one reliable connection, so the session layer
  is unchanged; the transport is
  [qmux-go](https://github.com/okdaichi/qmux-go) v0.3.0.
  - **`WebSocketHandler`** is an `http.Handler` for an HTTP/1.1 server, the
    counterpart of `WebTransportHandler`. A session behaves as a WebTransport
    one: the request URI is its path, and SETUP carries no Path. Setting its
    `Server` field makes its sessions that Server's: `Shutdown` (GOAWAY) and
    `Close` reach them, and `ConnContext` derives their context from the
    upgrade request's.
  - **`WebSocketHandler.Accepts`** tells a server, before the upgrade,
    whether a request is one the handler would take. A server that takes
    both transports on one route, or admits sessions itself, asks it first.
  - **`Dialer.Dial` accepts `wss://` and `ws://`.** `Dialer.DialWebSocketFunc`
    replaces the dial.
  - **`QUICConfig` configures WebSocket sessions too.** QMux provides QUIC's
    streams, so the settings that govern them carry over: the stream limits,
    the receive windows, the keep-alive period, the idle and handshake
    timeouts, and datagrams. A `Dialer` uses its `QUICConfig`; a
    `WebSocketHandler` its own, or its `Server`'s. Limits are set once for
    every transport. The keep-alive is the exception: a zero
    `KeepAlivePeriod` is 10 seconds over WebSocket, where QUIC would send
    none, since proxies close an idle WebSocket and QMux measures the
    round-trip time from its pings. A negative one sends none.
  - **The WebSocket subprotocol is the version negotiation**, since a
    WebSocket has no ALPN: `NextProtoQMux`, `qmux-02.moq-lite-05`. A request
    that does not offer it is refused with 400.
  - **`CheckOrigin` matters here.** Browsers do not apply CORS to WebSocket.
    Without it only same-origin requests are accepted.
  - Everything shares one TCP connection: a lost segment delays every
    stream, and there are no unreliable datagrams. Stream priorities order
    what waits for the connection.
- **@qumo/moq: `connect` takes `transport: "websocket"`.** It opens QMux
  over WebSocket in place of WebTransport, which stays the default. The
  WebSocket transport is
  [`@moq/qmux`](https://www.npmjs.com/package/@moq/qmux), which an `https:`
  URL reaches as `wss:`.
  - **The application chooses the transport.** `connect` opens the one it
    is told to, and fails if it cannot: it neither picks by browser nor
    falls back to another. Which transport a session runs on is then never
    in doubt, and a server that takes no WebSocket is an error at once, not
    a session that freezes later.
  - **`isWebKit(userAgent)`** tells the browsers that need WebSocket:
    `connect(url, { transport: isWebKit(navigator.userAgent) ? "websocket" : "webtransport" })`.
- **@qumo/moq: `ConnectInit.webSocketURL`** names where to dial WebSocket for
  a server that takes it at another host, port or path than WebTransport. By
  default it is the URL given to `connect`, with `wss:` for `https:`: a
  server reachable at one `https` URL over both transports needs no setting.
- **interop:** the Go server takes WebSocket on the TCP port of `-addr`, so one
  URL reaches it over either transport, and `go run ./cmd/interop` takes
  `-transport` (`webtransport`, `websocket`) for both clients.

### Fixed

- **moqt: configure WebTransport initial stream limits and reject unmatched application protocols (#452).**
  - **Safari stream creation:** WebTransport servers now send default initial stream limits (`MaxIncomingStreams: 100`, `MaxIncomingUniStreams: 100`, `MaxIncomingData: 10MB`). Previously, omitting these settings caused browsers like Safari (WebKit) to treat the initial stream limits as zero, blocking peer unidirectional and bidirectional stream creation (such as media ingestion).
  - **Configuration & inheritance:** `Server.QUICConfig` stream limits (`MaxIncomingStreams`, `MaxIncomingUniStreams`) are now automatically inherited by the WebTransport server if set. Callers can also explicitly override stream limits via the new `Server.WebTransportConfig` field or `NewWebTransportServerWithConfig`.
  - **Protocol mismatch rejection:** Per draft-ietf-webtrans-http3-15 Section 3.3, incoming WebTransport sessions offering `WT-Available-Protocols` that do not match any server-supported `ApplicationProtocols` are now rejected with an HTTP 400 Bad Request error rather than silently accepted without agreement.

### Dependencies

- Added `github.com/okdaichi/qmux-go` v0.3.0 and `github.com/coder/websocket`
  v1.8.15 (Go), and `npm:@moq/qmux` ^0.3.3 (`@qumo/moq`).

## [v0.22.1] - 2026-10-05

> **Dual release.** `v0.22.1` ships the Go module and `@qumo/moq` on JSR at the same version: `@qumo/moq` goes from `0.20.0` to `0.22.1`. Fixes only; no exported Go API changes, and `@qumo/moq` gains only an optional `onDone` parameter on the `GroupReader` constructor. Two behaviour changes are visible to callers:
> - **Go:** over WebTransport, `moqt.Cause` now returns a `*SessionError` carrying the peer's close code and reason, as over native QUIC. The raw `context.Cause` is a `*webtransport.SessionError` where it used to be `context.Canceled`.
> - **JS:** `TrackReader.close()` now ends the subscription on the wire (FIN) and cancels its group streams.
>
> **Dependencies:** quic-go goes to `v0.63.0`; webtransport-go goes to `v0.13.0-okdaichi.2`, which syncs with upstream v0.13.0. The wire protocol is unchanged, so this interoperates with `v0.22.0` peers.

### Fixed

- **moqt: WebTransport sessions keep the close code and reason (#444).**
  Closing with `CloseWithError(code, msg)` used to end the other side's
  `Session.Context()` with a bare `context.Canceled` over WebTransport. Native
  QUIC gave the peer's application error. Now `moqt.Cause` gives a
  `*SessionError` with the code, the message and `Remote` on both transports.
  For example, a client can tell a relay's `expired` from `refused`. The raw
  `context.Cause` is the transport's own error type: `*webtransport.SessionError`
  over WebTransport, `*transport.ApplicationError` over native QUIC.
  - **The fixes, in three layers:**
    - **webtransport-go:** bumped to `v0.13.0-okdaichi.2`. The session context now ends with the close error as its cause (okdaichi/webtransport-go#9). A dialed session's QUIC connection now stays open until its close capsule can arrive, instead of closing at once and losing it (#11). The fork also syncs with upstream v0.13.0, and quic-go goes to v0.63.0.
    - **`moqt.Cause`** converts that `*webtransport.SessionError` into the same `SessionError` it gives for native QUIC. The WebTransport wrapper passes the session's context through unchanged.
    - **On the server,** a WebTransport session still takes its values from the upgrade request. It now ends with the transport, or with the connection's `ConnContext` context. Before, the request's context could end first, with no cause, and hide the close reason. Cancelling `ConnContext`'s context still ends the session, as since v0.20.1.
- **@qumo/moq: closing a `TrackReader` now ends its subscription.** A normal
  `close()` sends FIN on the subscribe stream and cancels queued and active
  group streams. `closeWithError()` cancels them with the appropriate error
  codes, and late group streams are cancelled instead of left unread.

## [v0.22.0] - 2026-10-04

> Go-only minor release; `@qumo/moq` stays at `0.20.0` (no `moq-web` change beyond a doc comment). Fixes only, but two behavior changes are visible to callers: after a GOAWAY from the peer, a session keeps serving `Subscribe`, `Fetch`, `AcceptAnnounce`, `Probe` and `TrackInfo` instead of failing them with `ErrClosedSession`; and a control message larger than 64 KiB is now refused (no real one comes close).

### Fixed

- **moqt: SUBSCRIBE_END no longer names a group that was never opened after
  `OpenGroupAt`.** `OpenGroupAt(seq)` advanced the sequence counter to
  `seq+1`, while the counter holds the last sequence used. `TrackWriter.Close`
  then sent SUBSCRIBE_END for `seq+1`, so a subscriber's `AcceptGroup` waited
  for that group until the publisher closed the stream and the grace period
  passed, instead of returning `io.EOF` at once. A relay forwarding groups with
  `OpenGroupAt` delayed the end of every track this way. The next `OpenGroup`
  after `OpenGroupAt(seq)` now opens `seq+1`, not `seq+2`.
- **moqt: a native QUIC connection that fails SETUP is closed.** When the
  client's Setup Stream did not arrive, was malformed, or carried a missing or
  unrooted Path, or the Server had no Handler, the server returned without
  closing the connection: no Session owned it, so it stayed open for as long
  as the client kept it alive, and the client never learned why. It is now
  closed with `PROTOCOL_VIOLATION` (SETUP failures) or `INTERNAL_ERROR` (no
  Handler).
- **moqt: a declared message length no longer reserves memory the peer never
  sends.** Every message decoder allocated the declared body before reading it,
  up to the 50 MiB `MaxMessageSize`, so a peer could open many streams, declare
  near-50 MiB messages on each and make the endpoint reserve gigabytes without
  sending the bytes. This includes a native-QUIC SETUP, read before any
  application auth. Control messages are now capped at 64 KiB
  (`MaxMessageSize`); the largest real one, a SETUP whose Path carries a
  credential, is a few KiB. Frames keep a 50 MiB cap (`MaxFrameSize`), and their
  buffer now grows as payload bytes arrive instead of to the declared length.
- **moqt: a GOAWAY from the peer is only a hint; the session stays usable
  until it is closed.** Receiving GOAWAY set the same flag `CloseWithError`
  used to close only once, so a later `CloseWithError` returned without closing
  the connection: the server's deferred cleanup left the session in its
  connection set, and `Shutdown` could hang. GOAWAY now only calls `OnGoaway`.
  **Behavior change:** after a GOAWAY, `Subscribe`, `Fetch`, `AcceptAnnounce`,
  `Probe` and `TrackInfo` no longer fail with `ErrClosedSession` on a session
  that is still open; the application decides when to move, from `OnGoaway`.
  `CloseWithError` now claims the close with an atomic swap, so two concurrent
  callers can no longer both close.
- **moqt: a failed `Subscribe` no longer leaks its registration.** The
  subscription is registered before the response is read, so a group stream
  that arrives first is routed. A timeout, reset, read error or leading
  SUBSCRIBE_DROP left it registered for the life of the session, along with any
  group stream it had already queued; every failure now closes it, which
  unregisters it and cancels those streams.
- **moqt: an announce stream the peer ends now ends the `AnnouncementReader`.**
  When the peer closed or reset the stream after ANNOUNCE_OK, a blocked
  `ReceiveAnnouncement` never returned and the announcements still active never
  ended. Both now happen, as they already did for a bad ANNOUNCE_OK.
- **msf: a catalog delta applies and re-encodes its operations in wire order.**
  Interleaved same-type operations were merged by type, so
  `remove X, add X, remove X` applied as remove, remove, add: the second remove
  failed on an unknown track, or the delta left the wrong set of tracks.
  `ApplyDelta` and `MarshalJSON` now follow the decoded order; tracks a delta
  built or extended in code holds beyond its decoded operations follow as one
  operation per kind, in add, remove, clone order, as before.
- **moqt: `Session.Fetch` stops watching the request's context once the group
  ends.** Its `context.AfterFunc` registration was never stopped, so with a
  long-lived context every finished fetch stayed reachable until that context
  ended.

## [v0.21.0] - 2026-10-02

> Go-only minor release; `@qumo/moq` stays at `0.20.0` (no `moq-web` change). **Breaking Go API change:** `Session.RequestPath` is renamed `Session.RequestURI` and now includes the query, and `ErrQueryNotSupported` is removed. A native-QUIC client now carries a URL's query in the SETUP Path; a `v0.20.x` server sees it as part of its `RequestPath`, so the two interoperate.

### Changed

- **moqt: `Session.RequestPath` is renamed `Session.RequestURI`, and carries
  the query; a URL's query now reaches the server over native QUIC too.**
  `Session.RequestURI()` returns the request URI as received, like
  `http.Request.RequestURI`: the path, followed by `?` and the query when there
  is one (`"/live/alice?jwt=x"`), with no scheme or host. It is the same on
  WebTransport (`r.URL.RequestURI()`) and native QUIC (the SETUP Path), on both
  sides of a session; split it with `url.Parse`. A `moqt://` URL's query is now
  appended to the SETUP Path parameter after `?`, the form
  draft-ietf-moq-transport's PATH parameter and the moq-lite reference
  implementation (kixelated/moq) use. This is how a credential in the query
  (`?jwt=`) reaches a server over native QUIC. **Migration:** replace
  `RequestPath()` with `RequestURI()`; code that compared it to a bare path
  should compare `url.Parse(sess.RequestURI())`'s `Path` instead.

### Removed

- **moqt: `ErrQueryNotSupported`.** `Dialer.Dial` no longer refuses a `moqt://`
  URL that carries a query; it sends it (see Changed). Interop note: a peer
  running an older gomoqt keeps the whole SETUP Path, query included, as its
  `RequestPath`, so it sees the same string. One wire difference: the
  native-QUIC client now sends the path in its escaped URI form (`%20` for a
  space), where it used to send the decoded path, so a path with characters
  that need escaping reaches an older server escaped.

## [v0.20.1] - 2026-10-01

> Go-only patch release; `@qumo/moq` stays at `0.20.0` (no `moq-web` change). No exported API change and no wire change, so this interoperates with `v0.20.0` peers. Behavior changes for servers: handlers now see `Server.ConnContext` values, and a subscriber's `AcceptGroup` returns `io.EOF` after SUBSCRIBE_END where it used to block.

### Fixed

- **moqt: `Server.ConnContext` values now reach handlers, as in net/http**
  (#431). The hook mirrors `http.Server.ConnContext`, but its context was
  lost: native QUIC never called it, WebTransport sessions were built from the
  unwrapped connection, and a `TrackWriter` or `FetchRequest` context came
  from its stream alone. Now the session's context is a child of the context
  `ConnContext` returned (on WebTransport, through the upgrade request's
  context), ended with the connection's cause when the connection closes, so
  its values, deadline and cancellation all apply, as in net/http. Cancelling
  it ends the session's context but, as in net/http, does not itself close the
  connection. The contexts handed to a
  `TrackHandler` and `FetchHandler` carry the session's values and still end
  exactly when their stream does, with the stream's error as the cause, so
  `Cause` is unchanged. A server serving many sessions from one `TrackMux` can store
  per-connection state in `ConnContext` and read it in its handlers, for
  example to authorize a SUBSCRIBE per session.
- **moqt: a subscription now ends after SUBSCRIBE_END instead of blocking
  forever** (#435). `TrackReader` recorded SUBSCRIBE_END but never woke
  `AcceptGroup`, so a subscriber whose publisher closed the track (as a relay
  does when it switches a broadcast to a new route) waited with no data and no
  error. `AcceptGroup` now returns the groups still queued or in flight, then
  `io.EOF` once every group from the subscription's start to the last one the
  END names has arrived or been dropped (SUBSCRIBE_DROP). Group streams arrive
  in any order, so it waits for gaps, not only for the named group. A gap that
  never fills (a group skipped without SUBSCRIBE_DROP) is waited for until the
  publisher has closed the subscribe stream plus 100 ms and three round trips.
  `io.EOF` is sticky, and a group that arrives after it is cancelled rather
  than left holding stream credit.
- **moqt: data race between `TrackReader.Close` and a concurrent
  `AcceptGroup`** (#432). `AcceptGroup` read `queuedCh` outside the lock while
  `Close` set it to nil, so closing a subscription from any goroutine other
  than the reader's raced. `AcceptGroup` now snapshots the channel under the
  lock.

## [v0.20.0] - 2026-09-18

> **Dual release.** `v0.20.0` ships both packages at the same version: the Go module (`moqt`, consumed via `go get github.com/qumo-dev/gomoqt@v0.20.0`) and the TypeScript package (`@qumo/moq` on JSR). Minor-bumped from `v0.19.0` because both sides carry **breaking changes**. In Go, `Dialer.DialWebTransport` and `Dialer.DialQUIC`, deprecated in `v0.19.0`, are removed: `Dialer.Dial` is the only client entry point, and a `moqt` URL carrying a query now returns `ErrQueryNotSupported`. In TypeScript, `@qumo/moq`'s `msf` catalogs move to draft-ietf-moq-msf-01 (`initDataList`/`initRef`, and the `{op, tracks}` delta form), restoring interop with the Go `msf` package, which had been broken since `v0.18.0`. The MoQ wire protocol is unchanged, so this release interoperates with `v0.19.0` peers; `msf` catalog JSON from `@qumo/moq` ≤0.19.0 is not compatible.

### Changed

- **moqt: Breaking:** `Dialer.DialWebTransport` and `Dialer.DialQUIC`, deprecated
  in v0.19.0 (#426), are removed; **`Dialer.Dial(ctx, rawURL, mux)` is now the
  only way to establish a client session**. Both removed methods took a `host` and a `path` that
  `Dial` had just finished splitting out of a URL and that the callee
  immediately rejoined, so the pair carried no information the URL did not —
  while the TypeScript client has exposed exactly one URL-shaped entry point
  since v0.18.0 (`connect(url)`, with the older `dial` deprecated in its
  favor). Callers that need to supply their own connection or handshake still
  have `Dialer.DialQUICFunc` / `Dialer.DialWebTransportFunc`; these replace the
  handshake `Dial` performs, not its URL handling.

  Collapsing the surface fixes three defects that the split had been hiding:

  - `DialWebTransport` documented `host` as `host:port` but tested it with
    `strings.Contains(target, "://")` and accepted a full URL — in which case it
    **silently ignored its own `path` argument**. With one entry point the
    ambiguity cannot arise, and the branch is deleted.
  - `Dial` built the request URI as `"https://" + host + url.Path`, **discarding
    any query**: `https://host/session?token=x` reached the server as
    `/session`. The parsed URL is now dialed verbatim, so path and query alike
    reach the server's `http.Handler`. A fragment is stripped, being client-side
    only.
  - The default-`/` normalization existed twice, in different shapes and at
    different points (inside `DialWebTransport`'s non-`://` branch, and after the
    dial in `DialQUIC`). It is load-bearing — `handleNativeQUIC` rejects a SETUP
    Path that is not rooted at `/`, and `url.Parse("moqt://host")` yields an
    empty path — and now happens once, in `Dial`.

  One behavior change beyond the signatures: a **`moqt` URL carrying a query is
  now rejected** with the new `ErrQueryNotSupported`, instead of being dialed
  with the query silently dropped. Native QUIC conveys only a path, in the SETUP
  Path parameter, so such a URL cannot be honored; connecting anyway would reach
  an endpoint the caller did not name. The `https` binding is unaffected and is
  the one to use when the server needs a query. This does not change what goes
  on the wire for either binding — in particular the Path parameter still
  carries a path alone, since moq-lite draft-05 defines no query semantics for
  it.

  Migration is mechanical:

  ```go
  -sess, err := d.DialWebTransport(ctx, "host:4443", "/live", mux)
  +sess, err := d.Dial(ctx, "https://host:4443/live", mux)

  -sess, err := d.DialQUIC(ctx, "host:4433", "/live", mux)
  +sess, err := d.Dial(ctx, "moqt://host:4433/live", mux)
  ```

  Dialing the parsed URL verbatim also required tightening what "verbatim"
  means. Userinfo is cleared: it reaches neither binding's wire format and the
  old string concatenation dropped it, so preserving it would newly hand
  credentials to a caller-supplied `DialWebTransportFunc` and to anything
  logging the target. A bare `?` (`url.URL.ForceQuery`, with an empty
  `RawQuery`) is normalized away, so it is not dialed as a stray `?` on https
  while slipping past the moqt guard. And the rejection reports only
  `scheme://host/path` — the query is present by construction in that error and
  commonly carries a token.

  The three dialer tests that exercised the removed methods now go through
  `Dial`, and new tests cover query preservation, fragment stripping, the
  rejected `moqt` query, dropped userinfo, the bare `?` on both bindings, and
  that the rejection does not echo the query.

### Fixed

- **moq-web: `@qumo/moq`'s `msf` catalogs now speak draft-ietf-moq-msf-01, restoring Go↔TS interop broken since v0.18.0.** The v0.18.0 msf-01 upgrade (#392) was Go-only: the Go `msf` package moved to the draft-01 wire form while the TypeScript package stayed on draft-00, so the two sides of the same dual release disagreed on two wire-breaking points:
  - **Initialization data.** Go writes a catalog-level `initDataList` and a per-track `initRef`, with no inline `initData`; TS read only inline `initData`. TS did not reject a Go catalog — its schema is lenient — but filed `initRef`/`initDataList` under `extraFields` unresolved, so `track.initData` was `undefined`. Anything a Go publisher sent a browser subscriber arrived without its AVC decoder configuration or AAC `AudioSpecificConfig`.
  - **Delta updates.** Go writes `deltaUpdate` as an array of `{op, tracks}` objects; TS required `deltaUpdate: true` with sibling `addTracks`/`removeTracks`/`cloneTracks`, so `parseCatalogDelta` **threw** on every Go-emitted delta.

  Both now match the Go package. `parseCatalog` reads `initDataList` and resolves each track's `initRef` into `Track.initData`, so existing consumers that read `initData` keep working without code changes; `applyCatalogDelta` does the same for added and cloned tracks. `stringifyCatalog` never writes `initData` inline: a track's payload becomes an `initDataList` entry — tracks sharing a payload share one entry, and a payload edited after parsing gets its own entry rather than being hidden by a stale reference. The delta wire form is the draft-01 array; the in-memory `CatalogDelta` API is unchanged, as on the Go side. New: `InitDataRef`, `Catalog.initDataList`, `Track.initRef`, and `TrackClone.parentNamespace`; `validateCatalog` enforces the Go rules (unique ids, `"inline"` type, resolvable references).

  Two behavior changes follow from matching Go. A clone's parent is looked up in `parentNamespace`, else the catalog default — no longer in the clone's own namespace. And since a delta has no `initDataList`, `stringifyCatalogDelta` now throws for a track carrying `initData` without an `initRef`, rather than writing a payload the receiver cannot use.

  Interop is tested against the Go implementation itself, not this package's reading of the draft: the new `msf_interop_test.ts` parses JSON emitted verbatim by the Go `msf` package, and checks `applyCatalogDelta` against the result Go's own `Catalog.ApplyDelta` returns for the same inputs. In the other direction, TS-emitted catalogs and deltas were confirmed to unmarshal, validate, and apply in the Go package with every track's init data resolving.

  **Wire-breaking against older `@qumo/moq`:** a peer on this version and one on ≤0.19.0 no longer exchange deltas or init data — that is the point, since the older form never matched Go.

- **moq-web:** `stringifyCatalog` and `stringifyCatalogDelta` wrote each track's `extraFields` object as a literal `"extraFields"` key in the JSON, in addition to spreading its entries, because they spread the whole track after its extra fields. A test asserted the leaked key as expected output; it now asserts the entries only.

## [v0.19.0] - 2026-09-18

> **Dual release.** `v0.19.0` ships both packages at the same version: the Go module (`moqt`, consumed via `go get github.com/qumo-dev/gomoqt@v0.19.0`) and the TypeScript package (`@qumo/moq` on JSR). Minor-bumped from `v0.18.0` because both sides carry **breaking API changes**: in Go, `PathFromContext` is removed in favor of `Session.RequestPath`; in TypeScript, `@qumo/moq` stops re-exporting subscribe-stream and stream-type internals that have no exported Go counterpart. `Dialer.DialWebTransport` and `Dialer.DialQUIC` are deprecated in favor of `Dialer.Dial` and still work unchanged; their removal is planned for a later release. **No wire-protocol change** — this release interoperates with `v0.18.0` peers.

### Changed

- **moqt: Breaking:** `PathFromContext` is removed and replaced by
  **`Session.RequestPath() string`**. A handler now reads the session's request path
  the same way on both bindings — `sess.RequestPath()` — instead of `PathFromContext`
  for native QUIC and `r.URL.Path` for WebTransport. `PathFromContext` shipped
  in v0.18.0 with the draft-05 migration and had no caller in this repository
  or in qumo, so nothing depended on it in practice.

  The mechanism was the weakest one available for the job: it carried a value
  that is mandatory on its binding (`handleNativeQUIC` rejects a SETUP whose
  Path is missing or not rooted at `/`) and known before the `Session` exists,
  yet delivered it untyped through `context.Value`, behind a `pathContextConn`
  wrapper whose only purpose was to override `Context()`, and required an `ok`
  check for a value that was always present. The path now rides the existing
  `sessionSetup` struct — the same channel the native-QUIC *client* already used
  to carry its outgoing path — so `moqt/path_context.go` is deleted outright.
  `sessionSetup.setupPath` splits into `path` (the session's request path, set
  on every binding and in both roles) and `sendPath` (whether this endpoint must
  also transmit it in its own SETUP, true only for the native-QUIC client). The
  wire behavior is unchanged: WebTransport endpoints and the native-QUIC server
  still send no Path parameter, and receiving one is still a protocol violation.

  `Session.RequestPath` is populated in all four roles, so it is symmetric where
  `PathFromContext` was not (it returned `("", false)` for every WebTransport
  session and every client). It is always rooted at `/`. On the WebTransport
  client it reports the path of the URL actually dialed rather than the `path`
  argument, which `DialWebTransport` ignores when `host` already carries a
  scheme — so `Path` cannot disagree with the connection.

  Two defects found reviewing this change are fixed here rather than left for
  the follow-up. `dialedPath` fell back to the `path` argument when the target
  was unparsable — but in the branch where `host` already carries a scheme that
  argument is the one `DialWebTransport` discards, so `Session.RequestPath` could
  report a path the connection never used (confirmed: target
  `https://exa mple.com/from-host`, `Path()` `/from-arg`), reachable through the
  `DialWebTransportFunc` extension point. The fallback is now supplied only by
  the branch that owns it. And `DialQUIC` rooted only an *empty* path, so
  `DialQUIC(ctx, addr, "live/alice", mux)` both broke `Session.RequestPath`'s
  documented "rooted at `/`" contract and sent an unrooted SETUP Path that the
  peer rejects as invalid — an opaque remote teardown instead of a local error.
  It now roots the value, as `url.Parse` would for the equivalent URL.

  The accessor is named `RequestPath`, not `Path`, because in this package
  "path" already means `BroadcastPath` — thirteen exported signatures take a
  `path BroadcastPath`, and `Announcement` has a `BroadcastPath()` method. A
  bare `Session.Path()` sitting between `Session.Subscribe(ctx, path
  BroadcastPath, …)` and `Session.TrackInfo(ctx, path BroadcastPath, …)` in
  godoc would read as returning a broadcast path, which it does not.
  "Request path" is also the term both specs use.

  Test coverage follows the behavior rather than the accessor. The removed
  `TestPathContext_RoundTrips` exercised `context.WithValue` in isolation; the
  end-to-end contract the Path parameter exists for — a path a client sends
  reaching the handler — was asserted nowhere, and
  `TestServer_handleNativeQUIC_CallsHandlerOnValidSetup` dialed `/live` while
  checking only that the handler ran. New tests cover the handler observing the
  path on both bindings (`..._HandlerSeesSetupPath`,
  `..._HandlerSeesRequestPath`), `Session.RequestPath` after `Dial` on both schemes
  including the default-`/` and already-has-a-scheme branches
  (`TestDialer_Dial_PopulatesSessionPath`), and that a WebTransport session
  still omits the Path parameter while exposing it via `Session.RequestPath`.

### Deprecated

- **moqt:** `Dialer.DialWebTransport` and `Dialer.DialQUIC` are deprecated in
  favor of `Dialer.Dial`, and will be removed in a future release. Both take a
  `host` and a `path` that `Dial` derives from the URL and the callee
  immediately rejoins, so the pair carries no information the URL does not —
  while the TypeScript client already exposes exactly one URL-shaped entry point
  (`connect(url)`, with the older `dial` deprecated in its favor since v0.18.0).
  This release only marks them; they still work unchanged, so code compiles with
  a migration hint rather than an error.

  ```go
  -sess, err := d.DialWebTransport(ctx, "host:4443", "/live", mux)
  +sess, err := d.Dial(ctx, "https://host:4443/live", mux)

  -sess, err := d.DialQUIC(ctx, "host:4433", "/live", mux)
  +sess, err := d.Dial(ctx, "moqt://host:4433/live", mux)
  ```

  `DialQUIC`'s substitution is exact: `addr` is a host:port and `path` is rooted
  at `/`, so the URL form loses nothing, and it works for an already-resolved
  address — including an IPv6 literal, which `url.Parse` handles
  (`moqt://[::1]:4433/live`). This matters for peer-dialing code that resolves
  addresses itself before connecting.

  `DialWebTransport` additionally accepts a full URL as `host`, in which case it
  **silently ignores its own `path` argument** — an ambiguity `Dial` does not
  have, and a reason to migrate rather than wait for the removal.

  Callers that need to replace the handshake rather than the URL handling should
  use `Dialer.DialQUICFunc` / `Dialer.DialWebTransportFunc`, which `Dial` honors.

### Fixed

- **moq-web:** Narrowed `@qumo/moq`'s public API surface to match `moqt`'s exposure: `SendSubscribeStream`, `ReceiveSubscribeStream`, `SubscribeResponse`, `readSubscribeResponse`, and the `MESSAGE_TYPE_SUBSCRIBE_*` wire-message constants were re-exported from `mod.ts` via a blanket `export * from "./subscribe_stream.ts"`, even though their Go counterparts (`sendSubscribeStream`, `receiveSubscribeStream`, `subscribeResponse`, `readSubscribeResponse`) are unexported and unreachable outside the `moqt` package. `mod.ts` now re-exports only `TrackConfig`/`SubscribeDrop` (the two types with an exported Go equivalent, `SubscribeConfig`/`SubscribeDrop`) by name; the implementation classes stay reachable via relative import for `session.ts`/`track_reader.ts`/`track_writer.ts` and their tests, just not from the package entrypoint. Same fix for `BiStreamType`/`UniStreamType`/`BiStreamTypes`/`UniStreamTypes` (Go's equivalent, `message.StreamType`, lives entirely in `moqt/internal/message`) and `BitrateTrackerConfig` (its `BitrateTracker` class was already module-private; only the config type was, inconsistently, still exported — Go's `bitrateTracker`/`newBitrateTracker` are unexported with no public config type at all). Verified the four leaked symbols are unreachable via `import ... from "./mod.ts"` (a `@ts-expect-error`-guarded import check) while `TrackConfig`/`SubscribeDrop`/`Session`/`TrackReader`/`TrackWriter` remain reachable; `deno check`, `deno lint`, and the full test suite (206 passed, 528 steps) are unaffected since every internal consumer already imported these symbols by relative path, not through `mod.ts`.

## [v0.18.0] - 2026-09-17

> **Dual release.** `v0.18.0` ships both packages at the same version: the Go module (`moqt`, consumed via `go get github.com/qumo-dev/gomoqt@v0.18.0`) and the TypeScript package (`@qumo/moq` on JSR). Minor-bumped from `v0.17.0` because this release carries a **breaking protocol change**: the wire protocol moves from MoQ Lite draft-04 to draft-05 (SETUP negotiation, ANNOUNCE_REQUEST/ANNOUNCE_OK, TRACK metadata, SUBSCRIBE_END, timestamp deltas, the `moq-lite-05` ALPN token), so this release does not interoperate with draft-04 peers.

### Added

- **docs:** Documented `Session.TrackInfo` and `TrackInfoProvider`, both added by the draft-05 migration but never covered on the documentation site. `Session.TrackInfo` opens a Track Stream and requests a track's immutable publisher properties (TRACK_INFO) — priority, ordering, max latency, timescale — without subscribing; `TrackInfoProvider` is the optional interface the handler registered with `mux.Publish` for a broadcast path implements to answer those requests with real values instead of the zero-valued default. New "Track Info" sections on `moq/session.mdx` and `moq/produce_track.mdx`, cross-linked. Explains that TRACK_INFO is intentionally out-of-band from the MSF catalog (`msf.Track` has no `Priority`/`Ordered` fields to source it from), that `msf.Broadcast` does not implement `TrackInfoProvider` itself, and that the type assertion runs against the object registered with `mux.Publish` — not the per-track handler passed to `RegisterTrack`, which implementing `TrackInfoProvider` on has no effect. Documents the fix as composition: embed `*msf.Broadcast` in a wrapper that adds `TrackInfo`, and publish the wrapper. Notes that `msf.Track`'s spec-defined `TargetLatency`/`Timescale` already carry the same meaning as `PublishInfo.MaxLatency`/`Timescale` and can be forwarded, while `Priority`/`Ordered` have no catalog equivalent (tracked as a possible vendor extension in #420). All example code was verified to compile against the current API.

- **moqt:** QUIC stream priority scheduling driven by `SubscriberPriority` (SUBSCRIBE/SUBSCRIBE_UPDATE) using RFC 9218 urgency via quic-go `SetPriority` on group streams and FETCH streams. `transport.SendStream` gains `SetPriority(urgency, incremental)` across both QUIC and WebTransport backends, with `TrackPriority` (0–255) linearly mapped to RFC 9218 urgency (0–7).
- **moqt:** Ordered subscriptions now map to the RFC 9218 `incremental` bit: group streams of an ordered subscription are opened non-incremental, asking the transport to schedule them in stream-ID order instead of round-robin. `OpenGroup`/`OpenGroupAt` stay non-blocking and frame writes stay concurrent.

### Changed

- **moqt:** Updated the wire protocol and APIs from MoQ Lite draft-04 to draft-05, including SETUP negotiation, ANNOUNCE_REQUEST/ANNOUNCE_OK, TRACK metadata, SUBSCRIBE_END, timestamp deltas, and the `moq-lite-05` ALPN token. The Go and TypeScript clients now implement the draft-05 session, track, probe, and frame behavior.
- **moqt:** Refactored unit test doubles (`FakeQUICStream`, `FakeStreamConn`, `FakeEarlyListener`, `FakeWebTransportServer`) from function-field callbacks to declarative `resultsQueue` sequences, preventing unbounded allocations, data races, and tight-loop spinning across test suites.
- **deps:** Toolchain bumped to **Go 1.27.0** (released 2026-08-19), mirroring the 1.26.4 bump (#280): the `go` directive in all three modules (root, `magefiles`, `docs/moqt`) moves `1.26.4` → `1.27.0`, and the pinned `actions/setup-go` versions in `go.yml`, `benchmark-label.yml`, `lint.yml`, and `pages.yml` follow, as does the interop-test container's `FROM golang:1.26` base image (bumped to `golang:1.27` — the image's own toolchain would otherwise be older than the module requires, forcing a network toolchain download inside a container built for reproducibility). The golangci-lint `go_version` input moves `^1.26` → `^1.27` — golangci-lint must be built with a toolchain at least as new as the code it analyzes, so leaving it at `^1.26` would fail lint on a `go 1.27.0` module. The documented minimum Go version is refreshed to 1.27 as part of the same bump, fixing drift left by earlier ones: the READMEs (all six languages) and CONTRIBUTING.md still said "Go 1.25.0 or later" (never moved by the 1.26 bump), and the docs install guide said "Go 1.26 or later". No source changes — Go 1.27 is backward-compatible with existing code; `go build`/`go vet` and the full `go test -count=1 ./...` suite pass on go1.27.0 (windows/amd64), and `go mod tidy` reports no drift.
- **moqt:** Applied `go fix` (the toolchain's modernizer suite) across the module, continuing the by-hand modernizer work of #289 now that the module targets Go 1.27. Production changes: `track_writer.go` adopts `errors.AsType` (new in Go 1.27) in place of the declare-`var`-then-`errors.As` two-step at the two `GroupError` sites — the first gomoqt code that genuinely requires a 1.27 toolchain — and `announce.go`/`message_reader.go` replace their hand-rolled allocation-capacity clamps with the generic `min`. Test/benchmark-only changes: `for range n` over integer counters, `wg.Go(func(){...})` for the `Add(1)`/`go`/`defer Done()` pattern, `atomic.Int32` values over `atomic.AddInt32(&x, …)`, `min`/`max` clamps in the fan-out latency collectors, and inlined embedded-`Track` fields in `msf` `TrackClone` literals. The result contains no `omitzero`/JSON-tag changes, so wire formats and marshaling are untouched. All ten touched files are gofmt-clean; `go build`/`go vet` and the full `go test ./...` suite pass on go1.27.0.
- **docs:** Migrated the documentation site from Hugo/Hextra to **Mintlify**. All 27 English pages moved from `docs/moqt/content/en/**/*.md` to `docs/**/*.mdx`, with the Hextra shortcodes converted to Mintlify MDX components: `cards`/`card` → `<Columns>`/`<Card>`, `tabs`/`tab` → `<Tabs>`/`<Tab>`, `details` → `<Accordion>`, `steps` (heading-delimited) → `<Steps>`/`<Step>`, and `> [!NOTE]`/`> [!TIP]` callouts → `<Note>`/`<Tip>`. Section landing pages (`_index.md`) become explicit `overview.mdx` pages, so sidebar order now lives in `docs.json` rather than per-page `weight:` front matter — the duplicate-`weight` ambiguity fixed earlier this cycle is structurally gone. Hugo's directory-relative links (`../errors/#built-in-error-codes`) are rewritten as absolute page paths (`/moq/errors#built-in-error-codes`), and the Hextra home layout (`hextra/hero-*`, `feature-grid`) is replaced by a plain MDX landing page, since Mintlify has no hero shortcode. Verified with `mint broken-links`: 0 parse errors, 0 broken links. The site moves from `https://qumo-dev.github.io/gomoqt/` to `https://gomoqt.mintlify.site/`; the two in-repo references (`.github/ISSUE_TEMPLATE/config.yml`, `moqt/README.md`) follow.
- **CI:** The six `actions/setup-go` pins in `go.yml`, `lint.yml`, `benchmark-label.yml`, and `pages.yml` are replaced by `go-version-file` (`go.mod`; `pages.yml` points at `docs/moqt/go.mod`, the module its Hugo build actually resolves), making the `go` directives the single source of truth for CI toolchain versions. The pins were the drift surface flagged during the #400 review: nothing automated syncs them (`dependabot.yml` covers only `gomod` at `/`), and hand-bumping six sites is exactly the chore that let the documented minimums lag a full minor across the 1.25→1.26 bump. `benchmark-label.yml`'s base-vs-PR comparison stays like-for-like — its `setup-go` runs after the PR-head checkout, so both sides still build under one toolchain. The reviewdog `go_version: ^1.27` input stays explicit: it selects the toolchain golangci-lint itself is built with, a different concern from the module's `go` directive.

### Fixed

- **docs:** Pointed the MoQ Lite specification links in all six language READMEs at **draft-05** (18 links, 3 per file). They still pointed at `draft-lcurley-moq-lite-04.html` after the draft-04 → draft-05 protocol migration, so every README advertised a spec version the code no longer implements. The code, `SPECIFICATION.md`, and the documentation site were already on draft-05; the documentation site's own spec links are versionless datatracker URLs and were unaffected.
- **docs:** Updated organization badge and GoDoc links from `OkutaniDaichi0106/gomoqt` to `qumo-dev/gomoqt`, corrected broken relative links (`quic/`, `webtransport/` → `transport/`, `moqt/internal/`) across all six language READMEs (`README.md`, `README.ja.md`, `README.de.md`, `README.ko.md`, `README.ru.md`, `README.zh-cn.md`), and populated empty `cmd/README.md` and `moq-web/cli/README.md` overviews.
- **msf:** Fixed inner loop bounds tracking (`numSeen`) in `Catalog.Validate` when checking track identity uniqueness in catalogs with $\le 16$ tracks using stack-allocated arrays. Prevents duplicate detection from comparing against unpopulated or zero-initialized elements when prior duplicates are skipped.
- **moqt/internal/webtransportgo:** `Server.Shutdown` called with an already-canceled context nondeterministically returned `nil` instead of the context error: the `select` races `<-ctx.Done()` against a close-completion channel that an idle server satisfies near-instantly, and with both channels ready Go picks randomly. Observed once as the `race` job failure on `main` after #400 merged (`TestServer_Shutdown_WithCancelledContext`: "Expected error with `context canceled` in chain but got nil") — pure scheduling luck, not a Go 1.27 regression; the same code passed the PR-run `race` job 20 minutes earlier. `Shutdown` now returns `ctx.Err()` immediately for an expired context before spawning the close goroutine, making the canceled-context contract deterministic. The two other `<-ctx.Done()` selects in production code were audited and are unaffected (`Server.goAway` selects between two done-channels with no return-value race; the bitrate monitor's ticker loop has no competing completion channel).

### Removed

- **docs:** Removed the Hugo site (`docs/moqt/`, including its own `go.mod` that resolved the Hextra theme module, `hugo.yaml`, custom CSS, layouts, and the `i18n/` files for five languages that had no corresponding `content/` translations) and the `pages.yml` GitHub Pages workflow it fed. Mintlify deploys from the repository through its GitHub App, so no build workflow replaces it. The `**/docs/moqt/public` ignore rule is replaced by `**/.mint/`.
- **repo:** Removed tracked `.jules` bot instruction logs and `.vscode` configuration directories from the repository, adding `.jules` to `.gitignore`.
- **docs:** Audited every page of the Hugo site (`docs/moqt/content/en`) against the actual `moqt`/`msf`/`moq-web` sources and corrected the drift. Code samples that would not compile: `TrackWriter.OpenGroup`/`OpenGroupAt` were missing their `context.Context` first argument; `TrackWriter.Updated()` was still documented after the v0.17.0 rename to `ReadUpdate()`; `consume_track.md` and `relay.md` both called a non-existent `GroupReader.Close()` (the type only has `CancelRead` — a group ends when `ReadFrame` returns `io.EOF`, now stated explicitly); `TrackHandler.ServeTrack` was shown taking `(ctx, tw)` rather than `(*TrackWriter)`, and registered a value where the interface is satisfied by the pointer; `msf/broadcast.md` called `TrackMux.Publish` without its `ctx`; `announce_discover.md` used an unqualified `NewAnnouncement`.
- **docs:** Corrected factually wrong content: the TS install page directed users to `npm install @okutanidaichi/moqt` instead of `@qumo/moq` on JSR (rewritten with per-runtime install tabs and an example that checks `subscribe`'s `[value, error]` tuple); the Go install page listed `quic` and `webtransport` packages that do not exist (the module exposes `transport`, and `msf` was undocumented); `migrate.md` showed an `OnGoaway` field on `moqt.Server`, which only `moqt.Dialer` has; `dialer.md`/`server.md` credited `quic-go/webtransport-go` when the default is the `okdaichi` fork; the MoQ overview cited RFC 9293 (TCP) for WebTransport.
- **docs:** Migrated the Hugo site off the deprecated `tabs` shortcode `items` parameter — 7 tab groups / 24 tabs across `about/index.md`, `install/ts.md`, `moq/dialer.md`, `moq/errors.md`, and `moq/server.md` now use a bare `tabs` shortcode with a `name` attribute on each `tab`, per Hextra's current API, and the build is warning-free. This also fixes a latent rendering bug: the deprecated path splits `items` on `","` **without trimming whitespace**, so every tab after the first rendered with a leading space in its label (`" npm"`, `" Using Custom QUIC"`, `" AnnounceErrorCode"`); per-tab `name` attributes remove it. Verified by extracting all 24 rendered labels from the built HTML (correct text and order, no leading whitespace) and by checking tab-to-panel binding on the 6-tab `errors.md` group, where a misalignment would otherwise be silent. The other deprecated parameter, `defaultIndex` (now `selected` on `tab`), is unused.
- **docs:** Fixed navigation and consistency defects: two cards pointed at `track_group_frame/#produce-a-track`/`#consume-a-track`, anchors that do not exist; three `errors/#built-in-error-codes` links were missing `../` and resolved under the current page; duplicate `weight:` values (probe/migrate, install go/ts) made sidebar order nondeterministic. Documented the previously missing `Server.Counters` field and the full `WebTransportHandler` field table, and normalized `MOQ`/`MoQ-Lite` spellings to `MoQ`/`MoQ Lite` site-wide (preserving `MOQT` and identifiers such as `NextProtoMOQ`). Verified with a clean `hugo` build plus link/anchor checks over the rendered output (0 broken links, 0 broken anchors).

## [v0.17.0] - 2026-08-05

> **Dual release.** `v0.17.0` ships both packages at the same version: the Go module (`moqt`, consumed via `go get github.com/qumo-dev/gomoqt@v0.17.0`) and the TypeScript package (`@qumo/moq` on JSR). Minor-bumped from `v0.16.1`/JSR `0.16.2` (the `0.16.2` interim was a TS-only dependency-bump patch, see the July JSR release) because this release carries a **breaking API change** on both sides: `TrackWriter.Updated()`/`updated()` is replaced by `TrackWriter.ReadUpdate()`/`readUpdate()` (see below).

### Added

- **moqt:** `ReadBytes`/`ReadStringArray` (moqt/internal/message/message_reader.go) now return `ErrMessageTooLarge` instead of panicking when the decoded varint length exceeds `MaxMessageSize` (50MB) — the same cap already enforced by every outer message decoder — instead of the previous `panic` on `> math.MaxInt`, a threshold effectively unreachable on 64-bit platforms since QUIC varints are capped at 62 bits. Fails secure and consistent with the rest of the package's untrusted-input handling. Covered by `TestReadBytes_TooLarge`/`TestReadStringArray_TooLarge`.
- **moqt:** Expanded godoc coverage with illustrative `Example*` functions covering each usage scenario: publishing tracks via `TrackMux` (incl. a fan-out publisher writing live groups), writing groups and frames (`TrackWriter`, `GroupWriter`), subscribing and reading frames (`Session.Subscribe`, `GroupReader.Frames`), accepting announcements (`Session.AcceptAnnounce`, `AnnouncementReader`), fetching a single group (`Session.Fetch`), bitrate probing (`Session.Probe`), direct `Broadcast` registration, and a runnable `Frame` build/reuse example. Method-bound examples render under their respective symbols in pkg.go.dev; network-bound examples compile but do not execute, and `ExampleFrame` is runnable.
- **moqt:** `Server.Counters *ServerCounters` — optional, nil-safe atomic counters (`QUICAccepts`, `AcceptErrors`, `NativeSessions`, `BiStreamAccepts`, `SubscribesReceived`, `SubscribesServed`, `SubscribeErrors`) for diagnosing accept-pipeline bottlenecks in multi-hop relay topologies. Auto-allocated by `Server.init()` if unset; a caller-supplied `*ServerCounters` is preserved. Added while investigating a P≥3-edge relay fan-out failure report — the investigation itself found no reproduction in gomoqt (see the new `moqt/relay_multi_hop_test.go` regression tests below, all passing across 2–4 edges, disconnect/reconnect, and delayed-connection-timing scenarios), so the counters ship as a standing diagnostic for future reports rather than a fix for a located bug.
- **moqt:** `relay_multi_hop_test.go` — regression tests for hub→N-edge relay fan-out using the lazy (on-demand-subscribe) `TrackMux.Announce` handler pattern a production relay uses: `TestRelay_LazyHandlerFanOut` (2–4 edges, 5 subscribers each), `TestRelay_SubscriberDisconnectReconnect` (a wave of subscribers disconnecting doesn't break a later edge's fresh wave), `TestRelay_DelayedEdgeConnections` (edges joining the hub 2s apart). Replaces ad hoc hypothesis-elimination scratch tests from the P≥3 investigation with a shared `newRelayFixture` helper and deduplicated setup.

### Changed

- **msf:** `Broadcast.staleTrackNamesLocked`/`validateCatalogForBroadcast` (called from `SetCatalog`/`RegisterTrack`) now use a stack-allocated array + O(N²) comparison instead of a `map` for catalogs with ≤16 tracks, falling back to the existing map-based path above that threshold. Both functions are pure membership-check loops with no removal/reindex step, so the win holds cleanly (unlike three sibling PRs auditing the same "small-N map→array" idiom on `RemoveTrack`-shaped code, which all regressed — see the closed #351/#348/#347). Measured (`benchstat`, n=10, N∈{5,10,16}): `SetCatalog` (all-names-changed case) **−20.6% to −30.7%** (p=0.000); `RegisterTrack` **−2.9% to −10.1%** (p<0.05). N>16 (fallback path, byte-identical code) is correctly flat, confirming no regression at larger catalog sizes.
- **msf:** `Catalog.Validate`'s duplicate-track-identity check now uses the same ≤16-element stack-array fast path (same shape as the `Broadcast` change above), falling back to the map above that threshold. Same favorable structural shape: a pure membership-check loop, no removal/reindex step. Profiling showed the check is 78.4% of `Validate`'s total cost at N=16, of which ~23% is map-hashing overhead. Measured (`benchstat`, n=10, N∈{2,5,10,16,17,32,100,1000}): fast path **−43% to −51%** `sec/op` (p=0.000), with allocations eliminated entirely at N=10/16; geomean **−32.1%**. The N>16 fallback also improved (**−9.9% to −15.3%**, p=0.000) from an incidental second change riding in the same diff — indexed slice access (`c.Tracks[i]`) instead of `for i, track := range c.Tracks`, avoiding a per-iteration copy of the (multi-field, pointer-bearing) `Track` struct; `Track.ID()` only reads the receiver, so this is behaviorally identical. New `msf/catalog_validate_sweep_benchmark_test.go` added as a permanent regression guard for the N=16 threshold.
- **moqt:** `Server.ServeQUICListener`'s shutdown watcher goroutine no longer polls `shuttingDown()` every 100ms via `time.Sleep`; it now blocks on a `select` over a new `shutdownCtx` (canceled by `Close`/`Shutdown`) or the listener's own accept-loop context. Removes a busy-wait and cuts shutdown latency from up to 100ms to near-immediate. Also fixes a latent bug: `Server.Shutdown` didn't call `s.init()`, so calling `Shutdown` on a `Server` that never accepted a connection (`ListenAndServe`/`ServeQUICListener` never ran) would operate on a nil `connManager` and zero-value `listeners` map; `Shutdown` now initializes first, matching `Close`.
- **moqt:** `BroadcastPath.GetSuffix` slices the string directly instead of `strings.TrimPrefix`, and `Extension` uses `strings.LastIndexByte` instead of `strings.LastIndex` for the single-byte `.` search. Both are safe (`GetSuffix` is only reached after `HasPrefix`'s length guard) and functionally identical; single-digit-nanosecond effect on this control-plane routing path.
- **moqt:** `message.WriteString` now appends the string's bytes directly (`append(dest, s...)`) instead of delegating to `WriteBytes(dest, []byte(s))`, avoiding an intermediate `[]byte` conversion. Measured on `BenchmarkWriteString`/`BenchmarkWriteStringArray`: **~20% and ~11% faster respectively** (0 allocs/op unchanged both ways, confirmed locally with `-benchtime=1s -count=5`).
- **deps:** Rebased the `okdaichi/webtransport-go` fork onto upstream **v0.12.0** and bumped gomoqt to **`v0.12.0-okdaichi.2`**. This is the follow-up to the v0.11.0-okdaichi.2 quic-go-0.61 bump: the fork now tracks upstream v0.12.0, which adds WebTransport flow control (`Config`), the `Transport`/`ClientConn` session-pooling client model, the `send_stream.go`/`receive_stream.go` split, 6-arg `newSession`, and `StreamID()` exposure — while preserving okdaichi's custom `Upgrader` architecture (the fork's `Upgrader`/`HandshakeError`/`serverConnContext` handoff, restored `Session.ConnectionStats()`, and a `Dialer` compat shim over `Transport`). The fork's master was reset to a clean v0.12.0-based tree (it had been an orphan snapshot with no upstream ancestry) and tagged `v0.12.0-okdaichi.2`. quic-go remains v0.61.0, x/crypto v0.54.0. No gomoqt source change — the fork's API surface is preserved, so `moqt/internal/webtransportgo/` compiles unchanged. `go build`/`go vet`/`go test ./...` green.

- **deps:** Bumped `github.com/quic-go/quic-go` v0.60.0 → **v0.61.0** and `golang.org/x/crypto` v0.51.0 → **v0.54.0** (the version `quic-go` v0.61.0 requires; supersedes Dependabot #327's 0.52 target). Transitive bumps from `go mod tidy`: `x/net` → v0.56.0, `x/sys` → v0.47.0, `x/text` → v0.40.0. This required republishing the `okdaichi/webtransport-go` fork as **v0.11.0-okdaichi.2**: quic-go v0.61.0 removed `http3.ParseCapsule` in favor of the stateful `http3.CapsuleParser`/`CapsuleReader` API, so the fork's `parseNextCapsule` was adapted to match upstream `quic-go/webtransport-go` (no API change visible to gomoqt). Dependabot #375 is superseded — it failed CI because the fork pinned quic-go v0.60.0. `go build`/`go vet`/`go test ./...` green; gomoqt's own quic-go usage (`http3.Server`, a `StreamID` alias) is 0.61-compatible with no source changes.

- **moqt:** The per-session bitrate monitor is now started **lazily** — only the first time a peer opens a probe stream — instead of eagerly on every `newSession`. Sessions that are never probed (the common subscriber case in high-fan-out relaying) no longer run the `detectBitrateChanges` goroutine at all, saving one goroutine per such session; the target is sustaining a large number of concurrent subscriber sessions on a single node. `Stats().EstimatedBitrate` is preserved for non-probed sessions by sampling `ConnectionStats` on demand in `getEstimatedBitrate` (each `Stats()` call measures over the window since the previous call), so the observable API is unchanged. Measured on `BenchmarkSession_ContextCancellation` (create-then-close one session, isolating per-session cost): **allocs/op −16% (31 → 26, p=0.000) and B/op −9% (p=0.000)** — the removed goroutine's stack, ticker, and closure setup. Reader-scaling benchmarks (`BenchmarkSession_MemoryAllocation`) are flat, as expected. Internals: `bitrateTracker` gained a constructor (`newBitrateTracker`) and now owns all of its own locking (`next`, `record`, `getEstimatedBitrate` each manage `mu` internally; no caller touches the tracker's mutex); the `sync.Mutex` — not atomics — is required because the measurement is a multi-field read-modify-write (byte-delta baseline plus throttle bookkeeping).
- **moqt:** **Breaking:** SUBSCRIBE_UPDATE handling is now caller-driven. `TrackWriter.Updated() <-chan struct{}` is replaced by `TrackWriter.ReadUpdate() (*SubscribeConfig, error)`, which **blocks** until the subscriber sends the next SUBSCRIBE_UPDATE, applies it as the track's current config, and returns it (erroring once the subscribe stream ends). A publisher that follows updates calls it in a loop from its own goroutine (`for { cfg, err := tw.ReadUpdate(); if err != nil { break }; … }`); a publisher that ignores updates simply never calls it. **Semantic change beyond the goroutine:** `TrackConfig()` is no longer self-updating — it now advances only when `ReadUpdate` applies an update, so a publisher that polls `TrackConfig()` for the subscriber's current priority/latency must run a `ReadUpdate` loop to keep it fresh (previously the background reader did this implicitly). Concurrent `ReadUpdate` callers are serialized so their stream reads cannot interleave, but each gets a distinct update in unspecified order — prefer a single caller. Previously `newReceiveSubscribeStream` **eagerly started one background goroutine per inbound subscription** to read updates into the `Updated()` channel — so a relay fanning out to N subscribers ran N goroutines parked in `Decode`, reading SUBSCRIBE_UPDATEs the relay never consumed (that goroutine also outlived a graceful `close()`, a latent leak the channel hid). Now the subscribe stream is read only on demand, so **an inbound subscription spawns zero goroutines** — verified: 100 subscriptions add 100 goroutines on the old code, 0 on the new. `BenchmarkSession_TrackWriterOperations` (constructs one subscription per iteration, reads no updates): **allocs/op −25% (12 → 9, p=0.000), B/op −23%, sec/op −61%** — the removed goroutine's stack, closure, and `updatedCh` channel, plus the spawn/schedule cost. This also removes `updatedCh`, the `sync.Once`, and the channel-close handling in both close paths, leaving `receiveSubscribeStream` a plain mutex-guarded config holder (net −404 test/impl lines). No internal caller used `Updated()`; the qumo relay uses neither `Updated()` nor `TrackConfig()`.
- **moq-web:** **Breaking (TS parity):** the same change on the TypeScript side. `TrackWriter.updated(): Promise<void>` is replaced by `TrackWriter.readUpdate(): Promise<[TrackConfig, undefined] | [undefined, Error]>`, which awaits the next SUBSCRIBE_UPDATE, applies it as the current config (observable via `config`), and returns it. `ReceiveSubscribeStream` no longer starts the eager `#handleUpdates` read-loop in its constructor (nor the `Cond`/wait machinery it drove) — an inbound subscription now reads its update stream only on demand, so a never-drained subscription holds no pending stream read. As on the Go side, `config` advances only while a `readUpdate` loop runs, and concurrent `readUpdate` callers are serialized (a `Mutex`) but should prefer a single caller. Wire format and all other behavior unchanged.

## [v0.16.1] - 2026-07-01

> **Dual release.** `v0.16.1` ships both packages at the same version: the Go module (`moqt`, consumed via `go get github.com/qumo-dev/gomoqt@v0.16.1`) and the TypeScript package (`@qumo/moq` on JSR). The `moq-web` bullets below were published via the JSR release; the `moqt` and `deps` bullets ship via this Go tag — notably the `webtransport-go` → `v0.11.0-okdaichi.1` bump (which brings upstream #267, the transport-layer fix for the qumo #205 close-cancellation stall) and the accumulated `moqt` benchmark / dead-code / security work.

### Added

- **moqt:** New benchmark coverage for previously-unbenched routing/path primitives: `BenchmarkPrefixSegments` (the `prefixSegments` sibling of `pathSegments` — rewritten in #253 but, unlike `pathSegments`, had no dedicated benchmark), `BenchmarkBroadcastPath_HasPrefix/GetSuffix/Extension/Equal`, and `BenchmarkVarintLen/StringLen/BytesLen/StringArrayLen` (the message pre-sizing helpers called by every Encode). All report 0 allocs/op except `prefixSegments`, which allocates one segment slice scaling with depth.
- **moqt:** New benchmark coverage for the SUBSCRIBE control plane and connection lifecycle: `BenchmarkConnManager_AddRemove`/`_Snapshot` (the conn-manager snapshot that scales with connection count on every `Server.Close`/`Shutdown`), and `BenchmarkReceiveSubscribeStream_WriteInfo`/`WriteDrop`, `BenchmarkSendSubscribeStream_UpdateSubscribe`, and `BenchmarkReadSubscribeResponse` (the subscribe-stream glue around message Encode/Decode). These surface per-call allocations the message-level benchmarks do not — the `[]byte{byte(msgType)}` type-prefix writes and the `make([]byte, 1)` response head.
- **moqt:** New system-level fan-out benchmark PAIR isolating the two scaling axes of relay fan-out (both real-QUIC integration benches: loopback, `-short`-gated, measured in the `benchmark-integration` job). `BenchmarkFanOut_ViewerConnections` (1 track → N INDEPENDENT viewer QUIC connections — the broadcast/live model; `subs-{1,4,16,64,256}`) plus `BenchmarkFanOut_ViewerConnectionsLatency` (its latency lens: per-viewer one-way publish→deliver p50/p95/p99/max + fairness spread; gated publisher + monotonic `time.Since` stamp), and `BenchmarkFanOut_TracksPerConnection` (1 connection → N DISTINCT tracks — the contrast axis that isolates per-track from per-connection cost; `tracks-{1,4,16}`, publishers gated so all subscribes complete before blasting — ungated, already-blasting publishers starved later subscribe handshakes). They fill the gap no existing harness covers (steady-state, long-lived fan-out; `BenchmarkBroadcastServer_HighLoad` reconnects every client every iteration and measures connection churn, not fan-out). Comparing ViewerConnections vs TracksPerConnection at the same N answers whether the fan-out ceiling is per-connection or per-track. Both throughput benchmarks also emit advisory cross-reader fairness metrics (per-reader min/median/mean/p95/p99/max throughput, Jain's fairness index, starved-reader count) to begin characterizing fairness within a shared congestion-control domain — the data a future relay aggregate-vs-shard decision would need.
- **moq-web:** `message_benchmark.ts`, a `Deno.bench` suite for the message codec hot path — varint encode/decode (`writeVarint`/`readVarint`/`parseVarint` across all four widths), length-prefixed string/string-array encode, and `GroupMessage`/`SubscribeMessage` `encode`/`decode` round trips. Uses minimal in-memory `Reader`/`Writer` to isolate codec CPU from stream and async overhead. Establishes a baseline before optimizing the TS serialization layer.
- **moq-web:** `deno task bench` and a `bench` config block (`include: src/**/*_benchmark.ts`) so the benchmark suite is discoverable and runnable as a unit.
- **moq-web:** `group_stream_writeframe_benchmark.ts`, a frame-size sweep documenting why `GroupWriter.writeFrame` keeps its two-write shape (varint length prefix, then the payload zero-copy) rather than combining into one `[varint ++ payload]` write. Against a mock that copies each chunk (modelling WebTransport's native QUIC send-buffer copy), combining is 1.4× slower at 4 KB, 14.6× at 64 KB, and 8× at 256 KB (it makes JS copy the payload that the transport copies anyway, plus a per-frame large allocation → GC tails); it only "wins" ~10% at 256 B. The frame data plane is transport-bound, not CPU-bound — a guard against a tempting regression.
- **CI:** `moq-web-benchmark.yml`, a label-gated (`ts-performance-check`) workflow that runs the moq-web `deno bench` suite for both the PR head and its base SHA in the same job and posts a markdown sec/op comparison as a PR comment (mirrors the Go `performance-check` flow). Only runs when `moq-web/**` changed. Backed by `.github/scripts/deno-bench-report.ts`, which compares two `deno bench --json` runs and flags directional changes past a ±10% band.
- **moq-web:** `Session.closed`, a `Promise<MOQCloseInfo>` that resolves with a MOQ-level close descriptor (`{ code: SessionErrorCode, reason: string }`) when the session terminates — via `close()`, `closeWithError()`, a peer-initiated close, or the transport dropping. The new `MOQCloseInfo` type is MOQ-owned; the underlying transport's raw close object/reason is intentionally not exposed. It never rejects, and mirrors Go's `Session.Context().Done()`, giving consumers a single primitive to await for reconnect/cleanup (previously the only public lifecycle signal was `ready`).

### Changed

- **deps:** `webtransport-go` bumped from `v0.10.2-okdaichi.1` to `v0.11.0-okdaichi.1` (the fork release rebased onto current upstream `master`), pulling quic-go to `v0.60.0`. Notably brings upstream **#267** (fix: `ReceiveStream.Read` / `SendStream.Write` could freeze when the session was concurrently closed on the local and remote side — the transport-layer root cause of qumo #205's `handleSessionGoneError` stall; the blamed code path no longer exists in v0.11.0) and **#297** (`Session.Open{Uni}StreamSync` now honors context cancellation). The fork's `Upgrader` is also restructured (documented context handoff, `HandshakeError` typed error, `Server` no longer carries upgrade config), but gomoqt's wrapper already used the `Upgrader` API, so no source changes were needed. No gomoqt-side teardown/cancellation changes are included in this bump; #205 is expected to be covered by #267 and will be revisited if a reproducible case appears.
- **moqt:** `BenchmarkTrackMux_MemoryUsage` no longer emits a custom `allocs/op` metric computed from a `runtime.MemStats` TotalAlloc diff — it collided with `-benchmem`'s real `allocs/op` under the same label and was dominated by `fmt.Sprintf` allocations inside the timed loop. Paths are now pre-generated outside the loop; `b.ReportAllocs` provides the single, accurate allocs/op and B/op.
- **moqt:** `BenchmarkSession_ContextCancellation` removed the `time.Sleep(time.Millisecond)` inside its `b.N` loop — it dominated ns/op (wall-clock jitter, not the close path). `Session.CloseWithError` already drains stream-handling goroutines via `wg.Wait()`, so the sleep was redundant.
- **moqt/internal/message:** `BenchmarkWriteMessageLength` reuses one destination buffer across iterations instead of `make([]byte, 0, n)` per iteration, so the reported allocs/op reflects `WriteMessageLength`'s true cost (0) rather than the harness slice. Uses a constant-capacity destination (matching `BenchmarkWriteVarint`) to avoid an exact-cap escape-analysis artifact on the 1-byte case.
- **moq-web:** Repaired the stale `stream_memory_benchmark.ts` so it type-checks under the new `bench` task — the `ReceiveStream`/`SendStream` constructors no longer accept `streamId`. No behavior change.
- **moq-web/internal/message:** Message `encode` now serializes the whole body into a single buffer (new sync `MessageEncoder`) and issues **one** `Writer.write`, instead of one allocation + one awaited write per field. Measured via `message_benchmark.ts`: `GroupMessage.encode` −63%, `SubscribeMessage.encode` −74% (the encode path was ~2× its `decode`; it is now faster). `MessageEncoder` also UTF-8-encodes strings exactly once for correct sizing, where the removed `len`/`stringLen` pre-sizing counted UTF-16 units. Wire format is unchanged — the same varint/string primitives in the same field order, verified by the decode round-trip tests. `encode` keeps its `Error | undefined` signature and still returns a failed `Writer.write` as an error; an invalid field value (e.g. a negative varint) now throws instead of returning an error — a fail-fast programmer-error path no caller relied on. The per-field write-error unit tests were consolidated to the single combined write. The standalone `writeVarint`/`writeString` helpers are unchanged (still used for stream-type prefixes).
- **moq-web/internal/message:** `parseString`/`readString` now decode via a shared module-level `TextDecoder` instead of allocating a fresh one per string field, mirroring the existing shared `utf8Encoder`. Measured via `message_benchmark.ts` (5 runs/side, `git stash` toggle): `SubscribeMessage.decode` −13.3% (2478ns → 2148ns mean, complete separation across runs); the no-string `GroupMessage.decode` control stayed flat, isolating the effect to string decoding. `TextDecoder.decode()` without `{ stream: true }` is stateless per call, so sharing is safe. Wire format and behavior unchanged.
- **moq-web/internal/message:** Message `decode` now walks the message body with a new sync `MessageDecoder` cursor that owns the current offset (`d.varint()`, `d.string()`, `d.uint8()`, `d.stringArray()`, plus `bytes(n)`/`remaining()`/`eof()`), replacing the per-field IIFE offset-threading (`[this.x, offset] = (() => { ... })()`). This is a readability/symmetry refactor, not a perf change: the async boundary (read length prefix, read body into one buffer) and the low-level pure `parse*` helpers are unchanged, so encode and decode are now visually symmetric (`e.varint(this.x)` ↔ `this.x = d.varint()`). Wire format is unchanged (decode round-trips pass).
- **moq-web:** `GroupReader.readFrame` reads a frame straight into the destination `Frame`'s buffer when the sink is a `BytesBuffer` (the `frames()` loop's case), via a new `BytesBuffer.reserve(len)`. Previously it allocated a fresh `Uint8Array(len)` per frame, read into it, then `sink.write()` copied it again into the Frame — a per-frame temp allocation plus a redundant full-payload copy. Measured (`group_stream_readframe_benchmark.ts`, mock reader that copies into the target): **2.2× faster at 256 B, 4.1× at 4 KB, 18× at 64 KB, 11.5× at 256 KB**, and the per-frame temp allocation's GC tails (210–875 µs p99) are gone. Non-`BytesBuffer` sinks (`ByteSinkFunc`, custom `ByteSink`) keep the existing copy path. (Unlike the send side — see `group_stream_writeframe_benchmark.ts` — this copy was pure JS waste with no transport counterpart, so it is genuinely removable.)
- **CI:** `go-required-stub.yml`, a companion to `go.yml` that reports the required `build`/`race` status checks as passing on PRs that touch no Go files. `go.yml` is path-filtered to Go sources, so a TS-/docs-only PR never triggered it and stayed permanently blocked on those required checks (GitHub does not auto-pass a path-skipped required check). The stub always runs but detects Go changes and skips its `build`/`race` jobs when any Go source changed, so Go (and mixed) PRs are still gated by `go.yml`'s real jobs and the stub never double-reports.

### Removed

- **moqt:** Removed the empty `group_manager.go` — a dead leftover from the refactor that renamed `groupManager` to `groupReaderManager`/`groupWriterManager` (eb00586). It declared nothing; the types live in `group_reader.go`/`group_writer.go`.

### Fixed

- **Security (moq-web):** `GroupReader.readFrame` now rejects a frame whose varint length prefix exceeds `MAX_FRAME_SIZE` (50 MB) before allocating, closing an out-of-memory denial-of-service vector — the buffer was sized straight from an untrusted peer's length, so a single packet could request a multi-gigabyte allocation. Mirrors the Go implementation's `message.MaxMessageSize` guard (`moqt/frame.go`).

## [v0.16.0] - 2026-06-26

### Added

- **moq-web:** `TrackWriter.openGroup`/`openGroupAt` and `StreamConn.openStream`/`openUniStream` now accept an optional `AbortSignal` to cancel or time out stream creation, mirroring Go's `OpenGroup(ctx)` → `openUniStreamFunc(ctx)`. The signal is composed internally with `Promise.race` (golikejs `watchSignal`) against the track context; an aborted open never leaves an orphaned stream. Also fixes a leak where a failed group-header write left the allocated stream half-open (Go always `CancelWrite`s).
- **moqt:** `BenchmarkEgress_Saturating`, a saturating real-QUIC egress benchmark that drives `GroupWriter.WriteFrame` end-to-end (encode → QUIC stream → UDP). Run in the `benchmark-integration` job, not on PRs.

### Changed

- **moqt:** `Frame.decode()` now uses exponential capacity growth (`newCap := max(required, 2*cap(slice))`) instead of exactly-sized allocations, significantly reducing GC pressure and maintaining proper struct buffer invariants.
- **moqt/internal/message:** The `*_Encode` benchmarks now write to `io.Discard` instead of a `bytes.Buffer`. The Buffer's internal growth on `Write` was counted by `-benchmem`, inflating the reported Encode cost to ~3 allocs/op when Encode's own allocation is only 1 scratch buffer (~8–96 B by message size). No production behavior change; this corrects the measurement. (A production memprofile of the broadcast path confirms `message.Encode` is not an allocation hot spot — `(*Frame).decode`, QUIC stream setup, and `slog` dominate.)
- **moqt/internal/message:** `ReadMessageLength` now fast-paths `io.ByteReader` (bytes.Reader, bufio.Reader, QUIC streams), eliminating a per-call heap allocation (1 → 0) and ~65% faster varint-length decoding. Behavior is unchanged; non-ByteReader callers use the previous allocating path.
- **Dependencies:** Updated `quic-go` to v0.60.0.
- **moqt:** **Breaking:** `TrackWriter.OpenGroup` and `OpenGroupAt` now take a `context.Context` as their first argument. Update call sites: `tw.OpenGroup()` → `tw.OpenGroup(ctx)`.

### Deprecated

- **transport:** `StreamConn.OpenStream` and `OpenUniStream`; use `OpenStreamSync` / `OpenUniStreamSync`, which backpressure on the peer's stream-limit flow control instead of returning a stream-limit error. Slated for removal in a future release.

### Removed

- **moqt:** Removed the unused `Parameters` type and its `ParametersLen` / `WriteParameters` helpers from the internal `message` package; they had no production callers.

### Fixed

- **moqt:** Outgoing streams now backpressure on the peer's stream limit instead of aborting. Group streams open via `OpenUniStreamSync` (`OpenGroup`/`OpenGroupAt`) and control streams (`Subscribe`, `Fetch`, `AcceptAnnounce`, `Probe`, `Server.goAway`) via `OpenStreamSync` — both are now declared on `StreamConn`. Previously a stream-limit error could abort the publisher or stall the connection.
- **Security (moqt/internal/message, moqt/frame.go):** Fixed an Out-of-Memory (OOM) Denial-of-Service vulnerability. Message and frame `Decode` allocated byte slices directly from an untrusted QUIC varint length prefix (`make([]byte, size)`), so a peer could trigger a multi-GB allocation with a single packet and crash the process. Decoding now rejects lengths exceeding `MaxMessageSize` (50 MB) with `ErrMessageTooLarge` before allocating.
- **moqt:** `Server` now wires a `WebTransportHandler` (built from the Server's `Handler` / `TrackMux` / `Config`) as the default WebTransport handler. Previously `Server.init()` passed a nil HTTP handler, so every WebTransport request fell through to `http.DefaultServeMux` (no MOQ route) and 404'd — the Server's default WebTransport path was non-functional, and `BenchmarkBroadcastServer_HighLoad` silently reported 0 frames/op.
- **moqt:** `Server.Close()` no longer hangs when connections are active. Previously the "terminate sessions" loop had an empty body (active connections were never closed) and sessions were removed from the connection manager only on an explicit, successful `CloseWithError` — so peer-/force-closed sessions leaked and `Server.Close()`/`Shutdown()` blocked forever on `<-connManager.Done()`. `Server.Close()` now closes active connections, the serving paths (`WebTransportHandler.ServeHTTP`, `handleNativeQUIC`) clean up the session when the Handler returns, and `Session.CloseWithError` always removes the connection from the manager.

## [v0.15.0] - 2026-04-26

### Added

- **moqt:** `Session.Stats()` returns `SessionStats` with estimated bitrate, transport RTT, bytes sent, and bytes received.
- **moqt/moq-web:** Added comprehensive concurrent access tests for probe methods.

### Changed

- **moqt/moq-web:** Refactored `bitrateTracker` to be an active monitor, encapsulating its own monitoring loop and sampling logic.
- **moqt/moq-web:** Moved communication channels (`probeResponse` and `probeTargets`) back to the `Session` class, separating measurement from notification.
- **moqt/moq-web:** Implemented robust "latest-value" semantics (buffer size of 1) for all probe notifications.
- **moq-web:** Upgraded to `@okdaichi/golikejs@0.9.0` and integrated the native `Channel<T>` class for simplified asynchronous iteration.
- **moq-web:** Optimized `probe()` and `probeTargets()` to return native iterators directly.

### Fixed

- **moqt/moq-web:** Fixed a delta detection bug where raw measurements were incorrectly compared against themselves instead of the last sent baseline.
- **moqt:** Resolved a deadlock in tests by correctly linking mock stream contexts to the session lifecycle.
- **moq-web:** Fixed an initialization race condition in TypeScript where initial probe messages were sometimes omitted.
- **moqt:** Corrected visibility of internal components by unexporting `bitrateTracker` and its methods.

## [v0.14.0] - 2026-04-23

### Added

- **moqt:** `Session.ProbeTargets() <-chan ProbeResult` — publisher-side channel for the latest subscriber target bitrate (buffered 1, latest-value semantics).
- **moq-web:** `Session.probe()` support with `ProbeResult` handling for bitrate measurement.

### Changed

- Repository owner changed from `okdaichi` to `qumo-dev`.
- **moqt:** `Session.Probe()` reuses the same stream on repeated calls; the channel is closed when the stream or session ends.
- **moqt:** `ProbeResult.RTT` removed; RTT is available via the underlying transport API.
- **moqt:** Publisher now enforces a single active incoming probe stream; a new stream cancels the previous one.

### Fixed

- **moqt:** Fixed probe stream cleanup on session or stream close.

## [v0.13.4] - 2026-04-20

### Fixed

- **moqt:** Republished as `v0.13.4` to ensure Go module consumers can resolve the correct immutable version after the `v0.13.3` tag was moved.

## [v0.13.3] - 2026-04-20

### Changed

- **moqt:** Removed the unused `path` argument from `Dialer.DialQUIC()`. The native QUIC dialer now accepts only `addr` and `mux`.

## [v0.13.2] - 2026-04-19

### Added

- **moqt:** `NewWebTransportServer(handler http.Handler)` factory function for creating a `WebTransportServer` with a custom `http.Handler`.

### Fixed

- **moqt:** Fixed `NewHopID()` to always generate identifiers within the 62-bit varint range.

## [v0.13.1] - 2026-04-17

### Fixed

- **moqt:** Injected the WebTransport subprotocol externally and updated draft-04 references in WebTransport dialing.

## [v0.13.0] - 2026-04-16

### Added

- **moqt:** Graceful session migration per draft-04. `Server.NextSessionURI` specifies the redirect URI sent during `Shutdown()`. `Dialer.OnGoaway` delivers the received redirect URI to the client.
- **moqt:** `NewHopID()` for generating cryptographically random non-zero hop identifiers for relay nodes.
- **moqt:** `ProbeResult` struct now includes both `Bitrate` and `RTT` fields.

### Changed

- **moqt:** Upgraded protocol version from `moq-lite-03` to `moq-lite-04` (ALPN `moq-lite-04`).
- **moqt:** `NewTrackMux(id uint64)` now requires a hop ID. Pass `0` for edge nodes; relay nodes should use `NewHopID()`.
- **moqt:** `Session.Probe()` returns `(*ProbeResult, error)` instead of `(uint64, error)`.
- **moqt:** `Announcement.HopIDs() []uint64` replaces `Announcement.Hops() int` — returns an explicit hop ID list per draft-04.
- **moqt:** `AnnouncementWriter` supports `ExcludeHop` filtering and appends the local hop ID when forwarding announcements.

### Removed

- **moqt:** `AnnouncePleaseMessage` superseded by `AnnounceInterestMessage`.

## [v0.12.2] - 2026-04-16

### Added

- **moq-web:** `connect(url, init?)` as the primary API for opening MOQ sessions, following the browser `fetch(url, init?)` pattern.
- **moq-web:** `ConnectInit` interface replacing the positional `mux` argument, with fields: `mux?`, `transportOptions?`, `onGoaway?`, `transportFactory?`.
- **moq-web:** GOAWAY verification step to the TypeScript interop client.

### Changed

- **moq-web:** `Client` class is now `@deprecated`; use `connect()` instead. Kept as a back-compat shim.
- **moq-web:** `ConnectOptions` and `MOQOptions` are now `@deprecated` aliases for `ConnectInit`.
- **moq-web:** `TransportFactory` now returns `WebTransport` (the browser interface); automatically wrapped in `WebTransportSession` inside `connect()`.

## [v0.12.1] - 2026-04-14

### Added

- **docs:** New MSF documentation covering Catalog, Catalog Delta, Timeline, and Broadcast.
- **docs:** New pages for Dialer, Fetch, and Probe.
- **moq-web:** Comprehensive JSDoc documentation for all exported symbols, following JSR conventions.

### Changed

- **docs:** Restructured and updated existing documentation pages to reflect the current API.
- **README:** Added MSF package references to all language translations; removed outdated QUIC wrapper and WebTransport server references.

### Removed

- **docs:** Removed Hang protocol documentation and legacy `client.md` (replaced by `dialer.md`).

## [v0.12.0] - 2026-04-14

### Added

- **moqt:** `ProbeErrorCodeNotSupported` returned when the underlying connection does not support `ConnectionStats()`, allowing clients to distinguish capability absence from implementation errors.
- **moqt:** WebTransport sessions now support `ConnectionStats()`, enabling bitrate measurement for Probe streams over WebTransport.
- **transport:** Shared transport abstraction package with core connection/listener/config/error interfaces.
- **moqt:** Protocol constants `NextProtoMOQ` and `NextProtoH3` for ALPN-based negotiation.
- **moqt:** Top-level transport type aliases (e.g. `moqt.StreamConn`, `moqt.QUICListener`) to reduce `transport.` prefix leakage.
- **moqt:** `NativeQUICHandler` for native MOQ-over-QUIC session handling.

### Changed

- **moqt:** Native QUIC dialer now defaults `TLSConfig.NextProtos` to `moq-lite-03` if unset.
- **Dependencies:** Switched to `github.com/okdaichi/webtransport-go v0.10.2-okdaichi.1`.

### Fixed

- **moqt:** Fixed missing message-type prefix bytes for `SubscribeOk` and `SubscribeDrop` that caused type mismatches when a TypeScript client decoded subscribe responses.
- **moqt:** Fixed premature `CancelRead()` on group streams passed to a `TrackReader`.
- **moqt:** `WebTransportHandler.ServeHTTP` no longer panics when used standalone without `Server`.
- **moqt:** Fixed `Server.ListenAndServe()` and `Server.ListenAndServeTLS()` to correctly use a custom `Server.ListenFunc`.
- **cmd/interop:** Interop server now waits for the client to close the session before tearing down the connection.

### Removed

- **moqt:** Removed legacy `Version` API in favor of ALPN/subprotocol-based negotiation.
- **moqt:** Removed obsolete `Extension` API.
- **moq-web:** Removed obsolete version and extensions negotiation surfaces.

## [v0.11.0] - 2026-03-12

### Changed

- **moq-web/msf:** Adopted `zod` for JSON boundary validation in catalog, catalog delta, and timeline parsing.

## [v0.10.8] - 2026-03-12

### Changed

- **moq-web:** Reorganized MSF code into `src/msf/` with a generic `Broadcast` class and MSF-aware broadcast implementation.
- **moq-web:** Exposed `NotFoundTrackHandler` and added `NotFound` helper for API parity with Go.

## [v0.10.7] - 2026-02-27

### Added

- Non-root `appuser` and workspace ownership in Dockerfile.

### Changed

- Updated README files across all language translations.

## [v0.10.5] - 2026-02-20

### Added

- Allow overriding the interop server address via the `INTEROP_ADDR` environment variable.
- Magefile for build automation and environment setup.

## [v0.10.4] - 2026-02-20

### Fixed

- **moqt:** Enabled `EnableDatagrams` and `EnableStreamResetPartialDelivery` by default in `ListenAndServe()` / `ListenAndServeTLS()` so WebTransport connections work without manual configuration.
- **moqt:** Fixed server shutdown hang caused by a `WaitGroup` leak in `Close()` / `Shutdown()`.
- **webtransport:** Initialized HTTP/3 server pointer in `NewServer()` to avoid a nil-pointer panic with `webtransport-go v0.10.0`.

## [v0.10.2] - 2026-02-10

### Added

- **moq-web:** Validation for maximum varint size in `writeVarint` — returns `RangeError` for `Infinity` or values exceeding `MAX_VARINT8`.

### Changed

- **Dependencies:** Updated `quic-go` to v0.59.0 and `webtransport-go` to v0.10.0.

## [v0.10.1] - 2026-01-04

### Fixed

- **moq-web:** Fixed QUIC varint encoding/decoding for values exceeding 32 bits — JavaScript bitwise operations are limited to 32 bits, causing incorrect encoding of 8-byte varints.

### Changed

- **moq-web:** `GroupWriter.writeFrame()` now accepts `ByteSource | Uint8Array`; `GroupReader.readFrame()` now accepts `ByteSink | ByteSinkFunc`.

## [v0.10.0] - 2026-01-04

### Changed

- **moq-web:** Frame API redesigned with `ByteSource`/`ByteSink` pattern — replaced `bytes` property access with `ByteSource.copyTo()` for safer data handling.

### Fixed

- **moq-web:** Fixed buffer overflow in `Frame.copyTo()` caused by a mismatched internal buffer size.

## [v0.9.0] - 2025-12-24

### Added

- **moqt:** `TrackWriter.OpenGroupAt(seq GroupSequence)` to open a group with an explicit sequence number; the internal counter advances to at least `seq+1` to prevent collisions.

### Changed

- **moqt:** `OpenGroup()` now returns sequences starting from `0`.
- **moqt:** `GroupSequence.Next()` wraps from `MaxGroupSequence` to `1` (avoids returning unspecified `0`).

## [v0.8.0] - 2025-12-16

### Changed

- **moqt:** Improved message encoding/decoding performance by switching to direct buffer allocation.

## [v0.7.0] - 2025-12-16

### Changed

- **Protocol:** Message length encoding changed from uint16 big-endian to QUIC variable-length integer (varint), aligning with the QUIC spec and reducing overhead for small messages. **Breaking change** — all endpoints must be updated simultaneously.

### Removed

- **moqt:** Removed `bitrate` package (`ShiftDetector`, `EWMAShiftDetector`). The feature depended on non-public forked quic-go APIs, blocking library consumers. Preserved in the `feature/ewma-bitrate-notification` branch.
- **moqt:** Removed Go module `replace` directives for forked dependencies; now using upstream `quic-go` v0.57.1 and `webtransport-go`.

## [v0.6.2] - 2025-12-10

### Changed

- **moqt:** `sendSubscribeStream.UpdateSubscribe()` changed from public to private (`updateSubscribe()`). Use `TrackReader.Update()` as the public API for updating subscription configurations.

## [v0.6.1] - 2025-12-09

### Added

- README translations: Chinese (Simplified), Korean, Russian, German, Japanese.
- Language selection links in all README files.

### Changed

- Repository owner renamed from `OkutaniDaichi0106` to `okdaichi`.
- `Session.SessionUpdated()` renamed to `Session.Updated()`.
- `Session.Terminate()` renamed to `Session.CloseWithError()`.

## [v0.6.0] - 2025-12-05

### Added

- **moqt:** `bitrate` package with `ShiftDetector` interface and `EWMAShiftDetector` for EWMA-based bitrate shift detection.

### Fixed

- **moqt:** `AnnouncementWriter` now calls end functions asynchronously to avoid deadlock.

## [v0.5.0] - 2025-11-27

### Changed

- **Broadcast example:** Switched from LiveKit to UDP as media source.
- **moqt:** `Mux` returns `ErrNoSubscribers` when no subscribers are found, instead of sending GOAWAY.

## [v0.4.3] - 2025-11-26

### Changed

- **moqt:** Distinguish between temporary and permanent errors.

## [v0.4.2] - 2025-11-25

### Fixed

- **moqt:** Fixed duplicate panic in announcement handling.

## [v0.4.1] - 2025-11-24

### Fixed

- **moqt:** `TrackWriter.Close()` now handles stream closure errors correctly.
- **moqt:** Added nil check in `GroupWriter` to prevent panic on uninitialized frame field.

## [v0.4.0] - 2025-11-24

### Added

- **moqt:** New `TrackWriter`, `GroupWriter`, `FrameWriter` track writing API.
- **moqt:** `TrackWriter.Spawn()` for concurrent frame writing.
- **moqt:** `TrackWriter.Write()` for direct frame writing.

### Changed

- **moqt:** `TrackPublisher` replaced by the new `TrackWriter` API.
- **moqt:** `SendSubscribeStream` now returns `*TrackWriter`.

### Removed

- **moqt:** Old `TrackPublisher` API.

## [v0.3.0] - 2025-11-21

### Added

- **moqt:** Native QUIC support with examples in `examples/native_quic`.
- `quic` package wrapping QUIC functionality for the core library and examples.
- README translations: Russian, German, Japanese.

### Changed

- **Dependencies:** Separated QUIC and WebTransport dependencies for flexible usage.

## [v0.2.0] - 2025-11-15

### Added

- **moqt:** WebTransport support via `webtransport` package.
- Interoperability test suite in `cmd/interop`.
- TypeScript client in `moq-web`.

### Changed

- Improved session management and error handling.

## [v0.1.0] - 2025-11-01

### Added

- Initial implementation of MOQ Lite protocol.
- Core `moqt` package with session, track, group, and frame handling.
- Basic examples: broadcast, echo, relay.
- Mage build system integration.
