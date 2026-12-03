import { assert, assertEquals, assertInstanceOf } from "@std/assert";
import { SubscribeMessage } from "./subscribe.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError, type Writer } from "@okdaichi/golikejs/io";

Deno.test("SubscribeMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": {
			subscribeId: 123,
			broadcastPath: "path",
			trackName: "track",
			subscriberPriority: 1,
			subscriberMaxAge: 100,
			groupStart: 5,
			groupEnd: 10,
			frameStart: 2,
			frameEnd: 9,
		},
		"large values": {
			subscribeId: 1000000,
			broadcastPath: "long/path/to/resource",
			trackName: "long-track-name-with-hyphens",
			subscriberPriority: 255,
			subscriberMaxAge: 0,
			groupStart: 0,
			groupEnd: 0,
			frameStart: 70000,
			frameEnd: 80000,
		},
		"zero values": {
			subscribeId: 0,
			broadcastPath: "",
			trackName: "",
			subscriberPriority: 0,
			subscriberMaxAge: 0,
			groupStart: 0,
			groupEnd: 0,
			frameStart: 0,
			frameEnd: 0,
		},
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(200);
			const message = new SubscribeMessage(input);
			assertEquals(await message.encode(buffer), undefined);

			const decoded = new SubscribeMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, message);
		});
	}

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const message = new SubscribeMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("decode returns EOFError when the body is shorter than its length", async () => {
		const buffer = Buffer.make(10);
		// Message length 5, then only one byte of body.
		await buffer.write(new Uint8Array([0x05, 0x01]));
		const message = new SubscribeMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("encode returns the writer's error", async () => {
		const writeErr = new Error("Write failed");
		const writer: Writer = {
			write: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, writeErr],
		};

		const message = new SubscribeMessage({
			subscribeId: 1,
			broadcastPath: "path",
			trackName: "track",
			subscriberPriority: 1,
		});
		const err = await message.encode(writer);
		assertEquals(err, writeErr);
	});
});

Deno.test("SubscribeMessage - decode rejects a malformed body", async (t) => {
	// A valid SUBSCRIBE body, then variants that cut a varint short or leave
	// bytes over. Each must be an error, never a NaN field.
	const full = new Buffer(new ArrayBuffer(0));
	await new SubscribeMessage({
		subscribeId: 1,
		broadcastPath: "/a",
		trackName: "v",
		subscriberMaxAge: 1500, // a 2-byte varint
	}).encode(full);
	const encoded = full.bytes();
	// encoded[0] is the 1-byte length prefix; the body follows.
	const body = encoded.subarray(1);

	const cases: Record<string, Uint8Array> = {
		"a truncated Max Age varint": body.subarray(0, 9), // id, path, track, priority, first byte of Max Age
		"a body that ends before Frame End": body.subarray(0, body.length - 1),
		"trailing bytes": new Uint8Array([...body, 0x00]),
		"a string longer than the body": new Uint8Array([0x01, 0x3f, 0x2f]),
	};
	for (const [name, b] of Object.entries(cases)) {
		await t.step(name, async () => {
			const buf = new Buffer(new ArrayBuffer(0));
			await buf.write(new Uint8Array([b.length, ...b]));
			const msg = new SubscribeMessage();
			const err = await msg.decode(buf);
			assert(err instanceof Error, `${name}: decode should fail`);
			assert(!Number.isNaN(msg.subscriberMaxAge), `${name}: no NaN field`);
		});
	}
});
