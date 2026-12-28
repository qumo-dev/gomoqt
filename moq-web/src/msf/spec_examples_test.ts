import { assertEquals, assertThrows } from "@std/assert";
import { parseCatalog, stringifyCatalog, validateCatalog } from "./mod.ts";

// The catalog examples of draft-ietf-moq-msf-02 §5.6, extracted verbatim from
// the draft into the Go package's testdata, so both implementations check
// the same documents.
const EXAMPLE_DIR = new URL("../../../msf/testdata/draft02/", import.meta.url);

async function readExamples(): Promise<Map<string, string>> {
	const examples = new Map<string, string>();
	for await (const entry of Deno.readDir(EXAMPLE_DIR)) {
		if (entry.isFile && entry.name.endsWith(".json")) {
			examples.set(entry.name, await Deno.readTextFile(new URL(entry.name, EXAMPLE_DIR)));
		}
	}
	return new Map([...examples].sort(([a], [b]) => a.localeCompare(b)));
}

const examples = await readExamples();

Deno.test("the draft has 18 catalog example documents", () => {
	assertEquals(examples.size, 18);
});

Deno.test("every draft-02 catalog example parses, validates and round-trips", async (t) => {
	for (const [name, json] of examples) {
		await t.step(name, () => {
			if (json.includes('"deltaUpdate"')) {
				// A delta update is not an independent catalog.
				assertThrows(() => parseCatalog(json));
				return;
			}
			const catalog = parseCatalog(json);
			validateCatalog(catalog);
			const again = parseCatalog(stringifyCatalog(catalog));
			validateCatalog(again);
			assertEquals(stringifyCatalog(again), stringifyCatalog(catalog));
		});
	}
});
