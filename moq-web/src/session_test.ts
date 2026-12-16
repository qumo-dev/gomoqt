import { assert, assertEquals, assertExists, assertInstanceOf } from "@std/assert";
import { Session } from "./session.ts";
import type { SessionStats } from "./session.ts";
import {
	AnnounceRequestMessage,
	AuthErrorMessage,
	AuthMessage,
	AuthOkMessage,
	FetchMessage,
	GroupMessage,
	ProbeLevels,
	ProbeMessage,
	SetupMessage,
	SubscribeMessage,
	SubscribeOkMessage,
	writeVarint,
} from "./internal/message/mod.ts";
import { BiStreamTypes, UniStreamTypes } from "./stream_type.ts";
import { AuthError, AuthNotSupportedError, GroupErrorCode, SessionErrorCode } from "./error.ts";
import { AuthViolation } from "./auth.ts";
import { TrackMux } from "./track_mux.ts";
import type { TrackPrefix } from "./track_prefix.ts";
import { Writer } from "@okdaichi/golikejs/io";
import { EOFError } from "@okdaichi/golikejs/io";
import {
	ReceiveStream,
	SendStream,
	Stream,
	StreamConn,
	WebTransportStreamError,
} from "./internal/webtransport/mod.ts";
import { FetchRequest } from "./fetch.ts";
import type { FetchHandler } from "./fetch.ts";
import type { GroupWriter } from "./group_stream.ts";

// Utility class to implement Writer for encoding messages
class Uint8ArrayWriter implements Writer {
	chunks: Uint8Array[] = [];

	async write(chunk: Uint8Array): Promise<[number, Error | undefined]> {
		this.chunks.push(chunk.slice());
		return [chunk.length, undefined];
	}

	getBytes(): Uint8Array {
		return new Uint8Array(this.chunks.flatMap((c) => Array.from(c)));
	}
}

// Utility function to encode messages to Uint8Array
async function encodeMessageToUint8Array(
	encoder: (w: Writer) => Promise<Error | undefined>,
): Promise<Uint8Array> {
	const writer = new Uint8ArrayWriter();
	const err = await encoder(writer);
	if (err) throw err;
	return writer.getBytes();
}

// Mock WebTransportSession implementation
interface MockWebTransportSessionInit {
	openStreamResponses?: Uint8Array[];
	// openStreamEnds, per opened stream, is the error its reads return once its
	// data is read, in place of EOF; a reset, for example.
	openStreamEnds?: (Error | undefined)[];
	acceptStreamData?: AcceptedStreamData[];
	acceptUniStreamData?: AcceptedStreamData[];
	closedPromise?: Promise<WebTransportCloseInfo>;
	protocol?: string;
	stats?: MockTransportStats;
}

type MockTransportStats = {
	estimatedSendRate?: number | null;
	smoothedRtt?: number;
	bytesSent?: number;
	bytesReceived?: number;
};

// Builds an incoming Setup Stream item carrying the peer's SETUP message,
// advertising the given probe capability level. Feed this to
// acceptUniStreamData so capability-gated APIs (e.g. probe) can proceed.
async function peerSetupUniStream(
	probeLevel: number = ProbeLevels.Report,
): Promise<{ type: number; data: Uint8Array }> {
	const sm = new SetupMessage({});
	if (probeLevel !== ProbeLevels.None) {
		sm.addProbe(probeLevel);
	}
	const data = await encodeMessageToUint8Array(async (w) => {
		await writeVarint(w, UniStreamTypes.SetupStreamType);
		return await sm.encode(w);
	});
	return { type: UniStreamTypes.SetupStreamType, data };
}

/** What an accepted stream carries; a silent one sends nothing until the session closes. */
type AcceptedStreamData = { type: number; data: Uint8Array; silent?: boolean };

// readerOver returns a read function serving data, then `end` in place of more.
function readerOver(
	data: Uint8Array,
	end: Error,
): (p: Uint8Array) => Promise<[number, Error | undefined]> {
	let readOffset = 0;
	return async (p) => {
		if (readOffset >= data.length) {
			return [0, end];
		}
		const n = Math.min(p.length, data.length - readOffset);
		p.set(data.subarray(readOffset, readOffset + n));
		readOffset += n;
		return [n, undefined];
	};
}

// recordingWritable returns a send stream appending every write to writtenData.
function recordingWritable(writtenData: Uint8Array[]): SendStream {
	return {
		write: async (p: Uint8Array) => {
			writtenData.push(new Uint8Array(p));
			return [p.length, undefined];
		},
		close: async () => {},
		cancel: async (_code: number) => {},
		closed: () => new Promise<void>(() => {}),
	};
}

export class MockWebTransportSession implements StreamConn {
	#openStreamResponses: Uint8Array[];
	#openStreamEnds: (Error | undefined)[];
	#openStreamIndex = 0;
	#openStreamWrittenData: Uint8Array[][] = [];
	#acceptStreamData: AcceptedStreamData[];
	#acceptStreamIndex = 0;
	#acceptStreamWrittenData: Uint8Array[][] = [];
	#acceptUniStreamData: AcceptedStreamData[];
	#acceptUniStreamIndex = 0;
	#closed = false;
	#closedPromise: Promise<WebTransportCloseInfo>;
	#closedResolve?: (info: WebTransportCloseInfo) => void;
	#waitingAcceptResolvers: Array<() => void> = [];
	#stats: MockTransportStats = {};

	/** The codes each accepted bidirectional stream's read side was reset with, by accept order. */
	readonly acceptStreamResets: number[][] = [];
	/** The codes each accepted unidirectional stream was reset with, by accept order. */
	readonly acceptUniStreamResets: number[][] = [];

	ready: Promise<void> = Promise.resolve();
	readonly protocol: string;

