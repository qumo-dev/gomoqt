import type { ReceiveStream, SendStream } from "./internal/webtransport/mod.ts";
import { withCancelCause } from "@okdaichi/golikejs/context";
import type { CancelCauseFunc, Context } from "@okdaichi/golikejs/context";
import { WebTransportStreamError } from "./internal/webtransport/error.ts";
import type { GroupMessage } from "./internal/message/mod.ts";
import {
	readFull,
	readVarint,
	writeVarint,
	zigzagDecode,
	zigzagEncode,
} from "./internal/message/mod.ts";
import { GroupErrorCode } from "./error.ts";
import { GroupSequence } from "./alias.ts";
import { BytesBuffer, ByteSink, ByteSinkFunc, ByteSource, Frame } from "./frame.ts";
import { EOFError } from "@okdaichi/golikejs/io";
import type { GroupAges } from "./group_ages.ts";

/** How a {@link GroupWriter} limits the frames it sends, and who ages it. */
export interface GroupWriterOptions {
	/**
	 * Exclusive end of the frames sent: frames from this index on are counted
	 * but skipped (0 = the whole group).
	 */
	frameEnd?: number;
	/** Expires the track's groups the subscriber's Max Age leaves behind. */
	ages?: GroupAges;
}

/**
 * Maximum frame payload size accepted by {@link GroupReader.readFrame} (50 MB).
 *
 * `readFrame` allocates a buffer sized by a varint length prefix taken straight
 * from the peer, so an unbounded length is an out-of-memory denial-of-service
 * vector: one packet can ask for a multi-gigabyte allocation. Lengths above
 * this limit are rejected before allocating. Mirrors the Go implementation's
 * `message.MaxFrameSize` (`moqt/frame.go`).
 */
export const MAX_FRAME_SIZE = 50 * 1024 * 1024;

/**
 * Writes frames to a single group within a track.
 *
 * Obtained from {@link TrackWriter.openGroup}. Each frame is length-prefixed
 * on the wire.
 *
 * Frames are numbered from 0 within the group, in the order {@link writeFrame}
 * is called. When the subscription (or fetch) asked for only part of the
 * group, the frames outside that range are counted but not sent: write the
 * group whole and the writer sends the part that was asked for.
 */
export class GroupWriter {
	/** The group sequence number. */
	readonly sequence: GroupSequence;
	#stream: SendStream;
	readonly context: Context;
	#cancelFunc: CancelCauseFunc;
	// Previous frame's timestamp on this stream, used to delta-encode the
	// next frame (the first frame is encoded relative to 0).
	#prevTimestamp: number = 0;
	// Index within the group of the next frame written, and the range sent.
	#frameIndex: number = 0;
	readonly #frameStart: number;
	readonly #frameEnd: number;
	readonly #ages?: GroupAges;

