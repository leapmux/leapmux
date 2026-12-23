import type { ParsedMessageContent } from '~/lib/messageParser'
import type { ContextUsageInfo } from '~/models/agentSession'
import { pickNumber } from '~/lib/jsonPick'
import { messageUsage } from '~/lib/messageParser'

/**
 * Claude Code assistant `message.usage` shape: input_tokens + cache_creation/read_input_tokens.
 *
 * Claude Code answers a local command, such as `/config`, with a message of its own that states zero for each count. A
 * request to a model always has input, so such a message is no reading, and the last one stays valid.
 */
export function claudeContextUsageFromMessage(parsed: ParsedMessageContent): ContextUsageInfo | null {
  const usage = messageUsage(parsed)
  if (!usage || typeof usage.input_tokens !== 'number')
    return null
  const cacheCreationInputTokens = pickNumber(usage, 'cache_creation_input_tokens', 0)
  const cacheReadInputTokens = pickNumber(usage, 'cache_read_input_tokens', 0)
  return usage.input_tokens + cacheCreationInputTokens + cacheReadInputTokens > 0
    ? { inputTokens: usage.input_tokens, cacheCreationInputTokens, cacheReadInputTokens }
    : null
}
