import { assertEquals } from "@std/assert";
import { CurrentVersion, parseCatalog, stringifyCatalog } from "./mod.ts";
import type { Template } from "./template.ts";

const template: Template = {
	startMediaTime: 1000,
	deltaMediaTime: 2000,
	startLocation: { groupId: 5, objectId: 0 },
	deltaLocation: { groupId: 1, objectId: 0 },
	startWallclock: 1746104600000,
	deltaWallclock: 2000,
};

const wire = "[1000,2000,[5,0],[1,0],1746104600000,2000]";

Deno.test("a track's template is read from its six-element array form", () => {
	const catalog = parseCatalog(`{"tracks":[{"name":"v","template":${wire}}]}`);

	assertEquals(catalog.tracks[0]?.template, template);
});

Deno.test("a track's template is written in its six-element array form", () => {
	const json = stringifyCatalog({ version: CurrentVersion, tracks: [{ name: "v", template }] });

	assertEquals(JSON.parse(json).tracks[0].template, JSON.parse(wire));
});