	constructor(options: MockWebTransportSessionInit = {}) {
		this.#openStreamResponses = options.openStreamResponses ?? [];
		this.#openStreamEnds = options.openStreamEnds ?? [];
		this.#acceptStreamData = options.acceptStreamData ?? [];
		this.#acceptUniStreamData = options.acceptUniStreamData ?? [];
		this.protocol = options.protocol ?? "";
		this.#stats = options.stats ?? {};
		if (options.stats !== undefined) {
			Object.defineProperty(this, "getStats", {
				value: async () => this.#stats,
				configurable: true,
				enumerable: false,
				writable: false,
			});
		}

		if (options.closedPromise) {
			this.#closedPromise = options.closedPromise;
		} else {
			this.#closedPromise = new Promise((resolve) => {
				this.#closedResolve = resolve;
			});
		}
	}

	async openStream(
		_options?: { signal?: AbortSignal },
	): Promise<[Stream, undefined] | [undefined, Error]> {
		if (this.#closed) {
			return [undefined, new Error("session closed")];
		}

		const data = this.#openStreamResponses[this.#openStreamIndex] ??
			new Uint8Array();
		const end = this.#openStreamEnds[this.#openStreamIndex] ?? new EOFError();
		this.#openStreamIndex++;

		const writtenData: Uint8Array[] = [];
		this.#openStreamWrittenData.push(writtenData);
		const readable = {
			read: readerOver(data, end),
			cancel: async (_code: number) => {},
			closed: () => new Promise<void>(() => {}),
		};
		return [{ writable: recordingWritable(writtenData), readable }, undefined];
	}

	async openUniStream(
		_options?: { signal?: AbortSignal },
	): Promise<[SendStream, undefined] | [undefined, Error]> {
		if (this.#closed) {
			return [undefined, new Error("session closed")];
		}
		return [recordingWritable([]), undefined];
	}

	async acceptStream(): Promise<[Stream, undefined] | [undefined, Error]> {
		if (this.#closed) {
			return [undefined, new Error("session closed")];
		}
		if (this.#acceptStreamIndex >= this.#acceptStreamData.length) {
			await new Promise<void>((resolve) => {
				this.#waitingAcceptResolvers.push(resolve);
			});
			return [undefined, new Error("session closed")];
		}
		const item = this.#acceptStreamData[this.#acceptStreamIndex]!;
		const { data, silent } = item;
		this.#acceptStreamIndex++;

		const writtenData: Uint8Array[] = [];
		this.#acceptStreamWrittenData.push(writtenData);
		const resets: number[] = [];
		this.acceptStreamResets.push(resets);
		const readable = {
			read: silent ? this.#silentReader : readerOver(data, new EOFError()),
			cancel: async (code: number) => {
				resets.push(code);
			},
			closed: () => new Promise<void>(() => {}),
		};
		return [{ writable: recordingWritable(writtenData), readable }, undefined];
	}

	async acceptUniStream(): Promise<
		[ReceiveStream, undefined] | [undefined, Error]
	> {
		if (this.#closed) {
			return [undefined, new Error("session closed")];
		}
		if (this.#acceptUniStreamIndex >= this.#acceptUniStreamData.length) {
			await new Promise<void>((resolve) => {
				this.#waitingAcceptResolvers.push(resolve);
			});
			return [undefined, new Error("session closed")];
		}
		const uniItem = this.#acceptUniStreamData[this.#acceptUniStreamIndex]!;
		const { data, silent } = uniItem;
		this.#acceptUniStreamIndex++;

		const resets: number[] = [];
		this.acceptUniStreamResets.push(resets);
		return [{
			read: silent ? this.#silentReader : readerOver(data, new EOFError()),
			cancel: async (code: number) => {
				resets.push(code);
			},
			closed: () => new Promise<void>(() => {}),
		}, undefined];
	}

	// A silent stream's read waits until the session closes, then fails, as a
	// WebTransport stream's pending read does.
	#silentReader = async (): Promise<[number, Error | undefined]> => {
		await this.#closedPromise;
		return [0, new Error("session closed")];
	};

	close(_closeInfo?: WebTransportCloseInfo): void {
		this.#closed = true;
		for (const resolve of this.#waitingAcceptResolvers) {
			resolve();
		}
		this.#waitingAcceptResolvers = [];
		if (this.#closedResolve) {
			this.#closedResolve({ closeCode: 0, reason: "closed" });
		}
	}

	get closed(): Promise<WebTransportCloseInfo> {
		return this.#closedPromise;
	}

	get openStreamWrittenData(): Uint8Array[][] {
		return this.#openStreamWrittenData;
	}

	get acceptStreamWrittenData(): Uint8Array[][] {
		return this.#acceptStreamWrittenData;
	}
}

/** Resolves once cond holds, polling each timer turn; fails after timeoutMs. */
async function waitUntil(cond: () => boolean, timeoutMs = 2000): Promise<void> {
	const deadline = Date.now() + timeoutMs;
	while (!cond()) {
		if (Date.now() > deadline) {
			throw new Error(`condition not met within ${timeoutMs}ms`);
		}
		await new Promise((resolve) => setTimeout(resolve, 1));
	}
}

