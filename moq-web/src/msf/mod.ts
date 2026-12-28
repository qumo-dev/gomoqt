/**
 * MOQT Streaming Format (MSF, draft-ietf-moq-msf-02) catalogs and broadcast
 * helper.
 *
 * Provides parsing and validation for MSF catalogs
 * ({@link parseCatalog}, {@link validateCatalog}) and a catalog-aware
 * {@link Broadcast}.
 *
 * @example
 * ```ts
 * import { Broadcast, parseCatalog, validateCatalog } from "@qumo/moq/msf";
 *
 * const catalog = parseCatalog(catalogJson);
 * validateCatalog(catalog);
 * const broadcast = new Broadcast(catalog);
 * ```
 *
 * @module
 */

export {
	type AccessibilityDescriptor,
	type Buffers,
	type Catalog,
	cloneCatalog,
	cloneTrack,
	CurrentVersion,
	type Dependency,
	effectiveNamespace,
	initDataPropertyType,
	type InitDataRef,
	type InitDataType,
	type Packaging,
	parseCatalog,
	parseTrack,
	type Role,
	stringifyCatalog,
	type Track,
	trackId,
	validateCatalog,
	ValidationError,
} from "./catalog.ts";
export { Broadcast, DefaultCatalogTrackName } from "./broadcast.ts";
