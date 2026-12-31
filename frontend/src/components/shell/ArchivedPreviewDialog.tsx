import type { Component } from 'solid-js'
import type { LocalLinkActivationSource } from './localLinkActivation'
import type { ArtifactGroupLeafSelection } from '~/components/artifacts/artifactGroupData'
import type { MessageContextResolver } from '~/components/chat/messageContextResolver'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { ArtifactViewMode, FileDiffBase, FileOpenSource, FileTab } from '~/stores/tab.types'
import { createMemo, createSignal, Match, Switch, untrack } from 'solid-js'
import { ArtifactPreviewDialog } from '~/components/artifacts/ArtifactPreviewDialog'
import { ChatImageViewer } from '~/components/chat/ChatImageViewer'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { Dialog } from '~/components/common/Dialog'
import { FileViewer } from '~/components/fileviewer/FileViewer'
import { checkoutKeyOfFolder } from '~/components/workspace/branchKeys'
import { usePreferences } from '~/context/PreferencesContext'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { sameResolvedFilePath } from '~/lib/draftCommentFileAnchor'
import { optionalProp } from '~/lib/optionalProp'
import { basename, parentDirectory } from '~/lib/paths'
import { reviewBaseOf } from '~/stores/reviewBases'
import { fileInCheckout } from '~/stores/reviewMarks.store'
import { initialFileModes } from '~/stores/tabPresentation'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './ArchivedPreviewDialog.css'

export type ArchivedPreviewState
  = | {
    kind: 'file'
    workerId: string
    workspaceId: string
    filePath: string
    workingDir: string
    openSource?: FileOpenSource | undefined
    forceModes?: {
      fileViewMode: NonNullable<FileTab['fileViewMode']>
      fileDiffBase?: FileDiffBase | undefined
    } | undefined
    navigationTarget?: FileNavigationTarget | undefined
  }
  | {
    kind: 'image'
    workerId: string
    workspaceId: string
    agentId: string
    seq: bigint
    imageIndex: number
    title: string
  }
  | {
    kind: 'artifact'
    workerId: string
    workspaceId: string
    address: ArtifactAddress
    mode?: ArtifactViewMode | undefined
    title?: string | undefined
  }
  | {
    kind: 'artifactGroup'
    workerId: string
    workspaceId: string
    address: ArtifactGroupAddress
    title?: string | undefined
    initialSelection?: ArtifactGroupLeafSelection | undefined
  }

export interface ArchivedPreviewDialogProps {
  preview: ArchivedPreviewState
  onClose: () => void
  isViewerWorkerOnline?: ((id: string) => boolean) | undefined
  repoGitStore?: ReturnType<typeof createRepoGitStore> | undefined
  messageContext?: ((workerId: string, agentId: string) => MessageContextResolver | undefined) | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal?: AbortSignal) => boolean | Promise<boolean>) | undefined
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
  draftCommentJump?: {
    workerId: string
    resolvedFilePath?: string | undefined
    comment: ReviewDraftComment
    nonce: number
  } | undefined
  onDraftCommentJumpConsumed?: ((nonce: number) => void) | undefined
}

const ArchivedFilePreviewDialog: Component<{
  preview: Extract<ArchivedPreviewState, { kind: 'file' }>
  onClose: () => void
  isViewerWorkerOnline?: ((id: string) => boolean) | undefined
  repoGitStore?: ReturnType<typeof createRepoGitStore> | undefined
  onActivateLocalLink?: ((rawHref: string, source: LocalLinkActivationSource) => void) | undefined
  draftCommentJump?: ArchivedPreviewDialogProps['draftCommentJump']
  onDraftCommentJumpConsumed?: ((nonce: number) => void) | undefined
}> = (props) => {
  const preferences = usePreferences()
  const initial = untrack(() => props.preview.forceModes ?? initialFileModes(props.preview.openSource, preferences.diffView()))
  const [fileViewMode, setFileViewMode] = createSignal<NonNullable<FileTab['fileViewMode']>>(initial.fileViewMode)
  const [fileDiffBase, setFileDiffBase] = createSignal<FileDiffBase | undefined>(initial.fileDiffBase)
  const [displayMode, setDisplayMode] = createSignal<FileTab['displayMode']>()
  const [navTarget, setNavTarget] = createSignal<FileNavigationTarget | undefined>(untrack(() => props.preview.navigationTarget))

  const title = () => basename(props.preview.filePath) || props.preview.filePath
  const homeDir = () => workerInfoStore.getHomeDir(props.preview.workerId)
  const checkout = createMemo(() => {
    const { workerId, filePath } = props.preview
    return props.repoGitStore && checkoutKeyOfFolder({ workerId, workingDir: parentDirectory(filePath) }, props.repoGitStore)
  })
  const gitEntry = createMemo(() => {
    const key = checkout()
    const file = key && fileInCheckout(key, props.preview.filePath)
    const git = key && props.repoGitStore?.get(key)
    return file && git?.filesSeen
      ? git.files.find(({ path }) => path === file) ?? null
      : undefined
  })
  const baseRef = createMemo(() => {
    const key = checkout()
    return key && reviewBaseOf(key)
  })
  const hasStagedAndUnstaged = createMemo(() => {
    const entry = gitEntry()
    if (!entry)
      return false
    return entry.stagedStatus !== GitFileStatusCode.UNSPECIFIED
      && entry.unstagedStatus !== GitFileStatusCode.UNSPECIFIED
  })
  const localLinkContext = createMarkdownLocalLinkContext({
    workerId: () => props.preview.workerId,
    baseDir: () => parentDirectory(props.preview.filePath) || props.preview.workingDir,
    workingDir: () => props.preview.workingDir,
    homeDir,
    workerOs: workerId => workerInfoStore.getOs(workerId),
    getOnActivate: () => props.onActivateLocalLink,
    canOpenChild: () => false,
  })

  return (
    <Dialog
      title={title()}
      viewer
      huge
      data-testid="archived-file-preview-dialog"
      onClose={props.onClose}
    >
      <div class={styles.previewBody}>
        <div class={styles.previewPane}>
          <MarkdownLocalLinkProvider value={localLinkContext}>
            <FileViewer
              headerNotice={(
                <div class={styles.previewNotice} data-testid="archived-file-preview-notice">
                  Live file on disk (read-only) — archived workspace
                </div>
              )}
              workerOnline={props.isViewerWorkerOnline?.(props.preview.workerId)}
              workerId={props.preview.workerId}
              filePath={props.preview.filePath}
              visible
              rootPath={props.preview.workingDir || parentDirectory(props.preview.filePath)}
              homeDir={homeDir()}
              workspaceId={props.preview.workspaceId}
              workspaceArchived
              allowMention={false}
              {...optionalProp('displayMode', displayMode())}
              onDisplayModeChange={setDisplayMode}
              fileViewMode={fileViewMode()}
              onFileViewModeChange={setFileViewMode}
              {...optionalProp('fileDiffBase', fileDiffBase())}
              onFileDiffBaseChange={setFileDiffBase}
              {...optionalProp('gitFileStatus', gitEntry())}
              baseRef={baseRef()}
              hasStagedAndUnstaged={hasStagedAndUnstaged()}
              navigationTarget={navTarget()}
              onNavigationConsumed={(nonce) => {
                if (navTarget()?.nonce === nonce)
                  setNavTarget(undefined)
              }}
              draftCommentJump={(() => {
                const jump = props.draftCommentJump
                if (!jump || jump.workerId !== props.preview.workerId)
                  return undefined
                if (jump.resolvedFilePath && !sameResolvedFilePath(jump.resolvedFilePath, props.preview.filePath))
                  return undefined
                const target = jump.comment.anchor?.target
                if (target?.case !== 'fileDiff' && target?.case !== 'fileLines' && target?.case !== 'fileQuote')
                  return undefined
                return { comment: jump.comment, nonce: jump.nonce }
              })()}
              onDraftCommentJumpConsumed={props.onDraftCommentJumpConsumed}
            />
          </MarkdownLocalLinkProvider>
        </div>
      </div>
    </Dialog>
  )
}

