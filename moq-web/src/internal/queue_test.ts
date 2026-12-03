import { assertEquals } from "@std/assert";
import { Queue } from "./queue.ts";

Deno.test("internal/queue - basic enqueue/dequeue and close behavior", async (t) => {
	await t.step("closed reports whether close was called", () => {
		const q = new Queue<number>();
		assertEquals(q.closed, false);
		q.close();
		assertEquals(q.closed, true);
	});

	await t.step("enqueue and dequeue FIFO order", async () => {
		const q = new Queue<number>();
		await q.enqueue(1);
		await q.enqueue(2);
		await q.enqueue(3);

		const a = await q.dequeue();
		const b = await q.dequeue();
		const c = await q.dequeue();

		assertEquals(a, 1);
		assertEquals(b, 2);
		assertEquals(c, 3);
		q.close();
	});

	await t.step("falsy items are dequeued, not skipped", async () => {
		const q = new Queue<number | string | boolean>();
		await q.enqueue(0);
		await q.enqueue("");
		await q.enqueue(false);
		q.close();

		assertEquals(await q.dequeue(), 0);
		assertEquals(await q.dequeue(), "");
		assertEquals(await q.dequeue(), false);
		assertEquals(await q.dequeue(), undefined);
	});

	await t.step("wait for items when empty", async () => {
		const q = new Queue<number>();

		const p = q.dequeue();
		await q.enqueue(42);

		assertEquals(await p, 42);
		q.close();
	});

	await t.step("multiple waiters receive items in order", async () => {
		const q = new Queue<number>();
		const results: (number | undefined)[] = [];

		const promises = Array.from({ length: 3 }).map((_, i) =>
			q.dequeue().then((v) => {
				results[i] = v;
			})
		);

		// enqueue values
		await q.enqueue(100);
		await q.enqueue(200);
		await q.enqueue(300);

		await Promise.all(promises);
		assertEquals(results, [100, 200, 300]);
		q.close();
	});

	await t.step("dequeue after close returns undefined when empty", async () => {
		const q = new Queue<number>();
		q.close();
		const v = await q.dequeue();
		assertEquals(v, undefined);
	});

	await t.step("remaining items can be dequeued after close", async () => {
		const q = new Queue<number>();
		await q.enqueue(1);
		await q.enqueue(2);
		q.close();
		const a = await q.dequeue();
		const b = await q.dequeue();
		const c = await q.dequeue();
		assertEquals(a, 1);
		assertEquals(b, 2);
		assertEquals(c, undefined);
	});

	await t.step("close can be called multiple times", () => {
		const q = new Queue<number>();
		q.close();
		q.close();
		assertEquals(q.closed, true);
	});

	await t.step("close resolves pending dequeue", async () => {
		const q = new Queue<number>();
		let result: number | undefined;

		const p = q.dequeue().then((v) => {
			result = v;
		});

		// Close the queue
		q.close();

		await p;
		assertEquals(result, undefined);
	});

	await t.step("enqueue after close still adds items", async () => {
		const q = new Queue<number>();
		q.close();
		await q.enqueue(1); // Should still add the item
		const v = await q.dequeue();
		assertEquals(v, 1);
	});

	await t.step("tryEnqueue rejects items after close", async () => {
		const q = new Queue<number>();
		q.close();
		assertEquals(await q.tryEnqueue(1), false);
		assertEquals(await q.dequeue(), undefined);
	});
});

Deno.test("Queue - a stopped dequeue returns and takes no item", async () => {
	const q = new Queue<number>();
	let stop = () => {};
	const stopped = new Promise<void>((r) => {
		stop = r;
	});

	const pending = q.dequeue(stopped);
	stop();
	assertEquals(await pending, undefined);
	await q.enqueue(1);

	assertEquals(await q.dequeue(), 1, "the item enqueued after the stop is still there");
});
