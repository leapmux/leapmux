import type { ChatRow } from '~/components/chat/model/row'
import type { ArtifactAddress, DiscoveredArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'

export interface ArtifactInlineContext {
  workerId: string
  workspaceId: string
  messageId: string
  messageSeq: bigint
  lookup: (locator: string) => DiscoveredArtifactRevision | undefined
  failed: () => boolean
  retry: () => void
  observeToolRow?: ((row: ChatRow, retry?: boolean) => void) | undefined
  open?: ((address: ArtifactAddress) => void) | undefined
  visible: () => boolean
}
