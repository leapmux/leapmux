import type { Tab } from '~/stores/tab.types'
import type { AttentionTabRef, TabAttentionAckStore } from '~/stores/tabAttentionAck.store'
import { batch, createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { attentionTabKindFromProto } from '~/stores/tabAttentionAck.store'

export interface VisibleFocusedAttentionAutoAckOpts {
  attentionAck: Pick<TabAttentionAckStore, 'ack' | 'pendingAckSeq'>
  activeWorkspaceTabs: () => readonly Tab[]
  isTabVisible: (tab: Tab) => boolean
  isWorkspaceArchived: (workspaceId: string) => boolean
  canWriteTab?: (tab: Tab) => boolean
  /** Optional policy predicate; returns false to skip auto-acking suppressed (`MUTED` / non-fail-open `DELEGATED`) tabs. */
  shouldAutoAck?: (tab: Tab) => boolean
}

function readWindowVisibleAndFocused(): boolean {
  if (typeof document === 'undefined')
    return false
  return document.visibilityState === 'visible' && document.hasFocus()
}

/**
 * Automatically acknowledge Needs Attention for any tab currently visible in
 * the active workspace while the document is visible AND focused, skipping
 * archived workspaces and read-only sessions.
 */
export function useVisibleFocusedAttentionAutoAck(opts: VisibleFocusedAttentionAutoAckOpts): void {
  const [windowVisibleAndFocused, setWindowVisibleAndFocused] = createSignal(readWindowVisibleAndFocused())

  if (typeof document !== 'undefined' && typeof window !== 'undefined') {
    const syncFocusState = () => {
      setWindowVisibleAndFocused(readWindowVisibleAndFocused())
    }
    document.addEventListener('visibilitychange', syncFocusState)
    window.addEventListener('focus', syncFocusState)
    window.addEventListener('blur', syncFocusState)
    onCleanup(() => {
      document.removeEventListener('visibilitychange', syncFocusState)
      window.removeEventListener('focus', syncFocusState)
      window.removeEventListener('blur', syncFocusState)
    })
  }

  createEffect(() => {
    if (!windowVisibleAndFocused())
      return
    const tabs = opts.activeWorkspaceTabs()
    const toAck: Array<{ ref: AttentionTabRef, seq: number }> = []
    for (const tab of tabs) {
      const workerId = tab.workerId
      if (!workerId)
        continue
      const tabType = attentionTabKindFromProto(tab.type)
      if (!tabType)
        continue
      const attentionSeq = Number(tab.attentionSeq ?? 0n)
      if (attentionSeq <= 0)
        continue
      if (!opts.isTabVisible(tab))
        continue
      if (opts.isWorkspaceArchived(tab.workspaceId))
        continue
      if (opts.canWriteTab && !opts.canWriteTab(tab))
        continue
      if (opts.shouldAutoAck && !opts.shouldAutoAck(tab))
        continue
      const ackSeq = Number(tab.ackSeq ?? 0n)
      // Read pendingAckSeq untracked so a permanent rejection pruning it back
      // to 0 never re-triggers this effect in a tight retry loop.
      const pending = untrack(() => opts.attentionAck.pendingAckSeq(workerId, tabType, tab.id))
      if (attentionSeq <= Math.max(ackSeq, pending))
        continue
      toAck.push({
        ref: { workerId, tabType, tabId: tab.id },
        seq: attentionSeq,
      })
    }
    if (toAck.length === 0)
      return
    batch(() => {
      for (const item of toAck)
        opts.attentionAck.ack(item.ref, item.seq)
    })
  })
}
