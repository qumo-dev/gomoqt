import { assert, assertEquals, assertExists, assertInstanceOf, assertRejects } from "@std/assert";
import { FakeTime } from "@std/testing/time";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError } from "@okdaichi/golikejs/io";
import type { Stream } from "./internal/webtransport/mod.ts";
import { Client } from "./client.ts";
import { Session } from "./session.ts";
import { MockWebTransportSession } from "./session_test.ts";
import {
	AnnounceEndMessage,
	AnnounceMessageTypes,
	AnnounceOkMessage,
	AnnounceRequestMessage,
	AnnounceStartMessage,
	GoawayMessage,
	SetupMessage,
	SubscribeOkMessage,
	SubscribeRedirectMessage,
	TrackInfoMessage,
	writeVarint,
} from "./internal/message/mod.ts";
import { MESSAGE_TYPE_SUBSCRIBE_OK, MESSAGE_TYPE_SUBSCRIBE_REDIRECT } from "./subscribe_stream.ts";
import { BiStreamTypes, UniStreamTypes } from "./stream_type.ts";
import { DefaultTrackMux } from "./track_mux.ts";
import type { ConnectInit } from "./options.ts";
import { FetchRequest } from "./fetch.ts";
import { Frame } from "./frame.ts";
import {
	ClientClosedError,
	PublicationClosedError,
	type Redirect,
	RedirectError,
	StopRedirect,
	TooManyRedirectsError,
} from "./error.ts";

async function openMock(mock: MockWebTransportSession, init: ConnectInit): Promise<Session> {
	const s = new Session({
		transport: mock,
		mux: init.mux,
		fetchHandler: init.fetchHandler,
		onGoaway: init.onGoaway,
		checkRedirect: init.checkRedirect,
		options: init.options,
	});
	await s.ready;
	return s;
}

async function bytesOf(write: (b: Buffer) => Promise<unknown>): Promise<Uint8Array> {
	const buf = Buffer.make(64);
	await write(buf);
	return buf.bytes();
}

function redirectResponse(init: { connectUri?: string; broadcastPath: string; trackName: string }) {
	return bytesOf(async (b) => {
		await writeVarint(b, MESSAGE_TYPE_SUBSCRIBE_REDIRECT);
		await new SubscribeRedirectMessage(init).encode(b);
	});
}

function okResponse(group = 1) {
	return bytesOf(async (b) => {
		await writeVarint(b, MESSAGE_TYPE_SUBSCRIBE_OK);
		await new SubscribeOkMessage({ group }).encode(b);
	});
}

function trackInfoResponse(timescale = 1000, priority = 2, maxAge = 500) {
	return bytesOf(async (b) => {
		await new TrackInfoMessage({
			timescale,
			publisherPriority: priority,
			publisherMaxAge: maxAge,
		}).encode(b);
	});
}

function fetchGroupResponse(payloadText: string) {
	return bytesOf(async (b) => {
		const payload = new TextEncoder().encode(payloadText);
		await writeVarint(b, 0);
		await writeVarint(b, payload.length);
		await b.write(payload);
	});
}

function goawayStreamItem(newSessionURI: string): Promise<{ type: number; data: Uint8Array }> {
	return bytesOf(async (b) => {
		await writeVarint(b, BiStreamTypes.GoawayStreamType);
		await new GoawayMessage({ newSessionURI }).encode(b);
	}).then((data) => ({ type: BiStreamTypes.GoawayStreamType, data }));
}

function peerSetupUniStream(): Promise<{ type: number; data: Uint8Array }> {
	return bytesOf(async (b) => {
		await writeVarint(b, UniStreamTypes.SetupStreamType);
		await new SetupMessage({}).encode(b);
	}).then((data) => ({ type: UniStreamTypes.SetupStreamType, data }));
}

function announceRequestStreamItem(prefix: string): Promise<{ type: number; data: Uint8Array }> {
	return bytesOf(async (b) => {
		await writeVarint(b, BiStreamTypes.AnnounceStreamType);
		await new AnnounceRequestMessage({ prefix }).encode(b);
	}).then((data) => ({ type: BiStreamTypes.AnnounceStreamType, data }));
}

