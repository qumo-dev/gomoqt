import {
	assertEquals,
	assertExists,
	assertInstanceOf,
	assertRejects,
	assertStringIncludes,
} from "@std/assert";
import { FakeTime } from "@std/testing/time";

// Mock WebTransport for testing
// deno-lint-ignore-file no-explicit-any
class MockWebTransport implements WebTransport {
	ready: Promise<undefined>;
	closed: Promise<WebTransportCloseInfo>;
	incomingBidirectionalStreams: ReadableStream<WebTransportBidirectionalStream>;
	incomingUnidirectionalStreams: ReadableStream<any>;
	datagrams: WebTransportDatagramDuplexStream;
	#closeResolve?: (info: WebTransportCloseInfo) => void;

	constructor(_url: string | URL, _options?: WebTransportOptions) {
		this.ready = Promise.resolve(undefined);
		this.closed = new Promise((resolve) => {
			this.#closeResolve = resolve;
		});

		// Mock incoming streams (empty for testing)
		this.incomingBidirectionalStreams = new ReadableStream({
			start(_controller) {
				// No incoming bidirectional streams for basic tests
			},
		});

		this.incomingUnidirectionalStreams = new ReadableStream({
			start(_controller) {
				// No incoming unidirectional streams for basic tests
			},
		});

		// Mock datagrams (unused in MOQ but required by WebTransport interface)
		this.datagrams = {
			readable: new ReadableStream(),
			writable: new WritableStream(),
			incomingHighWaterMark: 0,
			incomingMaxAge: 0,
			maxDatagramSize: 0,
			outgoingHighWaterMark: 0,
			outgoingMaxAge: 0,
		} as WebTransportDatagramDuplexStream;
	}

	async createBidirectionalStream(): Promise<WebTransportBidirectionalStream> {
		const writable = new WritableStream({
			write(_chunk) {
				// Mock write implementation
			},
		});
		const readable = new ReadableStream({
			start(controller) {
				// Enqueue minimal mock setup payload
				controller.enqueue(new Uint8Array([0x00, 0x00]));
				controller.close();
			},
		});
		return { writable, readable } as unknown as WebTransportBidirectionalStream;
	}

	async createUnidirectionalStream(): Promise<any> {
		return new WritableStream();
	}

	close() {
		if (this.#closeResolve) {
			this.#closeResolve({});
		}
	}

	getStats(): Promise<any> {
		return Promise.resolve({});
	}
}

import { ALPN, Client, connect, connectAny, ProtocolMismatchError } from "./client.ts";
import type { ConnectInit } from "./options.ts";

Deno.test("connect - uses default WebTransport options", async () => {
	let capturedOptions: WebTransportOptions | undefined;
	const factory = (url: string | URL, opts?: WebTransportOptions) => {
		capturedOptions = opts;
		return new MockWebTransport(url, opts);
	};

	try {
		await connect("https://example.com", { transportFactory: factory });
	} catch {
		// Expected: mock doesn't speak MOQ setup
	}

	assertExists(capturedOptions);
	assertEquals(capturedOptions!.allowPooling, false);
	assertEquals(capturedOptions!.congestionControl, "low-latency");
	assertEquals(capturedOptions!.requireUnreliable, true);
});

Deno.test("connect - merges custom transportOptions", async () => {
	let capturedOptions: WebTransportOptions | undefined;
	const factory = (url: string | URL, opts?: WebTransportOptions) => {
		capturedOptions = opts;
		return new MockWebTransport(url, opts);
	};
	const init: ConnectInit = {
		transportOptions: { allowPooling: true, congestionControl: "throughput" },
		transportFactory: factory,
	};

	try {
		await connect("https://example.com", init);
	} catch {
		// Expected
	}

	assertEquals(capturedOptions!.allowPooling, true);
	assertEquals(capturedOptions!.congestionControl, "throughput");
	assertEquals(capturedOptions!.requireUnreliable, true);
});

