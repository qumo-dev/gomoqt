import { assertEquals } from "@std/assert";
import type { TrackHandler } from "./track_mux.ts";
import { TrackMux } from "./track_mux.ts";
import type { AnnouncementWriter } from "./announce_stream.ts";
import { Announcement } from "./announce_stream.ts";
import type { TrackPrefix } from "./track_prefix.ts";
import { background, type Context, withCancelCause } from "@okdaichi/golikejs/context";
import type { TrackWriter } from "./track_writer.ts";
import type { BroadcastPath } from "./broadcast_path.ts";
import { SubscribeErrorCode } from "./error.ts";

class MockTrackHandler implements TrackHandler {
	calls: TrackWriter[] = [];

	async serveTrack(trackWriter: TrackWriter): Promise<void> {
		this.calls.push(trackWriter);
	}
}

/** An AnnouncementWriter for TrackMux tests, recording what it is given. */
function fakeAnnouncementWriter(
	context: Context,
	sendErr?: Error,
): AnnouncementWriter & { sent: Announcement[]; inits: Announcement[][]; closes: number } {
	const fake = {
		context,
		sent: [] as Announcement[],
		inits: [] as Announcement[][],
		closes: 0,
		async send(announcement: Announcement): Promise<Error | undefined> {
			fake.sent.push(announcement);
			return sendErr;
		},
		async init(announcements: Announcement[]): Promise<Error | undefined> {
			fake.inits.push(announcements);
			return undefined;
		},
		async close(): Promise<void> {
			fake.closes++;
		},
	};
	// reason: AnnouncementWriter is a class with private state; TrackMux reads only these members.
	return fake as unknown as AnnouncementWriter & typeof fake;
}

Deno.test("TrackMux - announce", async (t) => {
	await t.step(
		"should notify existing announcers when path matches prefix",
		async () => {
			const trackMux = new TrackMux();
			const [ctx, cancelFunc] = withCancelCause(background());
			const announcement = new Announcement("/test/path", ctx.done());
			const writer = fakeAnnouncementWriter(ctx);
			const servePromise = trackMux.serveAnnouncement(writer, "/test/");

			await trackMux.announce(announcement, new MockTrackHandler());

			cancelFunc(undefined);
			await servePromise;
			assertEquals(writer.sent, [announcement]);
		},
	);

	await t.step("should clean up handler when announcement ends", async () => {
		const trackMux = new TrackMux();
		const handler = new MockTrackHandler();
		const [ctx, cancelFunc] = withCancelCause(background());
		await trackMux.announce(new Announcement("/test/path", ctx.done()), handler);
		cancelFunc(undefined);
		await new Promise((resolve) => setTimeout(resolve, 10)); // Wait for async cleanup
		const track = fakeRoutedTrack("/test/path");

		await trackMux.serveTrack(track);

		assertEquals(handler.calls.length, 0);
		assertEquals(track.closeCodes, [SubscribeErrorCode.TrackNotFound]);
	});

	await t.step("should not register an announcement that already ended", async () => {
		const trackMux = new TrackMux();
		const announcement = new Announcement("/test/path", Promise.resolve());
		await announcement.ended();
		await trackMux.announce(announcement, new MockTrackHandler());
		const track = fakeRoutedTrack("/test/path");

		await trackMux.serveTrack(track);

		assertEquals(track.closeCodes, [SubscribeErrorCode.TrackNotFound]);
	});

	await t.step("should replace existing announcement with different instance", async () => {
		const trackMux = new TrackMux();
		const handler1 = new MockTrackHandler();
		const handler2 = new MockTrackHandler();
		const [ctx1, cancelFunc1] = withCancelCause(background());
		const [ctx2, cancelFunc2] = withCancelCause(background());
		await trackMux.announce(new Announcement("/test/path", ctx1.done()), handler1);
		await trackMux.announce(new Announcement("/test/path", ctx2.done()), handler2);

		await trackMux.serveTrack(fakeRoutedTrack("/test/path"));

		assertEquals(handler1.calls.length, 0);
		assertEquals(handler2.calls.length, 1);
		cancelFunc1(undefined);
		cancelFunc2(undefined);
	});

	await t.step("should stop announcing to a writer whose send failed", async () => {
		const trackMux = new TrackMux();
		const [ctx, cancelFunc] = withCancelCause(background());
		const writer = fakeAnnouncementWriter(ctx, new Error("Send failed"));
		const servePromise = trackMux.serveAnnouncement(writer, "/test/");
		const [ctx2, cancelFunc2] = withCancelCause(background());
		await trackMux.announce(new Announcement("/test/a", ctx2.done()), new MockTrackHandler());

		await trackMux.announce(new Announcement("/test/b", ctx2.done()), new MockTrackHandler());

		assertEquals(writer.sent.map((a) => a.broadcastPath), ["/test/a"]);
		cancelFunc(undefined);
		await servePromise;
		cancelFunc2(undefined);
	});

	await t.step("should not announce to a writer for a non-matching prefix", async () => {
		const trackMux = new TrackMux();
		const [ctx, cancelFunc] = withCancelCause(background());
		const writer = fakeAnnouncementWriter(ctx);
		const servePromise = trackMux.serveAnnouncement(writer, "/other/");
		const [ctx2, cancelFunc2] = withCancelCause(background());

		await trackMux.announce(
			new Announcement("/test/path", ctx2.done()),
			new MockTrackHandler(),
		);

		assertEquals(writer.sent, []);
		cancelFunc(undefined);
		await servePromise;
		cancelFunc2(undefined);
	});
});

