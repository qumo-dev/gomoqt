import { assertEquals, assertThrows } from "@std/assert";
import { isValidBroadcastPath, validateBroadcastPath } from "./broadcast_path.ts";

Deno.test("BroadcastPath - isValidBroadcastPath", async (t) => {
	await t.step("returns true for valid paths", () => {
		assertEquals(isValidBroadcastPath("/"), true);
		assertEquals(isValidBroadcastPath("/test"), true);
		assertEquals(isValidBroadcastPath("/test/path"), true);
		assertEquals(isValidBroadcastPath("/alice.json"), true);
		assertEquals(isValidBroadcastPath("/video/stream"), true);
		assertEquals(isValidBroadcastPath("/path/with/multiple/segments"), true);
	});

	await t.step("returns false for invalid paths", () => {
		assertEquals(isValidBroadcastPath(""), false);
		assertEquals(isValidBroadcastPath("test"), false);
		assertEquals(isValidBroadcastPath("test/path"), false);
		assertEquals(isValidBroadcastPath("alice.json"), false);
	});
});

Deno.test("BroadcastPath - validateBroadcastPath", async (t) => {
	await t.step("returns path for valid paths", () => {
		assertEquals(validateBroadcastPath("/"), "/");
		assertEquals(validateBroadcastPath("/test"), "/test");
		assertEquals(validateBroadcastPath("/test/path"), "/test/path");
		assertEquals(validateBroadcastPath("/alice.json"), "/alice.json");
	});

	await t.step("throws error for invalid paths", () => {
		assertThrows(
			() => validateBroadcastPath(""),
			Error,
			'Invalid broadcast path: "". Must start with "/"',
		);
		assertThrows(
			() => validateBroadcastPath("test"),
			Error,
			'Invalid broadcast path: "test". Must start with "/"',
		);
		assertThrows(
			() => validateBroadcastPath("test/path"),
			Error,
			'Invalid broadcast path: "test/path". Must start with "/"',
		);
		assertThrows(
			() => validateBroadcastPath("alice.json"),
			Error,
			'Invalid broadcast path: "alice.json". Must start with "/"',
		);
	});
});
