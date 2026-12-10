import {
	AnnounceRequestMessage,
	AuthErrorMessage,
	AuthMessage,
	DEFAULT_COST,
	FetchMessage,
	GoawayMessage,
	GroupMessage,
	NewSessionURITooLongError,
	ProbeLevels,
	ProbeMessage,
	readVarint,
	SetupMessage,
	SetupParamIDs,
	SubscribeMessage,
	TrackInfoMessage,
	TrackMessage,
	writeVarint,
} from "./internal/message/mod.ts";
import { EOFError } from "@okdaichi/golikejs/io";
import {
	ReceiveStream,
	Stream,
	StreamConn,
	StreamConnError,
	StreamConnErrorInfo,
	WebTransportStreamError,
} from "./internal/webtransport/mod.ts";
import { authStreamCancelled, AuthViolation, Credential, readAuthReply } from "./auth.ts";
import { Channel } from "@okdaichi/golikejs";
import { background, withCancelCause } from "@okdaichi/golikejs/context";
import type { CancelCauseFunc, Context } from "@okdaichi/golikejs/context";
import { AnnouncementReader, AnnouncementWriter } from "./announce_stream.ts";
import type { TrackPrefix } from "./track_prefix.ts";
import {
	readSubscribeResponse,
	ReceiveSubscribeStream,
	SendSubscribeStream,
} from "./subscribe_stream.ts";
import type { TrackConfig } from "./subscribe_stream.ts";
import { trackRangeToWire } from "./subscribe_stream.ts";
import { type BroadcastPath, validateBroadcastPath } from "./broadcast_path.ts";
import { TrackReader } from "./track_reader.ts";
import { TrackWriter } from "./track_writer.ts";
import { GroupReader, GroupWriter } from "./group_stream.ts";
import type { TrackMux } from "./track_mux.ts";
import { DefaultTrackMux } from "./track_mux.ts";
import { BiStreamTypes, UniStreamTypes } from "./stream_type.ts";
import { Queue } from "./internal/queue.ts";
import type { SubscribeID, TrackName } from "./alias.ts";
import { FetchRequest } from "./fetch.ts";
import type { FetchHandler } from "./fetch.ts";
import {
	AuthError,
	AuthNotSupportedError,
	GroupErrorCode,
	ProbeErrorCode,
	RedirectError,
	SessionErrorCode,
	StopRedirect,
	SubscribeErrorCode,
	TooManyRedirectsError,
} from "./error.ts";
import type { Redirect } from "./error.ts";
import type { MoqOptions } from "./options.ts";
import { defaultProbeIntervalMs, defaultProbeMaxAgeMs, defaultProbeMaxDelta } from "./options.ts";
import { ProbeResult } from "./probe.ts";
import { DEFAULT_TIMESCALE, type Info } from "./info.ts";

/** Stream reset for an unknown stream type (gomoqt's NOT_SUPPORTED, 0x45). */
const streamNotSupported = 0x45;
/** Stream reset for an implementation-specific failure (INTERNAL_ERROR, 0x0). */
const streamInternalError = 0x0;

function cancelStreamWithError(stream: Stream, code: number): void {
	stream.readable.cancel(code).catch(() => {});
	stream.writable.cancel(code).catch(() => {});
}

type TransportStats = {
	estimatedSendRate?: number | null;
	smoothedRtt?: number;
	bytesSent?: number;
	bytesReceived?: number;
};

type TransportStatsCapable = {
	getStats?: () => Promise<TransportStats>;
};

/**
 * A snapshot of statistics for a {@link Session}.
 * Fields are 0 when not yet measured or not available.
 */
export interface SessionStats {
	/** Estimated outbound bitrate in bits per second (0 until measured via probe). */
	estimatedBitrate: number;
	/** Smoothed round-trip time in milliseconds (0 when not available). */
	rtt: number;
	/** Total bytes sent on the underlying connection (0 when not available). */
	bytesSent: number;
	/** Total bytes received on the underlying connection (0 when not available). */
	bytesReceived: number;
}

/**
 * Why a {@link Session} closed, in MOQ terms (not the underlying transport's
 * close object). Resolved by {@link Session.closed}.
 */
export interface MOQCloseInfo {
	/**
	 * The MOQ {@link SessionErrorCode}: `NoError` (0) on a graceful close,
	 * the application code on {@link Session.closeWithError}, or a best-effort
	 * code for a peer/transport-initiated close.
	 */
	code: SessionErrorCode;
	/** A short MOQ-side description of the close. */
	reason: string;
}

/**
 * How many redirects in a row {@link Session.subscribe} follows for one
 * subscription when no `checkRedirect` is set.
 */
const defaultMaxRedirects = 2;

/**
 * The most redirects {@link Session.subscribe} follows for one subscription,
 * whatever `checkRedirect` says, so that publishers redirecting to each other
 * cannot loop.
 */
const maxRedirects = 10;

/** How long a publisher waits for the subscriber's SETUP before a redirect, as Go's default setup timeout. */
const peerSetupWaitMs = 5_000;

/** Options for constructing a {@link Session}. */
export interface SessionInit {
	/** The underlying WebTransport (or compatible) stream connection. */
	transport: StreamConn;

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

	/** MOQ tuning options (probe intervals, thresholds, etc.). */
	options?: MoqOptions;
}

/**
 * A single MOQ session over a WebTransport connection.
 *
 * Provides methods for publishing, subscribing, announcing, fetching,
 * and probing. Created via {@link Client.dial} or directly with a
 * {@link SessionInit}.
 */
export class Session {
	/** Resolves when the underlying transport is ready. */
	readonly ready: Promise<void>;
	/**
	 * Resolves with a MOQ-level {@link MOQCloseInfo} when the session
	 * terminates — whether via {@link close}, {@link closeWithError}, a
	 * peer-initiated close, or the transport dropping. Never rejects.
	 *
	 * Mirrors Go's `Session.Context().Done()`, giving consumers a single
	 * primitive to await for reconnect/cleanup. The underlying transport's
	 * raw close object is intentionally not exposed.
	 */
	readonly closed: Promise<MOQCloseInfo>;
	/**
	 * The negotiated MOQ protocol identifier, such as `moq-lite-06`.
	 *
	 * This is available after {@link ready} resolves and is useful for
	 * diagnostics and version-gated application behavior.
	 */
	get protocol(): string {
		// Read from the transport each time: WebTransport learns it only once
		// ready, after this session is constructed.
		return this.#webtransport.protocol;
	}
	#resolveClosed!: (info: MOQCloseInfo) => void;
	#webtransport: StreamConn;
	#ctx: Context;
	#cancelFunc: CancelCauseFunc;