Deno.test("TrackMux - publish", async () => {
	const trackMux = new TrackMux();
	const handler = new MockTrackHandler();
	const [ctx, cancelFunc] = withCancelCause(background());
	await trackMux.publish(ctx.done(), "/test/path", handler);
	const track = fakeRoutedTrack("/test/path");

	await trackMux.serveTrack(track);

	assertEquals(handler.calls, [track]);
	cancelFunc(undefined);
});

Deno.test("TrackMux - publishFunc", async () => {
	const trackMux = new TrackMux();
	const [ctx, cancelFunc] = withCancelCause(background());
	let handlerCalled = false;
	await trackMux.publishFunc(ctx.done(), "/test/path", async (_trackWriter) => {
		handlerCalled = true;
	});

	await trackMux.serveTrack(fakeRoutedTrack("/test/path"));

	assertEquals(handlerCalled, true);
	cancelFunc(undefined);
});

Deno.test("TrackMux - serveTrack", async (t) => {
	await t.step("should call registered handler for matching path", async () => {
		const trackMux = new TrackMux();
		const handler = new MockTrackHandler();
		const [ctx, cancelFunc] = withCancelCause(background());
		await trackMux.announce(new Announcement("/test/path", ctx.done()), handler);
		const track = fakeRoutedTrack("/test/path");

		await trackMux.serveTrack(track);

		assertEquals(handler.calls, [track]);
		cancelFunc(undefined);
	});

	await t.step(
		"should call NotFoundHandler for unregistered path",
		async () => {
			const trackMux = new TrackMux();
			const track = fakeRoutedTrack("/different/path");

			await trackMux.serveTrack(track);

			assertEquals(track.closeCodes, [SubscribeErrorCode.TrackNotFound]);
		},
	);

	await t.step("does not hand a handler a path beneath its own", async () => {
		const trackMux = new TrackMux();
		const handler = new MockTrackHandler();
		const [ctx, cancelFunc] = withCancelCause(background());
		await trackMux.announce(new Announcement("/live", ctx.done()), handler);
		const track = fakeRoutedTrack("/live/alice");

		await trackMux.serveTrack(track);

		assertEquals(handler.calls.length, 0);
		assertEquals(track.closeCodes, [SubscribeErrorCode.TrackNotFound]);
		cancelFunc(undefined);
	});

	await t.step("reports no track info for a path beneath a handler's own", async () => {
		const trackMux = new TrackMux();
		const [ctx, cancelFunc] = withCancelCause(background());
		await trackMux.announce(new Announcement("/live", ctx.done()), new MockTrackHandler());

		const info = trackMux.trackInfo("/live/alice", "video");

		assertEquals(info, undefined);
		cancelFunc(undefined);
	});
});

Deno.test("TrackMux - serveAnnouncement", async (t) => {
	await t.step("sends the current announcements, none here, as the initial set", async () => {
		const trackMux = new TrackMux();
		const [ctx, cancelFunc] = withCancelCause(background());
		const writer = fakeAnnouncementWriter(ctx);
		const servePromise = trackMux.serveAnnouncement(writer, "/test/" as TrackPrefix);

		cancelFunc(undefined);
		await servePromise;

		assertEquals(writer.inits, [[]]);
	});

	await t.step("should clean up announcer when context ends", async () => {
		const trackMux = new TrackMux();
		const [ctx, cancelFunc] = withCancelCause(background());
		const writer = fakeAnnouncementWriter(ctx);
		const servePromise = trackMux.serveAnnouncement(writer, "/test/");
		cancelFunc(undefined);
		await servePromise;
		const [ctx2, cancelFunc2] = withCancelCause(background());

		await trackMux.announce(
			new Announcement("/test/path", ctx2.done()),
			new MockTrackHandler(),
		);

		assertEquals(writer.sent, []);
		cancelFunc2(undefined);
	});
});