Deno.test({
	name: "Session",
	sanitizeOps: false,
	sanitizeResources: false,
	fn: async (t) => {
		await t.step("constructor and ready sends client message", async () => {
			const mock = new MockWebTransportSession({ protocol: "moq-lite-06" });

			const session = new Session({ transport: mock });
			await session.ready;

			assertInstanceOf(session, Session);
			assertEquals(session.protocol, "moq-lite-06");
			await session.close();
		});

		await t.step("protocol follows the transport once it is ready", async () => {
			const mock = new MockWebTransportSession({});
			const session = new Session({ transport: mock });
			// WebTransport learns its protocol in the handshake, after the
			// session is made.
			(mock as { protocol: string }).protocol = "moq-lite-06";
			await session.ready;

			assertEquals(session.protocol, "moq-lite-06");
			await session.close();
		});

		await t.step("closed stays pending until close()", async () => {
			const mock = new MockWebTransportSession({});
			const session = new Session({ transport: mock });
			await session.ready;

			// closed must not resolve while the session is live.
			const sentinel = Symbol("pending");
			const raced = await Promise.race([
				session.closed.then(() => "closed" as const),
				new Promise<typeof sentinel>((r) => setTimeout(() => r(sentinel), 0)),
			]);
			assertEquals(raced, sentinel);

			await session.close();
			// Resolves (does not reject) with the MOQ-level close info.
			assertEquals(await session.closed, { code: 0, reason: "No Error" });
		});

		await t.step("closed resolves with the closeWithError info", async () => {
			const mock = new MockWebTransportSession({});
			const session = new Session({ transport: mock });
			await session.ready;

			await session.closeWithError(1, "boom");
			assertEquals(await session.closed, { code: 1, reason: "boom" });
		});

		await t.step("closed resolves with a MOQ info on transport drop", async () => {
			let dropTransport!: (info: WebTransportCloseInfo) => void;
			const closedPromise = new Promise<WebTransportCloseInfo>((r) => {
				dropTransport = r;
			});
			const mock = new MockWebTransportSession({ closedPromise });
			const session = new Session({ transport: mock });
			await session.ready;

			// Simulate an involuntary transport close (no local close() call).
			// The transport's raw reason is not surfaced — only the MOQ code.
			dropTransport({ closeCode: 1, reason: "connection lost" });
			assertEquals(await session.closed, { code: 1, reason: "session closed" });
		});

		await t.step("closed reports an unexpected transport close", async () => {
			let dropTransport!: (info: WebTransportCloseInfo) => void;
			const closedPromise = new Promise<WebTransportCloseInfo>((r) => {
				dropTransport = r;
			});
			const mock = new MockWebTransportSession({ closedPromise });
			const session = new Session({ transport: mock });
			await session.ready;

			// No close code or reason → treated as an unexpected drop.
			dropTransport({ closeCode: undefined, reason: undefined });
			assertEquals(await session.closed, {
				code: SessionErrorCode.InternalError,
				reason: "connection closed unexpectedly",
			});
		});

		await t.step("closed reports a rejected transport closed", async () => {
			let failTransport!: (reason: unknown) => void;
			const closedPromise = new Promise<WebTransportCloseInfo>((_, reject) => {
				failTransport = reject;
			});
			const mock = new MockWebTransportSession({ closedPromise });
			const session = new Session({ transport: mock });
			await session.ready;

			// The underlying `closed` promise rejecting must still resolve ours.
			failTransport(new Error("transport error"));
			assertEquals(await session.closed, {
				code: SessionErrorCode.InternalError,
				reason: "connection closed unexpectedly",
			});
		});

		await t.step(
			"subscribe returns error when SUBSCRIBE_OK decode fails",
			async () => {
				const truncatedBytes = new Uint8Array([0x80]);

				const mock = new MockWebTransportSession({
					openStreamResponses: [truncatedBytes],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const [track, err] = await session.subscribe(
					"/test/path",
					"track-name",
				);
				assertEquals(track, undefined);
				assertExists(err);
				await session.close();
			},
		);

		await t.step(
			"listening for subscribe stream calls mux serveTrack",
			async () => {
				let served = false;
				const mux: TrackMux = {
					serveTrack: async (_t: unknown) => {
						served = true;
					},
					trackInfo: () => undefined,
				} as unknown as TrackMux;

				const req = new SubscribeMessage({
					subscribeId: 1,
					broadcastPath: "/test/path",
					trackName: "name",
					subscriberPriority: 0,
				});
				const buf = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.SubscribeStreamType);
					return await req.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [],
					acceptStreamData: [{
						type: BiStreamTypes.SubscribeStreamType,
						data: buf,
					}],
				});

				const session = new Session({ transport: mock, mux });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));
				assertEquals(served, true);
				await session.close();
			},
		);

		await t.step(
			"listening for probe stream responds with current stats",
			async () => {
				const req = new ProbeMessage({ bitrate: 1234 });
				const expected = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.ProbeStreamType);
					return await req.encode(w);
				});

				const mock = new MockWebTransportSession({
					acceptStreamData: [{ type: BiStreamTypes.ProbeStreamType, data: expected }],
					stats: { estimatedSendRate: 4321 },
				});

				const session = new Session({ transport: mock });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));

				const written = mock.acceptStreamWrittenData[0] ?? [];
				const rsp = new ProbeMessage({ bitrate: 4321 });
				const expectedResponse = await encodeMessageToUint8Array(async (w) =>
					rsp.encode(w)
				);
				const actualResponse = new Uint8Array(
					written.flatMap((chunk) => Array.from(chunk)),
				);
				assertEquals(
					actualResponse.subarray(0, expectedResponse.length),
					expectedResponse,
				);
				assertEquals(actualResponse.length >= expectedResponse.length, true);

				await session.close();
			},
		);

		await t.step(
			"probe sends request and returns response bitrate",
			async () => {
				const rsp = new ProbeMessage({ bitrate: 4321 });
				const rspBytes = await encodeMessageToUint8Array(async (w) => rsp.encode(w));

				const mock = new MockWebTransportSession({
					openStreamResponses: [rspBytes],
					acceptUniStreamData: [await peerSetupUniStream()],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const [gen, err] = await session.probe(1234);
				assertEquals(err, undefined);
				const result = await gen!.next();
				assertEquals(result.done, false);
				assertEquals(result.value?.bitrate, 4321);

				const written = mock.openStreamWrittenData[0] ?? [];
				const actualRequest = new Uint8Array(written.flatMap((chunk) => Array.from(chunk)));
				const expectedRequest = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.ProbeStreamType);
					return await new ProbeMessage({ bitrate: 1234 }).encode(w);
				});
				assertEquals(actualRequest, expectedRequest);

				await session.close();
			},
		);

		await t.step(
			"incoming probe stream sends initial bitrate and updates on change",
			async () => {
				const stats = { estimatedSendRate: 4321 };
				const req = new ProbeMessage({ bitrate: 1234, rtt: 10 });
				const reqBytes = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.ProbeStreamType);
					return await req.encode(w);
				});
				const mock = new MockWebTransportSession({
					acceptStreamData: [{ type: BiStreamTypes.ProbeStreamType, data: reqBytes }],
					stats,
				});

				const session = new Session({ transport: mock });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 200));
				const initialWrites = mock.acceptStreamWrittenData[0]?.length ?? 0;
				assertEquals(initialWrites >= 1, true);

				stats.estimatedSendRate = 9876;
				await new Promise((resolve) => setTimeout(resolve, 500));

				const laterWrites = mock.acceptStreamWrittenData[0]?.length ?? 0;
				assertEquals(laterWrites > initialWrites, true);

				await session.close();
			},
		);

		await t.step(
			"probe reuses the same stream and supports queued responses",
			async () => {
				const rsp1 = new ProbeMessage({ bitrate: 4321 });
				const rsp2 = new ProbeMessage({ bitrate: 9876 });
				const rspBytes1 = await encodeMessageToUint8Array(async (w) => rsp1.encode(w));
				const rspBytes2 = await encodeMessageToUint8Array(async (w) => rsp2.encode(w));
				const mock = new MockWebTransportSession({
					openStreamResponses: [new Uint8Array([...rspBytes1, ...rspBytes2])],
					acceptUniStreamData: [await peerSetupUniStream()],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const [gen1, err1] = await session.probe(1234);
				assertEquals(err1, undefined);
				const r1 = await gen1!.next();
				assertEquals(r1.done, false);
				assertEquals(r1.value?.bitrate, 4321);

				const [gen2, err2] = await session.probe(5678);
				assertEquals(err2, undefined);
				const r2 = await gen2!.next();
				assertEquals(r2.done, false);
				assertEquals(r2.value?.bitrate, 9876);

				assertEquals(mock.openStreamWrittenData.length, 1);

				await session.close();
			},
		);

		await t.step("acceptAnnounce succeeds with valid messages", async () => {
			const mock = new MockWebTransportSession({
				openStreamResponses: [new Uint8Array(0)],
			});

			const session = new Session({ transport: mock });
			await session.ready;

			const [reader, err] = await session.acceptAnnounce(
				"/test/" as TrackPrefix,
			);
			assertExists(reader);
			assertEquals(err, undefined);
			await reader.close();
			await session.close();
		});

		await t.step("subscribe succeeds with valid messages", async () => {
			const ok = new SubscribeOkMessage({});
			const okBytes = await encodeMessageToUint8Array(async (w) => {
				await writeVarint(w, 0);
				return await ok.encode(w);
			});

			const mock = new MockWebTransportSession({
				openStreamResponses: [okBytes],
			});

			const session = new Session({ transport: mock });
			await session.ready;

			const [track, err] = await session.subscribe(
				"/test/path",
				"track-name",
			);
			assertExists(track);
			assertEquals(err, undefined);
			await session.close();
		});

		await t.step(
			"listening for announce stream calls mux serveAnnouncement",
			async () => {
				let served = false;
				let servedPrefix: TrackPrefix | undefined;
				const mux: TrackMux = {
					serveAnnouncement: async (_aw, prefix) => {
						served = true;
						servedPrefix = prefix;
					},
				} as TrackMux;

				const req = new AnnounceRequestMessage({ prefix: "/test/" });
				const buf = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.AnnounceStreamType);
					return await req.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [],
					acceptStreamData: [{
						type: BiStreamTypes.AnnounceStreamType,
						data: buf,
					}],
					// The announce stream waits for the peer's SETUP, whose Hop
					// ID it must not advertise back.
					acceptUniStreamData: [await peerSetupUniStream()],
				});

				const session = new Session({ transport: mock, mux });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));
				assertEquals(served, true);
				assertEquals(servedPrefix, "/test/");
				await session.close();
			},
		);

		await t.step("listening for group stream enqueues to track", async () => {
			const ok = new SubscribeOkMessage({});
			const okBytes = await encodeMessageToUint8Array(async (w) => {
				await writeVarint(w, 0);
				return await ok.encode(w);
			});

			const groupMsg = new GroupMessage({
				subscribeId: 0,
				sequence: 1,
			});
			const groupBuf = await encodeMessageToUint8Array(async (w) => {
				await writeVarint(w, UniStreamTypes.GroupStreamType);
				return await groupMsg.encode(w);
			});

			const mock = new MockWebTransportSession({
				openStreamResponses: [okBytes],
				acceptUniStreamData: [{
					type: UniStreamTypes.GroupStreamType,
					data: groupBuf,
				}],
			});

			const session = new Session({ transport: mock });
			await session.ready;

			const [track, err] = await session.subscribe(
				"/test/path",
				"track-name",
			);
			assertExists(track);
			assertEquals(err, undefined);

			const [group, groupErr] = await track.acceptGroup(new Promise(() => {}));

			assertEquals(groupErr, undefined);
			assertEquals(group?.sequence, 1);
			await session.close();
		});

		await t.step("close calls webtransport.close", async () => {
			let closeCalled = false;
			const mock = new MockWebTransportSession({
				openStreamResponses: [],
			});
			const originalClose = mock.close.bind(mock);
			mock.close = (_closeInfo?: WebTransportCloseInfo) => {
				closeCalled = true;
				originalClose(_closeInfo);
			};

			const session = new Session({ transport: mock });
			await session.ready;

			await session.close();
			assertEquals(closeCalled, true);
		});

		await t.step(
			"closeWithError calls webtransport.close with code and reason",
			async () => {
				let closeInfo: WebTransportCloseInfo | undefined;
				const mock = new MockWebTransportSession({
					openStreamResponses: [],
				});
				const originalClose = mock.close.bind(mock);
				mock.close = (info?: WebTransportCloseInfo) => {
					closeInfo = info;
					originalClose(info);
				};

				const session = new Session({ transport: mock });
				await session.ready;

				await session.closeWithError(0x123, "test error");
				assertExists(closeInfo);
				assertEquals(closeInfo.closeCode, 0x123);
				assertEquals(closeInfo.reason, "test error");
			},
		);

		await t.step(
			"closeWithError does nothing when context already has error",
			async () => {
				let closeCallCount = 0;
				const mock = new MockWebTransportSession({
					openStreamResponses: [],
				});
				const originalClose = mock.close.bind(mock);
				mock.close = (info?: WebTransportCloseInfo) => {
					closeCallCount++;
					originalClose(info);
				};

				const session = new Session({ transport: mock });
				await session.ready;

				await session.closeWithError(0x1, "first error");
				assertEquals(closeCallCount, 1);

				await session.closeWithError(0x2, "second error");
				assertEquals(closeCallCount, 1);
			},
		);

		await t.step(
			"multiple subscribes get different subscribe IDs",
			async () => {
				const ok = new SubscribeOkMessage({});
				const okBytes = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, 0);
					return await ok.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [okBytes, okBytes, okBytes],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const [track1, err1] = await session.subscribe("/path1", "name1");
				const [track2, err2] = await session.subscribe("/path2", "name2");
				const [track3, err3] = await session.subscribe("/path3", "name3");

				assertEquals([err1, err2, err3], [undefined, undefined, undefined]);
				const ids = [track1!.subscribeId, track2!.subscribeId, track3!.subscribeId];
				assertEquals(new Set(ids).size, 3);

				await session.close();
			},
		);

		await t.step(
			"acceptAnnounce returns error when openStream fails",
			async () => {
				const mock = new MockWebTransportSession({
					openStreamResponses: [],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				// Close the mock to simulate openStream failure
				mock.close();

				const [reader, err] = await session.acceptAnnounce(
					"/test/" as TrackPrefix,
				);
				assertEquals(reader, undefined);
				assertExists(err);
			},
		);

		await t.step(
			"subscribe returns error when openStream fails",
			async () => {
				const mock = new MockWebTransportSession({
					openStreamResponses: [],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				// Close the mock to simulate openStream failure
				mock.close();

				const [track, err] = await session.subscribe(
					"/test/path",
					"track-name",
				);
				assertEquals(track, undefined);
				assertExists(err);
			},
		);

		await t.step(
			"subscribe with trackConfig passes config values",
			async () => {
				const ok = new SubscribeOkMessage({});
				const okBytes = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, 0);
					return await ok.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [okBytes],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const [track, err] = await session.subscribe(
					"/test/path",
					"track-name",
					{ priority: 5, maxAge: 0, startGroup: 0, endGroup: 0 },
				);
				assertExists(track);
				assertEquals(err, undefined);

				// Verify track config is reflected
				const config = track.trackConfig;
				assertEquals(config.priority, 5);

				await session.close();
			},
		);

		await t.step(
			"close does nothing when context already has error",
			async () => {
				let closeCallCount = 0;
				const mock = new MockWebTransportSession({
					openStreamResponses: [],
				});
				const originalClose = mock.close.bind(mock);
				mock.close = (info?: WebTransportCloseInfo) => {
					closeCallCount++;
					originalClose(info);
				};

				const session = new Session({ transport: mock });
				await session.ready;

				await session.close();
				assertEquals(closeCallCount, 1);

				// Second close should be a no-op
				await session.close();
				assertEquals(closeCallCount, 1);
			},
		);

		// The NOT_SUPPORTED stream error code on the wire, pinned here so a
		// renumbering in error.ts fails this test.
		const streamNotSupported = 0x45;
		// 0x3f is the largest one-byte varint, and no stream type.
		const unknownStreamType = 0x3f;

		await t.step(
			"an unknown bidirectional stream type is reset with NotSupported",
			async () => {
				const mock = new MockWebTransportSession({
					acceptStreamData: [{
						type: unknownStreamType,
						data: new Uint8Array([unknownStreamType]),
					}],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				await waitUntil(() => (mock.acceptStreamResets[0]?.length ?? 0) > 0);
				assertEquals(mock.acceptStreamResets[0], [streamNotSupported]);
				await session.close();
			},
		);

		await t.step(
			"an unknown unidirectional stream type is reset with NotSupported",
			async () => {
				const mock = new MockWebTransportSession({
					acceptUniStreamData: [{
						type: unknownStreamType,
						data: new Uint8Array([unknownStreamType]),
					}],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				await waitUntil(() => (mock.acceptUniStreamResets[0]?.length ?? 0) > 0);
				assertEquals(mock.acceptUniStreamResets[0], [streamNotSupported]);
				await session.close();
			},
		);

		// 0xff starts an eight-byte varint, so a stream holding only it ends
		// before its type does.
		const truncatedStreamType = new Uint8Array([0xff]);

		await t.step(
			"a bidirectional stream that ends before its type is skipped, not fatal",
			async () => {
				const mock = new MockWebTransportSession({
					acceptStreamData: [
						{ type: 0xff, data: truncatedStreamType },
						{ type: unknownStreamType, data: new Uint8Array([unknownStreamType]) },
					],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				await waitUntil(() => (mock.acceptStreamResets[1]?.length ?? 0) > 0);
				assertEquals(mock.acceptStreamResets, [[], [streamNotSupported]]);
				await session.close();
			},
		);

		await t.step(
			"a unidirectional stream that ends before its type is skipped, not fatal",
			async () => {
				const mock = new MockWebTransportSession({
					acceptUniStreamData: [
						{ type: 0xff, data: truncatedStreamType },
						{ type: unknownStreamType, data: new Uint8Array([unknownStreamType]) },
					],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				let closed = false;
				session.closed.then(() => closed = true);

				// The next stream is still read: listening went on past the
				// truncated one.
				await waitUntil(() => (mock.acceptUniStreamResets[1]?.length ?? 0) > 0);
				assertEquals(mock.acceptUniStreamResets, [[], [streamNotSupported]]);
				assertEquals(closed, false);
				await session.close();
			},
		);

		for (const direction of ["bidirectional", "unidirectional"] as const) {
			await t.step(
				`a ${direction} stream that never sends its type does not hold up the next`,
				async () => {
					const streams: AcceptedStreamData[] = [
						{ type: 0, data: new Uint8Array(), silent: true },
						{ type: unknownStreamType, data: new Uint8Array([unknownStreamType]) },
					];
					const mock = new MockWebTransportSession(
						direction === "bidirectional"
							? { acceptStreamData: streams }
							: { acceptUniStreamData: streams },
					);
					const resets = () =>
						direction === "bidirectional"
							? mock.acceptStreamResets
							: mock.acceptUniStreamResets;

					const session = new Session({ transport: mock });
					await session.ready;

					await waitUntil(() => (resets()[1]?.length ?? 0) > 0);
					assertEquals(resets(), [[], [streamNotSupported]]);
					await session.close();
				},
			);
		}

		await t.step("ready resolves when the Setup Stream cannot be opened", async () => {
			const mock = new MockWebTransportSession({});
			mock.close();

			const session = new Session({ transport: mock });

			await session.ready;
			await session.close();
		});

		await t.step(
			"group stream for unknown subscribe ID is reset",
			async () => {
				// Create group message with subscribeId that doesn't exist
				const groupMsg = new GroupMessage({
					subscribeId: 999, // Non-existent subscribe ID
					sequence: 1,
				});
				const groupBuf = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, UniStreamTypes.GroupStreamType);
					return await groupMsg.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [],
					acceptUniStreamData: [{
						type: UniStreamTypes.GroupStreamType,
						data: groupBuf,
					}],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));
				assertEquals(mock.acceptUniStreamResets[0], [GroupErrorCode.SubscribeCanceled]);
				await session.close();
			},
		);

		await t.step("fetch sends FETCH message and returns GroupReader", async () => {
			// The response stream will be empty (EOF) — that's fine for testing the request path
			const mock = new MockWebTransportSession({
				openStreamResponses: [new Uint8Array(0)],
			});

			const session = new Session({ transport: mock });
			await session.ready;

			const req = new FetchRequest({
				broadcastPath: "/live/stream",
				trackName: "video",
				priority: 5,
				groupSequence: 42,
			});

			const [group, err] = await session.fetch(req);
			assertExists(group);
			assertEquals(err, undefined);

			await session.close();
		});

		await t.step("fetch reads the group", async () => {
			// A frame: timestamp delta 0, length 4, "body".
			const frame = new Uint8Array([0x00, 0x04, ...new TextEncoder().encode("body")]);
			const mock = new MockWebTransportSession({ openStreamResponses: [frame] });
			const session = new Session({ transport: mock });
			await session.ready;

			const [group, err] = await session.fetch(
				new FetchRequest({
					broadcastPath: "/live/stream",
					trackName: "video",
					priority: 0,
					groupSequence: 1,
				}),
			);
			assertEquals(err, undefined);
			assertExists(group);
			let body: Uint8Array | undefined;
			const readErr = await group.readFrame((b) => {
				body = b;
			});

			assertEquals(readErr, undefined);
			assertEquals(new TextDecoder().decode(body), "body");
			await session.close();
		});

		await t.step("the fetched group ends when the request is done", async () => {
			const frame = new Uint8Array([0x00, 0x04, ...new TextEncoder().encode("body")]);
			const mock = new MockWebTransportSession({ openStreamResponses: [frame] });
			const session = new Session({ transport: mock });
			await session.ready;
			let finish = () => {};
			const done = new Promise<void>((resolve) => {
				finish = resolve;
			});

			const [group] = await session.fetch(
				new FetchRequest({
					broadcastPath: "/live/stream",
					trackName: "video",
					priority: 0,
					groupSequence: 1,
					done,
				}),
			);
			assertExists(group);
			finish();
			await group.context.done();

			assertEquals(group.context.err() !== undefined, true);
			await session.close();
		});

		await t.step("fetch returns error when openStream fails", async () => {
			const mock = new MockWebTransportSession({
				openStreamResponses: [],
			});

			const session = new Session({ transport: mock });
			await session.ready;

			mock.close();

			const req = new FetchRequest({
				broadcastPath: "/live/stream",
				trackName: "video",
				priority: 5,
				groupSequence: 1,
			});

			const [group, err] = await session.fetch(req);
			assertEquals(group, undefined);
			assertExists(err);
		});

		await t.step(
			"incoming fetch stream calls fetchHandler.serveFetch",
			async () => {
				let served = false;
				let servedPath: string | undefined;
				let servedTrackName: string | undefined;
				const handler: FetchHandler = {
					serveFetch: async (_w: GroupWriter, r: FetchRequest) => {
						served = true;
						servedPath = r.broadcastPath;
						servedTrackName = r.trackName;
					},
				};

				const fm = new FetchMessage({
					broadcastPath: "/live/fetch",
					trackName: "audio",
					priority: 3,
					groupSequence: 10,
				});
				const buf = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.FetchStreamType);
					return await fm.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [],
					acceptStreamData: [{
						type: BiStreamTypes.FetchStreamType,
						data: buf,
					}],
				});

				const session = new Session({
					transport: mock,
					fetchHandler: handler,
				});
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));
				assertEquals(served, true);
				assertEquals(servedPath, "/live/fetch");
				assertEquals(servedTrackName, "audio");
				await session.close();
			},
		);

		await t.step(
			"incoming fetch stream without handler cancels stream",
			async () => {
				const fm = new FetchMessage({
					broadcastPath: "/live/fetch",
					trackName: "audio",
					priority: 3,
					groupSequence: 10,
				});
				const buf = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.FetchStreamType);
					return await fm.encode(w);
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [],
					acceptStreamData: [{
						type: BiStreamTypes.FetchStreamType,
						data: buf,
					}],
				});

				// No fetchHandler provided
				const session = new Session({ transport: mock });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));
				assertEquals(mock.acceptStreamResets[0], [GroupErrorCode.InternalError]);
				await session.close();
			},
		);

		await t.step(
			"incoming fetch stream with a malformed FETCH cancels stream",
			async () => {
				let served = false;
				const handler: FetchHandler = {
					serveFetch: () => {
						served = true;
						return Promise.resolve();
					},
				};
				// The stream type, then a FETCH cut short of its length.
				const buf = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.FetchStreamType);
					const [, err] = await writeVarint(w, 9);
					return err;
				});

				const mock = new MockWebTransportSession({
					openStreamResponses: [],
					acceptStreamData: [{
						type: BiStreamTypes.FetchStreamType,
						data: buf,
					}],
				});

				const session = new Session({ transport: mock, fetchHandler: handler });
				await session.ready;

				await new Promise((resolve) => setTimeout(resolve, 10));
				assertEquals(served, false);
				await session.close();
			},
		);

		await t.step("auth returns the grant and follows later answers", async () => {
			const ok1 = await encodeMessageToUint8Array((w) =>
				new AuthOkMessage({ root: "/room/1/", subscribePatterns: ["/"] }).encode(w)
			);
			const ok2 = await encodeMessageToUint8Array((w) =>
				new AuthOkMessage({ root: "/room/1/", subscribePatterns: ["/host"], expires: 1000 })
					.encode(w)
			);
			const mock = new MockWebTransportSession({
				openStreamResponses: [new Uint8Array([...ok1, ...ok2])],
			});
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred, err] = await session.auth(new TextEncoder().encode("room1"));
			assertEquals(err, undefined);
			assertExists(cred);
			assertEquals(cred.grant().root, "/room/1/");
			// The stream then ends: the second answer replaces the grant, and
			// the end of the stream ends the credential.
			await cred.context.done();

			assertEquals(cred.grant().subscribe, ["/host"]);
			assertEquals(cred.grant().maxAge, 1000);
			assertInstanceOf(cred.context.err(), Error);
			const written = mock.openStreamWrittenData[0] ?? [];
			assertEquals(written[0], new Uint8Array([BiStreamTypes.AuthStreamType]));
			await session.close();
		});

		await t.step("auth returns the refusal as an AuthError", async () => {
			const refusal = await encodeMessageToUint8Array((w) =>
				new AuthErrorMessage({
					code: SessionErrorCode.Unauthorized,
					reason: "unknown ticket",
				}).encode(w)
			);
			const mock = new MockWebTransportSession({ openStreamResponses: [refusal] });
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred, err] = await session.auth(new TextEncoder().encode("bad"));

			assertEquals(cred, undefined);
			assertInstanceOf(err, AuthError);
			assertEquals(err.code, SessionErrorCode.Unauthorized);
			assertEquals(err.reason, "unknown ticket");
			await session.close();
		});

		await t.step("a revoked grant ends the credential with an AuthError", async () => {
			const ok = await encodeMessageToUint8Array((w) =>
				new AuthOkMessage({ root: "/room/1/", subscribePatterns: ["/"] }).encode(w)
			);
			const revoke = await encodeMessageToUint8Array((w) =>
				new AuthErrorMessage({
					code: SessionErrorCode.Unauthorized,
					reason: "grant expired",
				}).encode(w)
			);
			const mock = new MockWebTransportSession({
				openStreamResponses: [new Uint8Array([...ok, ...revoke])],
			});
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred] = await session.auth(new TextEncoder().encode("room1"));
			assertExists(cred);
			await cred.context.done();

			assertInstanceOf(cred.context.err(), AuthError);
			await session.close();
		});

		await t.step("closing a credential withdraws its token and ends it", async () => {
			const ok = await encodeMessageToUint8Array((w) =>
				new AuthOkMessage({ root: "/room/1/", subscribePatterns: ["/"] }).encode(w)
			);
			const mock = new MockWebTransportSession({ openStreamResponses: [ok] });
			const session = new Session({ transport: mock });
			await session.ready;
			const [cred] = await session.auth(new TextEncoder().encode("room1"));
			assertExists(cred);

			await cred.close();

			assertEquals(cred.context.err()?.message, "moq: credential closed");
			await session.close();
		});

		await t.step("auth with no answer ends", async () => {
			const mock = new MockWebTransportSession({ openStreamResponses: [new Uint8Array(0)] });
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred, err] = await session.auth();

			assertEquals(cred, undefined);
			assertInstanceOf(err, Error);
			assertEquals(err.message, "moq: auth ended");
			await session.close();
		});

		await t.step("a grant with patterns but no root is a protocol violation", async () => {
			const bad = await encodeMessageToUint8Array((w) =>
				new AuthOkMessage({ subscribePatterns: ["/"] }).encode(w)
			);
			const mock = new MockWebTransportSession({ openStreamResponses: [bad] });
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred, err] = await session.auth();

			assertEquals(cred, undefined);
			assertInstanceOf(err, AuthViolation);
			await session.closed;
		});

		await t.step("auth reads a reset before any answer as no Auth Stream", async () => {
			const reset = new WebTransportStreamError(
				{ source: "stream", streamErrorCode: 0 },
				true,
			);
			const mock = new MockWebTransportSession({
				openStreamResponses: [new Uint8Array(0)],
				openStreamEnds: [reset],
			});
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred, err] = await session.auth(new TextEncoder().encode("room1"));

			assertEquals(cred, undefined);
			assertInstanceOf(err, AuthNotSupportedError);
			await session.close();
		});

		await t.step("auth fails on a closed session", async () => {
			const mock = new MockWebTransportSession({});
			const session = new Session({ transport: mock });
			await session.ready;
			await session.close();

			const [cred, err] = await session.auth();

			assertEquals(cred, undefined);
			assertInstanceOf(err, Error);
		});

		await t.step("a malformed later answer is a protocol violation", async () => {
			const ok = await encodeMessageToUint8Array((w) =>
				new AuthOkMessage({ root: "/room/1/", subscribePatterns: ["/"] }).encode(w)
			);
			// Then a reply of an unknown type.
			const mock = new MockWebTransportSession({
				openStreamResponses: [new Uint8Array([...ok, 9])],
			});
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred] = await session.auth(new TextEncoder().encode("room1"));
			assertExists(cred);
			const info = await session.closed;

			assertEquals(info.code, SessionErrorCode.ProtocolViolation);
			assertInstanceOf(cred.context.err(), AuthViolation);
		});

		await t.step("auth gives up when its signal settles first", async () => {
			const mock = new MockWebTransportSession({ openStreamResponses: [new Uint8Array(0)] });
			const session = new Session({ transport: mock });
			await session.ready;

			const [cred, err] = await session.auth(
				new TextEncoder().encode("room1"),
				Promise.resolve(),
			);

			assertEquals(cred, undefined);
			assertEquals(err?.message, "moq: auth abandoned");
			await session.close();
		});

		await t.step("a malformed incoming AUTH is a protocol violation", async () => {
			// The stream type, then an AUTH whose token runs past its body.
			const buf = await encodeMessageToUint8Array(async (w) => {
				await writeVarint(w, BiStreamTypes.AuthStreamType);
				const [, err] = await w.write(new Uint8Array([1, 9]));
				return err;
			});
			const mock = new MockWebTransportSession({
				openStreamResponses: [],
				acceptStreamData: [{ type: BiStreamTypes.AuthStreamType, data: buf }],
			});
			const session = new Session({ transport: mock });
			await session.ready;

			const info = await session.closed;

			assertEquals(info.code, SessionErrorCode.ProtocolViolation);
		});

		await t.step("an incoming auth stream is refused as not supported", async () => {
			const buf = await encodeMessageToUint8Array(async (w) => {
				await writeVarint(w, BiStreamTypes.AuthStreamType);
				return await new AuthMessage({ token: new TextEncoder().encode("t") }).encode(w);
			});
			const mock = new MockWebTransportSession({
				openStreamResponses: [],
				acceptStreamData: [{ type: BiStreamTypes.AuthStreamType, data: buf }],
			});
			const session = new Session({ transport: mock });
			await session.ready;

			await new Promise((resolve) => setTimeout(resolve, 10));

			const written = (mock.acceptStreamWrittenData[0] ?? []).flatMap((b) => [...b]);
			const refusal = await encodeMessageToUint8Array((w) =>
				new AuthErrorMessage({
					code: SessionErrorCode.NotSupported,
					reason: "tokens are not verified in band",
				}).encode(w)
			);
			assertEquals(new Uint8Array(written), refusal);
			await session.close();
		});

		await t.step("getStats returns zero values when transport has no getStats", async () => {
			const mock = new MockWebTransportSession({});

			const session = new Session({ transport: mock });
			await session.ready;

			const stats: SessionStats = await session.getStats();
			assertEquals(stats.estimatedBitrate, 0);
			assertEquals(stats.rtt, 0);
			assertEquals(stats.bytesSent, 0);
			assertEquals(stats.bytesReceived, 0);

			await session.close();
		});

		await t.step(
			"getStats populates rtt, bytesSent, bytesReceived from transport getStats",
			async () => {
				const mock = new MockWebTransportSession({
					stats: {
						smoothedRtt: 42,
						bytesSent: 1000,
						bytesReceived: 2000,
					},
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const stats: SessionStats = await session.getStats();
				assertEquals(stats.rtt, 42);
				assertEquals(stats.bytesSent, 1000);
				assertEquals(stats.bytesReceived, 2000);
				assertEquals(stats.estimatedBitrate, 0);

				await session.close();
			},
		);

		await t.step(
			"getStats reflects estimatedBitrate after probe response received",
			async () => {
				const rsp = new ProbeMessage({ bitrate: 5000 });
				const rspBytes = await encodeMessageToUint8Array(async (w) => rsp.encode(w));

				const mock = new MockWebTransportSession({
					openStreamResponses: [rspBytes],
					acceptUniStreamData: [await peerSetupUniStream()],
				});

				const session = new Session({ transport: mock });
				await session.ready;

				const [gen, err] = await session.probe(1234);
				assertEquals(err, undefined);
				await gen!.next();

				const stats: SessionStats = await session.getStats();
				assertEquals(stats.estimatedBitrate, 5000);

				await session.close();
			},
		);

		await t.step("getStats reflects estimatedBitrate set by detectProbeStats", async () => {
			const req = new ProbeMessage({ bitrate: 1234 });
			const reqBytes = await encodeMessageToUint8Array(async (w) => {
				await writeVarint(w, BiStreamTypes.ProbeStreamType);
				return await req.encode(w);
			});
			const mock = new MockWebTransportSession({
				acceptStreamData: [{ type: BiStreamTypes.ProbeStreamType, data: reqBytes }],
				stats: { estimatedSendRate: 7777 },
			});

			const session = new Session({ transport: mock });
			await session.ready;

			await new Promise((resolve) => setTimeout(resolve, 300));

			const stats: SessionStats = await session.getStats();
			assertEquals(stats.estimatedBitrate, 7777);

			await session.close();
		});

		await t.step(
			"getStats reflects frequent estimatedBitrate updates even if delta is small",
			async () => {
				const req = new ProbeMessage({ bitrate: 1234 });
				const reqBytes = await encodeMessageToUint8Array(async (w) => {
					await writeVarint(w, BiStreamTypes.ProbeStreamType);
					return await req.encode(w);
				});

				const stats = { estimatedSendRate: 8000 };
				const mock = new MockWebTransportSession({
					acceptStreamData: [{ type: BiStreamTypes.ProbeStreamType, data: reqBytes }],
					stats,
				});

				const session = new Session({
					transport: mock,
					options: {
						probeIntervalMs: 10,
						probeMaxDelta: 1000.0, // huge delta
					},
				});
				await session.ready;

				// Wait for initial detection
				await new Promise((resolve) => setTimeout(resolve, 50));
				let currentStats = await session.getStats();
				assertEquals(currentStats.estimatedBitrate, 8000);

				// Update bitrate by a small amount
				stats.estimatedSendRate = 8100; // 1.25% change, much smaller than 100000%

				// Wait for next tick
				await new Promise((resolve) => setTimeout(resolve, 50));
				currentStats = await session.getStats();
				assertEquals(currentStats.estimatedBitrate, 8100);

				await session.close();
			},
		);

		await t.step("each probe iterator ends when the session closes", async () => {
			const mock = new MockWebTransportSession({
				acceptUniStreamData: [await peerSetupUniStream()],
			});
			const session = new Session({ transport: mock });
			await session.ready;
			const [gen1] = await session.probe(1000);
			const [gen2] = await session.probe(2000);
			assert(gen1 !== gen2, "each call should return a new iterator");
			const drain = async (gen: AsyncGenerator<unknown>) => {
				for await (const _ of gen);
			};
			const draining = Promise.all([drain(gen1!), drain(gen2!)]);

			await session.close();

			await draining;
		});

		await t.step("probeTargets ends when the session closes", async () => {
			const session = new Session({ transport: new MockWebTransportSession({}) });
			await session.ready;
			const targets = session.probeTargets();

			await session.close();

			assertEquals((await targets.next()).done, true);
		});
	},
});
