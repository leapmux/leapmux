export interface SidebarHit {
  id: string
  fraction: number
  replaced?: boolean
  tabKey?: string | undefined
  label?: string | undefined
}

export type SidebarDropIntent
  = | { kind: 'insert' | 'location', anchor: string, after: boolean }
    | { kind: 'parent', parentId: string }
    | { kind: 'detach' }
    | { kind: 'transfer', workspaceId: string }
    | { kind: 'blocked', reason: string }

interface DropFacts {
  fraction: number
  source: 'tab' | 'location'
  target: 'tab' | 'location' | 'workspace'
  anchor: string
  workspaceId: string
  sameWorkspace: boolean
  archived: boolean
  manual: boolean
  siblings: boolean
  sameRow: boolean
  canParent: boolean
  canDetach: boolean
  canTransfer: boolean
  parentId: string
}

export function resolveSidebarDropIntent(facts: DropFacts): SidebarDropIntent {
  const { fraction, source, target, anchor, sameWorkspace, archived, manual, siblings } = facts
  const blocked = (reason: string): SidebarDropIntent => ({ kind: 'blocked', reason })
  if (!(fraction >= 0 && fraction < 1) || facts.sameRow)
    return blocked('Choose another row.')
  if (target === 'workspace' && !sameWorkspace && source === 'tab' && !archived && facts.canTransfer)
    return { kind: 'transfer', workspaceId: facts.workspaceId }
  if (!sameWorkspace)
    return blocked('Choose a row in the same workspace.')
  if (source === 'location') {
    if (target !== 'location' || !siblings)
      return blocked('Choose a checkout or folder with a known location.')
    if (!manual)
      return blocked('Choose Manual for Checkouts and Folders to reorder locations.')
    return { kind: 'location', after: fraction >= 0.5, anchor }
  }
  if (target !== 'tab')
    return !archived && facts.canDetach ? { kind: 'detach' } : blocked('This tab cannot move to the top level.')
  if (facts.canParent && !archived && fraction >= 0.25 && fraction < 0.75)
    return { kind: 'parent', parentId: facts.parentId }
  if (!manual)
    return blocked('Choose Manual for Tabs to reorder rows.')
  if (!siblings)
    return blocked('Choose a sibling with the same pin state.')
  return { kind: 'insert', after: fraction >= 0.5, anchor }
}
