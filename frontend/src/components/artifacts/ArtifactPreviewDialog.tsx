import type { Component } from 'solid-js'
import type { LocalLinkActivationSource } from '~/components/shell/localLinkActivation'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { createSignal, untrack } from 'solid-js'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { Dialog } from '~/components/common/Dialog'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { previewDialogBody } from './artifactsLibrary.css'
import { ArtifactTabView } from './ArtifactTabView'

export interface ArtifactPreviewDialogProps {
  workerId: string
  workspaceId: string
  address: ArtifactAddress
  initialTitle?: string | undefined
  initialViewMode?: ArtifactViewMode | undefined
  onClose: () => void
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal?: AbortSignal) => boolean | Promise<boolean>) | undefined
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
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

  const homeDir = () => workerInfoStore.getHomeDir(props.workerId)
  const localLinkContext = createMarkdownLocalLinkContext({
    workerId: () => props.workerId,
    baseDir: homeDir,
    workingDir: homeDir,
    homeDir,
    workerOs: workerId => workerInfoStore.getOs(workerId),
    getOnActivate: () => props.onActivateLocalLink,
    canOpenChild: () => false,
  })

  const backToMessage = async (
    workerId: string,
    agentId: string,
    messageSeq: bigint,
    messageId: string,
    signal: AbortSignal,
  ): Promise<boolean> => {
    const reveal = props.onRevealOrigin
    if (signal.aborted || !reveal)
      return false
    const revealed = await reveal(workerId, agentId, messageSeq, messageId, signal)
    if (revealed && !signal.aborted)
      props.onClose()
    return revealed
  }

  return (
    <Dialog
      title={title()}
      huge
      data-testid="artifact-preview-dialog"
      onClose={props.onClose}
    >
      <div class={previewDialogBody}>
        <MarkdownLocalLinkProvider value={localLinkContext}>
          <ArtifactTabView
            workerId={props.workerId}
            workspaceId={props.workspaceId}
            workspaceArchived
            address={address()}
            visible
            viewMode={viewMode()}
            onViewModeChange={setViewMode}
            onRevisionMeta={meta => setTitle(meta.title || 'Artifact preview')}
            onRevision={setAddress}
            backToMessage={props.onRevealOrigin
              ? backToMessage
              : undefined}
          />
        </MarkdownLocalLinkProvider>
      </div>
    </Dialog>
  )
}