Deno.test("TrackMux - close", async (t) => {
	await t.step("should close all sessions", async () => {
		const trackMux = new TrackMux();
		const [ctx, cancelFunc] = withCancelCause(background());
		const writer = fakeAnnouncementWriter(ctx);
		const servePromise = trackMux.serveAnnouncement(writer, "/test" as TrackPrefix);
		const [ctx2, cancelFunc2] = withCancelCause(background());
		await trackMux.announce(
			new Announcement("/test/path", ctx2.done()),
			new MockTrackHandler(),
		);

		await trackMux.close();

		cancelFunc(undefined);
		await servePromise;
		assertEquals(writer.closes, 1);
		cancelFunc2(undefined);
	});

	await t.step("should work with no sessions", async () => {
		const trackMux = new TrackMux();
		await trackMux.close(); // Should not throw
	});
});

/** A TrackWriter for routing tests, recording the codes it is closed with. */
function fakeRoutedTrack(
	broadcastPath: BroadcastPath,
): TrackWriter & { readonly closeCodes: number[] } {
	const closeCodes: number[] = [];
	// reason: TrackWriter is a class with private state; TrackMux reads only these members.
	return {
		broadcastPath,
		trackName: "video",
		closeCodes,
		async closeWithError(code: number): Promise<void> {
			closeCodes.push(code);
		},
		async close(): Promise<void> {},
	} as TrackWriter & { readonly closeCodes: number[] };
}

/** Publishes `handler` at "/live" behind `n` TrackMuxes and returns the outermost. */
async function nestedMuxes(
	ctx: Promise<void>,
	n: number,
	handler: TrackHandler,
): Promise<TrackMux> {
	let outer = new TrackMux();
	await outer.publish(ctx, "/live", handler);
	for (let i = 1; i < n; i++) {
		const next = new TrackMux();
		await next.publish(ctx, "/live", outer);
		outer = next;
	}
	return outer;
}

Deno.test("TrackMux - a mux that reaches itself ends the track with InternalError", async () => {
	const mux = new TrackMux();
	const [ctx, cancel] = withCancelCause(background());
	await mux.publish(ctx.done(), "/loop", mux);
	const track = fakeRoutedTrack("/loop");

	await mux.serveTrack(track);

	assertEquals(track.closeCodes, [SubscribeErrorCode.InternalError]);
	cancel(undefined);
});

Deno.test("TrackMux - a mux that reaches itself reports no track info", async () => {
	const mux = new TrackMux();
	const [ctx, cancel] = withCancelCause(background());
	await mux.publish(ctx.done(), "/loop", mux);

	const info = mux.trackInfo("/loop", "video");

	assertEquals(info, undefined);
	cancel(undefined);
});

Deno.test("TrackMux - the routing bound counts nesting, so a track routes again after returning", async () => {
	const mux = new TrackMux();
	const [ctx, cancel] = withCancelCause(background());
	await mux.publish(ctx.done(), "/loop", mux);
	const track = fakeRoutedTrack("/loop");
	await mux.serveTrack(track);

	await mux.serveTrack(track);

	assertEquals(track.closeCodes, [
		SubscribeErrorCode.InternalError,
		SubscribeErrorCode.InternalError,
	]);
	cancel(undefined);
});

Deno.test("TrackMux - serving reaches through as many nested muxes as the bound", async (t) => {
	const cases = [
		{ name: "eight muxes serve", muxes: 8, served: 1, closeCodes: [] },
		{
			name: "a ninth ends the track",
			muxes: 9,
			served: 0,
			closeCodes: [SubscribeErrorCode.InternalError],
		},
	];
	for (const c of cases) {
		await t.step(c.name, async () => {
			const [ctx, cancel] = withCancelCause(background());
			const handler = new MockTrackHandler();
			const mux = await nestedMuxes(ctx.done(), c.muxes, handler);
			const track = fakeRoutedTrack("/live");

			await mux.serveTrack(track);

			assertEquals(handler.calls.length, c.served);
			assertEquals(track.closeCodes, c.closeCodes);
			cancel(undefined);
		});
	}
});

Deno.test("TrackMux - track info reaches through as many nested muxes as the bound", async (t) => {
	const cases = [
		{ name: "eight muxes answer with defaults", muxes: 8, timescale: 1000 },
		{ name: "a ninth answers nothing", muxes: 9, timescale: undefined },
	];
	for (const c of cases) {
		await t.step(c.name, async () => {
			const [ctx, cancel] = withCancelCause(background());
			const mux = await nestedMuxes(ctx.done(), c.muxes, new MockTrackHandler());

			const info = mux.trackInfo("/live", "video");

			assertEquals(info?.timescale, c.timescale);
			cancel(undefined);
		});
	}
});
