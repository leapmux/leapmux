import type { DraftTab } from './draftTabs.store'
import type { Tab } from './tab.types'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'

export interface DraftPlacement {
  id: string
  leftId?: string | undefined
  rightId?: string | undefined
  preparedTabId?: string | undefined
  preparedType?: TabType | undefined
  preparedWorker?: string | undefined
}

export type StripItem<D extends DraftPlacement = DraftTab>
  = { kind: 'crdt', tab: Tab } | { kind: 'draft', draft: D }

export function isDraftPublication(draft: DraftPlacement, tab: Tab): boolean {
  return draft.preparedTabId === tab.id && draft.preparedType === tab.type && draft.preparedWorker === tab.workerId
}

// A gap belongs to the real item on its left until that item disappears. A draft
// is never pinned, so a gap among the pinned tabs moves to the end of them.
// A canonical publication occupies its own Hub position even before its reply.
export function draftStrip<D extends DraftPlacement>(tabs: readonly Tab[], drafts: readonly D[]): StripItem<D>[] {
  const indices = new Map(tabs.map((tab, index) => [tab.id, index]))
  let firstUnpinnedIdx = tabs.findIndex(tab => !tab.pinned)
  if (firstUnpinnedIdx === -1)
    firstUnpinnedIdx = tabs.length
  const gaps = new Map<number, D[]>()
  for (const draft of drafts) {
    const published = tabs[indices.get(draft.preparedTabId ?? '') ?? -1]
    if (published && isDraftPublication(draft, published))
      continue
    const left = indices.get(draft.leftId ?? '')
    const rawGap = left === undefined
      ? indices.get(draft.rightId ?? '') ?? tabs.length
      : left + 1
    const gap = Math.max(rawGap, firstUnpinnedIdx)
    const group = gaps.get(gap)
    if (group)
      group.push(draft)
    else
      gaps.set(gap, [draft])
  }
  const result: StripItem<D>[] = []
  for (let i = 0; i <= tabs.length; i++) {
    for (const draft of gaps.get(i) ?? [])
      result.push({ kind: 'draft', draft })
    const tab = tabs[i]
    if (tab)
      result.push({ kind: 'crdt', tab })
  }
  return result
}
