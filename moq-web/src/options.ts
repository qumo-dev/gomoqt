import type { TrackMux } from "./track_mux.ts";
import type { FetchHandler } from "./fetch.ts";
import type { TransportKind } from "./transport.ts";
import type { Redirect } from "./error.ts";

/**
 * Factory that creates a {@link WebTransport} instance for a MOQ session.
 *
 * The default factory calls `new WebTransport(url, options)`. Override this
 * to inject an alternative implementation that satisfies the {@link WebTransport}
 * interface (e.g. a WebSocket-backed shim, an in-memory fake for tests, etc.).
 * The returned object is automatically wrapped in a {@link WebTransportSession}
 * which adapts it to the internal stream API.
 *
 * @param url - The endpoint URL.
 * @param options - WebTransport options (may be ignored by custom factories).
 */
export type TransportFactory = (
	url: string | URL,
	options?: WebTransportOptions,
) => WebTransport;

/** Init object for {@link connect} — mirrors the `fetch(url, init?)` pattern. */
export interface ConnectInit {
	/** {@link TrackMux} for incoming track routing. Defaults to {@link DefaultTrackMux}. */
	mux?: TrackMux;
	/** Handler invoked for incoming fetch requests. */
	fetchHandler?: FetchHandler;
	/** Called when the server requests session migration via GOAWAY. */
	onGoaway?: (newSessionURI: string) => void;
	/**
	 * Decides whether {@link Session.subscribe} follows a redirect to another
	 * track on the same session, as Go's `Dialer.CheckRedirect` and
	 * `http.Client.CheckRedirect` do. `via` holds the initial subscription
	 * (`{ uri: "", broadcastPath, trackName }`) followed by each redirect
	 * already followed for this subscription, oldest first, as a copy. Return
	 * `undefined` to follow, {@link StopRedirect} to get the redirect back as a
	 * {@link RedirectError}, or any other error to get it back as that error's
	 * {@link RedirectError} cause. A redirect to another session is never
	 * followed and does not reach it.
	 *
	 * If unset, `subscribe` follows two redirects in a row and returns a
	 * {@link RedirectError} caused by {@link TooManyRedirectsError} on the
	 * third. Whatever it returns, `subscribe` stops after ten.
	 */
	checkRedirect?: (to: Redirect, via: Redirect[]) => Error | undefined;
	/**
	 * Which transport to use: `"webtransport"`, the default, or
	 * `"websocket"`. The application chooses, and a transport that cannot be
	 * opened fails the connection. WebKit browsers need `"websocket"`: see
	 * {@link isWebKit}. Ignored when {@link transportFactory} is set.
	 */
	transport?: TransportKind;
	/**
	 * Where to dial the WebSocket transport, for a server that takes
	 * WebSocket at another host, port or path than WebTransport. Defaults to
	 * the URL given to {@link connect}, with `wss:` for `https:`.
	 */
	webSocketURL?: string | URL;
	/**
	 * Low-level WebTransport options forwarded to the transport factory.
	 * The WebSocket transport takes none.
	 */
	transportOptions?: WebTransportOptions;
	/**
	 * Custom transport factory.
	 * Defaults to a standard {@link WebTransport}-backed implementation.
	 * Override to inject alternative transports (WebSocket, in-memory, etc.).
	 */
	transportFactory?: TransportFactory;
}
