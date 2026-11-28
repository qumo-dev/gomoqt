import { Session } from "./session.ts";
import type { ConnectInit, TransportFactory } from "./options.ts";
import { WebTransportSession } from "./internal/webtransport/mod.ts";
import { ALPN, openWebSocketTransport } from "./transport.ts";
import { tryInOrder } from "./internal/try_in_order.ts";
import {
	type BroadcastPath,
	isValidBroadcastPath,
	validateBroadcastPath,
} from "./broadcast_path.ts";
import { type TrackPrefix, validateTrackPrefix } from "./track_prefix.ts";
import type { GroupSequence, TrackName, TrackPriority } from "./alias.ts";
import type { TrackConfig } from "./subscribe_stream.ts";
import type { TrackReader } from "./track_reader.ts";
import type { TrackWriter } from "./track_writer.ts";
import { type TrackHandler, TrackMux } from "./track_mux.ts";
import type { Info } from "./info.ts";
import { Announcement, type AnnouncementReader } from "./announce_stream.ts";
import { FetchRequest } from "./fetch.ts";
import { type GroupReader, onGroupReaderDone } from "./group_stream.ts";
import {
	ClientClosedError,
	InvalidBroadcastPathError,
	PublicationClosedError,
	type Redirect,
	RedirectError,
	StopRedirect,
	TooManyRedirectsError,
} from "./error.ts";

export { ALPN };

const DEFAULT_MAX_REDIRECTS = 2;
const MAX_REDIRECTS = 10;
const DEFAULT_GOAWAY_GRACE_MS = 2000;
const MAX_GOAWAY_MIGRATIONS = 10;
const MAX_ACQUIRE_ATTEMPTS = 16;

const DefaultWebTransportOptions: WebTransportOptions = {
	allowPooling: false,
	congestionControl: "low-latency",
	requireUnreliable: true,
	// deno-lint-ignore no-explicit-any
	...(({ protocols: [ALPN] }) as any),
};

/**
 * Open a new MOQ session to the given URL.
 *
 * @example
 * ```ts
 * const session = await connect("https://localhost:4443/moq");
 * // ... use session ...
 * await session.closeWithError(0, "done");
 * ```
 *
 * @example With options
 * ```ts
 * const session = await connect(url, {
 *   mux,
 *   onGoaway: (uri) => console.log("migrate to", uri),
 * });
 * ```
 *
 * @example Over WebSocket, for a browser whose WebTransport does not work
 * ```ts
 * const transport = isWebKit(navigator.userAgent) ? "websocket" : "webtransport";
 * const session = await connect(url, { transport });
 * ```
 *
 * @example Custom transport (e.g. for testing)
 * ```ts
 * const session = await connect(url, {
 *   transportFactory: (u) => new MyTransport(u),
 * });
 * ```
 *
 * The transport is WebTransport unless {@link ConnectInit.transport} says
 * `"websocket"`. The application chooses, and a transport that cannot be
 * opened fails the connection: nothing is chosen or switched for it. See
 * {@link isWebKit} for the browsers that need WebSocket.
 *
 * The WebSocket is dialed at the same host and port as `url`, with `wss:`
 * for `https:`. A server that takes WebSocket elsewhere is reached with
 * {@link ConnectInit.webSocketURL}.
 *
 * @param url - MOQ server endpoint URL.
 * @param init - Connection init object (mux, onGoaway, transport, transportOptions, transportFactory).
 * @returns A ready-to-use {@link Session}.
 * @throws TypeError if `init.transport` is neither `"webtransport"` nor `"websocket"`.
 */
export async function connect(
	url: string | URL,
	init?: ConnectInit,
): Promise<Session> {
	return await open(url, init, transportFactoryFor(init));
}

/**
 * The transport factory `init` asks for: its own, or WebTransport, or
 * WebSocket at {@link ConnectInit.webSocketURL} or the URL dialed.
 *
 * @throws TypeError if `init.transport` is neither `"webtransport"` nor `"websocket"`.
 */
function transportFactoryFor(init?: ConnectInit): TransportFactory {
	const kind: unknown = init?.transport ?? "webtransport";
	if (kind !== "webtransport" && kind !== "websocket") {
		// A value from JavaScript or from configuration: opening WebTransport
		// for a misspelt "websocket" would be the wrong transport, silently.
		throw new TypeError(`transport must be "webtransport" or "websocket", not ${String(kind)}`);
	}
	return init?.transportFactory ??
		(kind === "websocket"
			? (u: string | URL) => openWebSocketTransport(init?.webSocketURL ?? u)
			: (u: string | URL, o?: WebTransportOptions) => new WebTransport(u, o));
}

/**
 * Opens a session to `url` with `factory`'s transport, as {@link connect}
 * does. It fails as soon as `signal` aborts, without waiting for the
 * transport. A session that fails or is abandoned is closed, with its
 * transport, so a failed open leaves nothing open.
 */
async function open(
	url: string | URL,
	init: ConnectInit | undefined,
	factory: TransportFactory,
	signal?: AbortSignal,
): Promise<Session> {
	const transportOptions: WebTransportOptions = {
		...DefaultWebTransportOptions,
		...(init?.transportOptions ?? {}),
	};

	let session: Session | undefined;
	try {
		signal?.throwIfAborted();
		session = new Session({
			transport: new WebTransportSession(factory(url, transportOptions)),
			mux: init?.mux,
			fetchHandler: init?.fetchHandler,
			onGoaway: init?.onGoaway,
			checkRedirect: init?.checkRedirect,
			options: init?.options,
		});
		await (signal === undefined
			? session.ready
			: Promise.race([session.ready, aborted(signal)]));
		signal?.throwIfAborted();
		return session;
	} catch (err) {
		// Not awaited: a transport that is stuck would hold up the failure
		// it is being closed for. close() settles its own errors.
		session?.close().catch(() => {});
		throw new Error(`failed to connect: ${err}`, { cause: err });
	}
}

/** A promise that rejects with `signal`'s reason once it aborts. */
function aborted(signal: AbortSignal): Promise<never> {
	return new Promise((_, reject) => {
		if (signal.aborted) {
			reject(signal.reason);
			return;
		}
		signal.addEventListener("abort", () => reject(signal.reason), { once: true });
	});
}

/** Races `promise` against `signal` abort, cleaning up the listener on settle. */
function raceAbort<T>(promise: Promise<T>, signal?: AbortSignal): Promise<T> {
	if (!signal) {
		return promise;
	}
	if (signal.aborted) {
		return Promise.reject(signal.reason);
	}
	let onAbort: (() => void) | undefined;
	const abortPromise = new Promise<never>((_, reject) => {
		onAbort = () => reject(signal.reason);
		signal.addEventListener("abort", onAbort, { once: true });
	});
	return Promise.race([promise, abortPromise]).finally(() => {
		if (onAbort) {
			signal.removeEventListener("abort", onAbort);
		}
	});
}

