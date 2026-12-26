import type { ArtifactGroupLeafSelection } from './artifactGroupData'
import type { ArtifactAddress, ArtifactGroupAddress, DiscoveredArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'

export interface ArtifactInlineContext {
  workerId: string
  workspaceId: string
  messageId: string
  messageSeq: bigint
  workspaceArchived?: boolean | undefined
  lookup: (locator: string) => DiscoveredArtifactRevision | undefined
  canSave?: (() => boolean) | undefined
  saving?: ((locator: string) => boolean) | undefined
  save?: ((locator: string) => Promise<DiscoveredArtifactRevision | undefined>) | undefined
  failed: () => boolean
  retry: () => void
  open?: ((address: ArtifactAddress, mode?: ArtifactViewMode) => void) | undefined
  openAsChild?: ((address: ArtifactAddress, title?: string, mode?: ArtifactViewMode) => void) | undefined
  /** Open a group in a tab. With `initialSelection`, the tab shows that artifact first. */
  openGroup?: ((address: ArtifactGroupAddress, initialSelection?: ArtifactGroupLeafSelection) => void) | undefined
  openGroupAsChild?: ((address: ArtifactGroupAddress, title?: string) => void) | undefined
  /** Whether the row is currently intersecting the viewport (governs playback and viewport-scoped discovery). */
  visible: () => boolean
  /**
   * Whether the row is actively mounted in the chat virtualizer window
   * (viewport or overscan) on an active tab. When provided, inline artifact
   * bodies preload and stay mounted across overscan so crossing the viewport
   * edge causes zero scroll shift. Falls back to `visible()` when omitted.
   */
  mounted?: (() => boolean) | undefined
  /** Current chat row content width in pixels, used to key inline preview height reservations. */
  contentWidthPx?: (() => number | undefined) | undefined
}