function announceStartBytes(suffix: string): Promise<Uint8Array> {
	return bytesOf(async (b) => {
		await writeVarint(b, AnnounceMessageTypes.Start);
		await new AnnounceStartMessage({ suffix }).encode(b);
	});
}

function announceEndBytes(announceId: number): Promise<Uint8Array> {
	return bytesOf(async (b) => {
		await writeVarint(b, AnnounceMessageTypes.End);
		await new AnnounceEndMessage({ announceId }).encode(b);
	});
}

function announceStreamResponse(
	items: Uint8Array[],
	activeCount = items.length,
): Promise<Uint8Array> {
	return bytesOf(async (b) => {
		await new AnnounceOkMessage({ activeCount }).encode(b);
		for (const item of items) {
			await b.write(item);
		}
	});
}

function concat(chunks: Uint8Array[]): Uint8Array {
	const out = new Uint8Array(chunks.reduce((n, c) => n + c.length, 0));
	let off = 0;
	for (const c of chunks) {
		out.set(c, off);
		off += c.length;
	}
	return out;
}

Deno.test("Client pools sessions across concurrent subscribes and isolates DefaultTrackMux", async () => {
	const defaultMux = DefaultTrackMux;
	await defaultMux.publishFunc(
		new Promise<void>(() => {}),
		"/local-secret",
		async () => {},
	);

	let connectCount = 0;
	const createdInits: ConnectInit[] = [];
	const mock = new MockWebTransportSession({
		openStreamResponses: [await okResponse(1), await okResponse(2)],
	});

	const client = new Client({
		connect: (_url, init) => {
			connectCount++;
			createdInits.push(init);
			return openMock(mock, init);
		},
	});

	const [[t1, e1], [t2, e2]] = await Promise.all([
		client.subscribe("https://relay-a.example/moq#frag", "/live/a", "video"),
		client.subscribe("https://relay-a.example/moq", "/live/b", "audio"),
	]);

	assertEquals(e1, undefined);
	assertEquals(e2, undefined);
	assertExists(t1);
	assertExists(t2);
	assertEquals(connectCount, 1);
	assertEquals(createdInits.length, 1);
	assert(createdInits[0]?.mux !== undefined);
	assert(createdInits[0]?.mux !== defaultMux, "must not expose DefaultTrackMux");
	assertEquals(createdInits[0]?.mux?.trackInfo("/local-secret", "video"), undefined);

	await t1.close();
	await t2.close();
	await client.close();
	await defaultMux.close();
});

