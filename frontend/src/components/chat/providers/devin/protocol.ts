/**
 * The `_meta` keys of a tool call that the browser alone reads.
 *
 * The keys that the Worker reads too are in `~/generated/contracts/devin-protocol`.
 */
export const DEVIN_TOOL_META = {
  /** Devin stopped the call because the user stopped the turn. */
  Canceled: 'cognition.ai/canceled',
  /** The user, or a rule of the user, refused the call. The tool never ran. */
  Rejected: 'cognition.ai/rejected',
  /** The pages that a web search found, in their order. */
  ResultUrls: 'cognition.ai/resultUrls',
} as const
