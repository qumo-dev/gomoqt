import { assertEquals, assertThrows } from "@std/assert";
import { extension, isValidBroadcastPath, validateBroadcastPath } from "./broadcast_path.ts";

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

Deno.test("BroadcastPath - extension", async (t) => {
	await t.step("returns correct extension for paths with extensions", () => {
		assertEquals(extension("/alice.json"), ".json");
		assertEquals(extension("/video/stream.mp4"), ".mp4");
		assertEquals(extension("/file.min.js"), ".js");
		assertEquals(extension("/test/path.backup.mp4"), ".mp4");
		assertEquals(extension("/test/.hidden.txt"), ".txt");
		assertEquals(extension("/test/path."), ".");
	});

	await t.step("returns empty string for paths without extensions", () => {
		assertEquals(extension("/test/path"), "");
		assertEquals(extension("/video/stream"), "");
		assertEquals(extension("/"), "");
	});

	await t.step("handles edge cases correctly", () => {
		assertEquals(extension("/test.dir/file"), "");
		assertEquals(extension("/test.dir/file.ext"), ".ext");
		assertEquals(extension("/.hidden"), "");
	});
});