Deno.test("Client.subscribe unifies same-session and cross-session redirects", async (t) => {
	await t.step(
		"default policy follows 2 same-session hops and stops on cross-session",
		async () => {
			let dialsA = 0;
			let dialsB = 0;
			const mockA = new MockWebTransportSession({
				openStreamResponses: [
					await redirectResponse({ broadcastPath: "/hop1", trackName: "video" }),
					await redirectResponse({ broadcastPath: "/hop2", trackName: "video" }),
					await okResponse(),
					await redirectResponse({
						connectUri: "https://relay-b.example/",
						broadcastPath: "/live/cam1",
						trackName: "video",
					}),
				],
			});

			const client = new Client({
				connect: (url, init) => {
					if (url.startsWith("https://relay-a.example")) {
						dialsA++;
						return openMock(mockA, init);
					}
					dialsB++;
					return Promise.reject(
						new Error("should not dial relay B when CheckRedirect is unset"),
					);
				},
			});

			const [track, err1] = await client.subscribe(
				"https://relay-a.example/",
				"/start",
				"video",
			);
			assertEquals(err1, undefined);
			assertEquals(track?.broadcastPath, "/hop2");
			await track?.close();

			const [track2, err2] = await client.subscribe(
				"https://relay-a.example/",
				"/remote",
				"video",
			);
			assertEquals(track2, undefined);
			assertInstanceOf(err2, RedirectError);
			assertEquals(err2.cause, undefined);
			assertEquals(err2.redirect, {
				uri: "https://relay-b.example/",
				broadcastPath: "/live/cam1",
				trackName: "video",
			});
			assertEquals([dialsA, dialsB], [1, 0]);
			await client.close();
		},
	);

	await t.step(
		"default stops on 3rd same-session redirect with TooManyRedirectsError",
		async () => {
			const mock = new MockWebTransportSession({
				openStreamResponses: [
					await redirectResponse({ broadcastPath: "/h1", trackName: "video" }),
					await redirectResponse({ broadcastPath: "/h2", trackName: "video" }),
					await redirectResponse({ broadcastPath: "/h3", trackName: "video" }),
				],
			});
			const client = new Client({
				connect: (_u, init) => openMock(mock, init),
			});

			const [, err] = await client.subscribe("https://relay-a.example/", "/start", "video");
			assertInstanceOf(err, RedirectError);
			assertInstanceOf(err.cause, TooManyRedirectsError);
			assertEquals(err.redirect.broadcastPath, "/h3");
			await client.close();
		},
	);

	await t.step(
		"custom checkRedirect sees via[0] with uri, follows Relay A -> Relay B, and can veto",
		async () => {
			const calls: Array<{ to: Redirect; via: Redirect[] }> = [];
			const outOfScope = new Error("out of scope");
			let dialsB = 0;
			let dialsEvil = 0;

			const mockA = new MockWebTransportSession({
				openStreamResponses: [
					await redirectResponse({
						connectUri: "https://relay-b.example/",
						broadcastPath: "/b/alias",
						trackName: "hd",
					}),
					await redirectResponse({
						connectUri: "https://evil.example/",
						broadcastPath: "/victim/secret",
						trackName: "video",
					}),
				],
			});
			const mockB = new MockWebTransportSession({
				openStreamResponses: [
					await redirectResponse({ broadcastPath: "/b/real", trackName: "hd" }),
					await okResponse(),
				],
			});

			const sessionHooks: string[] = [];
			const client = new Client({
				onSession: (url) => {
					sessionHooks.push(url);
				},
				checkRedirect: (to, via) => {
					calls.push({ to: { ...to }, via: via.map((v) => ({ ...v })) });
					if (via[0]?.broadcastPath === "/.abr/evil") {
						for (const v of via) {
							v.broadcastPath = "/tampered";
						}
						return outOfScope;
					}
					for (const v of via) {
						v.broadcastPath = "/tampered";
					}
					if (to.uri === "https://evil.example/") {
						return StopRedirect;
					}
					return undefined;
				},
				connect: (url, init) => {
					if (url === "https://relay-a.example/") {
						return openMock(mockA, init);
					}
					if (url === "https://relay-b.example/") {
						dialsB++;
						return openMock(mockB, init);
					}
					dialsEvil++;
					return Promise.reject(new Error("should not dial evil"));
				},
			});

			const [tr, err1] = await client.subscribe(
				"https://relay-a.example/",
				"/.abr/cam1",
				"video",
			);
			assertEquals(err1, undefined);
			assertEquals(tr?.broadcastPath, "/b/real");
			assertEquals(tr?.trackName, "hd");
			assertEquals(calls, [
				{
					to: {
						uri: "https://relay-b.example/",
						broadcastPath: "/b/alias",
						trackName: "hd",
					},
					via: [{
						uri: "https://relay-a.example/",
						broadcastPath: "/.abr/cam1",
						trackName: "video",
					}],
				},
				{
					to: { uri: "", broadcastPath: "/b/real", trackName: "hd" },
					via: [
						{
							uri: "https://relay-a.example/",
							broadcastPath: "/.abr/cam1",
							trackName: "video",
						},
						{
							uri: "https://relay-b.example/",
							broadcastPath: "/b/alias",
							trackName: "hd",
						},
					],
				},
			]);
			assertEquals(sessionHooks, ["https://relay-a.example/", "https://relay-b.example/"]);
			await tr?.close();

			const [, err2] = await client.subscribe(
				"https://relay-a.example/",
				"/.abr/evil",
				"video",
			);
			assertInstanceOf(err2, RedirectError);
			assertEquals(err2.cause, outOfScope);
			assertEquals([dialsB, dialsEvil], [1, 0]);
			await client.close();
		},
	);

	await t.step("onSession failure closes session and fails subscribe", async () => {
		const mock = new MockWebTransportSession();
		const authErr = new Error("auth rejected");
		let sessionClosed: Promise<unknown> | undefined;
		const client = new Client({
			onSession: () => {
				throw authErr;
			},
			connect: async (_u, init) => {
				const s = await openMock(mock, init);
				sessionClosed = s.closed;
				return s;
			},
		});

		const [tr, err] = await client.subscribe("https://relay-a.example/", "/live/cam", "video");
		assertEquals(tr, undefined);
		assertEquals(err, authErr);
		await sessionClosed;
		await client.close();
	});
});

