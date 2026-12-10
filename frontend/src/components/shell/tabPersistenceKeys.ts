// Canonical templated logical storage key builders. The persistence write path
// (`useTabPersistence`) and the restore path (`restoreTabSelection`) both need
// the same `${PREFIX}${workspaceId}` logical names (`activeTab:${wsId}`,
// `tileActiveTabs:${wsId}`, `focusedTile:${wsId}`). Routing every call through
// these helpers makes each template a typed function so a typo is a compile
// error. The prefix constants themselves and non-templated singletons such as
// `KEY_EXPANDED_WORKSPACES` live in `~/lib/browserStorage` next to the TTL
// registry that grants them persistence.
//
// Every key here is a per-workspace synchronous IndexedDB key (`LOCAL_KEY_SPECS`)
// so active tabs, per-tile selections, and focused tiles survive tab close,
// new-tab open, and Desktop restarts. Workspace recency lives beside them under
// the exact `KEY_WORKSPACE_MRU`. `browserStorage` scopes every key to the
// signed-in account, so the user id is no longer part of any name a caller writes.

import type { SyncLocalKey } from '~/lib/browserStorage'
import { PREFIX_ACTIVE_TAB, PREFIX_FOCUSED_TILE, PREFIX_TILE_ACTIVE_TABS } from '~/lib/browserStorage'

export function activeTabKey(workspaceId: string): SyncLocalKey {
  return `${PREFIX_ACTIVE_TAB}${workspaceId}`
}

export function tileActiveTabsKey(workspaceId: string): SyncLocalKey {
  return `${PREFIX_TILE_ACTIVE_TABS}${workspaceId}`
}

export function focusedTileKey(workspaceId: string): SyncLocalKey {
  return `${PREFIX_FOCUSED_TILE}${workspaceId}`
}
