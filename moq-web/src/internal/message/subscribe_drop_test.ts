import { assertEquals, assertInstanceOf } from "@std/assert";
import { SubscribeDropMessage } from "./subscribe_drop.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError, type Writer } from "@okdaichi/golikejs/io";

Deno.test("SubscribeDropMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": { groupStart: 10, groupEnd: 20, errorCode: 1 },
		"zero values": { groupStart: 0, groupEnd: 0, errorCode: 0 },
		"large numbers": { groupStart: 1000000, groupEnd: 2000000, errorCode: 65535 },
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(100);
			const msg = new SubscribeDropMessage(input);
			assertEquals(await msg.encode(buffer), undefined);

			const decoded = new SubscribeDropMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, msg);
		});
	}
});

Deno.test("SubscribeDropMessage - error cases", async (t) => {
	await t.step("encode returns the writer's error", async () => {
		const writeErr = new Error("Write failed");
		const writer: Writer = {
			write: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, writeErr],
		};
		const err = await new SubscribeDropMessage({ groupStart: 1 }).encode(writer);
		assertEquals(err, writeErr);
	});

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const err = await new SubscribeDropMessage({}).decode(buffer);
		assertInstanceOf(err, EOFError);
	});
});