Deno.test("RemoteBroadcast remembers redirect target for fetchGroup and trackInfo", async () => {
	const mockA = new MockWebTransportSession({
		openStreamResponses: [
			await redirectResponse({
				connectUri: "https://relay-b.example/",
				broadcastPath: "/origin/cam1",
				trackName: "video-raw",
			}),
		],
	});
	const mockB = new MockWebTransportSession({
		openStreamResponses: [
			await okResponse(1),
			await fetchGroupResponse("keyframe-42"),
			await trackInfoResponse(90000, 1, 2000),
		],
	});

	const client = new Client({
		checkRedirect: () => undefined,
		connect: (url, init) => openMock(url === "https://relay-b.example/" ? mockB : mockA, init),
	});

	const rb = client.broadcast("https://relay-a.example/", "/.abr/cam1");
	assertEquals(rb.uri, "https://relay-a.example/");
	assertEquals(rb.resolvedUri, "https://relay-a.example/");
	assertEquals(rb.resolvedBroadcastPath, "/.abr/cam1");

	const [tr, subErr] = await rb.subscribe("video");
	assertEquals(subErr, undefined);
	assertExists(tr);
	assertEquals(rb.resolvedUri, "https://relay-b.example/");
	assertEquals(rb.resolvedBroadcastPath, "/origin/cam1");
	assertEquals(tr.trackName, "video-raw");

	const [gr, fetchErr] = await rb.fetchGroup("video", 42);
	assertEquals(fetchErr, undefined);
	assertExists(gr);
	const frame = new Frame(new ArrayBuffer(64));
	assertEquals(await gr.readFrame(frame), undefined);
	assertEquals(new TextDecoder().decode(frame.bytes), "keyframe-42");
	await gr.readFrame(frame);

	const [info, infoErr] = await rb.trackInfo("video");
	assertEquals(infoErr, undefined);
	assertEquals(info, { priority: 1, maxAge: 2000, timescale: 90000 });

	assertEquals(mockA.openStreamWrittenData.length, 1);
	assertEquals(mockB.openStreamWrittenData.length, 3);

	await tr.close();
	await client.close();
});

