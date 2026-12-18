import type { CompactionDetails, NotificationEntry } from '../../model/notification'
import type { ACPNativeNotifications } from '../acp/notification'
import { DEVIN_COMPACTION_STATUS, DEVIN_METHOD } from '~/generated/contracts/devin-protocol'
import { pickObject, pickString } from '~/lib/jsonPick'
import { retryEntry, tokenCount } from '../../model/notification'

/**
 * Read one native line that the Worker stores as a notice: a model request that Devin sends again, the end of a compaction,
 * or a notice about the account.
 */
export function devinNotificationEntry(message: Record<string, unknown>): NotificationEntry[] {
  const params = pickObject(message, 'params')
  if (!params)
    return []
  switch (pickString(message, 'method')) {
    case DEVIN_METHOD.ConnectionRetry: {
      const attempt = tokenCount(params.attempt)
      const maxAttempts = tokenCount(params.maxAttempts)
      return [
        retryEntry('api', {
          ...(attempt !== undefined
            ? { attempt }
            : {}),
          ...(maxAttempts !== undefined
            ? { maxAttempts }
            : {}),
        }),
      ]
    }
    case DEVIN_METHOD.Compaction:
      return devinCompactionEntries(pickString(params, 'status'))
    case DEVIN_METHOD.AgentNotification: {
      const text = [
        pickString(params, 'title').trim(),
        pickString(params, 'body').trim(),
      ].filter(Boolean).join(': ')
      return text
        ? [
            { kind: 'text', text },
          ]
        : []
    }
    default:
      return []
  }
}

function devinCompactionEntries(status: string): NotificationEntry[] {
  switch (status) {
    case DEVIN_COMPACTION_STATUS.Completed:
      return [
        { kind: 'compaction', phase: 'end', outcome: 'completed' },
      ]
    case DEVIN_COMPACTION_STATUS.Failed:
      return [
        { kind: 'compaction', phase: 'end', outcome: 'failed' },
      ]
    default:
      return []
  }
}

/** Each end of a compaction is a boundary. Devin states no token count for it. */
export function devinCompactionBoundary(message: Record<string, unknown>): CompactionDetails | null {
  return pickString(message, 'method') === DEVIN_METHOD.Compaction
    && devinCompactionEntries(pickString(pickObject(message, 'params'), 'status')).length > 0
    ? {}
    : null
}

export const devinNativeNotifications: ACPNativeNotifications = {
  isMember: message => devinNotificationEntry(message).length > 0,
  entries: devinNotificationEntry,
  compactionBoundary: devinCompactionBoundary,
}
