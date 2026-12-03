import { assertEquals, assertInstanceOf } from "@std/assert";
import { AnnounceRequestMessage } from "./announce_request.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError, type Writer } from "@okdaichi/golikejs/io";

Deno.test("AnnounceRequestMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": { prefix: "test" },
		"empty prefix": { prefix: "" },
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(100);
			const message = new AnnounceRequestMessage(input);
			assertEquals(await message.encode(buffer), undefined);

			const decoded = new AnnounceRequestMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, message);
		});
	}

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const message = new AnnounceRequestMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("decode returns EOFError when the body is shorter than its length", async () => {
		const buffer = Buffer.make(10);
		// Message length 10, but no body follows.
		await buffer.write(new Uint8Array([0x0a]));
		const message = new AnnounceRequestMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("encode returns the writer's error", async () => {
		const writeErr = new Error("Write failed");
		const writer: Writer = {
			write: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, writeErr],
		};

		const message = new AnnounceRequestMessage({ prefix: "test" });
		const err = await message.encode(writer);
		assertEquals(err, writeErr);
	});
});