/** How long {@link connectAny} gives one URL by default, in milliseconds. */
export const DEFAULT_ATTEMPT_TIMEOUT = 5000;

/** Init object for {@link connectAny}. */
export interface ConnectAnyInit extends Omit<ConnectInit, "webSocketURL"> {
	/**
	 * How long one URL may take to connect, in milliseconds, before the next
	 * is tried. Defaults to {@link DEFAULT_ATTEMPT_TIMEOUT}; zero or less
	 * means no limit.
	 */
	attemptTimeout?: number;
	/**
	 * Where to dial the WebSocket transport for each URL, for servers that
	 * take WebSocket at another host, port or path than WebTransport. Called
	 * with the URL being tried. Defaults to that URL, with `wss:` for
	 * `https:`.
	 */
	webSocketURL?: (url: string | URL) => string | URL;
	/** Stops trying: the attempt in progress is closed and nothing more is tried. */
	signal?: AbortSignal;
}

/** The session {@link connectAny} opened, and which URL it opened it to. */
export interface ConnectedSession {
	/** The ready session. */
	readonly session: Session;
	/** The URL the session was opened to, as given. */
	readonly url: string | URL;
	/** The URL's place in the list given to {@link connectAny}. */
	readonly index: number;
}

/**
 * Open a MOQ session to the first of `urls` that takes it.
 *
 * The URLs are tried one at a time, in order, each with {@link connect}'s
 * behaviour and `init`; the first session to become ready is returned. A URL
 * that fails or takes longer than {@link ConnectAnyInit.attemptTimeout} is
 * given up on, its transport closed, and the next one is tried.
 *
 * Use it with a list of relays in preference order, such as a placement
 * service's answer: a relay that is full refuses new sessions, so the client
 * lands on the next one instead of failing. A browser does not show why a
 * WebTransport or WebSocket connection was refused, so every failure moves
 * on, whatever its cause.
 *
 * With `transport: "websocket"`, each URL's WebSocket is dialed where
 * {@link ConnectAnyInit.webSocketURL} says for that URL, or at that URL's
 * host and port.
 *
 * @example
 * ```ts
 * const { session, url } = await connectAny(relays.map((r) => r.url));
 * ```
 *
 * @param urls - MOQ server endpoint URLs, most preferred first.
 * @param init - Options for each attempt, plus the per-attempt timeout and an abort signal.
 * @returns The ready session and the URL it was opened to.
 * @throws TypeError when `urls` is empty, `init.transport` is unknown, or
 * `init.webSocketURL` is not a function.
 * @throws AggregateError of every attempt's error, in order, when no URL took the session.
 * @throws `init.signal`'s reason when it aborts first.
 */
export async function connectAny(
	urls: readonly (string | URL)[],
	init?: ConnectAnyInit,
): Promise<ConnectedSession> {
	const { attemptTimeout, signal, webSocketURL, ...connectInit } = init ?? {};
	const ws: unknown = webSocketURL;
	if (ws !== undefined && typeof ws !== "function") {
		// connect's single URL, passed from JavaScript, would send every
		// attempt to one server.
		throw new TypeError("webSocketURL must be a function of the URL being tried");
	}
	// Every URL's init and factory are worked out before any is dialed, so a
	// mistake in them, such as an unknown transport or a webSocketURL that
	// throws, comes back as itself and not as one failed relay after another.
	const candidates = urls.map((url) => {
		const attemptInit: ConnectInit = { ...connectInit, webSocketURL: webSocketURL?.(url) };
		return { url, init: attemptInit, factory: transportFactoryFor(attemptInit) };
	});
	const tried = await tryInOrder(
		candidates,
		(c, attemptSignal) => open(c.url, c.init, c.factory, attemptSignal),
		{ attemptTimeout: attemptTimeout ?? DEFAULT_ATTEMPT_TIMEOUT, signal },
	);
	return { session: tried.value, url: tried.candidate.url, index: tried.index };
}

/** Configuration options for constructing a {@link Client}. */
export interface ClientInit extends Omit<ConnectInit, "onGoaway" | "webSocketURL"> {
	/**
	 * Decides whether {@link Client.subscribe} follows a redirect (either within
	 * the same session when `to.uri === ""` or to another session when
	 * `to.uri !== ""`). `via[0]` holds the initial request (`{ uri, broadcastPath,
	 * trackName }`), followed by each redirect already followed, oldest first,
	 * as a copy.
	 *
	 * If unset, `Client` follows up to two same-session redirects and stops on
	 * any cross-session redirect with a {@link RedirectError}. Whatever it
	 * returns, `Client` stops after ten redirects.
	 */
	checkRedirect?: (to: Redirect, via: Redirect[]) => Error | undefined;
	/**
	 * Called once after a new session becomes ready, before any request uses it
	 * (for instance to present credentials via {@link Session.auth}). Returning
	 * or throwing an error closes the session and fails the connection.
	 */
	onSession?: (url: string, session: Session) => void | Promise<void>;
	/** Called after a pooled session receives GOAWAY and enters draining state. */
	onGoaway?: (url: string, newSessionURI: string) => void;
	/**
	 * Milliseconds to keep an idle pooled session open before closing it. Zero
	 * or undefined keeps idle sessions open until `close()` / `closeIdleSessions()`.
	 */
	idleTimeout?: number;
	/** WebSocket endpoint URL or per-target mapper (when `transport: "websocket"`). */
	webSocketURL?: string | URL | ((url: string | URL) => string | URL);
	/**
	 * Custom connection opener used by {@link Client} when creating sessions.
	 * Defaults to {@link connect}.
	 */
	connect?: (url: string, init: ConnectInit, signal?: AbortSignal) => Promise<Session>;
}

interface PooledSession {
	readonly key: string;
	readonly session: Session;
	readonly mux: TrackMux;
	refs: number;
	draining: boolean;
	closed: boolean;
	idleTimer?: ReturnType<typeof setTimeout>;
	goawayURI: string;
	readonly goawayPromise: Promise<string>;
	resolveGoaway: (uri: string) => void;
}

interface PublicationHost {
	acquireSession(url: string | URL, signal?: AbortSignal): Promise<PooledSession>;
	releaseSession(ps: PooledSession): void;
	onClose(fn: () => void): () => void;
	isClosed(): boolean;
}

interface ResolvedTarget {
	readonly uri: string;
	readonly path: BroadcastPath;
	readonly name: TrackName;
}

function normalizeUrl(rawUrl: string | URL): string {
	const parsed = rawUrl instanceof URL ? new URL(rawUrl.href) : new URL(rawUrl);
	parsed.username = "";
	parsed.password = "";
	parsed.hash = "";
	return parsed.href;
}

function stopAllRedirects(): Error {
	return StopRedirect;
}

function closeSessionQuietly(sess: Session): Promise<void> {
	return sess.close().catch(() => {
		// reason: best-effort teardown of pooled or abandoned session
	});
}

