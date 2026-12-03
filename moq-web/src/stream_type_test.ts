import { assertEquals } from "@std/assert";
import { BiStreamTypes, UniStreamTypes } from "./stream_type.ts";

// The stream type codepoints are on the wire: changing one breaks interop.
Deno.test("stream types carry their wire codepoints", () => {
	assertEquals(BiStreamTypes, {
		AnnounceStreamType: 0x01,
		SubscribeStreamType: 0x02,
		FetchStreamType: 0x03,
		ProbeStreamType: 0x04,
		GoawayStreamType: 0x05,
		TrackStreamType: 0x06,
		AuthStreamType: 0x07,
	});
	assertEquals(UniStreamTypes, {
		GroupStreamType: 0x00,
		SetupStreamType: 0x01,
	});
});
