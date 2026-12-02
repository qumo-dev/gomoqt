import type { AnnouncementWriter } from "./announce_stream.ts";
import { Announcement, routeSuffix } from "./announce_stream.ts";
import { type BroadcastPath, isValidBroadcastPath } from "./broadcast_path.ts";
import { NotFoundTrackHandler } from "./broadcast.ts";
import { InvalidBroadcastPathError, SubscribeErrorCode } from "./error.ts";

import type { RedirectTarget, TrackWriter } from "./track_writer.ts";
import type { TrackPrefix } from "./track_prefix.ts";
import { DEFAULT_TIMESCALE, type Info } from "./info.ts";

/**
 * How many TrackMuxes may route one track in turn, so a TrackMux that reaches
 * itself through its handlers ends the track instead of routing it forever.
 */
const MAX_ROUTE_DEPTH = 8;

/** The number of TrackMuxes currently routing each track. */
const routeDepths = new WeakMap<TrackWriter, number>();

type AnnouncedTrackHandler = {
	announcement: Announcement;
	handler: TrackHandler;
};

/**
 * Multiplexes incoming subscribe and announce requests to registered {@link TrackHandler}s.
 *
 * Tracks are registered via {@link announce} (or the convenience helpers {@link publish}
 * and {@link publishFunc}), then automatically dispatched when a subscriber requests them.
 */
export class TrackMux {
	#handlers: Map<BroadcastPath, AnnouncedTrackHandler> = new Map();
	#announcers: Map<TrackPrefix, Set<AnnouncementWriter>> = new Map();

	constructor() {}

	/**
	 * Register a track announcement with its handler.
	 * @param announcement - The {@link Announcement} describing the broadcast path.
	 * @param handler - The {@link TrackHandler} invoked when a subscriber requests this track.
	 */
	async announce(
		announcement: Announcement,
		handler: TrackHandler,
	): Promise<void> {
		const path = announcement.broadcastPath;

		if (!announcement.isActive()) {
			console.warn(`[TrackMux] announcement is not active for path: ${path}`);
			return;
		}

		const existing = this.#handlers.get(path);
		if (existing !== undefined && existing.announcement !== announcement) {
			console.warn(`[TrackMux] track already announced for path: ${path}`);

			// End the old announcement
			existing.announcement.end();
		}

		// Register the new announcement and handler
		this.#handlers.set(path, { announcement, handler });

		const completePromises: Promise<void>[] = [];

		for (const [prefix, announcers] of this.#announcers.entries()) {
			// A route covers every path beneath it, so a request for a prefix
			// at or below it sees it too, clamped (moq-lite-06 §5.1.1).
			if (routeSuffix(path, prefix) !== undefined) {
				const sendPromises: Promise<void>[] = [];
				const failed: AnnouncementWriter[] = [];

				// Notify all announcers for this prefix
				for (const announcer of announcers) {
					const sendPromise = announcer.send(announcement).then((err) => {
						if (err) {
							console.warn(
								`[TrackMux] failed to announce track for path: ${path} to prefix: ${prefix}: ${err}`,
							);
							failed.push(announcer);
						}
					});
					sendPromises.push(sendPromise);
				}

				// Wait for all sends to complete and then clean up failed announcers
				const completedPromise = Promise.all(sendPromises).then(() => {
					for (const failedAnnouncer of failed) {
						announcers.delete(failedAnnouncer);
					}
					if (announcers.size === 0) {
						this.#announcers.delete(prefix);
					}
				});

				completePromises.push(completedPromise);
			}
		}

		// Wait for all notifications to complete
		await Promise.all(completePromises);

		// Wait for the announcement to end
		announcement.ended().then(() => {
			// Only remove the handler if the stored announcement is the same
			// instance that ended. This prevents a replaced announcement from
			// causing the newly-registered handler to be removed.
			const current = this.#handlers.get(path);
			if (current && current.announcement === announcement) {
				this.#handlers.delete(path);
			}
		}).catch(() => {});
	}

	/**
	 * Convenience wrapper: create an {@link Announcement} and register it with a handler.
	 * @param ctx - Promise whose resolution ends the announcement.
	 * @param path - Broadcast path.
	 * @param handler - Track handler.
	 */
	async publish(
		ctx: Promise<void>,
		path: BroadcastPath,
		handler: TrackHandler,
	) {
		await this.announce(new Announcement(path, ctx), handler);
	}

	/**
	 * Like {@link publish}, but accepts a plain function instead of a {@link TrackHandler} object.
	 */
	async publishFunc(
		ctx: Promise<void>,
		path: BroadcastPath,
		handler: (trackWriter: TrackWriter) => void | Promise<void>,
	) {
		await this.publish(ctx, path, { serveTrack: handler });
	}

	/**
	 * Look up the immutable publisher properties for a track, used to answer
	 * TRACK_INFO requests. Returns `undefined` when the broadcast path is not
	 * announced or the handler reports the track as unknown. Handlers that do
	 * not implement {@link TrackInfoProvider} are served with defaults.
	 */
	trackInfo(path: BroadcastPath, name: string): Info | undefined {
		return this.#trackInfo(path, name, 0);
	}

