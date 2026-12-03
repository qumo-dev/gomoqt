import { assertEquals, assertInstanceOf } from "@std/assert";
import { GoawayMessage } from "./goaway.ts";
import { Buffer } from "@okdaichi/golikejs/bytes";
import { EOFError, type Writer } from "@okdaichi/golikejs/io";

Deno.test("GoawayMessage - encode/decode roundtrip", async (t) => {
	const testCases = {
		"normal case": { newSessionURI: "https://example.com/new-session" },
		"empty URI": { newSessionURI: "" },
		"URI longer than 63 bytes": {
			newSessionURI: "https://very-long-host.example.com/path/to/new/session?token=abc123",
		},
	};

	for (const [caseName, input] of Object.entries(testCases)) {
		await t.step(caseName, async () => {
			const buffer = Buffer.make(200);
			const message = new GoawayMessage(input);
			assertEquals(await message.encode(buffer), undefined);

			const decoded = new GoawayMessage({});
			assertEquals(await decoded.decode(buffer), undefined);
			assertEquals(decoded, message);
		});
	}

	await t.step("decode returns EOFError on empty input", async () => {
		const buffer = Buffer.make(0);
		const message = new GoawayMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("decode returns EOFError when the body is shorter than its length", async () => {
		const buffer = Buffer.make(10);
		await buffer.write(new Uint8Array([0x0a]));
		const message = new GoawayMessage({});
		const err = await message.decode(buffer);
		assertInstanceOf(err, EOFError);
	});

	await t.step("encode returns the writer's error", async () => {
		const writeErr = new Error("Write failed");
		const writer: Writer = {
			write: async (_p: Uint8Array): Promise<[number, Error | undefined]> => [0, writeErr],
		};

		const message = new GoawayMessage({ newSessionURI: "https://example.com" });
		const err = await message.encode(writer);
		assertEquals(err, writeErr);
	});
});

Deno.test("GoawayMessage decodes a URI whose length uses a longer varint", async () => {
	const uri = "a".repeat(8191);
	// Message length 8195 (2-byte varint), then 8191 in the 4-byte varint form.
	const head = new Uint8Array([0x60, 0x03, 0x80, 0x00, 0x1f, 0xff]);
	const buffer = Buffer.make(head.length + uri.length);
	await buffer.write(head);
	await buffer.write(new TextEncoder().encode(uri));
	const message = new GoawayMessage({});

	const err = await message.decode(buffer);

	assertEquals(err, undefined);
	assertEquals(message.newSessionURI, uri);
});
