import { assertEquals, assertInstanceOf, assertThrows } from "@std/assert";
import { WebTransportStreamError } from "./error.ts";

Deno.test("webtransport/error - StreamError behavior", async (t) => {
	await t.step("constructor sets fields correctly", () => {
		const error = new WebTransportStreamError(
			{ source: "stream", streamErrorCode: 404 },
			false,
		);

		assertEquals(error.code, 404);
		assertEquals(error.message, "stream was reset with code 404");
		assertEquals(error.remote, false);
		assertEquals(error.name, "Error");
	});

	await t.step("constructor accepts remote flag", () => {
		const error = new WebTransportStreamError(
			{ source: "stream", streamErrorCode: 500 },
			true,
		);

		assertEquals(error.remote, true);
	});

	await t.step("is an Error and a WebTransportStreamError", () => {
		const error = new WebTransportStreamError(
			{ source: "stream", streamErrorCode: 123 },
			false,
		);

		assertInstanceOf(error, Error);
		assertEquals(Object.getPrototypeOf(error), WebTransportStreamError.prototype);
	});

	await t.step("serializes code and remote to JSON, without the message", () => {
		const error = new WebTransportStreamError({
			source: "stream",
			streamErrorCode: 123,
		}, true);

		const parsed = JSON.parse(JSON.stringify(error));

		assertEquals(parsed, { code: 123, remote: true });
	});

	await t.step("circular references throw on JSON.stringify", () => {
		const error = new WebTransportStreamError(
			{ source: "stream", streamErrorCode: 456 },
			false,
		);
		(error as unknown as Record<string, unknown>).self = error;
		assertThrows(() => {
			JSON.stringify(error);
		});
	});
});
