import type { GroupOverviewView } from './ArtifactGroupOverview'
import type { ArtifactGroupSelection } from './ArtifactGroupTree'
import { createSignal } from 'solid-js'
import { createAccountScopedCache } from '~/lib/accountScopedCache'
import { lruGet, lruSet } from '~/lib/mapLru'
import { DEFAULT_GROUP_OVERVIEW_VIEW } from './ArtifactGroupOverview'

/** The overview of the group itself, which a tab shows first. */
export function rootGroupSelection(groupId: string): ArtifactGroupSelection {
  return { kind: 'folder', groupId, relativePath: '' }
}

function createArtifactGroupTabState(groupId: string) {
  const [selection, setSelection] = createSignal(rootGroupSelection(groupId))
  /** The group whose overview comes back when the user leaves an artifact. */
  const [returnFolder, setReturnFolder] = createSignal(groupId)
  /** The artifacts that the gallery showed when the user opened one. Undefined follows the tree. */
  const [galleryOrder, setGalleryOrder] = createSignal<readonly string[]>()
  const [view, setView] = createSignal<GroupOverviewView>(DEFAULT_GROUP_OVERVIEW_VIEW)
  const [expanded, setExpanded] = createSignal<ReadonlySet<string>>(new Set([groupId]))
  const [treeOpen, setTreeOpen] = createSignal(true)
  return {
    selection,
    setSelection,
    returnFolder,
    setReturnFolder,
    galleryOrder,
    setGalleryOrder,
    view,
    setView,
    expanded,
    setExpanded,
    treeOpen,
    setTreeOpen,
  }
}

const MAX_TAB_STATES = 64
const states = new Map<string, ReturnType<typeof createArtifactGroupTabState>>()
const stateAccount = createAccountScopedCache(() => states.clear())

/**
 * What one group tab shows, apart from the content of the group.
 *
 * The state outlives the view. The app builds a view again when the window changes
 * between the wide and the narrow layout, and when the tab moves to another tile, and the
 * user must not lose the open artifact then. A preview without a tab gets a new state.
 */
export function artifactGroupTabState(workerId: string, tabId: string | undefined, groupId: string) {
  if (!tabId)
    return createArtifactGroupTabState(groupId)
  stateAccount.sync()
  const key = JSON.stringify([workerId, tabId, groupId])
  const existing = lruGet(states, key)
  if (existing !== undefined)
    return existing
  const state = createArtifactGroupTabState(groupId)
  lruSet(states, key, state, MAX_TAB_STATES)
  return state
}