	/** trackInfo at `depth` TrackMuxes in, bounded as serveTrack is. */
	#trackInfo(path: BroadcastPath, name: string, depth: number): Info | undefined {
		const announced = depth < MAX_ROUTE_DEPTH ? this.#handlers.get(path) : undefined;
		if (!announced) {
			return undefined;
		}
		const handler = announced.handler;
		if (handler instanceof TrackMux) {
			return handler.#trackInfo(path, name, depth + 1);
		}
		if (isTrackInfoProvider(handler)) {
			return handler.trackInfo(path, name);
		}
		// Handler exists but declares no explicit properties: serve defaults.
		return { priority: 0, maxAge: 0, timescale: DEFAULT_TIMESCALE };
	}

	/**
	 * Dispatch an incoming subscription to the matching handler.
	 * If no handler is found, responds with {@link NotFoundTrackHandler}.
	 */
	async serveTrack(track: TrackWriter): Promise<void> {
		// A TrackMux reached again through its own handlers, directly or
		// through other TrackMuxes, would route the track forever.
		const depth = routeDepths.get(track) ?? 0;
		if (depth >= MAX_ROUTE_DEPTH) {
			await track.closeWithError(SubscribeErrorCode.InternalError);
			return;
		}
		routeDepths.set(track, depth + 1);
		try {
			await this.#route(track);
		} finally {
			routeDepths.set(track, depth);
		}
	}

	async #route(track: TrackWriter): Promise<void> {
		const path = track.broadcastPath;
		const announced = this.#handlers.get(path);
		if (!announced) {
			console.warn(`[TrackMux] no handler for track for path: ${path}`);
			await NotFoundTrackHandler.serveTrack(track);
			return;
		}

		const stop = announced.announcement.afterFunc(() => {
			track.close();
		});

		await announced.handler.serveTrack(track);

		// Ensure cleanup after serving
		stop();
	}

	/**
	 * Begin serving announcements to a remote announce writer.
	 * Sends existing matching announcements as the initial batch, then
	 * blocks until the writer's context ends.
	 */
	async serveAnnouncement(
		writer: AnnouncementWriter,
		prefix: TrackPrefix,
	): Promise<void> {
		let announced: AnnouncedTrackHandler;
		const init: Announcement[] = [];
		for (announced of this.#handlers.values()) {
			// Routes at or above the prefix are included, clamped to it.
			if (routeSuffix(announced.announcement.broadcastPath, prefix) !== undefined) {
				init.push(announced.announcement);
			}
		}

		// Initialize the announcers map for this prefix if it doesn't exist
		if (!this.#announcers.has(prefix)) {
			this.#announcers.set(prefix, new Set());
		}

		// Register the writer as an announcer for this prefix
		const announcers = this.#announcers.get(prefix)!;
		announcers.add(writer);

		// Send initial announcements
		await writer.init(init);

		// Wait for the context to be done
		await writer.context.done();

		// Remove the announcer when the context is done
		announcers.delete(writer);
		if (announcers.size === 0) {
			this.#announcers.delete(prefix);
		}
	}

	/** Close all announcers and clear all registered handlers. */
	async close(): Promise<void> {
		const closePromises: Promise<void>[] = [];
		for (const announcers of this.#announcers.values()) {
			for (const announcer of announcers) {
				closePromises.push(announcer.close());
			}
		}
		await Promise.allSettled(closePromises);
		this.#announcers.clear();
		this.#handlers.clear();
	}
}

/** Shared default {@link TrackMux} instance used when none is provided. */
export const DefaultTrackMux: TrackMux = new TrackMux();

/**
 * Interface for handling incoming track subscriptions.
 *
 * Implement `serveTrack` to write groups into the provided {@link TrackWriter}.
 */
export interface TrackHandler {
	/**
	 * Called when a subscriber requests a track.
	 * @param trackWriter - Writer for sending groups to the subscriber.
	 */
	serveTrack(trackWriter: TrackWriter): void | Promise<void>;
}

/**
 * Optionally implemented by {@link TrackHandler}s that can answer TRACK_INFO
 * requests with a track's immutable publisher properties.
 */
export interface TrackInfoProvider {
	/**
	 * Returns the publisher properties for the named track of the broadcast at
	 * `path`, or `undefined` when the track does not exist.
	 */
	trackInfo(path: BroadcastPath, name: string): Info | undefined;
}

/** Reports whether `handler` also answers TRACK_INFO. */
function isTrackInfoProvider(handler: TrackHandler): handler is TrackHandler & TrackInfoProvider {
	return "trackInfo" in handler && typeof handler.trackInfo === "function";
}

/**
 * Returns a {@link TrackHandler} that answers every subscription it receives
 * with a redirect to `to`, as Go's `moqt.RedirectHandler` and
 * `http.RedirectHandler` do. An omitted or empty `trackName` keeps the
 * subscriber's track name. When {@link TrackWriter.redirect} returns an error
 * (for example, {@link RedirectNotSupportedError}), the subscription is closed
 * with {@link SubscribeErrorCode.TrackNotFound}. Throws an
 * {@link InvalidBroadcastPathError} if `to.broadcastPath` is not a valid
 * broadcast path, as Go's `moqt.RedirectHandler` panics.
 */
export function redirectHandler(to: RedirectTarget): TrackHandler {
	if (!isValidBroadcastPath(to.broadcastPath)) {
		throw new InvalidBroadcastPathError(to.broadcastPath);
	}
	const target: RedirectTarget = {
		broadcastPath: to.broadcastPath,
		...(to.trackName !== undefined ? { trackName: to.trackName } : {}),
	};
	return {
		async serveTrack(trackWriter: TrackWriter): Promise<void> {
			const err = await trackWriter.redirect(target);
			if (err !== undefined) {
				await trackWriter.closeWithError(SubscribeErrorCode.TrackNotFound);
			}
		},
	};
}
