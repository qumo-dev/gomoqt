import { assertEquals, assertInstanceOf } from "@std/assert";
import { GroupMessage } from "./group.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError, type Reader, type Writer } from "@okdaichi/golikejs/io";

Deno.test("GroupMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": { subscribeId: 123, sequence: 456, frameStart: 7 },
		"zero values": { subscribeId: 0, sequence: 0, frameStart: 0 },
		"large numbers": { subscribeId: 1000000, sequence: 2000000, frameStart: 70000 },
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(100);
			const msg = new GroupMessage(input);
			assertEquals(await msg.encode(buffer), undefined);

			const decoded = new GroupMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, msg);
		});
	}
});

Deno.test("GroupMessage - error cases", async (t) => {
	await t.step("decode returns the reader's error", async () => {
		const readErr = new Error("Read failed");
		const reader: Reader = {
			read: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, readErr],
		};

		const err = await new GroupMessage({}).decode(reader);
		assertEquals(err, readErr);
	});

	await t.step("decode returns EOFError when the body is shorter than its length", async () => {
		// Message length 2, then only one byte of body.
		const buffer = Buffer.make(10);
		await buffer.write(new Uint8Array([2, 1]));

		const err = await new GroupMessage({}).decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("encode returns the writer's error", async () => {
		const writeErr = new Error("Write failed");
		const writer: Writer = {
			write: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, writeErr],
		};

		const err = await new GroupMessage({ subscribeId: 1, sequence: 1 }).encode(writer);
		assertEquals(err, writeErr);
	});
});