Deno.test("connect opens the global WebTransport when given no transportFactory", async () => {
	const opened: string[] = [];
	const original = (globalThis as any).WebTransport;
	(globalThis as any).WebTransport = class extends MockWebTransport {
		constructor(url: string | URL, options?: WebTransportOptions) {
			super(url, options);
			opened.push(String(url));
		}
	};
	try {
		const session = await connect(new URL("https://example.com/moq"));
		await session.close();
	} finally {
		(globalThis as any).WebTransport = original;
	}

	assertEquals(opened, ["https://example.com/moq"]);
});

Deno.test("Client.dial connects with the init it was made with", async () => {
	const opened: string[] = [];
	const client = new Client({
		transportFactory: (u, o) => {
			opened.push(String(u));
			return new MockWebTransport(u, o);
		},
	});

	const session = await client.dial("https://example.com");
	await session.close();

	assertEquals(opened, ["https://example.com"]);
});

Deno.test("connect - propagates transport errors", async () => {
	class FailingTransport extends MockWebTransport {
		constructor(url: string | URL, options?: WebTransportOptions) {
			super(url, options);
			this.ready = Promise.reject(new Error("Connection refused"));
			this.ready.catch(() => {});
		}
	}

	await assertRejects(
		() =>
			connect("https://example.com", {
				transportFactory: (u, o) => new FailingTransport(u, o),
			}),
		Error,
	);
});

Deno.test("Client - ALPN constant is moq-lite-06", () => {
	assertEquals(ALPN, "moq-lite-06");
});

/**
 * A transport whose server picks `picked`, as WebTransport reports it: the
 * protocol is empty until the handshake completes.
 */
class NegotiatingTransport extends MockWebTransport {
	protocol = "";
	constructor(url: string | URL, options: WebTransportOptions | undefined, picked: string) {
		super(url, options);
		this.ready = this.ready.then(() => {
			this.protocol = picked;
			return undefined;
		});
	}
}

Deno.test("connect offers moq-lite-06 and gives the version the server picked", async () => {
	let offered: unknown;
	const session = await connect("https://example.com", {
		transportFactory: (u, o) => {
			offered = (o as { protocols?: unknown }).protocols;
			return new NegotiatingTransport(u, o, "moq-lite-06");
		},
	});
	await session.close();

	assertEquals(offered, ["moq-lite-06"]);
	assertEquals(session.protocol, "moq-lite-06");
});

Deno.test("connect checks the version the server picks", async (t) => {
	const cases: { name: string; offered?: string[]; picked: string; mismatch: boolean }[] = [
		{ name: "a server that names none speaks the one offered", picked: "", mismatch: false },
		{ name: "one offered, another picked", picked: "moq-lite-07", mismatch: true },
		{
			name: "several offered, one picked",
			offered: ["moq-lite-07", "moq-lite-06"],
			picked: "moq-lite-06",
			mismatch: false,
		},
		{
			name: "several offered, none picked",
			offered: ["moq-lite-07", "moq-lite-06"],
			picked: "",
			mismatch: true,
		},
	];
	for (const c of cases) {
		await t.step(c.name, async () => {
			const init: ConnectInit = {
				transportOptions: c.offered ? ({ protocols: c.offered } as any) : undefined,
				transportFactory: (u, o) => new NegotiatingTransport(u, o, c.picked),
			};
			if (!c.mismatch) {
				const session = await connect("https://example.com", init);
				await session.close();
				return;
			}
			const offered = c.offered ?? ["moq-lite-06"];
			const err = await assertRejects(() => connect("https://example.com", init), Error);
			const cause = err.cause;
			assertInstanceOf(cause, ProtocolMismatchError);
			assertEquals(cause.offered, offered);
			assertEquals(cause.negotiated, c.picked);
			assertStringIncludes(cause.message, offered.join(", "));
		});
	}
});

// A transport whose handshake fails, as a full relay's refused upgrade does.
class RefusedTransport extends MockWebTransport {
	constructor(url: string | URL, options?: WebTransportOptions) {
		super(url, options);
		this.ready = Promise.reject(new Error(`refused: ${url}`));
		this.ready.catch(() => {});
	}
}

// A transport whose handshake completes only when the test calls
// completeHandshake, if ever. It records being closed.
class HangingTransport extends MockWebTransport {
	closedByClient = false;
	completeHandshake: () => void = () => {};
	constructor(url: string | URL, options?: WebTransportOptions) {
		super(url, options);
		this.ready = new Promise((resolve) => {
			this.completeHandshake = () => resolve(undefined);
		});
	}
	override close() {
		this.closedByClient = true;
		super.close();
	}
}