Deno.test("Client.discover handles ANNOUNCE_END and seamless GOAWAY migration", async (t) => {
	class HoldOpenAnnounceMock extends MockWebTransportSession {
		#streamUnblocks: Array<() => void> = [];
		#goawayReady?: Promise<void>;
		#releaseGoaway?: () => void;

		constructor(
			init: ConstructorParameters<typeof MockWebTransportSession>[0],
			gateAcceptStream = false,
		) {
			super(init);
			if (gateAcceptStream) {
				this.#goawayReady = new Promise<void>((r) => {
					this.#releaseGoaway = r;
				});
			}
		}

		triggerGoaway(): void {
			this.#releaseGoaway?.();
			this.#releaseGoaway = undefined;
		}

		override async openStream(
			options?: { signal?: AbortSignal },
		): Promise<[Stream, undefined] | [undefined, Error]> {
			const res = await super.openStream(options);
			if (!res[0] || this.openStreamWrittenData.length !== 1) {
				return res;
			}
			const inner = res[0];
			let resolved = false;
			let unblock!: () => void;
			const hold = new Promise<void>((r) => {
				unblock = () => {
					if (!resolved) {
						resolved = true;
						r();
					}
				};
			});
			this.#streamUnblocks.push(unblock);
			const origRead = inner.readable.read;
			const origCancel = inner.readable.cancel;
			const origClose = inner.writable.close;
			return [{
				writable: {
					...inner.writable,
					close: async () => {
						unblock();
						await origClose();
					},
				},
				readable: {
					...inner.readable,
					read: async (p: Uint8Array) => {
						const r = await origRead(p);
						if (r[1] instanceof EOFError && !resolved) {
							await hold;
						}
						return r;
					},
					cancel: async (code: number) => {
						unblock();
						await origCancel(code);
					},
				},
			}, undefined];
		}

		override async acceptStream(): Promise<[Stream, undefined] | [undefined, Error]> {
			if (this.#goawayReady) {
				await this.#goawayReady;
				this.#goawayReady = undefined;
			}
			return await super.acceptStream();
		}

		override close(closeInfo?: WebTransportCloseInfo): void {
			this.triggerGoaway();
			for (const u of this.#streamUnblocks) u();
			super.close(closeInfo);
		}
	}

	await t.step("ANNOUNCE_END closes RemoteBroadcast", async () => {
		const mock = new HoldOpenAnnounceMock({
			acceptUniStreamData: [await peerSetupUniStream()],
			openStreamResponses: [
				concat([
					await announceStreamResponse([await announceStartBytes("cam1")], 1),
					await announceEndBytes(0),
				]),
			],
		});
		const client = new Client({
			connect: (_u, init) => openMock(mock, init),
		});

		const ac = new AbortController();
		const gen = client.discover("https://relay-a.example/", "/live/" as const, {
			signal: ac.signal,
		});
		const rb = (await gen.next()).value!;
		assertEquals(rb.broadcastPath, "/live/cam1");
		await rb.ended();
		assertEquals(rb.isActive(), false);

		ac.abort();
		await gen.return(undefined);
		await client.close();
	});

	await t.step("GOAWAY migrates seamlessly without duplicate yields", async () => {
		using time = new FakeTime();

		const mockA = new HoldOpenAnnounceMock({
			acceptUniStreamData: [await peerSetupUniStream()],
			openStreamResponses: [
				await announceStreamResponse([
					await announceStartBytes("survives"),
					await announceStartBytes("vanishes-on-migrate"),
				], 2),
			],
			acceptStreamData: [
				await goawayStreamItem("https://relay-b.example/"),
			],
		}, true);
		const mockB = new HoldOpenAnnounceMock({
			acceptUniStreamData: [await peerSetupUniStream()],
			openStreamResponses: [
				await announceStreamResponse([
					await announceStartBytes("survives"),
					await announceStartBytes("only-on-b"),
				], 2),
				await okResponse(),
			],
		});

		const goaways: Array<[string, string]> = [];
		const client = new Client({
			onGoaway: (u, next) => goaways.push([u, next]),
			connect: (url, init) =>
				openMock(url === "https://relay-b.example/" ? mockB : mockA, init),
		});
		client._setGoawayGraceMs(50);

		const ac = new AbortController();
		const gen = client.discover("https://relay-a.example/", "/live/" as const, {
			signal: ac.signal,
		});

		try {
			const first = (await gen.next()).value!;
			const second = (await gen.next()).value!;
			assertEquals([first.broadcastPath, second.broadcastPath], [
				"/live/survives",
				"/live/vanishes-on-migrate",
			]);

			const thirdPromise = gen.next();
			mockA.triggerGoaway();
			await time.runMicrotasks();
			const third = (await thirdPromise).value!;
			assertEquals(third.broadcastPath, "/live/only-on-b");
			assertEquals(goaways, [["https://relay-a.example/", "https://relay-b.example/"]]);

			assertEquals(first.isActive(), true);
			assertEquals(first.uri, "https://relay-b.example/");
			assertEquals(second.isActive(), true);
			await time.tickAsync(60);
			assertEquals(second.isActive(), false);
			await second.ended();

			const [tr, err] = await client.subscribe(
				"https://relay-a.example/",
				"/live/only-on-b",
				"video",
			);
			assertEquals(err, undefined);
			assertEquals(tr?.broadcastPath, "/live/only-on-b");
			await tr?.close();
		} finally {
			ac.abort();
			await gen.return(undefined);
			await client.close();
		}
	});

	await t.step("client.close ends active discover with ClientClosedError", async () => {
		const mock = new HoldOpenAnnounceMock({
			acceptUniStreamData: [await peerSetupUniStream()],
			openStreamResponses: [
				await announceStreamResponse([await announceStartBytes("cam1")], 1),
			],
		});
		const client = new Client({
			connect: (_u, init) => openMock(mock, init),
		});

		const gen = client.discover("https://relay-a.example/", "/live/" as const);
		try {
			const rb = (await gen.next()).value!;
			assertEquals(rb.broadcastPath, "/live/cam1");
			const nextPromise = gen.next();
			await client.close();
			await assertRejects(() => nextPromise, ClientClosedError);
			assertEquals(rb.isActive(), false);
		} finally {
			await gen.return(undefined);
			await client.close();
		}
	});
});

