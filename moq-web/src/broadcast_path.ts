/**
 * Type definition and utilities for broadcast paths.
 * A BroadcastPath is a string that starts with a forward slash '/'.
 */

/**
 * A broadcast path is simply a string with specific format requirements.
 * Use validation functions to ensure correctness at runtime.
 */
export type BroadcastPath = `/${string}`;

/**
 * Runtime type guard to check if a string is a valid BroadcastPath.
 * @param path - The string to validate
 * @returns true if the path is a valid BroadcastPath
 */
export function isValidBroadcastPath(path: string): boolean {
	return path.startsWith("/") && path.length >= 1;
}

/**
 * Validates and returns a BroadcastPath, throwing an error if invalid.
 * @param path - The string to validate
 * @returns The validated BroadcastPath
 * @throws Error if the path is not a valid BroadcastPath
 */
export function validateBroadcastPath(path: string): BroadcastPath {
	if (!isValidBroadcastPath(path)) {
		throw new Error(`Invalid broadcast path: "${path}". Must start with "/"`);
	}
	return path as BroadcastPath;
}