// A factory giving a HangingTransport for "https://slow.example" and a
// working one for any other URL; it keeps the hanging ones it made.
class SlowFirstFactory {
	readonly hanging: HangingTransport[] = [];
	make = (u: string | URL, o?: WebTransportOptions): WebTransport => {
		if (String(u) !== "https://slow.example") return new MockWebTransport(u, o);
		const t = new HangingTransport(u, o);
		this.hanging.push(t);
		return t;
	};
}

Deno.test("connectAny opens the next URL when the first refuses", async () => {
	const factory = (u: string | URL, o?: WebTransportOptions) =>
		String(u) === "https://full.example"
			? new RefusedTransport(u, o)
			: new MockWebTransport(u, o);

	const got = await connectAny(["https://full.example", "https://next.example"], {
		transportFactory: factory,
	});
	await got.session.close();

	assertEquals({ url: got.url, index: got.index }, { url: "https://next.example", index: 1 });
});

Deno.test("connectAny closes a URL that does not answer in time", async () => {
	using time = new FakeTime();
	const factory = new SlowFirstFactory();

	const opening = connectAny(["https://slow.example", "https://next.example"], {
		transportFactory: factory.make,
		attemptTimeout: 10,
	});
	await time.tickAsync(10);
	await (await opening).session.close();

	assertEquals(factory.hanging.map((t) => t.closedByClient), [true]);
});

Deno.test("connectAny opens the next URL after one does not answer in time", async () => {
	using time = new FakeTime();
	const factory = new SlowFirstFactory();

	const opening = connectAny(["https://slow.example", "https://next.example"], {
		transportFactory: factory.make,
		attemptTimeout: 10,
	});
	await time.tickAsync(10);
	const got = await opening;
	await got.session.close();

	assertEquals(got.url, "https://next.example");
});

Deno.test("connectAny leaves closed a session whose handshake completes after its timeout", async () => {
	using time = new FakeTime();
	const factory = new SlowFirstFactory();

	const opening = connectAny(["https://slow.example", "https://next.example"], {
		transportFactory: factory.make,
		attemptTimeout: 10,
	});
	await time.tickAsync(10);
	await (await opening).session.close();
	factory.hanging[0]?.completeHandshake();
	await time.runMicrotasks();

	assertEquals(factory.hanging.map((t) => t.closedByClient), [true]);
});

Deno.test("connectAny closes the attempt in progress when its signal aborts", async () => {
	const factory = new SlowFirstFactory();
	const controller = new AbortController();
	const reason = new Error("unmounted");

	const opening = connectAny(["https://slow.example", "https://next.example"], {
		transportFactory: factory.make,
		attemptTimeout: 0,
		signal: controller.signal,
	});
	controller.abort(reason);
	const err = await assertRejects(() => opening);

	assertEquals({ err, closed: factory.hanging.map((t) => t.closedByClient) }, {
		err: reason,
		closed: [true],
	});
});

Deno.test("connectAny rejects with each URL's error, in order, when none takes the session", async () => {
	const err = await assertRejects(
		() =>
			connectAny(["https://a.example", "https://b.example"], {
				transportFactory: (u, o) => new RefusedTransport(u, o),
			}),
		AggregateError,
	);

	assertEquals(
		err.errors.map((e: Error) => e.cause instanceof Error ? e.cause.message : undefined),
		["refused: https://a.example", "refused: https://b.example"],
	);
});

Deno.test("connectAny reports a timed-out URL's error as connect reports a refused one", async () => {
	using time = new FakeTime();

	const opening = connectAny(["https://slow.example"], {
		transportFactory: new SlowFirstFactory().make,
		attemptTimeout: 10,
	});
	opening.catch(() => {});
	await time.tickAsync(10);
	const err = await assertRejects(() => opening, AggregateError);

	assertEquals(
		err.errors.map((e: Error) => [
			e.message.startsWith("failed to connect:"),
			e.cause instanceof DOMException ? e.cause.name : undefined,
		]),
		[[true, "TimeoutError"]],
	);
});