/**
 * Content-oriented MOQ client that pools sessions across relay URLs, follows
 * same-session and cross-session redirects under a single `checkRedirect` policy,
 * migrates across GOAWAY, publishes broadcasts via per-session {@link TrackMux}es,
 * and exposes discovered broadcasts as {@link RemoteBroadcast} handles.
 */
export class Client {
	#init: ClientInit;
	#sessions = new Map<string, PooledSession>();
	#draining = new Set<PooledSession>();
	#inFlight = new Map<string, Promise<PooledSession>>();
	#migrations = new Map<string, string>();
	#closed = false;
	#closeListeners = new Set<() => void>();
	// Overridden in tests via _setGoawayGraceMs; defaults to 2000ms.
	#goawayGraceMs = DEFAULT_GOAWAY_GRACE_MS;

	constructor(init?: ClientInit) {
		this.#init = { ...init };
	}

	#onClose(fn: () => void): () => void {
		if (this.#closed) {
			fn();
			return () => {};
		}
		this.#closeListeners.add(fn);
		return () => {
			this.#closeListeners.delete(fn);
		};
	}

	/**
	 * Back-compat shim that directly opens an unpooled session via {@link connect}.
	 * @deprecated Use {@link connect} or pooled methods (`subscribe`, `discover`, `broadcast`, `fetch`) instead.
	 */
	dial(url: string | URL): Promise<Session> {
		const {
			onSession: _onSession,
			onGoaway: _onGoaway,
			idleTimeout: _idleTimeout,
			webSocketURL,
			connect: _connect,
			...rest
		} = this.#init;
		const connectInit: ConnectInit = {
			...rest,
			webSocketURL: typeof webSocketURL === "function" ? webSocketURL(url) : webSocketURL,
		};
		return connect(url, connectInit);
	}

	/** @internal */
	_setGoawayGraceMs(ms: number): void {
		this.#goawayGraceMs = ms;
	}

	#resolveMigration(key: string): string {
		let cur = key;
		const seen = new Set<string>([key]);
		for (let i = 0; i < MAX_GOAWAY_MIGRATIONS; i++) {
			const next = this.#migrations.get(cur);
			if (!next || next === cur || seen.has(next)) {
				return cur;
			}
			seen.add(next);
			cur = next;
		}
		return cur;
	}

	async #acquireSession(rawUrl: string | URL, signal?: AbortSignal): Promise<PooledSession> {
		signal?.throwIfAborted();
		if (this.#closed) {
			throw new ClientClosedError();
		}
		const key = normalizeUrl(rawUrl);

		for (let attempt = 0; attempt < MAX_ACQUIRE_ATTEMPTS; attempt++) {
			signal?.throwIfAborted();
			if (this.#closed) {
				throw new ClientClosedError();
			}

			const targetKey = this.#resolveMigration(key);
			const existing = this.#sessions.get(targetKey);
			if (existing && !existing.draining && !existing.closed) {
				existing.refs++;
				if (existing.idleTimer !== undefined) {
					clearTimeout(existing.idleTimer);
					existing.idleTimer = undefined;
				}
				return existing;
			}

			let connecting = this.#inFlight.get(targetKey);
			if (!connecting) {
				connecting = this.#openPooledSession(targetKey);
				this.#inFlight.set(targetKey, connecting);
				connecting.finally(() => {
					if (this.#inFlight.get(targetKey) === connecting) {
						this.#inFlight.delete(targetKey);
					}
				}).catch(() => {
					// reason: dial errors are observed by #acquireSession callers
				});
			}

			let ps: PooledSession;
			try {
				ps = await raceAbort(connecting, signal);
			} catch (err) {
				if (
					!signal?.aborted && targetKey !== key && this.#migrations.get(key) === targetKey
				) {
					this.#migrations.delete(key);
				}
				throw err;
			}

			if (this.#closed) {
				throw new ClientClosedError();
			}

			if (!ps.draining && !ps.closed) {
				ps.refs++;
				if (ps.idleTimer !== undefined) {
					clearTimeout(ps.idleTimer);
					ps.idleTimer = undefined;
				}
				return ps;
			}
		}

		throw new Error("moq: session migrated or closed before becoming ready");
	}

	async #openPooledSession(targetKey: string): Promise<PooledSession> {
		if (this.#closed) {
			throw new ClientClosedError();
		}

		const { promise: goawayPromise, resolve: resolveGoaway } = Promise.withResolvers<string>();
		let preGoaway: string | undefined;
		let sawPreGoaway = false;
		let onGoawayCallback = (newURI: string): void => {
			sawPreGoaway = true;
			preGoaway = newURI;
		};

		const {
			onSession: _onSession,
			onGoaway: _onGoaway,
			idleTimeout: _idleTimeout,
			webSocketURL,
			connect: customConnect,
			...rest
		} = this.#init;

		const resolvedWs = typeof webSocketURL === "function"
			? webSocketURL(targetKey)
			: webSocketURL;

		const mux = new TrackMux();
		const sessionInit: ConnectInit = {
			...rest,
			// Isolate each Client session from DefaultTrackMux (and other relays)
			// so local publications are never served to redirected relays.
			mux,
			checkRedirect: stopAllRedirects,
			webSocketURL: resolvedWs,
			onGoaway: (newURI: string) => onGoawayCallback(newURI),
		};

		const opener = customConnect ??
			((u: string, ci: ConnectInit, sig?: AbortSignal) =>
				open(u, ci, transportFactoryFor(ci), sig));

		const sess = await opener(targetKey, sessionInit);
		let sessEnded = false;

		const pooled: PooledSession = {
			key: targetKey,
			session: sess,
			mux,
			refs: 0,
			draining: false,
			closed: false,
			goawayURI: "",
			goawayPromise,
			resolveGoaway,
		};
		onGoawayCallback = (newURI: string) => this.#handleGoaway(pooled, newURI);
		sess.closed.then(() => {
			sessEnded = true;
			this.#evictSession(pooled);
		}).catch(() => {
			// reason: eviction handles close; close errors are observed by session callers
		});

		if (sawPreGoaway) {
			this.#handleGoaway(pooled, preGoaway ?? "");
		}

		const abortIfUnusable = async (): Promise<boolean> => {
			if (!this.#closed && !pooled.draining && !sessEnded && !pooled.closed) {
				return false;
			}
			if (!pooled.closed) {
				pooled.closed = true;
				await closeSessionQuietly(sess);
			}
			if (this.#closed) {
				throw new ClientClosedError();
			}
			return true;
		};

		if (await abortIfUnusable()) {
			return pooled;
		}

		if (this.#init.onSession) {
			try {
				await this.#init.onSession(targetKey, sess);
			} catch (err) {
				pooled.closed = true;
				await closeSessionQuietly(sess);
				throw err;
			}
			if (await abortIfUnusable()) {
				return pooled;
			}
		}

		this.#sessions.set(targetKey, pooled);
		if (this.#init.idleTimeout !== undefined && this.#init.idleTimeout > 0) {
			pooled.idleTimer = setTimeout(() => {
				this.#closeIfIdle(pooled);
			}, this.#init.idleTimeout);
		}

		return pooled;
	}

	#handleGoaway(ps: PooledSession, newSessionURI: string): void {
		if (ps.draining) {
			return;
		}
		let normURI = "";
		if (newSessionURI !== "") {
			try {
				normURI = normalizeUrl(newSessionURI);
			} catch {
				normURI = "";
			}
		}

		ps.draining = true;
		ps.goawayURI = normURI;
		if (ps.idleTimer !== undefined) {
			clearTimeout(ps.idleTimer);
			ps.idleTimer = undefined;
		}
		if (this.#sessions.get(ps.key) === ps) {
			this.#sessions.delete(ps.key);
		}
		if (normURI !== "" && normURI !== ps.key) {
			this.#migrations.set(ps.key, normURI);
		}

		let closeNow = false;
		if (!ps.closed) {
			if (ps.refs === 0) {
				ps.closed = true;
				closeNow = true;
			} else {
				this.#draining.add(ps);
			}
		}

		ps.resolveGoaway(normURI);
		this.#init.onGoaway?.(ps.key, normURI);

		if (closeNow) {
			closeSessionQuietly(ps.session);
		}
	}

	#releaseSession(ps: PooledSession | undefined): void {
		if (!ps) {
			return;
		}
		if (ps.refs > 0) {
			ps.refs--;
		}
		if (ps.refs === 0 && !ps.closed) {
			if (ps.draining) {
				this.#draining.delete(ps);
				ps.closed = true;
				if (ps.idleTimer !== undefined) {
					clearTimeout(ps.idleTimer);
					ps.idleTimer = undefined;
				}
				closeSessionQuietly(ps.session);
			} else if (
				this.#init.idleTimeout !== undefined &&
				this.#init.idleTimeout > 0 &&
				this.#sessions.get(ps.key) === ps &&
				!this.#closed
			) {
				ps.idleTimer = setTimeout(() => {
					this.#closeIfIdle(ps);
				}, this.#init.idleTimeout);
			}
		}
	}

	#closeIfIdle(ps: PooledSession): void {
		ps.idleTimer = undefined;
		if (ps.refs === 0 && !ps.closed) {
			if (this.#sessions.get(ps.key) === ps) {
				this.#sessions.delete(ps.key);
			}
			this.#draining.delete(ps);
			ps.closed = true;
			closeSessionQuietly(ps.session);
		}
	}

	#evictSession(ps: PooledSession): void {
		if (this.#sessions.get(ps.key) === ps) {
			this.#sessions.delete(ps.key);
		}
		this.#draining.delete(ps);
		if (ps.idleTimer !== undefined) {
			clearTimeout(ps.idleTimer);
			ps.idleTimer = undefined;
		}
		ps.closed = true;
	}

	#allowRedirect(to: Redirect, via: Redirect[]): Error | undefined {
		const followed = Math.max(via.length - 1, 0);
		if (followed >= MAX_REDIRECTS) {
			return new TooManyRedirectsError();
		}
		if (this.#init.checkRedirect) {
			return this.#init.checkRedirect({ ...to }, via.map((v) => ({ ...v })));
		}
		if (to.uri !== "") {
			return StopRedirect;
		}
		if (followed >= DEFAULT_MAX_REDIRECTS) {
			return new TooManyRedirectsError();
		}
		return undefined;
	}

	/**
	 * Returns a pooled {@link Session} for `url`, dialing one if needed.
	 * Streams opened directly on the returned session are not reference-counted
	 * by `Client`.
	 */
	async session(url: string | URL, options?: { signal?: AbortSignal }): Promise<Session> {
		const ps = await this.#acquireSession(url, options?.signal);
		const sess = ps.session;
		this.#releaseSession(ps);
		return sess;
	}

	/**
	 * Subscribe to a track on a pooled session for `url`, following both
	 * same-session and cross-session redirects as `checkRedirect` allows.
	 */
	async subscribe(
		url: string | URL,
		path: BroadcastPath,
		name: TrackName,
		config?: TrackConfig,
	): Promise<[TrackReader, undefined] | [undefined, Error]> {
		const [track, , err] = await this._subscribeResolved(url, path, name, config);
		if (track === undefined) {
			return [undefined, err];
		}
		return [track, undefined];
	}

	/** @internal */
	async _subscribeResolved(
		url: string | URL,
		path: BroadcastPath,
		name: TrackName,
		config?: TrackConfig,
	): Promise<[TrackReader, ResolvedTarget, undefined] | [undefined, undefined, Error]> {
		if (!isValidBroadcastPath(path)) {
			return [undefined, undefined, new InvalidBroadcastPathError(path)];
		}

		let curUrl: string;
		try {
			curUrl = normalizeUrl(url);
		} catch (err) {
			return [undefined, undefined, err instanceof Error ? err : new Error(String(err))];
		}

		let curPath = path;
		let curName = name;
		let via: Redirect[] = [];

		while (true) {
			let ps: PooledSession;
			try {
				ps = await this.#acquireSession(curUrl);
			} catch (err) {
				return [undefined, undefined, err instanceof Error ? err : new Error(String(err))];
			}

			const [track, subErr] = await ps.session.subscribe(curPath, curName, config);
			if (!subErr) {
				let released = false;
				const releaseOnce = () => {
					if (released) return;
					released = true;
					this.#releaseSession(ps);
				};
				track.context.done().then(releaseOnce).catch(releaseOnce);
				return [
					track,
					{ uri: ps.key, path: track.broadcastPath, name: track.trackName },
					undefined,
				];
			}

			this.#releaseSession(ps);

			if (!(subErr instanceof RedirectError)) {
				return [undefined, undefined, subErr];
			}

			if (via.length === 0) {
				via = [{ uri: ps.key, broadcastPath: curPath, trackName: curName }];
			}
			const to = subErr.redirect;
			const refusal = this.#allowRedirect(to, via);
			if (refusal === StopRedirect) {
				return [undefined, undefined, new RedirectError(to)];
			}
			if (refusal) {
				return [undefined, undefined, new RedirectError(to, refusal)];
			}
			if (!isValidBroadcastPath(to.broadcastPath)) {
				return [
					undefined,
					undefined,
					new RedirectError(to, new InvalidBroadcastPathError(to.broadcastPath)),
				];
			}
			const nextPath = validateBroadcastPath(to.broadcastPath);
			if (to.uri !== "") {
				try {
					curUrl = normalizeUrl(to.uri);
				} catch (err) {
					return [
						undefined,
						undefined,
						new RedirectError(
							to,
							err instanceof Error ? err : new Error(String(err)),
						),
					];
				}
			}

			via = [...via, to];
			curPath = nextPath;
			curName = to.trackName;
		}
	}

	/** Fetch a single group from a track using a pooled session for `url`. */
	async fetch(
		url: string | URL,
		req: FetchRequest,
	): Promise<[GroupReader, undefined] | [undefined, Error]> {
		if (!isValidBroadcastPath(req.broadcastPath)) {
			return [undefined, new InvalidBroadcastPathError(req.broadcastPath)];
		}

		let ps: PooledSession;
		try {
			ps = await this.#acquireSession(url);
		} catch (err) {
			return [undefined, err instanceof Error ? err : new Error(String(err))];
		}

		const [group, fetchErr] = await ps.session.fetch(req);
		if (fetchErr) {
			this.#releaseSession(ps);
			return [undefined, fetchErr];
		}

		let released = false;
		const releaseOnce = () => {
			if (released) return;
			released = true;
			this.#releaseSession(ps);
		};
		onGroupReaderDone(group, releaseOnce);
		req.done().then(releaseOnce, releaseOnce);
		return [group, undefined];
	}

	/** Query immutable track properties via TRACK_INFO on a pooled session for `url`. */
	async trackInfo(
		url: string | URL,
		path: BroadcastPath,
		name: TrackName,
	): Promise<[Info, undefined] | [undefined, Error]> {
		if (!isValidBroadcastPath(path)) {
			return [undefined, new InvalidBroadcastPathError(path)];
		}

		let ps: PooledSession;
		try {
			ps = await this.#acquireSession(url);
		} catch (err) {
			return [undefined, err instanceof Error ? err : new Error(String(err))];
		}

		try {
			return await ps.session.trackInfo(path, name);
		} finally {
			this.#releaseSession(ps);
		}
	}

	/**
	 * Construct a {@link RemoteBroadcast} handle for `(url, path)` without
	 * waiting for an announcement.
	 */
	broadcast(url: string | URL, path: BroadcastPath): RemoteBroadcast {
		const validPath = validateBroadcastPath(path);
		const uri = normalizeUrl(url);
		const rb = new RemoteBroadcast(this, uri, validPath);
		if (this.#closed) {
			rb._end();
			return rb;
		}
		rb._setStopClient(this.#onClose(() => {
			rb._end();
		}));
		return rb;
	}

	/**
	 * Subscribe to announcements matching `prefix` at `url` and yield each newly
	 * active broadcast as a {@link RemoteBroadcast} handle. Automatically migrates
	 * across GOAWAY without yielding duplicate entries for surviving broadcasts.
	 */
	async *discover(
		url: string | URL,
		prefix: TrackPrefix,
		options?: { signal?: AbortSignal },
	): AsyncGenerator<RemoteBroadcast> {
		const validPrefix = validateTrackPrefix(prefix);
		const signal = options?.signal;
		signal?.throwIfAborted();
		if (this.#closed) {
			throw new ClientClosedError();
		}

		let curURI = normalizeUrl(url);
		let curPS = await this.#acquireSession(curURI, signal);
		let curAR: AnnouncementReader | undefined;
		{
			const [ar, arErr] = await curPS.session.acceptAnnounce(validPrefix);
			if (arErr) {
				this.#releaseSession(curPS);
				throw arErr;
			}
			curAR = ar;
		}

		type Event =
			| { type: "ann"; token: number; ann: Announcement }
			| { type: "err"; token: number; err: Error }
			| { type: "goaway"; ps: PooledSession; newURI: string }
			| { type: "abort" }
			| { type: "clientClosed" };

		const events: Event[] = [];
		let wake: (() => void) | undefined;
		const push = (ev: Event): void => {
			events.push(ev);
			if (wake) {
				const w = wake;
				wake = undefined;
				w();
			}
		};

		const onAbort = () => push({ type: "abort" });
		signal?.addEventListener("abort", onAbort, { once: true });

		let stopped = false;
		const stopClose = this.#onClose(() => {
			if (!stopped) {
				push({ type: "clientClosed" });
			}
		});

		const attachGoaway = (ps: PooledSession): void => {
			ps.goawayPromise.then((newURI) => {
				if (!stopped) {
					push({ type: "goaway", ps, newURI });
				}
			});
		};
		attachGoaway(curPS);

		let pumpToken = 0;
		let pumpResolve: (() => void) | undefined;
		let pumpDone = Promise.resolve();

		const startPump = (ar: AnnouncementReader, token: number): void => {
			const stopPromise = new Promise<void>((resolve) => {
				pumpResolve = resolve;
			});
			pumpDone = (async () => {
				while (true) {
					const [ann, err] = await ar.receive(stopPromise);
					if (err) {
						push({ type: "err", token, err });
						return;
					}
					push({ type: "ann", token, ann });
				}
			})();
		};

		const stopPump = async (): Promise<void> => {
			pumpToken++;
			pumpResolve?.();
			pumpResolve = undefined;
			if (curAR) {
				await curAR.close().catch(() => {
					// reason: best-effort close during discover stop or migration
				});
			}
			await pumpDone;
		};

		startPump(curAR, pumpToken);

		const active = new Map<BroadcastPath, RemoteBroadcast>();
		let graceTimer: ReturnType<typeof setTimeout> | undefined;
		const stopGrace = () => {
			if (graceTimer !== undefined) {
				clearTimeout(graceTimer);
				graceTimer = undefined;
			}
		};

		const bindAnnouncement = (rb: RemoteBroadcast, ann: Announcement): void => {
			rb._bind(ann, () => {
				const cur = active.get(ann.broadcastPath);
				if (cur === rb && rb._isBoundTo(ann)) {
					active.delete(ann.broadcastPath);
					rb._end();
				}
			});
		};

		const migrate = async (newURI: string): Promise<void> => {
			for (const rb of active.values()) {
				rb._markMigrating();
			}
			await stopPump();
			const targetURI = newURI !== "" ? newURI : curURI;
			const nextPS = await this.#acquireSession(targetURI, signal);
			const [nextAR, nextErr] = await nextPS.session.acceptAnnounce(validPrefix);
			if (nextErr) {
				this.#releaseSession(nextPS);
				throw nextErr;
			}
			this.#releaseSession(curPS);
			curPS = nextPS;
			curAR = nextAR;
			curURI = nextPS.key;
			attachGoaway(curPS);
			pumpToken++;
			startPump(curAR, pumpToken);

			stopGrace();
			graceTimer = setTimeout(() => {
				graceTimer = undefined;
				for (const [p, rb] of active.entries()) {
					if (rb._isMigrating()) {
						active.delete(p);
						rb._end();
					}
				}
			}, this.#goawayGraceMs);
		};

		const tryMigrate = async (newURI: string): Promise<boolean> => {
			try {
				await migrate(newURI);
				return true;
			} catch (err) {
				if (signal?.aborted) {
					return false;
				}
				if (this.#closed) {
					throw new ClientClosedError();
				}
				throw err;
			}
		};

		try {
			while (true) {
				if (events.length === 0) {
					if (signal?.aborted) {
						return;
					}
					if (this.#closed) {
						throw new ClientClosedError();
					}
					await new Promise<void>((resolve) => {
						wake = resolve;
					});
				}

				while (events.length > 0) {
					const ev = events.shift();
					if (ev === undefined) {
						break;
					}
					switch (ev.type) {
						case "abort":
							return;
						case "clientClosed":
							throw new ClientClosedError();
						case "goaway": {
							if (ev.ps !== curPS) {
								break;
							}
							if (!(await tryMigrate(ev.newURI))) {
								return;
							}
							break;
						}
						case "err": {
							if (ev.token !== pumpToken) {
								break;
							}
							if (signal?.aborted) {
								return;
							}
							if (this.#closed) {
								throw new ClientClosedError();
							}
							if (curPS.draining) {
								if (!(await tryMigrate(curPS.goawayURI))) {
									return;
								}
								break;
							}
							throw ev.err;
						}
						case "ann": {
							if (ev.token !== pumpToken) {
								break;
							}
							const path = ev.ann.broadcastPath;
							const existing = active.get(path);
							if (existing && existing.isActive()) {
								existing._setOriginUri(curPS.key);
								bindAnnouncement(existing, ev.ann);
								break;
							}

							const rb = new RemoteBroadcast(this, curPS.key, path);
							rb._setStopClient(this.#onClose(() => rb._end()));
							bindAnnouncement(rb, ev.ann);
							active.set(path, rb);
							yield rb;
							break;
						}
						default: {
							const _: never = ev;
							void _;
						}
					}
				}
			}
		} finally {
			stopped = true;
			stopClose();
			signal?.removeEventListener("abort", onAbort);
			stopGrace();
			await stopPump();
			this.#releaseSession(curPS);
			for (const rb of active.values()) {
				rb._end();
			}
			active.clear();
		}
	}

	/**
	 * Announce `path` on a pooled session for `url` and serve incoming track
	 * subscriptions with `handler`. The returned {@link Publication} stays active
	 * across GOAWAY migrations until closed, superseded, session drop, or `client.close()`.
	 */
	async publish(
		url: string | URL,
		path: BroadcastPath,
		handler: TrackHandler,
		options?: { signal?: AbortSignal },
	): Promise<[Publication, undefined] | [undefined, Error]> {
		if (options?.signal?.aborted) {
			const reason = options.signal.reason;
			return [
				undefined,
				reason instanceof Error ? reason : new Error(String(reason)),
			];
		}
		if (!isValidBroadcastPath(path)) {
			return [undefined, new InvalidBroadcastPathError(path)];
		}
		if (!handler || typeof handler.serveTrack !== "function") {
			return [undefined, new Error("moq: track handler cannot be nil")];
		}
		if (this.#closed) {
			return [undefined, new ClientClosedError()];
		}
		try {
			normalizeUrl(url);
		} catch (err) {
			return [undefined, err instanceof Error ? err : new Error(String(err))];
		}

		let ps: PooledSession;
		try {
			ps = await this.#acquireSession(url, options?.signal);
		} catch (err) {
			return [undefined, err instanceof Error ? err : new Error(String(err))];
		}

		if (this.#closed) {
			this.#releaseSession(ps);
			return [undefined, new ClientClosedError()];
		}

		const host: PublicationHost = {
			acquireSession: (u, sig) => this.#acquireSession(u, sig),
			releaseSession: (s) => this.#releaseSession(s),
			onClose: (fn) => this.#onClose(fn),
			isClosed: () => this.#closed,
		};
		const pub = new Publication(host, ps, path, handler);
		await pub._start(ps);
		if (!pub.isActive()) {
			return [undefined, pub.err() ?? new ClientClosedError()];
		}
		return [pub, undefined];
	}

	/**
	 * Register a function handler to serve `path` on a pooled session for `url`.
	 * Convenience wrapper around {@link publish}.
	 */
	publishFunc(
		url: string | URL,
		path: BroadcastPath,
		fn: (trackWriter: TrackWriter) => void | Promise<void>,
		options?: { signal?: AbortSignal },
	): Promise<[Publication, undefined] | [undefined, Error]> {
		if (typeof fn !== "function") {
			return Promise.resolve([
				undefined,
				new Error("moq: track handler function cannot be nil"),
			]);
		}
		return this.publish(url, path, { serveTrack: fn }, options);
	}

	/**
	 * Close all pooled and draining sessions that have no active subscriptions,
	 * fetches, discoveries, or publications.
	 */
	async closeIdleSessions(): Promise<void> {
		const toClose: PooledSession[] = [];
		for (const [k, ps] of this.#sessions.entries()) {
			if (ps.refs === 0 && !ps.closed) {
				this.#sessions.delete(k);
				ps.closed = true;
				if (ps.idleTimer !== undefined) {
					clearTimeout(ps.idleTimer);
					ps.idleTimer = undefined;
				}
				toClose.push(ps);
			}
		}
		for (const ps of this.#draining) {
			if (ps.refs === 0 && !ps.closed) {
				this.#draining.delete(ps);
				ps.closed = true;
				if (ps.idleTimer !== undefined) {
					clearTimeout(ps.idleTimer);
					ps.idleTimer = undefined;
				}
				toClose.push(ps);
			}
		}
		await Promise.allSettled(toClose.map((ps) => ps.session.close()));
	}

	/** Close the Client and all pooled or draining sessions. */
	async close(): Promise<void> {
		if (this.#closed) {
			return;
		}
		this.#closed = true;
		const listeners = [...this.#closeListeners];
		this.#closeListeners.clear();
		for (const fn of listeners) {
			fn();
		}

		const toClose: PooledSession[] = [];
		for (const ps of this.#sessions.values()) {
			if (!ps.closed) {
				ps.closed = true;
				if (ps.idleTimer !== undefined) {
					clearTimeout(ps.idleTimer);
					ps.idleTimer = undefined;
				}
				toClose.push(ps);
			}
		}
		this.#sessions.clear();
		for (const ps of this.#draining) {
			if (!ps.closed) {
				ps.closed = true;
				if (ps.idleTimer !== undefined) {
					clearTimeout(ps.idleTimer);
					ps.idleTimer = undefined;
				}
				toClose.push(ps);
			}
		}
		this.#draining.clear();
		await Promise.allSettled(toClose.map((ps) => ps.session.close()));
	}
}

/**
 * Discovered or directly addressed remote broadcast handle.
 *
 * Remembers redirect resolutions across {@link RemoteBroadcast.subscribe} calls so
 * subsequent {@link RemoteBroadcast.fetchGroup} and {@link RemoteBroadcast.trackInfo}
 * requests hit the resolved relay and path transparently.
 */
export class RemoteBroadcast {
	#client: Client;
	readonly broadcastPath: BroadcastPath;
	#originUri: string;
	#resolvedUri: string;
	#resolvedPath: BroadcastPath;
	#resolvedTracks = new Map<TrackName, ResolvedTarget>();

	#boundAnn?: Announcement;
	#migrating = false;
	#stopAnn?: () => boolean;
	#stopClient?: () => void;
	#active = true;
	#endedPromise: Promise<void>;
	#resolveEnded: () => void;

	constructor(client: Client, uri: string, path: BroadcastPath) {
		this.#client = client;
		this.#originUri = uri;
		this.broadcastPath = path;
		this.#resolvedUri = uri;
		this.#resolvedPath = path;
		const { promise, resolve } = Promise.withResolvers<void>();
		this.#endedPromise = promise;
		this.#resolveEnded = resolve;
	}

	/** Current origin session URI. */
	get uri(): string {
		return this.#originUri;
	}

	/** Session URI resolved by the most recent {@link subscribe}, or the origin URI. */
	get resolvedUri(): string {
		return this.#resolvedUri;
	}

	/** Broadcast path resolved by the most recent {@link subscribe}, or `broadcastPath`. */
	get resolvedBroadcastPath(): BroadcastPath {
		return this.#resolvedPath;
	}

	/** Whether this broadcast handle is still active. */
	isActive(): boolean {
		return this.#active;
	}

	/** Resolves once the broadcast's announcement ends or its {@link Client} closes. */
	ended(): Promise<void> {
		return this.#endedPromise;
	}

	/** @internal */
	_setOriginUri(uri: string): void {
		if (this.#resolvedUri === this.#originUri) {
			this.#resolvedUri = uri;
		}
		this.#originUri = uri;
	}

	/** @internal */
	_markMigrating(): void {
		this.#migrating = true;
		this.#stopAnn?.();
		this.#stopAnn = undefined;
	}

	/** @internal */
	_isMigrating(): boolean {
		return this.#migrating;
	}

	/** @internal */
	_isBoundTo(ann: Announcement): boolean {
		return this.#boundAnn === ann && !this.#migrating;
	}

	/** @internal */
	_bind(ann: Announcement, onEnd: () => void): void {
		this.#stopAnn?.();
		this.#boundAnn = ann;
		this.#migrating = false;
		this.#stopAnn = ann.afterFunc(onEnd);
	}

	/** @internal */
	_setStopClient(stop: () => void): void {
		if (!this.#active) {
			stop();
			return;
		}
		this.#stopClient = stop;
	}

	/** @internal */
	_end(): void {
		if (!this.#active) {
			return;
		}
		this.#active = false;
		this.#stopAnn?.();
		this.#stopAnn = undefined;
		this.#stopClient?.();
		this.#stopClient = undefined;
		this.#resolveEnded();
	}

	#resolveForTrack(name: TrackName): ResolvedTarget {
		const exact = this.#resolvedTracks.get(name);
		if (exact) {
			return exact;
		}
		return { uri: this.#resolvedUri, path: this.#resolvedPath, name };
	}

	/**
	 * Subscribe to `name` on this broadcast, following same-session and
	 * cross-session redirects and recording the resolved target for subsequent
	 * {@link fetchGroup} and {@link trackInfo} calls.
	 */
	async subscribe(
		name: TrackName,
		config?: TrackConfig,
	): Promise<[TrackReader, undefined] | [undefined, Error]> {
		const [track, target, err] = await this.#client._subscribeResolved(
			this.#originUri,
			this.broadcastPath,
			name,
			config,
		);
		if (err) {
			return [undefined, err];
		}
		this.#resolvedUri = target.uri;
		this.#resolvedPath = target.path;
		this.#resolvedTracks.set(name, target);
		return [track, undefined];
	}

	/**
	 * Fetch a single group of `name`, targeting the relay and path resolved by
	 * {@link subscribe} when available.
	 */
	async fetchGroup(
		name: TrackName,
		groupSequence: GroupSequence,
		options?: { priority?: TrackPriority; done?: Promise<void>; signal?: AbortSignal },
	): Promise<[GroupReader, undefined] | [undefined, Error]> {
		const target = this.#resolveForTrack(name);
		let done = options?.done;
		let cleanupSignal: (() => void) | undefined;
		if (options?.signal) {
			const sig = options.signal;
			let cleaned = false;
			const signalDone = new Promise<void>((resolve) => {
				if (sig.aborted) {
					resolve();
					return;
				}
				const onAbort = () => resolve();
				sig.addEventListener("abort", onAbort, { once: true });
				cleanupSignal = () => {
					if (cleaned) return;
					cleaned = true;
					sig.removeEventListener("abort", onAbort);
				};
			});
			done = done ? Promise.race([done, signalDone]) : signalDone;
		}
		const req = new FetchRequest({
			broadcastPath: target.path,
			trackName: target.name,
			priority: options?.priority ?? 0,
			groupSequence,
			done,
		});
		const [group, err] = await this.#client.fetch(target.uri, req);
		if (err) {
			cleanupSignal?.();
			return [undefined, err];
		}
		if (cleanupSignal) {
			onGroupReaderDone(group, cleanupSignal);
			req.done().then(cleanupSignal, cleanupSignal);
		}
		return [group, undefined];
	}

	/**
	 * Query publisher properties for `name` via TRACK_INFO, targeting the relay
	 * and path resolved by {@link subscribe} when available.
	 */
	trackInfo(name: TrackName): Promise<[Info, undefined] | [undefined, Error]> {
		const target = this.#resolveForTrack(name);
		return this.#client.trackInfo(target.uri, target.path, target.name);
	}
}

