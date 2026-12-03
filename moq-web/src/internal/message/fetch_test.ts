import { assertEquals, assertInstanceOf } from "@std/assert";
import { FetchMessage } from "./fetch.ts";
import { MessageDecodeError } from "./message.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError } from "@okdaichi/golikejs/io";

Deno.test("FetchMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": {
			broadcastPath: "/live/stream",
			trackName: "video",
			priority: 1,
			groupSequence: 42,
			frameStart: 3,
			frameEnd: 7,
		},
		"zero values": {
			broadcastPath: "",
			trackName: "",
			priority: 0,
			groupSequence: 0,
			frameStart: 0,
			frameEnd: 0,
		},
		"large values": {
			broadcastPath: "long/path/to/resource",
			trackName: "long-track-name-with-hyphens",
			priority: 255,
			groupSequence: 1000000,
			frameStart: 70000,
			frameEnd: 80000,
		},
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(200);
			const message = new FetchMessage(input);
			assertEquals(await message.encode(buffer), undefined);

			const decoded = new FetchMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, message);
		});
	}

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const message = new FetchMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("decode returns MessageDecodeError on bytes past the last field", async () => {
		// Message length 20: empty path, empty track, then zero fields and padding.
		const buffer = Buffer.make(21);
		await buffer.write(new Uint8Array([20]));
		await buffer.write(new Uint8Array(20));

		const decoded = new FetchMessage({});
		const err = await decoded.decode(buffer);
		assertInstanceOf(err, MessageDecodeError);
	});
});
