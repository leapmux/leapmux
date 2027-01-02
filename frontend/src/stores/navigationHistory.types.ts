import type { ArtifactGroupSelection } from '~/components/artifacts/artifactGroupTreeState'
import type { ViewerPosition } from '~/components/common/viewerPosition'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { LineRange } from '~/lib/linkFragments'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { UsageViewMode } from '~/stores/tab.types'
import type { SideChatRef } from '~/stores/tabMetadata.store'

/** Maximum number of entries retained in the in-memory navigation trail. */
export const MAX_HISTORY_ENTRIES = 100

/** Maximum number of compact semantic anchors persisted across reloads. */
export const MAX_PERSISTED_HISTORY_ENTRIES = 50

/** Dwell time before a provisional cycling entry settles into the trail. */
export const PROVISIONAL_DWELL_MS = 600

/** Settle delay before tabs newly exposed by provisional traversal may auto-ack attention. */
export const PROVISIONAL_AUTO_ACK_SETTLE_MS = 1000

/** Pixel tolerance when deduplicating adjacent chat anchor offsets. */
export const CHAT_OFFSET_TOLERANCE_PX = 1

/** Line tolerance when deduplicating adjacent file line-range jumps. */
export const FILE_LINE_TOLERANCE = 5

export type NavigationCause = 'visit' | 'cycle' | 'attention-cycle' | 'repair' | 'external'

export type NavigationTriggerSource
  = | 'keyboard'
    | 'mouse'
    | 'titlebar'
    | 'popover'
    | 'palette'
    | 'mobile'
    | 'menu'
    | 'chat-origin'

export interface TabHistoryTarget {
  kind: 'tab'
  tabType: TabType
  tabId: string
  workerId?: string | undefined
  workspaceHintId: string
}

export interface DraftHistoryTarget {
  kind: 'draft'
  draftId: string
  workspaceHintId: string
}

export interface WorkspaceHistoryTarget {
  kind: 'workspace'
  workspaceId: string
}

export type HistoryTarget
  = | TabHistoryTarget
    | DraftHistoryTarget
    | WorkspaceHistoryTarget

/**
 * Serializable chat reading anchor. Uses decimal-stringified `bigint` sequence
 * numbers so history entries never hold raw `bigint` values or message text.
 */
export type ChatHistoryPosition
  = | { kind: 'tail' }
    | { kind: 'anchor', seq: string, offsetWithinRow: number }
    | { kind: 'message', seq: string, messageId?: string | undefined }

export interface ChatSubLocation {
  kind: 'chat'
  position: ChatHistoryPosition
}

export interface FileSubLocation {
  kind: 'file'
  filePath?: string | undefined
  lineRange?: LineRange | undefined
  fragment?: string | undefined
  viewerPosition?: ViewerPosition | undefined
}

export interface ArtifactGroupSubLocation {
  kind: 'artifact-group'
  selection: ArtifactGroupSelection
  headingId?: string | undefined
  scrollTop?: number | undefined
}

export interface UsageSubLocation {
  kind: 'usage'
  mode: UsageViewMode
}

/** The side chat that the Side Chats tab shows. Without one, the tab shows only its list. */
export interface SideChatsSubLocation {
  kind: 'side-chats'
  chat?: SideChatRef | undefined
}

export type TabSubLocation
  = | ChatSubLocation
    | FileSubLocation
    | ArtifactGroupSubLocation
    | UsageSubLocation
    | SideChatsSubLocation

export interface HistoryEntry {
  visitId: string
  target: HistoryTarget
  subLocation?: TabSubLocation | undefined
  recordedAt: number
}

export interface ChatOriginRecord {
  originVisitId?: string | undefined
  fallbackPosition: ChatHistoryPosition
}

export interface ProvisionalState {
  entryIndex: number
  prevIndex: number
  savedForward: readonly HistoryEntry[]
  cause: 'cycle' | 'attention-cycle'
}

export interface ActiveTraversal {
  epoch: number
  requestedIndex: number
  entry: HistoryEntry
  direction: -1 | 1
}

export interface PersistedNavigationHistoryV1 {
  version: 1
  browserTabId: string
  committedIndex: number
  entries: HistoryEntry[]
}

export interface FileHistoryHandle {
  capture: () => FileSubLocation | undefined
  restore: (sub: FileSubLocation) => void
}

export interface ArtifactGroupHistoryHandle {
  capture: () => ArtifactGroupSubLocation | undefined
  restore: (sub: ArtifactGroupSubLocation) => void
}

export interface UsageHistoryHandle {
  capture: () => UsageSubLocation
  restore: (sub: UsageSubLocation) => void
}

export interface SideChatsHistoryHandle {
  capture: () => SideChatsSubLocation
  restore: (sub: SideChatsSubLocation) => void
}

/** Convert a live `SavedViewportScroll` snapshot into a JSON-serializable `ChatHistoryPosition`. */
export function savedScrollToChatHistoryPosition(state: SavedViewportScroll | undefined): ChatHistoryPosition | undefined {
  if (!state)
    return undefined
  if (state.atBottom && !state.hasMoreNewer)
    return { kind: 'tail' }
  if (state.anchor?.seq !== undefined) {
    return {
      kind: 'anchor',
      seq: state.anchor.seq.toString(),
      offsetWithinRow: state.anchor.offsetWithinRow,
    }
  }
  if (state.atBottom)
    return { kind: 'tail' }
  return undefined
}

/** Convert a serializable `ChatHistoryPosition` back into a `SavedViewportScroll` snapshot. */
export function chatHistoryPositionToSavedScroll(position: ChatHistoryPosition): SavedViewportScroll {
  switch (position.kind) {
    case 'tail':
      return { atBottom: true, hasMoreNewer: false }
    case 'anchor':
      return {
        atBottom: false,
        hasMoreNewer: false,
        anchor: {
          id: '',
          seq: BigInt(position.seq),
          offsetWithinRow: position.offsetWithinRow,
        },
      }
    case 'message':
      return {
        atBottom: false,
        hasMoreNewer: false,
        anchor: {
          id: position.messageId ?? '',
          seq: BigInt(position.seq),
          offsetWithinRow: 0,
        },
      }
  }
}