	#wg: Promise<void>[] = [];
	#subscribeIDCounter: number = 0;

	/** The {@link TrackMux} used by this session for incoming track dispatch. */
	readonly mux: TrackMux;
	#fetchHandler?: FetchHandler;
	#onGoaway?: (newSessionURI: string) => void;

	#queues: Map<
		SubscribeID,
		Queue<[ReceiveStream, GroupMessage]>
	> = new Map();

	#outgoingProbeStream?: Stream;
	#outgoingProbeStreamClosed: boolean = false;
	#probeResponseChan: Channel<ProbeResult> = new Channel(1);

	#incomingProbeStream?: Stream;
	#probeTargetsChan: Channel<ProbeResult> = new Channel(1);

	#bitrateTracker: BitrateTracker;

	// The Probe capability level advertised in our SETUP.
	#localProbeLevel: number = ProbeLevels.None;
	// Resolves once the peer's SETUP message has been processed.
	#peerSetup: Promise<void>;
	#resolvePeerSetup!: () => void;
	#peerSetupReceived: boolean = false;
	// Whether the peer's SETUP said it follows SUBSCRIBE_REDIRECT.
	#peerFollowsRedirect: boolean = false;
	#peerProbeLevel: number = ProbeLevels.None;
	// The Hop ID and Cost the peer declared in its SETUP.
	#peerHopId: number = 0;
	#peerCost: number = DEFAULT_COST;
	// Set by the first GOAWAY; a second one is a protocol violation.
	#goawayReceived: boolean = false;

	// Decides which redirects subscribe follows; see SessionInit.checkRedirect.
	#checkRedirect?: (to: Redirect, via: Redirect[]) => Error | undefined;

