import { assertEquals, assertInstanceOf } from "@std/assert";
import { SubscribeUpdateMessage } from "./subscribe_update.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError } from "@okdaichi/golikejs/io";

Deno.test("SubscribeUpdateMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": {
			subscriberPriority: 1,
			subscriberMaxAge: 100,
			groupStart: 5,
			groupEnd: 10,
			frameStart: 2,
			frameEnd: 9,
		},
		"zero values": {
			subscriberPriority: 0,
			subscriberMaxAge: 0,
			groupStart: 0,
			groupEnd: 0,
			frameStart: 0,
			frameEnd: 0,
		},
		"max priority": {
			subscriberPriority: 255,
			subscriberMaxAge: 0,
			groupStart: 0,
			groupEnd: 0,
			frameStart: 0,
			frameEnd: 0,
		},
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(100);
			const message = new SubscribeUpdateMessage(input);
			assertEquals(await message.encode(buffer), undefined);

			const decoded = new SubscribeUpdateMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, message);
		});
	}

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const message = new SubscribeUpdateMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("decode returns EOFError when the body is shorter than its length", async () => {
		const buffer = Buffer.make(10);
		// Message length 5, but no body follows.
		await buffer.write(new Uint8Array([0x05]));
		const message = new SubscribeUpdateMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});
});