Deno.test("connectAny refuses an empty list", async () => {
	await assertRejects(() => connectAny([]), TypeError);
});

Deno.test("connectAny refuses an unknown transport", async () => {
	// reason: a value that the type forbids, as JavaScript or configuration can pass.
	const init = { transport: "carrier-pigeon" } as unknown as Parameters<typeof connectAny>[1];

	await assertRejects(() => connectAny(["https://a.example"], init), TypeError);
});

Deno.test("connectAny lets a webSocketURL that throws reject with its own error", async () => {
	const err = new RangeError("no WebSocket address for this relay");

	const got = await assertRejects(() =>
		connectAny(["https://a.example"], {
			webSocketURL: () => {
				throw err;
			},
		})
	);

	assertEquals(got, err);
});

/**
 * Starts a local HTTP server that refuses every request with 400 and records
 * what was asked of it: enough to see where and how `connect` dials a
 * WebSocket, without a QMux peer.
 */
function startRefusingServer(): {
	port: number;
	requests: { path: string; subprotocols: string | null }[];
	stop: () => Promise<void>;
} {
	const requests: { path: string; subprotocols: string | null }[] = [];
	const server = Deno.serve({ port: 0, hostname: "127.0.0.1", onListen: () => {} }, (req) => {
		const url = new URL(req.url);
		requests.push({
			path: url.pathname + url.search,
			subprotocols: req.headers.get("sec-websocket-protocol"),
		});
		return new Response("refused", { status: 400 });
	});
	return { port: server.addr.port, requests, stop: () => server.shutdown() };
}

const webSocketDialCases = [
	{
		name: "at the URL it was given",
		init: { transport: "websocket" },
		expectedPath: "/moq?jwt=a.b.c",
	},
	{
		name: "at webSocketURL when there is one",
		init: { transport: "websocket", webSocketURL: "/elsewhere?jwt=x.y.z" },
		expectedPath: "/elsewhere?jwt=x.y.z",
	},
] as const;

for (const c of webSocketDialCases) {
	Deno.test({
		name: `connect dials the WebSocket ${c.name}`,
		fn: async () => {
			const server = startRefusingServer();
			const base = `http://127.0.0.1:${server.port}`;
			const init = "webSocketURL" in c.init
				? { ...c.init, webSocketURL: base + c.init.webSocketURL }
				: c.init;

			try {
				await assertRejects(
					() => connect(`${base}/moq?jwt=a.b.c`, init),
					Error,
					"failed to connect",
				);
			} finally {
				await server.stop();
			}

			assertEquals(server.requests, [{
				path: c.expectedPath,
				subprotocols: "qmux-02.moq-lite-06",
			}]);
		},
	});
}

const invalidTransports = ["ws", "WebSocket", "auto", ""] as const;

for (const transport of invalidTransports) {
	Deno.test(`connect rejects the transport ${JSON.stringify(transport)}`, async () => {
		// reason: a value that the type forbids, as JavaScript or configuration can pass.
		const init = { transport } as unknown as Parameters<typeof connect>[1];

		await assertRejects(
			() => connect("https://example.com", init),
			TypeError,
			'transport must be "webtransport" or "websocket"',
		);
	});
}

Deno.test({
	name: "connectAny dials each URL's WebSocket where webSocketURL says for it",
	fn: async () => {
		const server = startRefusingServer();
		const base = `http://127.0.0.1:${server.port}`;

		try {
			await assertRejects(
				() =>
					connectAny([`${base}/a`, `${base}/b`], {
						transport: "websocket",
						webSocketURL: (u) => `${u}/ws`,
					}),
				AggregateError,
			);
		} finally {
			await server.stop();
		}

		assertEquals(server.requests.map((r) => r.path), ["/a/ws", "/b/ws"]);
	},
});

Deno.test("connectAny refuses a webSocketURL that is not a function", async () => {
	// reason: a value that the type forbids, as JavaScript can pass.
	const init = { webSocketURL: "wss://one.example" } as unknown as Parameters<
		typeof connectAny
	>[1];

	await assertRejects(() => connectAny(["https://a.example"], init), TypeError);
});
