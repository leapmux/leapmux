/** The number of characters in a code, without the hyphen of the displayed form. */
export const USER_CODE_LENGTH = 6

/**
 * Strips the formatting characters (whitespace, hyphens) of a code that a person typed or
 * pasted, and uppercases it. It does NOT validate the alphabet: `verifycode.Normalize` of
 * the Hub is the source of truth for that, and it refuses bad input. A second copy of the
 * alphabet here would only create two places to update.
 */
export function normalizeUserCode(input: string): string {
  return input.replace(/[\s-]/g, '').toUpperCase()
}
