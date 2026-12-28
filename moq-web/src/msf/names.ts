/**
 * Naming rules of draft-ietf-moq-msf-02 §5.2.2 and §11.2: which strings may
 * be a catalog namespace or name a track.
 *
 * @module
 */

/** The most Track Namespace Fields a catalog namespace may yield. */
const MAX_NAMESPACE_FIELDS = 32;

/**
 * Matches a lone (unpaired) UTF-16 surrogate, which has no UTF-8 encoding.
 * @internal
 */
export const LONE_SURROGATE = /\p{Cs}/u;

/** Describes what makes namespace invalid, or returns undefined. */
export function namespaceProblem(namespace: string): string | undefined {
	if (namespace === "") {
		return "namespace must not be empty";
	}
	const fields = namespace.split("/");
	if (fields.some((field) => field === "")) {
		return `namespace ${JSON.stringify(namespace)} contains an empty field`;
	}
	if (fields.length > MAX_NAMESPACE_FIELDS) {
		return `namespace ${
			JSON.stringify(namespace)
		} has ${fields.length} fields; at most ${MAX_NAMESPACE_FIELDS} are allowed`;
	}
	return nameTextProblem(namespace);
}

/**
 * Applies the string-to-bytes rules of draft-ietf-moq-msf-02 §11.2.1 to a
 * naming field: it must have a UTF-8 encoding, so no lone surrogate, and
 * must not contain U+0000. Returns the problem, or undefined.
 */
export function nameTextProblem(s: string): string | undefined {
	if (s.includes("\u0000")) {
		return `${JSON.stringify(s)} contains a NUL character`;
	}
	if (LONE_SURROGATE.test(s)) {
		return `${JSON.stringify(s)} is not valid UTF-8`;
	}
	return undefined;
}
