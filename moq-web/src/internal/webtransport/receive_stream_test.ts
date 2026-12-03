import { assertEquals, assertInstanceOf } from "@std/assert";
import { ReceiveStream } from "./receive_stream.ts";
import { streamReadError } from "./receive_stream.ts";
import { EOFError } from "@okdaichi/golikejs/io";
import { WebTransportStreamError } from "./error.ts";

function setupReader(data: Uint8Array[]) {
	let index = 0;
	const readableStream = new ReadableStream<Uint8Array>({
		pull(controller) {
			if (index < data.length) {
				controller.enqueue(data[index]!);
				index++;
			} else {
				controller.close();
			}
		},
	});
	const reader = new ReceiveStream({ stream: readableStream });
	return { reader };
}

Deno.test("ReceiveStream", async (t) => {
	await t.step("read - should read data from stream", async () => {
		const { reader } = setupReader([new Uint8Array([1, 2, 3, 4, 5])]);

		const buf = new Uint8Array(5);
		const [n, err] = await reader.read(buf);

		assertEquals(err, undefined);
		assertEquals(n, 5);
		assertEquals(buf, new Uint8Array([1, 2, 3, 4, 5]));
	});

	await t.step(
		"read - should return EOFError when stream is empty",
		async () => {
			const { reader } = setupReader([]);

			const buf = new Uint8Array(5);
			const [n, err] = await reader.read(buf);

			assertEquals(n, 0);
			assertInstanceOf(err, EOFError);
		},
	);

	await t.step("read - skips empty chunks", async () => {
		const { reader } = setupReader([new Uint8Array(0), new Uint8Array([7])]);

		const buf = new Uint8Array(1);
		const [n, err] = await reader.read(buf);

		assertEquals(err, undefined);
		assertEquals(n, 1);
		assertEquals(buf, new Uint8Array([7]));
	});

	await t.step("read - should handle partial reads", async () => {
		const { reader } = setupReader([new Uint8Array([1, 2, 3, 4, 5])]);

		// Read only 3 bytes
		const buf1 = new Uint8Array(3);
		const [n1, err1] = await reader.read(buf1);

		assertEquals(err1, undefined);
		assertEquals(n1, 3);
		assertEquals(buf1, new Uint8Array([1, 2, 3]));

		// Read remaining 2 bytes
		const buf2 = new Uint8Array(2);
		const [n2, err2] = await reader.read(buf2);

		assertEquals(err2, undefined);
		assertEquals(n2, 2);
		assertEquals(buf2, new Uint8Array([4, 5]));
	});

	await t.step("read - should handle multiple chunks", async () => {
		const { reader } = setupReader([
			new Uint8Array([1, 2]),
			new Uint8Array([3, 4, 5]),
		]);

		// Read all 5 bytes across chunks
		const buf1 = new Uint8Array(2);
		const [n1, err1] = await reader.read(buf1);
		assertEquals(err1, undefined);
		assertEquals(n1, 2);
		assertEquals(buf1, new Uint8Array([1, 2]));

		const buf2 = new Uint8Array(3);
		const [n2, err2] = await reader.read(buf2);
		assertEquals(err2, undefined);
		assertEquals(n2, 3);
		assertEquals(buf2, new Uint8Array([3, 4, 5]));
	});

	await t.step("cancel - should cancel the stream", async () => {
		let cancelReason: unknown = undefined;
		const readableStream = new ReadableStream<Uint8Array>({
			cancel(reason) {
				cancelReason = reason;
			},
		});
		const reader = new ReceiveStream({ stream: readableStream });

		await reader.cancel(1);

		assertInstanceOf(cancelReason, WebTransportStreamError);
		assertEquals(cancelReason.code, 1);
		assertEquals(cancelReason.remote, false);
	});

	await t.step("closed() proxies the underlying reader closed promise", async () => {
		const readableStream = new ReadableStream<Uint8Array>({
			start(controller) {
				controller.close();
			},
		});
		const reader = new ReceiveStream({ stream: readableStream });

		assertEquals(await reader.closed(), undefined);
	});

	await t.step("read - should handle large buffer request", async () => {
		const { reader } = setupReader([new Uint8Array([1, 2, 3])]);

		// Request more than available
		const buf = new Uint8Array(10);
		const [n, err] = await reader.read(buf);

		assertEquals(err, undefined);
		assertEquals(n, 3);
		assertEquals(buf.subarray(0, 3), new Uint8Array([1, 2, 3]));
	});

	await t.step(
		"read returns an error for a stream WebTransportError without a code",
		async () => {
			const readable = new ReadableStream<Uint8Array>({
				pull(_controller) {
					return Promise.reject({ source: "stream", streamErrorCode: null });
				},
			});
			const r = new ReceiveStream({ stream: readable });

			const p = new Uint8Array(4);
			const [n, err] = await r.read(p);
			assertEquals(n, 0);
			assertInstanceOf(err, Error);
		},
	);

	await t.step(
		"cancel sets error and subsequent read returns error",
		async () => {
			let canceled = false;
			const readable = new ReadableStream<Uint8Array>({
				start(_controller) {},
				cancel(_reason) {
					canceled = true;
					return Promise.resolve();
				},
			});
			const r = new ReceiveStream({ stream: readable });
			await r.cancel(1);

			const p = new Uint8Array(4);
			const [n, err] = await r.read(p);
			assertEquals(n, 0);
			assertInstanceOf(err, WebTransportStreamError);
			assertEquals(canceled, true);
		},
	);
});

Deno.test("streamReadError - a peer's reset carries its application code", async (t) => {
	const cases = [
		{
			name: "browser WebTransportError",
			err: { source: "stream", streamErrorCode: 5 },
			code: 5,
		},
		{
			name: "Deno reset naming the HTTP/3 code",
			err: new Error("stream reset by peer: error 91141958510815"),
			code: 4,
		},
		{
			name: "Deno reset skipping a reserved code",
			err: new Error("stream reset by peer: error 91141958510817"),
			code: 6,
		},
	];
	for (const c of cases) {
		await t.step(c.name, () => {
			const err = streamReadError(c.err);

			assertInstanceOf(err, WebTransportStreamError);
			assertEquals(err.code, c.code);
			assertEquals(err.remote, true);
		});
	}
});

Deno.test("streamReadError - keeps other errors", () => {
	const other = new Error("connection lost");

	assertEquals(streamReadError(other), other);
	assertInstanceOf(streamReadError("gone"), Error);
});
