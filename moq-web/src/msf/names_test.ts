import { assertEquals, assertStringIncludes } from "@std/assert";
import { namespaceProblem } from "./names.ts";

Deno.test("namespaceProblem accepts 1 to 32 fields, whatever their case and script", () => {
	for (const namespace of ["conference.example.com/Café/alice", Array(32).fill("x").join("/")]) {
		assertEquals(namespaceProblem(namespace), undefined);
	}
});

Deno.test("namespaceProblem rejects namespaces that break §5.2.2", async (t) => {
	const cases: { name: string; namespace: string; message: string }[] = [
		{ name: "empty", namespace: "", message: "namespace must not be empty" },
		{ name: "leading slash", namespace: "/a", message: "contains an empty field" },
		{ name: "trailing slash", namespace: "a/", message: "contains an empty field" },
		{ name: "doubled slash", namespace: "a//b", message: "contains an empty field" },
		{ name: "33 fields", namespace: Array(33).fill("x").join("/"), message: "has 33 fields" },
		{ name: "NUL", namespace: "a/\u0000", message: "contains a NUL character" },
		{ name: "lone surrogate", namespace: "a/\udc00", message: "is not valid UTF-8" },
	];
	for (const c of cases) {
		await t.step(c.name, () => {
			assertStringIncludes(namespaceProblem(c.namespace) ?? "", c.message);
		});
	}
});
