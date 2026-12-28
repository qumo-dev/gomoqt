import { z } from "zod";
import { zodSchemaError } from "./json.ts";

/** A `[groupId, objectId]` location reference within a MOQT track. */
export interface Location {
	groupId: number;
	objectId: number;
}

/**
 * A media timeline template for tracks with fixed-duration segments
 * (draft-ietf-moq-msf-02 §5.2.16, §7.4). Its wire form is the array
 * `[startMediaTime, deltaMediaTime, [groupId, objectId], [deltaGroup, deltaObject], startWallclock, deltaWallclock]`.
 */
export interface Template {
	/** Media presentation timestamp of the first entry. */
	startMediaTime: number;
	/** Constant interval between media timestamps, in milliseconds. */
	deltaMediaTime: number;
	/** MOQT Location of the first entry. */
	startLocation: Location;
	/** Constant interval between MOQT Locations. */
	deltaLocation: Location;
	/** Wallclock time of the first entry; 0 for VOD. */
	startWallclock: number;
	/** Constant interval between wallclock times, in milliseconds. */
	deltaWallclock: number;
}

const locationSchema = z.tuple([z.number(), z.number()]);

const templateSchema = z.tuple([
	z.number().int(),
	z.number().int(),
	locationSchema,
	locationSchema,
	z.number().int(),
	z.number().int(),
]);

/** Decodes a template from its six-element array form. Internal. */
export function decodeTemplate(value: unknown): Template {
	if (!Array.isArray(value) || value.length !== 6) {
		throw new Error("msf: media timeline template must contain exactly 6 items");
	}
	const parsed = templateSchema.safeParse(value);
	if (!parsed.success) {
		throw zodSchemaError("msf: media timeline template", parsed.error);
	}
	const [startMediaTime, deltaMediaTime, start, delta, startWallclock, deltaWallclock] =
		parsed.data;
	return {
		startMediaTime,
		deltaMediaTime,
		startLocation: { groupId: start[0], objectId: start[1] },
		deltaLocation: { groupId: delta[0], objectId: delta[1] },
		startWallclock,
		deltaWallclock,
	};
}

/** Encodes a template into its six-element array form. Internal. */
export function encodeTemplate(
	template: Template,
): [number, number, [number, number], [number, number], number, number] {
	return [
		template.startMediaTime,
		template.deltaMediaTime,
		[template.startLocation.groupId, template.startLocation.objectId],
		[template.deltaLocation.groupId, template.deltaLocation.objectId],
		template.startWallclock,
		template.deltaWallclock,
	];
}
