import type { CompactionDetails, NotificationEntry } from '../../model/notification'
import type { ACPNativeNotifications } from '../acp/notification'
import { GROK_METHOD, GROK_NOTIFICATION, GROK_RATE_LIMIT } from '~/generated/contracts/grok-protocol'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { retryEntry, tokenCount } from '../../model/notification'

// The Worker stores Grok's retry and compaction frames as whole session
// notification lines, so every reader opens the same envelope first.
function grokUpdate(message: Record<string, unknown>): Record<string, unknown> | null {
  if (pickString(message, 'method') !== GROK_METHOD.SessionNotification)
    return null
  return pickObject(pickObject(message, 'params'), 'update')
}

const promptRateLimit = `prompt failed: json-rpc error ${GROK_RATE_LIMIT.Code}: Rate limited: `
const apiRateLimit = `${GROK_RATE_LIMIT.APIError}: `
const pricingRequired = `${GROK_RATE_LIMIT.UsagePricingRequired}: `

function formatGrokError(error: string, rpc: unknown): string {
  let detail: string
  if (isObject(rpc)) {
    if (rpc.code !== Number(GROK_RATE_LIMIT.Code))
      return error
    detail = isObject(rpc.data)
      ? pickString(rpc.data, 'message').trim()
      : pickString(rpc, 'data').trim()
  }
  else {
    // Saved agent_error rows can carry only the diagnostic text.
    if (!error.startsWith(promptRateLimit))
      return error
    detail = error.slice(promptRateLimit.length).trim()
  }
  if (detail.startsWith(apiRateLimit))
    detail = detail.slice(apiRateLimit.length)
  if (detail.startsWith(pricingRequired))
    detail = detail.slice(pricingRequired.length)
  if (detail.startsWith('{')) {
    try {
      const data: unknown = JSON.parse(detail)
      detail = isObject(data)
        ? pickString(data, 'message').trim()
        : ''
    }
    catch {
      return error
    }
  }
  return detail.replace(/\.: (?=[A-Z])/, '. ').trim() || error
}

export function grokNotificationEntry(message: Record<string, unknown>): NotificationEntry[] {
  const update = grokUpdate(message)
  if (!update)
    return []
  if (pickString(update, 'sessionUpdate') === GROK_NOTIFICATION.RetryState && pickString(update, 'type') === 'retrying') {
    const reason = pickString(update, 'reason')
    const attempt = tokenCount(update.attempt)
    const maxAttempts = tokenCount(update.max_retries)
    return [
      retryEntry('api', {
        ...(attempt !== undefined
          ? { attempt }
          : {}),
        ...(maxAttempts !== undefined
          ? { maxAttempts }
          : {}),
        error: reason.startsWith(apiRateLimit + pricingRequired)
          ? 'Rate limited'
          : reason,
      }),
    ]
  }
  return grokCompactionEntries(update)
}

function grokCompactionEntries(update: Record<string, unknown>): NotificationEntry[] {
  switch (pickString(update, 'sessionUpdate')) {
    case GROK_NOTIFICATION.AutoCompactCompleted: {
      const detail = grokCompactionDetails(update)
      return [
        {
          kind: 'compaction',
          phase: 'end',
          outcome: 'completed',
          ...(detail !== null
            ? { detail }
            : {}),
        },
      ]
    }
    case GROK_NOTIFICATION.AutoCompactFailed:
      return [
        {
          kind: 'compaction',
          phase: 'end',
          outcome: 'failed',
          ...(pickString(update, 'error').trim()
            ? {
                error: pickString(update, 'error').trim(),
              }
            : {}),
        },
      ]
    case GROK_NOTIFICATION.AutoCompactCancelled:
      return [
        { kind: 'compaction', phase: 'end', outcome: 'aborted' },
      ]
    default:
      return []
  }
}

function grokCompactionDetails(update: Record<string, unknown>): CompactionDetails | null {
  const pre = tokenCount(update.tokens_before)
  const post = tokenCount(update.tokens_after)
  if (pre === undefined && post === undefined)
    return null
  return {
    ...(pre !== undefined
      ? { pre }
      : {}),
    ...(post !== undefined
      ? { post }
      : {}),
  }
}

/** Every native compaction end is a boundary; a completed one states its counts. */
export function grokCompactionBoundary(message: Record<string, unknown>): CompactionDetails | null {
  const update = grokUpdate(message)
  if (!update)
    return null
  switch (pickString(update, 'sessionUpdate')) {
    case GROK_NOTIFICATION.AutoCompactCompleted:
    case GROK_NOTIFICATION.AutoCompactFailed:
    case GROK_NOTIFICATION.AutoCompactCancelled:
      return grokCompactionDetails(update) ?? {}
    default:
      return null
  }
}

export const grokNativeNotifications: ACPNativeNotifications = {
  hiddenMethods: new Set([GROK_METHOD.SettingsUpdate, GROK_METHOD.AnnouncementsUpdate]),
  formatAgentError: formatGrokError,
  isMember: message => grokNotificationEntry(message).length > 0,
  entries: grokNotificationEntry,
  compactionBoundary: grokCompactionBoundary,
}
