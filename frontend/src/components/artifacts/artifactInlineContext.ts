import type { ArtifactAddress, DiscoveredArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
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
  visible: () => boolean
}
