import type { Component } from 'solid-js'
import type { ArtifactGroupLeafSelection } from './artifactGroupData'
import type { LocalLinkActivationSource } from '~/components/shell/localLinkActivation'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { createSignal, untrack } from 'solid-js'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { Dialog } from '~/components/common/Dialog'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { ArtifactGroupTabView } from './ArtifactGroupTabView'
import { previewDialogBody } from './artifactsLibrary.css'
import { ArtifactTabView } from './ArtifactTabView'

/** What the dialog shows: one artifact, or a group with an optional first artifact. */
export type ArtifactPreviewTarget
  = | { kind: 'artifact', address: ArtifactAddress, viewMode?: ArtifactViewMode | undefined }
    | { kind: 'group', address: ArtifactGroupAddress, initialSelection?: ArtifactGroupLeafSelection | undefined }

export interface ArtifactPreviewDialogProps {
  workerId: string
  workspaceId: string
  target: ArtifactPreviewTarget
  initialTitle?: string | undefined
  onClose: () => void
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal?: AbortSignal) => boolean | Promise<boolean>) | undefined
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
  focusedDraftCommentId?: string | undefined
  onFocusedDraftCommentHandled?: (() => void) | undefined
}

/**
 * Client-local read-only preview modal for unopened artifacts and artifact groups
 * in an archived workspace. Hosts `ArtifactTabView` or `ArtifactGroupTabView` with
 * `workspaceArchived={true}`. The dialog keeps the shown version in local state, so
 * revision switching works in-place with zero CRDT writes.
 */
export const ArtifactPreviewDialog: Component<ArtifactPreviewDialogProps> = (props) => {
  const target = untrack(() => props.target)
  const fallbackTitle = target.kind === 'group'
    ? 'Artifact group preview'
    : 'Artifact preview'
  const [title, setTitle] = createSignal(untrack(() => props.initialTitle || fallbackTitle))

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

  const revealMessage = () => props.onRevealOrigin
    ? backToMessage
    : undefined

  const ArtifactPreview = (preview: { target: Extract<ArtifactPreviewTarget, { kind: 'artifact' }> }) => {
    const [address, setAddress] = createSignal(untrack(() => preview.target.address))
    const [viewMode, setViewMode] = createSignal(untrack(() => preview.target.viewMode))
    return (
      <ArtifactTabView
        workerId={props.workerId}
        workspaceId={props.workspaceId}
        workspaceArchived
        address={address()}
        visible
        viewMode={viewMode()}
        onViewModeChange={setViewMode}
        onRevisionMeta={meta => setTitle(meta.title || fallbackTitle)}
        onRevision={setAddress}
        backToMessage={revealMessage()}
        focusedDraftCommentId={props.focusedDraftCommentId}
        onFocusedDraftCommentHandled={props.onFocusedDraftCommentHandled}
      />
    )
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
          {target.kind === 'group'
            ? (
                <ArtifactGroupTabView
                  workerId={props.workerId}
                  workspaceId={props.workspaceId}
                  workspaceArchived
                  address={target.address}
                  initialSelection={target.initialSelection}
                  visible
                  onGroupMeta={meta => setTitle(meta.title || fallbackTitle)}
                  backToMessage={revealMessage()}
                />
              )
            : <ArtifactPreview target={target} />}
        </MarkdownLocalLinkProvider>
      </div>
    </Dialog>
  )
}
