import type { Component } from 'solid-js'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { createSignal, untrack } from 'solid-js'
import { Dialog } from '~/components/common/Dialog'
import { previewDialogBody } from './artifactsLibrary.css'
import { ArtifactTabView } from './ArtifactTabView'

export interface ArtifactPreviewDialogProps {
  workerId: string
  workspaceId: string
  address: ArtifactAddress
  initialTitle?: string | undefined
  initialViewMode?: ArtifactViewMode | undefined
  onClose: () => void
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void) | undefined
}

/**
 * Client-local read-only preview modal for unopened artifacts in an archived
 * workspace. Hosts `ArtifactTabView` with `workspaceArchived={true}` and a
 * local `address` signal so revision switching works in-place with zero CRDT
 * writes.
 */
export const ArtifactPreviewDialog: Component<ArtifactPreviewDialogProps> = (props) => {
  const [address, setAddress] = createSignal(untrack(() => props.address))
  const [title, setTitle] = createSignal(untrack(() => props.initialTitle || 'Artifact preview'))
  const [viewMode, setViewMode] = createSignal<ArtifactViewMode | undefined>(untrack(() => props.initialViewMode))

  const backToMessage = async (
    workerId: string,
    agentId: string,
    messageSeq: bigint,
    messageId: string,
    signal: AbortSignal,
  ): Promise<boolean> => {
    if (signal.aborted || !props.onRevealOrigin)
      return false
    props.onClose()
    props.onRevealOrigin(workerId, agentId, messageSeq, messageId)
    return true
  }

  return (
    <Dialog
      title={title()}
      huge
      data-testid="artifact-preview-dialog"
      onClose={props.onClose}
    >
      <div class={previewDialogBody}>
        <ArtifactTabView
          workerId={props.workerId}
          workspaceId={props.workspaceId}
          workspaceArchived
          address={address()}
          visible
          viewMode={viewMode()}
          onViewModeChange={setViewMode}
          onTitle={next => setTitle(next || 'Artifact preview')}
          onRevision={setAddress}
          backToMessage={backToMessage}
        />
      </div>
    </Dialog>
  )
}