	constructor(options: SessionInit) {
		this.#webtransport = options.transport;
		this.mux = options.mux ?? DefaultTrackMux;
		this.#fetchHandler = options.fetchHandler;
		this.#onGoaway = options.onGoaway;
		this.#checkRedirect = options.checkRedirect;

		this.#bitrateTracker = new BitrateTracker({
			intervalMs: options.options?.probeIntervalMs ?? defaultProbeIntervalMs,
			maxAgeMs: options.options?.probeMaxAgeMs ?? defaultProbeMaxAgeMs,
			maxDelta: options.options?.probeMaxDelta ?? defaultProbeMaxDelta,
		});

		const [ctx, cancel] = withCancelCause(background());
		this.#ctx = ctx;
		this.#cancelFunc = cancel;
		this.#peerSetup = new Promise<void>((resolve) => {
			this.#resolvePeerSetup = resolve;
		});
		this.closed = new Promise<MOQCloseInfo>((resolve) => {
			this.#resolveClosed = resolve;
		});
		this.ready = this.#setup();

		// Cancel the session context on an involuntary (peer/transport) close
		// and resolve `closed` with a MOQ-level description. A local close()/
		// closeWithError() resolves `closed` first, so its info wins; a later
		// resolve here is a no-op.
		const onTransportClosed = (info: WebTransportCloseInfo | undefined): void => {
			// Some runtimes close with no info at all.
			const unexpected = info?.closeCode === undefined && info?.reason === undefined;
			if (!this.#ctx.err()) {
				cancel(
					unexpected
						? new Error("webtransport: connection closed unexpectedly")
						: new StreamConnError(info as StreamConnErrorInfo, true),
				);
			}
			this.#resolveClosed({
				code: unexpected ? SessionErrorCode.InternalError : (info?.closeCode ?? 0),
				reason: unexpected ? "connection closed unexpectedly" : "session closed",
			});
		};
		this.#webtransport.closed.then(onTransportClosed, (reason) => {
			if (!this.#ctx.err()) {
				cancel(new Error(String(reason)));
			}
			this.#resolveClosed({
				code: SessionErrorCode.InternalError,
				reason: "connection closed unexpectedly",
			});
		});
	}

	async #setup(): Promise<void> {
		await this.#webtransport.ready;

		// Initialize bitrate tracker baseline after transport is ready
		const transport = this.#webtransport as unknown as TransportStatsCapable;
		if (transport.getStats) {
			const stats = await transport.getStats();
			this.#bitrateTracker.init(stats, Date.now());
			// The bitrate tracker can measure and report the current sending
			// rate, so advertise the Report capability in SETUP.
			this.#localProbeLevel = ProbeLevels.Report;
		}

		// Start listening for incoming streams
		this.#wg.push(this.#listenBiStreams());
		this.#wg.push(this.#listenUniStreams());

		// Advertise capabilities on the mandatory Setup Stream. WebTransport
		// carries the request path in its handshake URI, so no Path parameter.
		this.#wg.push(this.#openSetupStream());

		return;
	}

	async #openSetupStream(): Promise<void> {
		const [stream, openErr] = await this.#webtransport.openUniStream();
		if (openErr) {
			console.error("moq: failed to open setup stream:", openErr);
			return;
		}

		const [, typeErr] = await writeVarint(stream, UniStreamTypes.SetupStreamType);
		if (typeErr) {
			console.error("moq: failed to write setup stream type:", typeErr);
			await stream.cancel(streamInternalError).catch(() => {});
			return;
		}

		// This endpoint has no Hop ID (it is not a relay), so it sends no Hop
		// parameter, and no Cost: an absent Cost is the neutral default of 1.
		const sm = new SetupMessage({});
		if (this.#localProbeLevel !== ProbeLevels.None) {
			sm.addProbe(this.#localProbeLevel);
		}
		// subscribe follows SUBSCRIBE_REDIRECT.
		sm.addRedirect();
		const err = await sm.encode(stream);
		if (err) {
			console.error("moq: failed to send SETUP message:", err);
			await stream.cancel(streamInternalError).catch(() => {});
			return;
		}

		// The opener sends a single SETUP message and immediately FINs.
		await stream.close().catch(() => {});
	}

	async #handleSetupStream(stream: ReceiveStream): Promise<void> {
		// A protocol violation terminates the session. closeWithError joins the
		// listen loops (via #wg), and this handler runs inside one of them, so
		// the close must be fire-and-forget — awaiting it would deadlock.
		const violate = (reason: string): void => {
			this.closeWithError(SessionErrorCode.ProtocolViolation, reason).catch(() => {});
		};

		if (this.#peerSetupReceived) {
			// A second Setup Stream is a protocol violation.
			violate("duplicate setup stream");
			return;
		}
		this.#peerSetupReceived = true;

		const sm = new SetupMessage({});
		const err = await sm.decode(stream);
		if (err) {
			violate("malformed SETUP message");
			return;
		}

		// A server MUST NOT send a Path parameter.
		if (sm.path() !== undefined) {
			violate("server sent Path parameter");
			return;
		}
		// Only a client sends the Role parameter (moq-lite-06 §7.3.3).
		if (sm.has(SetupParamIDs.Role)) {
			violate("server sent Role parameter");
			return;
		}

		this.#peerProbeLevel = sm.probeLevel();
		this.#peerFollowsRedirect = sm.followsRedirect();
		this.#peerHopId = sm.hopId();
		this.#peerCost = sm.cost();
		this.#resolvePeerSetup();
	}

	/**
	 * Send a target bitrate hint to the publisher and return a channel that
	 * receives measured bitrates reported by the publisher.
	 * Calling `probe` again on the same session updates the target bitrate;
	 * the same {@link AsyncGenerator} is returned on subsequent calls.
	 * The generator ends when the session terminates.
	 *
	 * Mirrors Go's `Session.Probe(targetBitrate uint64) (<-chan ProbeResult, error)`.
	 *
	 * @param targetBitrate - Target bitrate hint in bits per second.
	 * @returns The shared result channel, or an Error if the stream cannot be opened.
	 */
	async probe(
		targetBitrate: number,
	): Promise<[AsyncGenerator<ProbeResult>, undefined] | [undefined, Error]> {
		if (this.#ctx.err()) {
			return [undefined, new Error("session is closing")];
		}

		// The publisher advertises its Probe capability in SETUP; a subscriber
		// MUST consult it before relying on a Probe Stream.
		await Promise.race([this.#peerSetup, this.#ctx.done()]);
		if (this.#ctx.err()) {
			return [undefined, new Error("session is closing")];
		}
		if (this.#peerProbeLevel === ProbeLevels.None) {
			return [undefined, new Error("moq: peer does not support probing")];
		}

		if (!this.#outgoingProbeStream || this.#outgoingProbeStreamClosed) {
			const [stream, openErr] = await this.#webtransport.openStream();
			if (openErr) {
				console.error("moq: failed to open probe stream:", openErr);
				return [undefined, openErr];
			}

			const [, err] = await writeVarint(stream.writable, BiStreamTypes.ProbeStreamType);
			if (err) {
				console.error("moq: failed to open probe stream:", err);
				cancelStreamWithError(stream, ProbeErrorCode.Internal);
				return [undefined, err];
			}

			this.#outgoingProbeStream = stream;
			this.#outgoingProbeStreamClosed = false;
			this.#readProbeResponses(stream).catch((err) => {
				console.warn("moq: probe stream reader failed:", err);
			});
		}

		const stream = this.#outgoingProbeStream!;
		const req = new ProbeMessage({ bitrate: targetBitrate });
		const err = await req.encode(stream.writable);
		if (err) {
			console.error("moq: failed to send PROBE message:", err);
			cancelStreamWithError(stream, ProbeErrorCode.Internal);
			return [undefined, err];
		}

		return [
			this.#probeResponseChan[Symbol.asyncIterator]() as AsyncGenerator<ProbeResult>,
			undefined,
		];
	}

	/**
	 * Returns a channel that yields the latest target bitrate hints sent by
	 * the subscriber via PROBE messages.
	 * The generator ends when the session terminates.
	 *
	 * Mirrors Go's `Session.ProbeTargets() <-chan ProbeResult`.
	 */
	probeTargets(): AsyncGenerator<ProbeResult> {
		return this.#probeTargetsChan[Symbol.asyncIterator]() as AsyncGenerator<ProbeResult>;
	}

	async #readProbeResponses(stream: Stream): Promise<void> {
		try {
			for (;;) {
				const rsp = new ProbeMessage({});
				const err = await rsp.decode(stream.readable);
				if (err) {
					if (err instanceof EOFError) {
						return;
					}
					throw err;
				}

				this.#bitrateTracker.record(rsp.bitrate, Date.now());

				// Notify any active probe() calls of the new measurement result.
				this.#probeResponseChan.tryReceive(); // drop old
				this.#probeResponseChan.trySend({ bitrate: rsp.bitrate });
			}
		} catch (err) {
			if (!this.#ctx.err()) {
				console.warn(`moq: probe stream error: ${err}`);
				cancelStreamWithError(stream, ProbeErrorCode.Internal);
			}
		} finally {
			this.#outgoingProbeStreamClosed = true;
			if (this.#outgoingProbeStream === stream) {
				this.#outgoingProbeStream = undefined;
			}
		}
	}

	/**
	 * Request announcements matching the given prefix.
	 * @param prefix - Track prefix to filter announcements (e.g. `"/"`)
	 * @returns An {@link AnnouncementReader} that yields matching announcements.
	 */
	async acceptAnnounce(
		prefix: TrackPrefix,
	): Promise<[AnnouncementReader, undefined] | [undefined, Error]> {
		const [stream, openErr] = await this.#webtransport.openStream();
		if (openErr) {
			console.error("moq: failed to open announce stream:", openErr);
			return [undefined, openErr];
		}
		// Send STREAM_TYPE
		let [, err] = await writeVarint(
			stream.writable,
			BiStreamTypes.AnnounceStreamType,
		);
		if (err) {
			console.error("moq: failed to open announce stream:", err);
			return [undefined, err];
		}

		// Send ANNOUNCE_REQUEST message
		const req = new AnnounceRequestMessage({ prefix });
		err = await req.encode(stream.writable);
		if (err) {
			console.error("moq: failed to send ANNOUNCE_REQUEST message:", err);
			return [undefined, err];
		}

		// debug log removed

		return [
			new AnnouncementReader(this.#ctx, stream, req, {
				peerCost: async () => (await this.#waitPeerSetup()) ? this.#peerCost : DEFAULT_COST,
				onProtocolViolation: (reason) => {
					this.closeWithError(SessionErrorCode.ProtocolViolation, reason).catch(() => {});
				},
			}),
			undefined,
		];
	}

	// Waits for the peer's SETUP, up to peerSetupWaitMs, and reports whether it
	// arrived. The session ending also ends the wait.
	async #waitPeerSetup(): Promise<boolean> {
		if (this.#peerSetupReceived) {
			await Promise.race([this.#peerSetup, this.#ctx.done()]);
			return !this.#ctx.err();
		}
		let timer: ReturnType<typeof setTimeout> | undefined;
		let processed = false;
		const setup = this.#peerSetup.then(() => {
			processed = true;
		});
		const timeout = new Promise<void>((resolve) => {
			timer = setTimeout(resolve, peerSetupWaitMs);
		});
		await Promise.race([setup, this.#ctx.done(), timeout]);
		clearTimeout(timer);
		return processed;
	}

	/**
	 * Subscribe to a track and receive its groups.
	 * @param path - Broadcast path (e.g. `"/broadcast"`).
	 * @param name - Track name within the broadcast.
	 * @param config - Optional subscriber-side configuration.
	 * @returns A {@link TrackReader} for consuming groups.
	 *
	 * A publisher may answer with a redirect instead. `subscribe` follows one
	 * to another track on this session by itself, as the `checkRedirect`
	 * option allows (by default up to two in a row), and returns the reader of
	 * the track it ended at: its `broadcastPath` and `trackName` say which. A
	 * redirect to another session, which the caller connects to, returns a
	 * {@link RedirectError}; so does one `checkRedirect` refused, with its
	 * error, or a {@link TooManyRedirectsError}, as the cause.
	 */
	subscribe(
		path: BroadcastPath,
		name: TrackName,
		config?: TrackConfig,
	): Promise<[TrackReader, undefined] | [undefined, Error]> {
		return this.#subscribe(path, name, config, []);
	}

	// #subscribe is subscribe after following the redirects in via.
	async #subscribe(
		path: BroadcastPath,
		name: TrackName,
		config: TrackConfig | undefined,
		via: Redirect[],
	): Promise<[TrackReader, undefined] | [undefined, Error]> {
		const subscribeId = this.#subscribeIDCounter++;
		// Check for subscribe ID collision
		if (this.#queues.has(subscribeId)) {
			// Subscribe ID collision, should not happen
			// This is handled as a panic

			throw new Error(
				`moq: subscribe ID duplicate for subscribe ID ${subscribeId}`,
			);
		}
		const [stream, openErr] = await this.#webtransport.openStream();
		if (openErr) {
			console.error("moq: failed to open subscribe stream:", openErr);
			return [undefined, openErr];
		}
		// Send STREAM_TYPE
		let [, err] = await writeVarint(
			stream.writable,
			BiStreamTypes.SubscribeStreamType,
		);
		if (err) {
			console.error("moq: failed to open subscribe stream:", err);
			return [undefined, err];
		}

		// Send SUBSCRIBE message
		const req = new SubscribeMessage({
			subscribeId: subscribeId,
			broadcastPath: path,
			trackName: name,
			subscriberPriority: config?.priority ?? 0,
			subscriberMaxAge: config?.maxAge ?? 0,
			...(config ? trackRangeToWire(config) : {}),
		});
		err = await req.encode(stream.writable);
		if (err) {
			console.error("moq: failed to send SUBSCRIBE message:", err);
			return [undefined, err];
		}

		// Add queue for incoming group streams
		const queue = new Queue<[ReceiveStream, GroupMessage]>();
		this.#queues.set(subscribeId, queue);

		// Read the first response: SUBSCRIBE_OK resolves the start group;
		// SUBSCRIBE_END without a preceding OK means the track has already
		// ended with no matching groups.
		const [resp, respErr] = await readSubscribeResponse(stream.readable);
		if (respErr) {
			console.error("moq: failed to read SUBSCRIBE response:", respErr);
			return [undefined, respErr];
		}
		if (resp.redirect) {
			// The publisher answered and ended the stream. Close our side, stop
			// reading, and cancel any group a publisher sent anyway, so the
			// streams complete.
			this.#queues.delete(subscribeId);
			queue.close();
			const early = await queue.drain();
			await Promise.all([
				stream.writable.close().catch(() => {}),
				stream.readable.cancel(SubscribeErrorCode.InternalError).catch(() => {}),
				...early.map(([group]) =>
					group.cancel(GroupErrorCode.SubscribeCanceled).catch(() => {})
				),
			]);
			const history = via.length === 0
				? [{ uri: "", broadcastPath: path, trackName: name }]
				: via;
			return this.#followRedirect(
				{
					uri: resp.redirect.connectUri,
					broadcastPath: resp.redirect.broadcastPath,
					trackName: resp.redirect.trackName,
				},
				config,
				history,
			);
		}
		if (!resp.ok && !resp.end) {
			const dropErr = new Error("moq: unexpected SUBSCRIBE_DROP message before SUBSCRIBE_OK");
			console.error(dropErr.message);
			return [undefined, dropErr];
		}

		const subscribeStream = new SendSubscribeStream(
			this.#ctx,
			stream,
			req,
			resp.ok,
			resp.end,
		);

		subscribeStream.onProtocolViolation = (reason) => {
			this.closeWithError(SessionErrorCode.ProtocolViolation, reason).catch(() => {});
		};
		// Start background reading of subscribe responses (Ok updates, Drops)
		subscribeStream.readSubscribeResponses();

		const track = new TrackReader(
			path,
			name,
			subscribeStream,
			queue,
			() => {
				this.#queues.delete(req.subscribeId);
				queue.close();
			},
		);

		return [track, undefined];
	}

	// #followRedirect subscribes where a publisher redirected a subscription,
	// when it is on this session and checkRedirect allows it. via begins with
	// the initial subscription followed by each redirect already followed.
	#followRedirect(
		to: Redirect,
		config: TrackConfig | undefined,
		via: Redirect[],
	): Promise<[TrackReader, undefined] | [undefined, Error]> {
		if (to.uri !== "") {
			return Promise.resolve([undefined, new RedirectError(to)]);
		}
		const followed = via.length - 1;
		let refusal: Error | undefined;
		if (followed >= maxRedirects) {
			refusal = new TooManyRedirectsError();
		} else if (this.#checkRedirect) {
			// A copy, so checkRedirect cannot change the history it is judged by.
			refusal = this.#checkRedirect({ ...to }, via.map((v) => ({ ...v })));
		} else if (followed >= defaultMaxRedirects) {
			refusal = new TooManyRedirectsError();
		}
		if (refusal === StopRedirect) {
			return Promise.resolve([undefined, new RedirectError(to)]);
		}
		if (refusal) {
			return Promise.resolve([undefined, new RedirectError(to, refusal)]);
		}
		if (!to.broadcastPath.startsWith("/")) {
			return Promise.resolve([
				undefined,
				new RedirectError(to, new Error(`moq: invalid redirect path: ${to.broadcastPath}`)),
			]);
		}
		return this.#subscribe(to.broadcastPath as BroadcastPath, to.trackName, config, [
			...via,
			to,
		]);
	}

	async fetch(
		req: FetchRequest,
	): Promise<[GroupReader, undefined] | [undefined, Error]> {
		const [stream, openErr] = await this.#webtransport.openStream();
		if (openErr) {
			console.error("moq: failed to open fetch stream:", openErr);
			return [undefined, openErr];
		}

		// Send STREAM_TYPE
		let [, err] = await writeVarint(
			stream.writable,
			BiStreamTypes.FetchStreamType,
		);
		if (err) {
			console.error("moq: failed to write fetch stream type:", err);
			return [undefined, err];
		}

		// Send FETCH message
		const msg = new FetchMessage({
			broadcastPath: req.broadcastPath,
			trackName: req.trackName,
			priority: req.priority,
			groupSequence: req.groupSequence,
		});
		err = await msg.encode(stream.writable);
		if (err) {
			console.error("moq: failed to encode FETCH message:", err);
			return [undefined, err];
		}

		const group = new GroupReader(
			this.#ctx,
			stream.readable,
			// A fetch asks for the whole group, so it starts at frame 0.
			new GroupMessage({ sequence: req.groupSequence }),
		);

		// Cancel the group when the request is done
		req.done().then(() => {
			group.cancel(GroupErrorCode.SubscribeCanceled);
		}).catch(() => {});

		return [group, undefined];
	}

	/**
	 * Presents token to the peer on a new Auth Stream and waits for its first
	 * answer. An empty token presents the credential the connection itself
	 * carried. Returns an {@link AuthError} when the peer refuses the token, and
	 * an {@link AuthNotSupportedError} when the peer does not support the Auth
	 * Stream. The grant lasts until {@link Credential.close} withdraws the
	 * token, the peer revokes it, or the session ends. `signal`, when it
	 * settles first, abandons the wait for the answer.
	 *
	 * Mirrors Go's `Session.Auth(ctx, token) (*Credential, error)`.
	 */
	async auth(
		token: Uint8Array = new Uint8Array(0),
		signal?: Promise<void>,
	): Promise<[Credential, undefined] | [undefined, Error]> {
		if (this.#ctx.err()) {
			return [undefined, new Error("session is closing")];
		}

		const [stream, openErr] = await this.#webtransport.openStream();
		if (openErr) {
			return [undefined, openErr];
		}

		let [, err] = await writeVarint(stream.writable, BiStreamTypes.AuthStreamType);
		if (!err) {
			err = await new AuthMessage({ token }).encode(stream.writable);
		}
		if (err) {
			cancelStreamWithError(stream, authStreamCancelled);
			return [undefined, err];
		}

		const violate = (reason: string): void => {
			this.closeWithError(SessionErrorCode.ProtocolViolation, reason).catch(() => {});
		};
		let abandoned = false;
		signal?.then(() => {
			abandoned = true;
			cancelStreamWithError(stream, authStreamCancelled);
		}, () => {});
		const [grant, replyErr] = await readAuthReply(stream);
		if (abandoned) {
			return [undefined, new Error("moq: auth abandoned")];
		}
		if (replyErr) {
			cancelStreamWithError(stream, authStreamCancelled);
			if (replyErr instanceof AuthError) {
				return [undefined, replyErr];
			}
			if (replyErr instanceof WebTransportStreamError) {
				return [undefined, new AuthNotSupportedError()];
			}
			if (replyErr instanceof EOFError) {
				return [undefined, new Error("moq: auth ended", { cause: replyErr })];
			}
			if (replyErr instanceof AuthViolation) {
				violate(replyErr.message);
			}
			return [undefined, replyErr];
		}

		return [new Credential(stream, grant, this.#ctx, violate), undefined];
	}

	// handleAuthStream answers a token the peer presents. This endpoint verifies
	// no tokens, so it refuses each with NOT_SUPPORTED, as a Go session with no
	// AuthHandler does. A malformed AUTH is a protocol violation.
	async #handleAuthStream(stream: Stream): Promise<void> {
		const decodeErr = await new AuthMessage().decode(stream.readable);
		if (decodeErr) {
			cancelStreamWithError(stream, authStreamCancelled);
			if (
				!(decodeErr instanceof EOFError) && !(decodeErr instanceof WebTransportStreamError)
			) {
				this.closeWithError(
					SessionErrorCode.ProtocolViolation,
					`AUTH: ${decodeErr.message}`,
				).catch(() => {});
			}
			return;
		}
		const err = await new AuthErrorMessage({
			code: SessionErrorCode.NotSupported,
			reason: "tokens are not verified in band",
		}).encode(stream.writable);
		if (err) {
			cancelStreamWithError(stream, authStreamCancelled);
			return;
		}
		await stream.writable.close().catch(() => {});
		await stream.readable.cancel(authStreamCancelled).catch(() => {});
	}

	/**
	 * Request a track's immutable publisher properties (TRACK_INFO) over a
	 * Track Stream, including the timescale needed to interpret frame
	 * timestamps. The returned properties are fixed for the lifetime of the
	 * track and should be cached by the caller.
	 *
	 * Mirrors Go's `Session.TrackInfo(ctx, path, name) (*PublishInfo, error)`.
	 */
	async trackInfo(
		path: BroadcastPath,
		name: TrackName,
	): Promise<[Info, undefined] | [undefined, Error]> {
		if (this.#ctx.err()) {
			return [undefined, new Error("session is closing")];
		}

		const [stream, openErr] = await this.#webtransport.openStream();
		if (openErr) {
			console.error("moq: failed to open track stream:", openErr);
			return [undefined, openErr];
		}

		let [, err] = await writeVarint(stream.writable, BiStreamTypes.TrackStreamType);
		if (err) {
			cancelStreamWithError(stream, streamInternalError);
			return [undefined, err];
		}

		const req = new TrackMessage({ broadcastPath: path, trackName: name });
		err = await req.encode(stream.writable);
		if (err) {
			cancelStreamWithError(stream, streamInternalError);
			return [undefined, err];
		}

		const rsp = new TrackInfoMessage({});
		err = await rsp.decode(stream.readable);
		if (err) {
			cancelStreamWithError(stream, streamInternalError);
			return [undefined, err];
		}

		await stream.writable.close().catch(() => {});

		if (rsp.timescale === 0) {
			// moq-lite-06 §7.12: reset the stream with a protocol violation.
			cancelStreamWithError(stream, SubscribeErrorCode.InvalidRange);
			return [undefined, new Error("moq: received TRACK_INFO with zero Timescale")];
		}

		return [{
			priority: rsp.publisherPriority,
			maxAge: rsp.publisherMaxAge,
			timescale: rsp.timescale,
		}, undefined];
	}

	async #handleTrackStream(stream: Stream): Promise<void> {
		const req = new TrackMessage({});
		const err = await req.decode(stream.readable);
		if (err) {
			console.error("Failed to decode TrackMessage:", err);
			cancelStreamWithError(stream, streamInternalError);
			return;
		}

		const info = this.mux.trackInfo(
			validateBroadcastPath(req.broadcastPath),
			req.trackName,
		);
		if (info === undefined) {
			// Unknown track: reset the stream.
			cancelStreamWithError(stream, SubscribeErrorCode.TrackNotFound);
			return;
		}

		const rsp = new TrackInfoMessage({
			publisherPriority: info.priority,
			publisherMaxAge: info.maxAge,
			timescale: info.timescale === 0 ? DEFAULT_TIMESCALE : info.timescale,
		});
		const encErr = await rsp.encode(stream.writable);
		if (encErr) {
			console.error("moq: failed to encode TRACK_INFO message:", encErr);
			cancelStreamWithError(stream, streamInternalError);
			return;
		}

		// The publisher FINs immediately after TRACK_INFO.
		await stream.writable.close().catch(() => {});
	}

	async #handleGroupStream(reader: ReceiveStream): Promise<void> {
		const req = new GroupMessage({});
		const err = await req.decode(reader);
		if (err) {
			console.error("Failed to decode GroupMessage:", err);
			return;
		}

		// debug log removed

		const queue = this.#queues.get(req.subscribeId);
		if (!queue) {
			await reader.cancel(GroupErrorCode.SubscribeCanceled);
			return;
		}
		try {
			if (!await queue.tryEnqueue([reader, req])) {
				await reader.cancel(GroupErrorCode.SubscribeCanceled);
			}
		} catch (e) {
			console.error(
				`moq: failed to enqueue group for subscribe ID ${req.subscribeId}:`,
				e,
			);
		}
	}

	async #handleSubscribeStream(stream: Stream): Promise<void> {
		const req = new SubscribeMessage({});
		const reqErr = await req.decode(stream.readable);
		if (reqErr) {
			console.error("Failed to decode SubscribeMessage:", reqErr);
			return;
		}

		const subscribeStream = new ReceiveSubscribeStream(this.#ctx, stream, req);
		if (subscribeStream.validateRange()) {
			// moq-lite-06 §3.6: a protocol violation that resets the stream.
			await subscribeStream.closeWithError(SubscribeErrorCode.InvalidRange);
			return;
		}

		const path = validateBroadcastPath(req.broadcastPath);
		const trackWriter = new TrackWriter(
			path,
			req.trackName,
			subscribeStream,
			this.#webtransport.openUniStream.bind(this.#webtransport),
			(signal) => this.#followsRedirect(signal),
			// Max Age is measured in the track's own timestamps.
			this.mux.trackInfo(path, req.trackName)?.timescale || DEFAULT_TIMESCALE,
		);

		await this.mux.serveTrack(trackWriter);
	}

	// #followsRedirect reports whether the peer advertised that it follows
	// SUBSCRIBE_REDIRECT, waiting for its SETUP for up to peerSetupWaitMs. A
	// peer that sent none in that time has not said so. The session ending, or
	// signal aborting, ends the wait with an error instead.
	async #followsRedirect(
		signal: AbortSignal,
	): Promise<readonly [boolean, undefined] | readonly [undefined, Error]> {
		// #peerSetup resolves once the SETUP is processed, not when it starts
		// arriving, so wait on it rather than on #peerSetupReceived.
		let processed = false;
		const setup = this.#peerSetup.then(() => {
			processed = true;
		});
		let timer: ReturnType<typeof setTimeout> | undefined;
		const timeout = new Promise<void>((resolve) => {
			timer = setTimeout(resolve, peerSetupWaitMs);
		});
		let onAbort: (() => void) | undefined;
		const aborted = new Promise<void>((resolve) => {
			onAbort = () => resolve();
			if (signal.aborted) resolve();
			else signal.addEventListener("abort", onAbort, { once: true });
		});
		await Promise.race([setup, this.#ctx.done(), timeout, aborted]);
		clearTimeout(timer);
		if (onAbort) signal.removeEventListener("abort", onAbort);

		if (processed) {
			return [this.#peerFollowsRedirect, undefined];
		}
		const sessionErr = this.#ctx.err();
		if (sessionErr !== undefined) {
			return [undefined, sessionErr];
		}
		if (signal.aborted) {
			const reason: unknown = signal.reason;
			return [
				undefined,
				reason instanceof Error ? reason : new Error("moq: redirect aborted"),
			];
		}
		return [false, undefined];
	}

	async #handleAnnounceStream(stream: Stream): Promise<void> {
		const req = new AnnounceRequestMessage({});
		const err = await req.decode(stream.readable);
		if (err) {
			console.error("Failed to decode AnnounceRequestMessage:", err);
			return;
		}

		// debug log removed

		// A path through the Hop ID the peer declared in its SETUP is never
		// advertised to it (moq-lite-06 §5.1.1.1), so the SETUP is waited for.
		await this.#waitPeerSetup();
		const aw = new AnnouncementWriter(this.#ctx, stream, req, this.#peerHopId);

		await this.mux.serveAnnouncement(aw, aw.prefix);
	}

	async #handleProbeStream(stream: Stream): Promise<void> {
		const quic = this.#webtransport as unknown as TransportStatsCapable;

		// We did not advertise the Probe capability; the spec requires
		// resetting a Probe Stream we cannot serve. Use NotSupported so a
		// subscriber can distinguish it from an internal fault (matches Go).
		if (this.#localProbeLevel === ProbeLevels.None) {
			cancelStreamWithError(stream, ProbeErrorCode.NotSupported);
			return;
		}

		if (this.#incomingProbeStream && this.#incomingProbeStream !== stream) {
			cancelStreamWithError(this.#incomingProbeStream, ProbeErrorCode.Internal);
		}
		this.#incomingProbeStream = stream;

		if (quic.getStats) {
			this.#bitrateTracker.monitor(this.#ctx, quic, async (bitrate, rtt) => {
				const rsp = new ProbeMessage({ bitrate, rtt });
				const err = await rsp.encode(stream.writable);
				if (err) {
					cancelStreamWithError(stream, ProbeErrorCode.Internal);
					return;
				}
			}).catch((err) => {
				console.warn(`moq: probe detection failed: ${err}`);
			});
		}

		try {
			for (;;) {
				const req = new ProbeMessage({});
				const err = await req.decode(stream.readable);
				if (err) {
					if (err instanceof EOFError) {
						return;
					}
					throw err;
				}

				// Notify publisher-side consumers of the new target bitrate.
				this.#probeTargetsChan.tryReceive(); // drop old
				this.#probeTargetsChan.trySend({ bitrate: req.bitrate });

				let bitrate = 0;
				if (quic.getStats) {
					const stats = await quic.getStats();
					bitrate = stats.estimatedSendRate ?? 0;
				}

				const rsp = new ProbeMessage({ bitrate, rtt: req.rtt });
				const encErr = await rsp.encode(stream.writable);
				if (encErr) {
					throw encErr;
				}
			}
		} catch (err) {
			if (!this.#ctx.err()) {
				console.warn(`moq: probe stream error: ${err}`);
				cancelStreamWithError(stream, ProbeErrorCode.Internal);
			}
		} finally {
			if (this.#incomingProbeStream === stream) {
				this.#incomingProbeStream = undefined;
			}
		}
	}

	async #handleFetchStream(stream: Stream): Promise<void> {
		const handler = this.#fetchHandler;
		if (!handler) {
			cancelStreamWithError(stream, GroupErrorCode.InternalError);
			return;
		}

		const fm = new FetchMessage({});
		const err = await fm.decode(stream.readable);
		if (err) {
			console.error("Failed to decode FetchMessage:", err);
			cancelStreamWithError(stream, GroupErrorCode.InternalError);
			return;
		}

		const [fetchCtx, cancelFetch] = withCancelCause(this.#ctx);

		const req = new FetchRequest({
			broadcastPath: validateBroadcastPath(fm.broadcastPath),
			trackName: fm.trackName,
			priority: fm.priority,
			groupSequence: fm.groupSequence,
			done: fetchCtx.done(),
		});
		if (fm.frameEnd !== 0 && fm.frameEnd <= fm.frameStart) {
			// moq-lite-06 §7.16: a Frame End below Frame Start is a protocol
			// violation.
			cancelFetch(undefined);
			cancelStreamWithError(stream, GroupErrorCode.InvalidRange);
			return;
		}

		const group = new GroupWriter(
			fetchCtx,
			stream.writable,
			new GroupMessage({ sequence: fm.groupSequence, frameStart: fm.frameStart }),
			{ frameEnd: fm.frameEnd },
		);

		try {
			await handler.serveFetch(group, req);
		} catch (e) {
			console.error("moq: fetch handler error:", e);
			await group.cancel(GroupErrorCode.InternalError).catch(() => {});
		} finally {
			cancelFetch(undefined);
		}
	}

	async #handleGoawayStream(stream: Stream): Promise<void> {
		const violate = (reason: string): void => {
			this.closeWithError(SessionErrorCode.ProtocolViolation, reason).catch(() => {});
		};
		// moq-lite-06 §7.18: more than one GOAWAY is a protocol violation.
		if (this.#goawayReceived) {
			violate("duplicate GOAWAY");
			return;
		}
		this.#goawayReceived = true;

		const gm = new GoawayMessage({});
		const err = await gm.decode(stream.readable);
		if (err) {
			if (err instanceof NewSessionURITooLongError) {
				violate("GOAWAY new session URI too long");
				return;
			}
			console.error("Failed to decode GoawayMessage:", err);
			return;
		}

		if (this.#onGoaway) {
			this.#onGoaway(gm.newSessionURI);
		}
	}

	/** Reads a bidirectional stream's type and serves it; a stream that ends first is dropped. */
	async #serveBiStream(stream: Stream): Promise<void> {
		const [num, , err] = await readVarint(stream.readable);
		if (err) {
			console.error("Failed to read from bidirectional stream:", err);
			return;
		}

		switch (num) {
			case BiStreamTypes.SubscribeStreamType:
				return this.#handleSubscribeStream(stream);
			case BiStreamTypes.AnnounceStreamType:
				return this.#handleAnnounceStream(stream);
			case BiStreamTypes.FetchStreamType:
				return this.#handleFetchStream(stream);
			case BiStreamTypes.ProbeStreamType:
				return this.#handleProbeStream(stream);
			case BiStreamTypes.GoawayStreamType:
				return this.#handleGoawayStream(stream);
			case BiStreamTypes.TrackStreamType:
				return this.#handleTrackStream(stream);
			case BiStreamTypes.AuthStreamType:
				return this.#handleAuthStream(stream);
			default:
				// Unknown stream types are reset, never fatal: it is how an
				// extension stream fails against a peer without it.
				cancelStreamWithError(stream, streamNotSupported);
		}
	}

	/** Reads a unidirectional stream's type and serves it; a stream that ends first is dropped. */
	async #serveUniStream(stream: ReceiveStream): Promise<void> {
		const [num, , err] = await readVarint(stream);
		if (err) {
			console.error("Failed to read from unidirectional stream:", err);
			return;
		}

		switch (num) {
			case UniStreamTypes.GroupStreamType:
				return this.#handleGroupStream(stream);
			case UniStreamTypes.SetupStreamType:
				return this.#handleSetupStream(stream);
			default:
				stream.cancel(streamNotSupported).catch(() => {});
		}
	}

	async #listenBiStreams(): Promise<void> {
		const pendingHandles: Promise<void>[] = [];
		try {
			while (true) {
				const [stream, acceptErr] = await this.#webtransport.acceptStream();
				if (acceptErr) {
					// Only log as error if session is not closing
					if (!this.#ctx.err()) {
						console.error("Bidirectional stream closed", acceptErr);
					}
					break;
				}
				// Each stream reads its own type, so one that is slow to send it
				// does not hold up the streams accepted after it.
				pendingHandles.push(
					this.#serveBiStream(stream).catch((e) =>
						console.error("Error serving bidirectional stream:", e)
					),
				);
			}
		} catch (error) {
			if (error instanceof Error && error.message === "timed out") {
				// expected
			} else {
				console.error("Error in listenBiStreams:", error);
			}
			return;
		} finally {
			if (pendingHandles.length > 0) {
				await Promise.allSettled(pendingHandles);
			}
		}
	}

	async #listenUniStreams(): Promise<void> {
		const pendingHandles: Promise<void>[] = [];
		try {
			while (true) {
				const [stream, acceptErr] = await this.#webtransport.acceptUniStream();
				if (acceptErr) {
					if (!this.#ctx.err()) {
						console.error("Unidirectional stream closed", acceptErr);
					}
					break;
				}
				// Each stream reads its own type, so one that is slow to send it
				// does not hold up the streams accepted after it.
				pendingHandles.push(
					this.#serveUniStream(stream).catch((e) =>
						console.error("Error serving unidirectional stream:", e)
					),
				);
			}
		} catch (error) {
			if (error instanceof Error && error.message === "timed out") {
				// expected
			} else {
				console.error("Error in listenUniStreams:", error);
			}
			return;
		} finally {
			if (pendingHandles.length > 0) {
				await Promise.allSettled(pendingHandles);
			}
		}
	}

	/**
	 * Returns a snapshot of current session statistics.
	 *
	 * Mirrors Go's `Session.Stats() SessionStats`.
	 * RTT, bytes sent/received are populated from the underlying transport's
	 * `getStats()` when available (standard WebTransport API); all fields
	 * default to `0` when not yet measured or not supported.
	 *
	 * @returns A {@link SessionStats} snapshot.
	 */
	async getStats(): Promise<SessionStats> {
		const stats: SessionStats = {
			estimatedBitrate: this.#bitrateTracker.estimatedBitrate,
			rtt: 0,
			bytesSent: 0,
			bytesReceived: 0,
		};

		const transport = this.#webtransport as unknown as TransportStatsCapable;
		if (transport.getStats) {
			const wtStats = await transport.getStats();
			stats.rtt = wtStats.smoothedRtt ?? 0;
			stats.bytesSent = wtStats.bytesSent ?? 0;
			stats.bytesReceived = wtStats.bytesReceived ?? 0;
		}

		return stats;
	}

	/** Gracefully close the session. */
	async close(): Promise<void> {
		if (this.#ctx.err()) {
			return;
		}

		// Cancel context first to signal shutdown to all listeners
		this.#cancelFunc(new Error("session closing"));
		this.#resolveClosed({ code: SessionErrorCode.NoError, reason: "No Error" });

		this.#webtransport.close({
			closeCode: 0x0, // Normal closure
			reason: "No Error",
		});

		if (this.#incomingProbeStream) {
			cancelStreamWithError(this.#incomingProbeStream, ProbeErrorCode.Internal);
		}
		if (this.#outgoingProbeStream) {
			cancelStreamWithError(this.#outgoingProbeStream, ProbeErrorCode.Internal);
		}

		this.#probeResponseChan.close();
		this.#probeTargetsChan.close();

		try {
			await Promise.allSettled(this.#wg);
		} catch (_e) {
			// ignore
		}
		this.#wg = [];
	}

	/**
	 * Close the session with an application-level error.
	 * @param code - Error code sent to the peer.
	 * @param message - Human-readable reason.
	 */
	async closeWithError(code: number, message: string): Promise<void> {
		if (this.#ctx.err()) {
			return;
		}

		// Cancel context first to signal shutdown to all listeners
		this.#cancelFunc(new Error(message));
		this.#resolveClosed({ code, reason: message });

		this.#webtransport.close({
			closeCode: code,
			reason: message,
		});

		if (this.#incomingProbeStream) {
			cancelStreamWithError(this.#incomingProbeStream, ProbeErrorCode.Internal);
		}
		if (this.#outgoingProbeStream) {
			cancelStreamWithError(this.#outgoingProbeStream, ProbeErrorCode.Internal);
		}

		this.#probeResponseChan.close();
		this.#probeTargetsChan.close();

		try {
			await Promise.allSettled(this.#wg);
		} catch (_e) {
			// ignore
		}
		this.#wg = [];
	}
}

interface BitrateTrackerConfig {
	intervalMs: number;
	maxAgeMs: number;
	maxDelta: number;
}

class BitrateTracker {
	#intervalMs: number;
	#maxAgeMs: number;
	#maxDelta: number;

	#initialized = false;
	#bytesSent = 0;
	#sampleTime = 0;
	#estimatedBitrate = 0;
	#lastSentBitrate = 0;

	#lastSentAt = 0;

	constructor(config: BitrateTrackerConfig) {
		this.#intervalMs = config.intervalMs;
		this.#maxAgeMs = config.maxAgeMs;
		this.#maxDelta = config.maxDelta;
	}

	get estimatedBitrate(): number {
		return this.#estimatedBitrate;
	}

	set estimatedBitrate(value: number) {
		this.#estimatedBitrate = value;
	}

	init(stats: TransportStats, now: number): void {
		this.#initialized = true;
		this.#bytesSent = stats.bytesSent ?? 0;
		this.#sampleTime = now;
		if (stats.estimatedSendRate != null) {
			this.#estimatedBitrate = stats.estimatedSendRate;
		}
	}

	record(bitrate: number, now: number): void {
		this.#estimatedBitrate = bitrate;
		this.#lastSentBitrate = bitrate;
		this.#lastSentAt = now;
	}

	async monitor(
		ctx: Context,
		quic: TransportStatsCapable,
		onProbe: (bitrate: number, rtt: number) => Promise<void>,
	): Promise<void> {
		if (!quic.getStats) return;

		while (true) {
			if (ctx.err()) {
				return;
			}

			const stats = await quic.getStats();
			const now = Date.now();
			const [bitrate, ok] = this.next(stats, now);

			if (ok) {
				await onProbe(bitrate, stats.smoothedRtt ? Math.floor(stats.smoothedRtt) : 0);
			}

			await new Promise((resolve) => setTimeout(resolve, this.#intervalMs));
		}
	}

	next(stats: TransportStats, now: number): [number, boolean] {
		const bitrate = this.measureBitrate(stats, now);

		if (this.#lastSentAt === 0) {
			this.record(bitrate, now);
			return [bitrate, true];
		}

		if (
			now - this.#lastSentAt >= this.#maxAgeMs ||
			this.#hasDelta(this.#lastSentBitrate, bitrate, this.#maxDelta)
		) {
			this.record(bitrate, now);
			return [bitrate, true];
		}

		return [bitrate, false];
	}

	measureBitrate(stats: TransportStats, now: number): number {
		// Prefer estimatedSendRate if provided (e.g. standard WebTransport)
		if (stats.estimatedSendRate != null) {
			this.#estimatedBitrate = stats.estimatedSendRate;
		}

		if (stats.bytesSent === undefined) {
			return this.#estimatedBitrate;
		}

		if (!this.#initialized) {
			this.init(stats, now);
			return this.#estimatedBitrate;
		}

		const elapsed = (now - this.#sampleTime) / 1000;
		if (elapsed <= 0) {
			return this.#estimatedBitrate;
		}

		const bytesSent = stats.bytesSent;
		let bytesDelta = 0;
		if (bytesSent >= this.#bytesSent) {
			bytesDelta = bytesSent - this.#bytesSent;
		}
		this.#bytesSent = bytesSent;
		this.#sampleTime = now;

		// Only update #estimatedBitrate from bytes delta if estimatedSendRate was NOT provided
		if (stats.estimatedSendRate == null) {
			this.#estimatedBitrate = Math.floor((bytesDelta * 8) / elapsed);
		}
		return this.#estimatedBitrate;
	}

	#hasDelta(oldVal: number, newVal: number, maxDelta: number): boolean {
		if (oldVal === 0) {
			return newVal !== 0;
		}
		const diff = Math.abs(newVal - oldVal);
		return diff / oldVal >= maxDelta;
	}
}