Deno.test("Client respects idleTimeout, closeIdleSessions, and close", async () => {
	using time = new FakeTime();

	const mock1 = new MockWebTransportSession({
		openStreamResponses: [await okResponse(), await fetchGroupResponse("g1")],
	});
	const mock2 = new MockWebTransportSession({
		openStreamResponses: [await okResponse()],
	});

	const closedFlags = [false, false];
	let idx = 0;
	const client = new Client({
		idleTimeout: 50,
		connect: async (_u, init) => {
			const i = idx++;
			const s = await openMock(i === 0 ? mock1 : mock2, init);
			s.closed.then(() => {
				closedFlags[i] = true;
			});
			return s;
		},
	});

	const [tr] = await client.subscribe("https://relay.example/", "/live/cam", "video");
	assertExists(tr);
	const [gr] = await client.fetch(
		"https://relay.example/",
		new FetchRequest({
			broadcastPath: "/live/cam",
			trackName: "video",
			priority: 0,
			groupSequence: 1,
		}),
	);
	assertExists(gr);

	await time.tickAsync(200);
	assertEquals(closedFlags[0], false);

	const f = new Frame(new ArrayBuffer(32));
	await gr.readFrame(f);
	await gr.readFrame(f);
	await tr.close();
	await time.runMicrotasks();

	await time.tickAsync(30);
	assertEquals(closedFlags[0], false);
	await time.tickAsync(30);
	assertEquals(closedFlags[0], true);

	// closeIdleSessions immediately closes idle pooled sessions without waiting.
	const [tr2] = await client.subscribe("https://relay.example/", "/live/cam", "video");
	assertExists(tr2);
	await client.closeIdleSessions();
	assertEquals(closedFlags[1], false);
	await tr2.close();
	await time.runMicrotasks();
	await client.closeIdleSessions();
	assertEquals(closedFlags[1], true);

	await client.close();
	const [, errAfterClose] = await client.subscribe(
		"https://relay.example/",
		"/live/cam",
		"video",
	);
	assertInstanceOf(errAfterClose, ClientClosedError);
});

Deno.test("Client.publish shares pooled session with subscribe and isolates redirected relays", async () => {
	const defaultMux = DefaultTrackMux;
	await defaultMux.publishFunc(
		new Promise<void>(() => {}),
		"/default-secret",
		async () => {},
	);

	let dialsA = 0;
	let dialsB = 0;
	let muxA: ConnectInit["mux"];
	let muxB: ConnectInit["mux"];
	const mockA = new MockWebTransportSession({
		openStreamResponses: [
			await okResponse(),
			await redirectResponse({
				connectUri: "https://relay-b.example/",
				broadcastPath: "/origin/other",
				trackName: "video",
			}),
		],
	});
	const mockB = new MockWebTransportSession({
		openStreamResponses: [await okResponse()],
	});

	const client = new Client({
		checkRedirect: () => undefined,
		connect: (url, init) => {
			if (url === "https://relay-b.example/") {
				dialsB++;
				muxB = init.mux;
				return openMock(mockB, init);
			}
			dialsA++;
			muxA = init.mux;
			return openMock(mockA, init);
		},
	});

	// Input validation checks.
	const [, badPathErr] = await client.publishFunc(
		"https://relay-a.example/",
		"bad-path" as `/${string}`,
		async () => {},
	);
	assert(badPathErr !== undefined);
	// deno-lint-ignore no-explicit-any
	const [, nilHandlerErr] = await client.publish(
		"https://relay-a.example/",
		"/room/1/alice",
		null as any,
	);
	assert(nilHandlerErr !== undefined);
	// deno-lint-ignore no-explicit-any
	const [, nilFnErr] = await client.publishFunc(
		"https://relay-a.example/",
		"/room/1/alice",
		null as any,
	);
	assert(nilFnErr !== undefined);

	const [tr, subErr] = await client.subscribe(
		"https://relay-a.example/",
		"/server/track",
		"video",
	);
	assertEquals(subErr, undefined);
	assertExists(tr);

	const [pub, pubErr] = await client.publishFunc(
		"https://relay-a.example/",
		"/room/1/alice",
		async () => {},
	);
	assertEquals(pubErr, undefined);
	assertExists(pub);
	assertEquals(pub.uri, "https://relay-a.example/");
	assertEquals(pub.broadcastPath, "/room/1/alice");
	assertEquals(pub.isActive(), true);
	assertEquals(pub.err(), undefined);
	assertEquals(dialsA, 1);

	assertExists(muxA);
	assert(muxA.trackInfo("/room/1/alice", "audio") !== undefined);
	assertEquals(defaultMux.trackInfo("/room/1/alice", "audio"), undefined);

	// Follow cross-session redirect to relay B and verify relay B sees neither relay A's pub nor DefaultTrackMux.
	const [trB, subBErr] = await client.subscribe(
		"https://relay-a.example/",
		"/.abr/other",
		"video",
	);
	assertEquals(subBErr, undefined);
	assertExists(trB);
	assertEquals(dialsB, 1);
	assertExists(muxB);
	assertEquals(muxB.trackInfo("/room/1/alice", "audio"), undefined);
	assertEquals(muxB.trackInfo("/default-secret", "audio"), undefined);

	await tr.close();
	await trB.close();
	await pub.close();
	await client.close();
	await defaultMux.close();
});