/**
 * Client-local read-only preview modal for unopened files, chat images,
 * artifacts, and artifact groups in an archived workspace. Zero CRDT mutations or tab registrations.
 */
export const ArchivedPreviewDialog: Component<ArchivedPreviewDialogProps> = (props) => {
  return (
    <Switch>
      <Match
        when={props.preview.kind === 'artifact'
          ? props.preview
          : undefined}
        keyed
      >
        {item => (
          <ArtifactPreviewDialog
            workerId={item.workerId}
            workspaceId={item.workspaceId}
            target={{ kind: 'artifact', address: item.address, viewMode: item.mode }}
            initialTitle={item.title}
            onClose={props.onClose}
            onRevealOrigin={props.onRevealOrigin}
            onActivateLocalLink={props.onActivateLocalLink}
            focusedDraftCommentId={(() => {
              const jump = props.draftCommentJump
              const anchor = jump?.comment.anchor?.target
              if (!jump || jump.workerId !== item.workerId || anchor?.case !== 'artifact')
                return undefined
              if (anchor.value.artifactId !== item.address.ref?.artifactId || anchor.value.artifactRevisionId !== item.address.ref?.revisionId)
                return undefined
              return jump.comment.id
            })()}
            onFocusedDraftCommentHandled={() => {
              const jump = props.draftCommentJump
              if (jump)
                props.onDraftCommentJumpConsumed?.(jump.nonce)
            }}
          />
        )}
      </Match>
      <Match
        when={props.preview.kind === 'artifactGroup'
          ? props.preview
          : undefined}
        keyed
      >
        {item => (
          <ArtifactPreviewDialog
            workerId={item.workerId}
            workspaceId={item.workspaceId}
            target={{ kind: 'group', address: item.address, initialSelection: item.initialSelection }}
            initialTitle={item.title}
            onClose={props.onClose}
            onRevealOrigin={props.onRevealOrigin}
            onActivateLocalLink={props.onActivateLocalLink}
          />
        )}
      </Match>
      <Match
        when={props.preview.kind === 'image'
          ? props.preview
          : undefined}
        keyed
      >
        {item => (
          <Dialog
            viewer
            title={item.title || 'Image'}
            huge
            data-testid="archived-image-preview-dialog"
            onClose={props.onClose}
          >
            <div class={styles.previewBody}>
              <div class={styles.previewPane}>
                <ChatImageViewer
                  workerId={item.workerId}
                  agentId={item.agentId}
                  seq={item.seq}
                  imageIndex={item.imageIndex}
                  title={item.title}
                  messages={props.messageContext?.(item.workerId, item.agentId)}
                />
              </div>
            </div>
          </Dialog>
        )}
      </Match>
      <Match
        when={props.preview.kind === 'file'
          ? props.preview
          : undefined}
        keyed
      >
        {item => (
          <ArchivedFilePreviewDialog
            isViewerWorkerOnline={props.isViewerWorkerOnline}
            preview={item}
            onClose={props.onClose}
            repoGitStore={props.repoGitStore}
            onActivateLocalLink={props.onActivateLocalLink}
            draftCommentJump={props.draftCommentJump}
            onDraftCommentJumpConsumed={props.onDraftCommentJumpConsumed}
          />
        )}
      </Match>
    </Switch>
  )
}
