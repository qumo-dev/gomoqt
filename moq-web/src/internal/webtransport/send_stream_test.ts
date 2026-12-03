import { assertEquals, assertInstanceOf } from "@std/assert";
import { EOFError } from "@okdaichi/golikejs/io";
import { SendStream } from "./send_stream.ts";
import { WebTransportStreamError } from "./error.ts";

function setupWriter() {
	const writtenData: Uint8Array[] = [];
	const state = { streamClosed: false };
	const writableStream = new WritableStream<Uint8Array>({
		write(chunk) {
			writtenData.push(chunk.slice()); // Clone to preserve data
		},
		close() {
			state.streamClosed = true;
		},
	});
	const writer = new SendStream({ stream: writableStream });
	return { writer, writtenData, state };
}

Deno.test("SendStream", async (t) => {
	await t.step("write - should write data to stream", async () => {
		const { writer, writtenData } = setupWriter();
		const data = new Uint8Array([1, 2, 3, 4, 5]);
		const [n, err] = await writer.write(data);

		assertEquals(err, undefined);
		assertEquals(n, 5);
		assertEquals(writtenData.length, 1);
		assertEquals(writtenData[0], data);
	});

	await t.step("write - should handle empty array", async () => {
		const { writer, writtenData } = setupWriter();
		const data = new Uint8Array([]);
		const [n, err] = await writer.write(data);

		assertEquals(err, undefined);
		assertEquals(n, 0);
		assertEquals(writtenData.length, 1);
		assertEquals(writtenData[0]!.length, 0);
	});

	await t.step("write - should handle multiple writes", async () => {
		const { writer, writtenData } = setupWriter();
		const data1 = new Uint8Array([1, 2, 3]);
		const data2 = new Uint8Array([4, 5, 6, 7]);

		const [n1, err1] = await writer.write(data1);
		assertEquals(err1, undefined);
		assertEquals(n1, 3);

		const [n2, err2] = await writer.write(data2);
		assertEquals(err2, undefined);
		assertEquals(n2, 4);

		assertEquals(writtenData.length, 2);
		assertEquals(writtenData[0], data1);
		assertEquals(writtenData[1], data2);
	});

	await t.step("close - should close the stream", async () => {
		const { writer, state } = setupWriter();
		await writer.close();
		assertEquals(state.streamClosed, true);
	});

	await t.step("closed() proxies the underlying stream closed promise", async () => {
		const writer = new SendStream({ stream: new WritableStream<Uint8Array>() });

		const closed = writer.closed();
		await writer.close();

		assertEquals(await closed, undefined);
	});

	await t.step("cancel - should abort the stream with error", async () => {
		let abortReason: unknown = undefined;
		const writableStream = new WritableStream<Uint8Array>({
			abort(reason) {
				abortReason = reason;
			},
		});
		const writer = new SendStream({ stream: writableStream });

		await writer.cancel(1);

		assertInstanceOf(abortReason, WebTransportStreamError);
		assertEquals(abortReason.code, 1);
		assertEquals(abortReason.remote, false);
	});

	await t.step("write - should return error on stream failure", async () => {
		const writableStream = new WritableStream<Uint8Array>({
			write(_chunk) {
				throw new Error("Write failed");
			},
		});
		const writer = new SendStream({ stream: writableStream });

		const data = new Uint8Array([1, 2, 3]);
		const [n, err] = await writer.write(data);

		assertEquals(n, 0);
		assertEquals(err instanceof Error, true);
		assertEquals(err!.message, "Write failed");
	});

	await t.step(
		"write handles WebTransportError with null streamErrorCode as EOFError",
		async () => {
			const writable = new WritableStream<Uint8Array>({
				write(_chunk) {
					// Reject with WebTransportError-like object (non-Error)
					return Promise.reject({ source: "stream", streamErrorCode: null });
				},
			});
			const s = new SendStream({ stream: writable });

			const [n, err] = await s.write(new Uint8Array([1, 2, 3]));
			assertEquals(n, 0);
			assertInstanceOf(err, EOFError);

			const [n2, err2] = await s.write(new Uint8Array([4, 5]));
			assertEquals(n2, 0);
			assertEquals(err2, err);
		},
	);

	await t.step(
		"write handles WebTransportError with streamErrorCode set as StreamError",
		async () => {
			const writable = new WritableStream<Uint8Array>({
				write(_chunk) {
					// Reject with WebTransportError-like object (non-Error)
					return Promise.reject({ source: "stream", streamErrorCode: 123 });
				},
			});
			const s = new SendStream({ stream: writable });

			const [n, err] = await s.write(new Uint8Array([1, 2, 3]));
			assertEquals(n, 0);
			assertInstanceOf(err, WebTransportStreamError);

			// Further writes should immediately return the same StreamError
			const [n2, err2] = await s.write(new Uint8Array([4, 5]));
			assertEquals(n2, 0);
			assertInstanceOf(err2, WebTransportStreamError);
		},
	);

	await t.step("write after cancel returns the cancel error", async () => {
		const s = new SendStream({ stream: new WritableStream<Uint8Array>() });
		await s.cancel(1);
		const [n, err] = await s.write(new Uint8Array([1]));
		assertEquals(n, 0);
		assertInstanceOf(err, WebTransportStreamError);
	});
});
