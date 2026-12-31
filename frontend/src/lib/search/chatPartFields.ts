/**
 * Canonical `SearchPart.Field` values emitted by the Worker search index
 * (`backend/internal/worker/agent/search_text.go`) and carried on
 * `ChatHitTarget.part_field` and `SearchMatchLocation.part_field`.
 */
export const SEARCH_PART_FIELD = {
  PROMPT: 'prompt',
  REPLY: 'reply',
  THINKING: 'thinking',
  PLAN: 'plan',
  TOOL_CALL: 'tool_call',
  TOOL_OUTPUT: 'tool_output',
  ERROR: 'error',
  NOTIFICATION: 'notification',
} as const