Deno.test("Publication.reannounce, supersession, and idleTimeout", async () => {
	using time = new FakeTime();

	const mock = new MockWebTransportSession({
		acceptUniStreamData: [await peerSetupUniStream()],
		acceptStreamData: [await announceRequestStreamItem("/room/1/")],
	});
	const closedFlags = [false];
	let sessionMux: ConnectInit["mux"];
	const client = new Client({
		idleTimeout: 50,
		connect: async (_u, init) => {
			sessionMux = init.mux;
			const s = await openMock(mock, init);
			s.closed.then(() => {
				closedFlags[0] = true;
			});
			return s;
		},
	});

	const [pub1, err1] = await client.publishFunc(
		"https://relay.example/",
		"/room/1/alice",
		async () => {},
	);
	assertEquals(err1, undefined);
	assertExists(pub1);

	// Wait until mock peer announce stream writes ANNOUNCE_OK + initial ANNOUNCE_START.
	await time.runMicrotasks();
	assert(mock.acceptStreamWrittenData[0]!.length >= 3);
	const beforeCount = mock.acceptStreamWrittenData[0]!.length;

	// reannounce emits ANNOUNCE_END then ANNOUNCE_START without ending Publication.
	const reannErr = await pub1.reannounce();
	assertEquals(reannErr, undefined);
	assertEquals(pub1.isActive(), true);
	await time.runMicrotasks();
	assert(mock.acceptStreamWrittenData[0]!.length > beforeCount);
	assert(sessionMux?.trackInfo("/room/1/alice", "audio") !== undefined);

	// Second publication on the same (url, path) supersedes pub1 cleanly.
	const [pub2, err2] = await client.publishFunc(
		"https://relay.example/",
		"/room/1/alice",
		async () => {},
	);
	assertEquals(err2, undefined);
	assertExists(pub2);
	await pub1.ended();
	assertEquals(pub1.isActive(), false);
	assertEquals(pub1.err(), undefined);
	assertEquals(pub2.isActive(), true);

	// Active publication keeps session alive past idleTimeout.
	await time.tickAsync(200);
	assertEquals(closedFlags[0], false);

	// Closing pub2 releases the session ref and schedules idleTimeout close.
	await pub2.close();
	assertEquals(pub2.isActive(), false);
	assertEquals(pub2.err(), undefined);
	assertInstanceOf(await pub2.reannounce(), PublicationClosedError);
	assertEquals(sessionMux?.trackInfo("/room/1/alice", "audio"), undefined);

	await time.tickAsync(60);
	assertEquals(closedFlags[0], true);
	await client.close();
});