/**
 * Active broadcast publication managed by {@link Client}.
 *
 * Keeps the broadcast announced across GOAWAY migrations until {@link close},
 * supersession by another publication at the same `(url, broadcastPath)`, session
 * termination, or `client.close()`.
 */
export class Publication {
	readonly #host: PublicationHost;
	readonly broadcastPath: BroadcastPath;
	readonly #handler: TrackHandler;

	#uri: string;
	#curPS?: PooledSession;
	#curAnn?: Announcement;
	#stopAnn?: () => boolean;
	#stopClient?: () => void;
	#active = true;
	#closedByUser = false;
	#err?: Error;

	#abortController = new AbortController();
	#stopPromise: Promise<void>;
	#resolveStop: () => void;
	#supersededPromise: Promise<void>;
	#resolveSuperseded: () => void;
	#endedPromise: Promise<void>;
	#resolveEnded: () => void;
	#monitorDone: Promise<void> = Promise.resolve();
	#opChain: Promise<void> = Promise.resolve();

	constructor(
		host: PublicationHost,
		ps: PooledSession,
		path: BroadcastPath,
		handler: TrackHandler,
	) {
		this.#host = host;
		this.#uri = ps.key;
		this.#curPS = ps;
		this.broadcastPath = path;
		this.#handler = handler;

		const stop = Promise.withResolvers<void>();
		this.#stopPromise = stop.promise;
		this.#resolveStop = stop.resolve;
		const superseded = Promise.withResolvers<void>();
		this.#supersededPromise = superseded.promise;
		this.#resolveSuperseded = superseded.resolve;
		const ended = Promise.withResolvers<void>();
		this.#endedPromise = ended.promise;
		this.#resolveEnded = ended.resolve;

		this.#stopClient = this.#host.onClose(() => {
			this.#resolveStop();
		});
	}

	/** Current origin session URI for this publication. */
	get uri(): string {
		return this.#uri;
	}

	/** Whether this publication is still active. */
	isActive(): boolean {
		return this.#active;
	}

	/** Resolves once the publication ends. */
	ended(): Promise<void> {
		return this.#endedPromise;
	}

	/** Error that ended the publication, or `undefined` on close/supersession. */
	err(): Error | undefined {
		return this.#err;
	}

	/** @internal */
	async _start(ps: PooledSession): Promise<void> {
		const ann = this.#makeAnnouncement();
		this.#curAnn = ann;
		this.#stopAnn = ann.afterFunc(() => this.#onAnnouncementEnded(ann));
		await ps.mux.announce(ann, this.#handler);
		if (this.#host.isClosed() || this.#abortController.signal.aborted) {
			this.#finish(new ClientClosedError());
			return;
		}
		this.#monitorDone = this.#monitor();
	}

	/**
	 * End the current announcement, wait for the mux route to clear, and
	 * re-announce the broadcast on the active pooled session.
	 */
	async reannounce(options?: { signal?: AbortSignal }): Promise<Error | undefined> {
		if (options?.signal?.aborted) {
			return options.signal.reason instanceof Error
				? options.signal.reason
				: new Error(String(options.signal.reason));
		}
		return await this.#runOp(async () => {
			if (options?.signal?.aborted) {
				return options.signal.reason instanceof Error
					? options.signal.reason
					: new Error(String(options.signal.reason));
			}
			const ps = this.#curPS;
			if (!this.#active || !ps || this.#host.isClosed()) {
				return new PublicationClosedError();
			}

			const oldAnn = this.#curAnn;
			const oldStop = this.#stopAnn;
			this.#curAnn = undefined;
			this.#stopAnn = undefined;
			oldStop?.();
			if (oldAnn) {
				oldAnn.end();
				await oldAnn.ended();
				// Allow TrackMux and AnnouncementWriter .then() listeners to delete
				// the old route and enqueue ANNOUNCE_END before ANNOUNCE_START.
				await Promise.resolve();
			}

			if (!this.#active || this.#curPS !== ps || this.#host.isClosed()) {
				return new PublicationClosedError();
			}

			const newAnn = this.#makeAnnouncement();
			this.#curAnn = newAnn;
			this.#stopAnn = newAnn.afterFunc(() => this.#onAnnouncementEnded(newAnn));
			await ps.mux.announce(newAnn, this.#handler);
			return undefined;
		});
	}

	/** Withdraw the announcement and release the underlying pooled session. */
	async close(): Promise<void> {
		this.#closedByUser = true;
		// Abort any in-flight acquireSession before awaiting #monitorDone so close
		// never deadlocks behind an ongoing GOAWAY migration.
		this.#abortController.abort();
		this.#resolveStop();
		await this.#monitorDone;
		this.#finish(undefined);
	}

	#makeAnnouncement(): Announcement {
		return new Announcement(this.broadcastPath, this.#stopPromise);
	}

	#onAnnouncementEnded(ann: Announcement): void {
		if (this.#active && this.#curAnn === ann) {
			this.#resolveSuperseded();
		}
	}

	#runOp<T>(fn: () => Promise<T>): Promise<T> {
		const res = this.#opChain.then(fn, fn);
		this.#opChain = res.then(() => undefined, () => undefined);
		return res;
	}

	async #monitor(): Promise<void> {
		while (this.#active) {
			const ps = this.#curPS;
			if (!ps) {
				return;
			}
			if (this.#host.isClosed()) {
				this.#finish(this.#closedByUser ? undefined : new ClientClosedError());
				return;
			}
			if (ps.draining) {
				try {
					await this.#runOp(() => this.#migrate(ps));
				} catch (err) {
					this.#finishMigrateErr(err);
					return;
				}
				continue;
			}

			const winner = await Promise.race([
				this.#stopPromise.then(() => "stop" as const),
				this.#supersededPromise.then(() => "superseded" as const),
				ps.goawayPromise.then(() => "goaway" as const),
				ps.session.closed.then(
					() => "closed" as const,
					() => "closed" as const,
				),
			]);

			switch (winner) {
				case "stop":
					this.#finish(this.#closedByUser ? undefined : new ClientClosedError());
					return;
				case "superseded":
					this.#finish(undefined);
					return;
				case "goaway":
					try {
						await this.#runOp(() => this.#migrate(ps));
					} catch (err) {
						this.#finishMigrateErr(err);
						return;
					}
					break;
				case "closed":
					if (ps.draining) {
						try {
							await this.#runOp(() => this.#migrate(ps));
						} catch (err) {
							this.#finishMigrateErr(err);
							return;
						}
						break;
					}
					this.#finish(
						this.#closedByUser
							? undefined
							: this.#host.isClosed()
							? new ClientClosedError()
							: new Error("moq: session closed"),
					);
					return;
				default: {
					const _: never = winner;
					return _;
				}
			}
		}
	}

	#finishMigrateErr(err: unknown): void {
		if (this.#closedByUser) {
			this.#finish(undefined);
			return;
		}
		if (this.#host.isClosed()) {
			this.#finish(new ClientClosedError());
			return;
		}
		this.#finish(err instanceof Error ? err : new Error(String(err)));
	}

	async #migrate(oldPS: PooledSession): Promise<void> {
		if (!this.#active || this.#curPS !== oldPS) {
			return;
		}
		const targetURI = oldPS.goawayURI !== "" ? oldPS.goawayURI : oldPS.key;
		const nextPS = await this.#host.acquireSession(
			targetURI,
			this.#abortController.signal,
		);
		if (
			!this.#active ||
			this.#closedByUser ||
			this.#host.isClosed() ||
			this.#curPS !== oldPS ||
			this.#abortController.signal.aborted
		) {
			this.#host.releaseSession(nextPS);
			return;
		}

		const oldAnn = this.#curAnn;
		const oldStop = this.#stopAnn;
		const newAnn = this.#makeAnnouncement();
		const newStop = newAnn.afterFunc(() => this.#onAnnouncementEnded(newAnn));
		this.#curPS = nextPS;
		this.#uri = nextPS.key;
		this.#curAnn = newAnn;
		this.#stopAnn = newStop;

		await nextPS.mux.announce(newAnn, this.#handler);
		oldStop?.();
		oldAnn?.end();
		this.#host.releaseSession(oldPS);
	}

	#finish(err: Error | undefined): void {
		if (!this.#active) {
			return;
		}
		this.#active = false;
		this.#err = err;
		const oldStop = this.#stopAnn;
		const oldAnn = this.#curAnn;
		const ps = this.#curPS;
		const stopClient = this.#stopClient;
		this.#stopAnn = undefined;
		this.#curAnn = undefined;
		this.#curPS = undefined;
		this.#stopClient = undefined;
		oldStop?.();
		oldAnn?.end();
		stopClient?.();
		if (ps) {
			this.#host.releaseSession(ps);
		}
		this.#abortController.abort();
		this.#resolveStop();
		this.#resolveEnded();
	}
}
