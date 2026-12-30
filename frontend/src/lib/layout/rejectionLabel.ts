import type { LayoutCommandRejected } from '~/generated/proto/leapmux/v1/layout_pb'
import { ConnectError } from '@connectrpc/connect'
import { LayoutCommandRejectionReason } from '~/generated/proto/leapmux/v1/layout_pb'

export function isLayoutRejectedPayload(value: unknown): value is LayoutCommandRejected {
  return typeof value === 'object'
    && value !== null
    && 'reason' in value
    && typeof (value as { reason?: unknown }).reason === 'number'
}

export function layoutRejectionLabel(reason: unknown, fallback = 'The Hub rejected this layout change.'): string {
  if (isLayoutRejectedPayload(reason)) {
    switch (reason.reason) {
      case LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE:
        return 'You do not have permission to edit this workspace.'
      case LayoutCommandRejectionReason.UNKNOWN_WORKSPACE:
        return 'This workspace no longer exists.'
      case LayoutCommandRejectionReason.NOT_FOUND:
        return 'The target tab or tile no longer exists.'
      case LayoutCommandRejectionReason.ROOT_NODE_PROTECTED:
        return 'You cannot close the last tile of the workspace.'
      case LayoutCommandRejectionReason.TAB_PLACEMENT_INVALID:
        return 'The target tile is no longer valid.'
      case LayoutCommandRejectionReason.VALUE_DOMAIN:
        return 'The layout change contained invalid values.'
      case LayoutCommandRejectionReason.INVALID_WORKER_REF:
        return 'The target Worker is unavailable.'
      case LayoutCommandRejectionReason.TAB_PARENT_INVALID:
        return 'The target parent tab is no longer valid.'
      case LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED:
        return 'The tab hierarchy changed before this action could finish. Try again.'
      case LayoutCommandRejectionReason.IDEMPOTENCY_CONFLICT:
        return 'The Hub refused this layout change. Try again.'
      case LayoutCommandRejectionReason.WORKSPACE_ARCHIVED:
        return 'This action is unavailable in Archived.'
      case LayoutCommandRejectionReason.ORDER_CHANGED:
        return 'The order changed. Try moving the row again.'
      case LayoutCommandRejectionReason.FLOATING_MOVE_WITH_DESCENDANTS:
        return 'Close or move tabs out of the floating window before moving it to another workspace.'
      case LayoutCommandRejectionReason.DUPLICATE_ID:
        return 'A layout item with that ID already exists.'
      case LayoutCommandRejectionReason.TAB_PINNED:
        return 'Unpin pinned tabs before closing them.'
      default:
        return reason.message || fallback
    }
  }
  if (reason instanceof ConnectError && reason.rawMessage)
    return reason.rawMessage
  if (reason instanceof Error && reason.message)
    return reason.message
  return fallback
}
