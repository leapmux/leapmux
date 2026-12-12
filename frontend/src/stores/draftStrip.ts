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

// A gap belongs to the real item on its left until that item disappears.
// A canonical publication occupies its own Hub position even before its reply.
export function draftStrip<D extends DraftPlacement>(tabs: readonly Tab[], drafts: readonly D[]): StripItem<D>[] {
  const indices = new Map(tabs.map((tab, index) => [tab.id, index]))
  const gaps = new Map<number, D[]>()
  for (const draft of drafts) {
    const published = tabs[indices.get(draft.preparedTabId ?? '') ?? -1]
    if (published && published.type === draft.preparedType && published.workerId === draft.preparedWorker)
      continue
    const left = indices.get(draft.leftId ?? '')
    const gap = left === undefined
      ? indices.get(draft.rightId ?? '') ?? tabs.length
      : left + 1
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
