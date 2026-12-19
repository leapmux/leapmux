/**
 * What `leapmux agent send --wait` reports for a steer that Grok Build 2.0.15 took.
 *
 * Grok acknowledges an interjection when it queues it, and states no point at which the model reads it: no ACP update
 * marks that point, and the session journal of Grok Build 1.0, which LeapMux read for it, no longer exists. LeapMux
 * therefore cannot tell which reply answers the steer. The outcome is `unproved`, and the result holds no reply.
 */
export const GROK_UNPROVED_STEER_REPLY = { turn_outcome: 'unproved', replies: [] } as const