	constructor(
		trackCtx: Context,
		writer: SendStream,
		group: GroupMessage,
		options?: GroupWriterOptions,
	) {
		this.sequence = group.sequence;
		this.#stream = writer;
		this.#frameStart = group.frameStart;
		this.#frameEnd = options?.frameEnd ?? 0;
		this.#ages = options?.ages;
		[this.context, this.#cancelFunc] = withCancelCause(trackCtx);
		if (this.#ages) {
			const ages = this.#ages;
			const aged = {
				sequence: this.sequence,
				expire: () => {
					this.cancel(GroupErrorCode.ExpiredGroup).catch(() => {});
				},
			};
			ages.add(aged);
			this.#aged = aged;
			this.context.done().then(() => ages.closed(aged));
		}

		trackCtx.done().then(() => {
			this.cancel(GroupErrorCode.SubscribeCanceled);
		});
	}

	/**
	 * Write a single frame to the group.
	 * @param src - Frame data as a {@link ByteSource} or raw `Uint8Array`.
	 * @param timestamp - Presentation timestamp in the track's timescale
	 * units. When `src` is a {@link Frame}/`BytesBuffer` its `timestamp`
	 * field is used unless this parameter is given.
	 */
	async writeFrame(
		src: ByteSource | Uint8Array,
		timestamp?: number,
	): Promise<Error | undefined> {
		// Convert source to bytes
		const bytes = src instanceof Uint8Array ? src : (() => {
			const buf = new Uint8Array(src.byteLength);
			src.copyTo(buf);
			return buf;
		})();

		const ts = timestamp ?? (src instanceof BytesBuffer ? src.timestamp : 0);

		if (this.#ages && this.#aged) {
			this.#ages.observe(this.#aged, ts);
		}
		const idx = this.#frameIndex;
		if (idx < this.#frameStart || (this.#frameEnd !== 0 && idx >= this.#frameEnd)) {
			// Outside the range the subscriber asked for: counted, not sent.
			this.#frameIndex++;
			return undefined;
		}

		// Write the timestamp delta (zigzag varint) relative to the previous
		// frame on this stream, then the length prefix, then the payload.
		let [, err] = await writeVarint(this.#stream, zigzagEncode(ts - this.#prevTimestamp));
		if (err) {
			return err;
		}

		[, err] = await writeVarint(this.#stream, bytes.byteLength);
		if (err) {
			return err;
		}

		// Write frame data
		[, err] = await this.#stream.write(bytes);
		if (err) {
			return err;
		}

		this.#prevTimestamp = ts;
		this.#frameIndex++;

		return undefined;
	}

	#aged?: { readonly sequence: number; expire(): void };

	/** Close the group stream normally. */
	async close(): Promise<void> {
		if (this.context.err()) {
			return;
		}
		this.#cancelFunc(undefined); // Notify the context about closure
		await this.#stream.close();
	}

	/**
	 * Cancel the group stream with an error.
	 * @param code - The {@link GroupErrorCode} to signal.
	 */
	async cancel(code: GroupErrorCode): Promise<void> {
		if (this.context.err()) {
			// Do nothing if already cancelled
			return;
		}
		const cause = new WebTransportStreamError(
			{ source: "stream", streamErrorCode: code },
			false,
		);
		this.#cancelFunc(cause); // Notify the context about cancellation
		await this.#stream.cancel(code);
	}
}

const groupDoneCallbacks = new WeakMap<GroupReader, Set<() => void>>();
const doneGroups = new WeakSet<GroupReader>();

/**
 * Registers a callback invoked once when `group` ends (on `EOFError`, read
 * failure, or `cancel`). Used internally by {@link Client.fetch}.
 * @internal
 */
export function onGroupReaderDone(group: GroupReader, fn: () => void): void {
	if (doneGroups.has(group)) {
		fn();
		return;
	}
	let set = groupDoneCallbacks.get(group);
	if (!set) {
		set = new Set();
		groupDoneCallbacks.set(group, set);
	}
	set.add(fn);
}

/**
 * Reads frames from a single group within a track.
 *
 * Obtained from {@link TrackReader.acceptGroup}. Use {@link readFrame} for
 * manual reads or {@link frames} for a convenient `for await` loop.
 */
export class GroupReader {
	/** The group sequence number. */
	readonly sequence: GroupSequence;
	#reader: ReceiveStream;
	readonly context: Context;
	#cancelFunc: CancelCauseFunc;
	#onDone?: () => void;
	#doneCalled: boolean = false;
	// Previous frame's timestamp on this stream, used to resolve the next
	// frame's delta-encoded timestamp.
	#prevTimestamp: number = 0;
	/** Timestamp of the most recently read frame, in timescale units. */
	lastTimestamp: number = 0;

	constructor(
		trackCtx: Context,
		reader: ReceiveStream,
		group: GroupMessage,
		onDone?: () => void,
	) {
		this.sequence = group.sequence;
		// The GROUP message's Frame Start (moq-lite-06 §7.19) is not kept: this
		// endpoint only asks for whole groups, so it is 0 from a conforming
		// peer.
		this.#reader = reader;
		this.#onDone = onDone;
		[this.context, this.#cancelFunc] = withCancelCause(trackCtx);

		trackCtx.done().then(() => {
			this.cancel(GroupErrorCode.SubscribeCanceled);
		});
	}

	#notifyDone(): void {
		if (this.#doneCalled) {
			return;
		}
		this.#doneCalled = true;
		doneGroups.add(this);
		this.#onDone?.();
		const callbacks = groupDoneCallbacks.get(this);
		if (callbacks) {
			groupDoneCallbacks.delete(this);
			for (const fn of callbacks) {
				fn();
			}
		}
	}

	/**
	 * Records that the stream itself ended, at EOF or with a reset or another
	 * read error, so the reader's owner stops tracking it, and returns err.
	 * An oversized length or a sink error leaves the stream open: the caller
	 * still owns it and cancels it.
	 */
	#streamEnded(err: Error): Error {
		this.#notifyDone();
		return err;
	}

	/**
	 * Read a single frame into a sink.
	 * @param sink - A {@link ByteSink}, {@link ByteSinkFunc}, or callback receiving the raw bytes.
	 * @returns `undefined` on success, {@link EOFError} at end-of-stream, or another Error.
	 *
	 * Not safe to call concurrently on the same reader — frames are read
	 * sequentially from one stream, so callers must await each read before the
	 * next (as {@link frames} does). When `sink` is a {@link Frame}/`BytesBuffer`,
	 * the frame is filled in place and its buffer is reused across reads: copy
	 * `frame.bytes` if you need it past the next read, and treat the frame's
	 * contents as undefined when this returns an error.
	 */
	async readFrame(sink: ByteSink | ByteSinkFunc): Promise<Error | undefined> {
		// Read the timestamp delta (zigzag varint) relative to the previous
		// frame on this stream.
		const [delta, , errTs] = await readVarint(this.#reader);
		// errTs may be an EOFError coming from the underlying stream.  We
		// propagate it verbatim so callers can detect a normal end‑of‑stream
		// and break out of their read loops (see `frames()` below).
		if (errTs) {
			return this.#streamEnded(errTs);
		}
		const ts = this.#prevTimestamp + zigzagDecode(delta);

		// Read length prefix as varint
		const [len, , err1] = await readVarint(this.#reader);
		if (err1) {
			return this.#streamEnded(err1);
		}

		// Reject an oversized length before allocating — guards against an
		// out-of-memory DoS from an untrusted peer (see {@link MAX_FRAME_SIZE}).
		if (len > MAX_FRAME_SIZE) {
			return new Error(
				`moq: frame length ${len} exceeds maximum ${MAX_FRAME_SIZE}`,
			);
		}

		try {
			// Fast path: a BytesBuffer (Frame) sink can be filled in place, so
			// read straight into its buffer instead of allocating a temporary and
			// copying it back in via write(). This is the `frames()` loop's case.
			if (sink instanceof BytesBuffer) {
				const dst = sink.reserve(len);
				const [, err2] = await readFull(this.#reader, dst);
				if (err2) {
					return this.#streamEnded(err2);
				}
				sink.timestamp = ts;
				this.#prevTimestamp = ts;
				this.lastTimestamp = ts;
				return undefined;
			}

			// Create a buffer for reading
			const buf = new Uint8Array(len);

			// Read the frame data
			const [, err2] = await readFull(this.#reader, buf);
			if (err2) {
				return this.#streamEnded(err2);
			}

			// Write to sink (handle both ByteSink and ByteSinkFunc)
			if (typeof sink === "function") {
				await sink(buf);
			} else {
				await sink.write(buf);
			}
		} catch (e) {
			return e instanceof Error ? e : new Error(String(e));
		}

		this.#prevTimestamp = ts;
		this.lastTimestamp = ts;

		return undefined;
	}

	/**
	 * Cancel the group stream with an error.
	 * @param code - The {@link GroupErrorCode} to signal.
	 */
	async cancel(code: GroupErrorCode): Promise<void> {
		if (this.context.err()) {
			// Do nothing if already cancelled
			return;
		}
		const reason = new WebTransportStreamError(
			{ source: "stream", streamErrorCode: code },
			false,
		);
		this.#cancelFunc(reason);
		this.#notifyDone();
		await this.#reader.cancel(code);
	}

	/**
	 * Async generator yielding decoded {@link Frame}s from the group.
	 *
	 * Iteration ends normally on EOF and throws on other errors.
	 *
	 * @param buf - Optional reusable buffer to avoid allocations.
	 *
	 * @example
	 * ```ts
	 * for await (const frame of group.frames()) {
	 *   console.log(frame.bytes);
	 * }
	 * ```
	 */
	public async *frames(buf?: Frame): AsyncGenerator<Frame> {
		if (!buf) {
			buf = new Frame(new ArrayBuffer(0));
		}
		while (true) {
			const err = await this.readFrame(buf);
			if (err instanceof EOFError) {
				return; // normal termination
			}
			if (err) {
				throw err;
			}
			yield buf;
		}
	}
}
