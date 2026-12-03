import { assertEquals, assertInstanceOf } from "@std/assert";
import { ProbeMessage } from "./probe.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError, type Writer } from "@okdaichi/golikejs/io";

Deno.test("ProbeMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": { bitrate: 5000, rtt: 25 },
		"zero values": { bitrate: 0, rtt: 0 },
		"large numbers": { bitrate: 1000000, rtt: 100000 },
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(100);
			const msg = new ProbeMessage(input);
			assertEquals(await msg.encode(buffer), undefined);

			const decoded = new ProbeMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, msg);
		});
	}
});

Deno.test("ProbeMessage - error cases", async (t) => {
	await t.step("encode returns the writer's error", async () => {
		const writeErr = new Error("Write failed");
		const writer: Writer = {
			write: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, writeErr],
		};
		const err = await new ProbeMessage({ bitrate: 1 }).encode(writer);
		assertEquals(err, writeErr);
	});

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const err = await new ProbeMessage({}).decode(buffer);
		assertInstanceOf(err, EOFError);
	});
});