Deno.test("Publication migrates across GOAWAY and ends on session drop or client close", async () => {
	class GatedGoawayMock extends MockWebTransportSession {
		#goawayReady: Promise<void>;
		#release?: () => void;
		constructor(init: ConstructorParameters<typeof MockWebTransportSession>[0]) {
			super(init);
			this.#goawayReady = new Promise<void>((r) => {
				this.#release = r;
			});
		}
		triggerGoaway(): void {
			this.#release?.();
			this.#release = undefined;
		}
		override async acceptStream(): Promise<[Stream, undefined] | [undefined, Error]> {
			await this.#goawayReady;
			return await super.acceptStream();
		}
		override close(info?: WebTransportCloseInfo): void {
			this.triggerGoaway();
			super.close(info);
		}
	}

	const mockA = new GatedGoawayMock({
		acceptStreamData: [await goawayStreamItem("https://relay-b.example/")],
	});
	const mockB = new MockWebTransportSession();
	const mockC = new MockWebTransportSession();

	let muxA: ConnectInit["mux"];
	let muxB: ConnectInit["mux"];
	const closedA = { done: false };
	const sessionHooks: string[] = [];

	const client = new Client({
		onSession: (url) => {
			sessionHooks.push(url);
		},
		connect: async (url, init) => {
			if (url === "https://relay-a.example/") {
				muxA = init.mux;
				const s = await openMock(mockA, init);
				s.closed.then(() => {
					closedA.done = true;
				});
				return s;
			}
			if (url === "https://relay-b.example/") {
				muxB = init.mux;
				return await openMock(mockB, init);
			}
			return await openMock(mockC, init);
		},
	});

	const [pub, err] = await client.publishFunc(
		"https://relay-a.example/",
		"/room/1/alice",
		async () => {},
	);
	assertEquals(err, undefined);
	assertExists(pub);

	mockA.triggerGoaway();
	for (let i = 0; i < 20 && pub.uri !== "https://relay-b.example/"; i++) {
		await new Promise((r) => setTimeout(r, 0));
	}
	assertEquals(pub.uri, "https://relay-b.example/");
	assertEquals(pub.isActive(), true);
	assertEquals(sessionHooks, ["https://relay-a.example/", "https://relay-b.example/"]);
	assert(muxB?.trackInfo("/room/1/alice", "audio") !== undefined);
	assertEquals(muxA?.trackInfo("/room/1/alice", "audio"), undefined);
	assertEquals(closedA.done, true);

	// Involuntary session drop without GOAWAY ends publication with an error.
	mockB.close();
	await pub.ended();
	assertEquals(pub.isActive(), false);
	assert(pub.err() !== undefined);

	// Client.close ends active publications with ClientClosedError.
	const [pubC, errC] = await client.publishFunc(
		"https://relay-c.example/",
		"/room/2/bob",
		async () => {},
	);
	assertEquals(errC, undefined);
	assertExists(pubC);

	await client.close();
	await pubC.ended();
	assertEquals(pubC.isActive(), false);
	assertInstanceOf(pubC.err(), ClientClosedError);

	const [, afterCloseErr] = await client.publishFunc(
		"https://relay-c.example/",
		"/room/2/charlie",
		async () => {},
	);
	assertInstanceOf(afterCloseErr, ClientClosedError);
});

Deno.test("Client skips onSession on pre-ready GOAWAY and retries migration target", async () => {
	const mockA = new MockWebTransportSession();
	const mockB = new MockWebTransportSession({
		openStreamResponses: [await okResponse()],
	});

	const seenOnSession: string[] = [];
	const client = new Client({
		onSession: (url) => {
			seenOnSession.push(url);
		},
		connect: async (url, init) => {
			if (url === "https://relay-a.example/") {
				const s = await openMock(mockA, init);
				init.onGoaway?.("https://relay-b.example/");
				return s;
			}
			return await openMock(mockB, init);
		},
	});

	const [tr, err] = await client.subscribe("https://relay-a.example/", "/live/cam", "video");
	assertEquals(err, undefined);
	assertExists(tr);
	assertEquals(seenOnSession, ["https://relay-b.example/"]);

	await tr.close();
	await client.close();
});
