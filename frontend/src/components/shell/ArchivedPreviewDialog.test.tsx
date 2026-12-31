import type { MessageContextResolver } from '~/components/chat/messageContextResolver'
import type { FileViewer } from '~/components/fileviewer/FileViewer'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactRepresentation,
  GetArtifactResponseSchema,
  ListArtifactRevisionsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { resetReviewBases, setReviewBase } from '~/stores/reviewBases'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { fakeArtifactGroupWorker, fakeArtifactId, fakeGroupId } from '~/test-support/artifactGroupTree'
import { ArchivedPreviewDialog } from './ArchivedPreviewDialog'

const capturedFileViewerProps: Array<Parameters<typeof FileViewer>[0]> = []
const preferences = vi.hoisted(() => ({ diffView: 'unified' }))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    diffView: () => preferences.diffView,
  }),
}))

vi.mock('~/components/fileviewer/FileViewer', () => ({
  FileViewer: (props: Parameters<typeof FileViewer>[0]) => {
    capturedFileViewerProps.push(props)
    return (
      <div data-testid="mock-file-viewer">
        {props.headerNotice}
        {props.filePath}
      </div>
    )
  },
}))

vi.mock('~/components/chat/ChatImageViewer', () => ({
  ChatImageViewer: (props: {
    workerId: string
    agentId: string
    seq: bigint
    imageIndex: number
    title?: string
    messages?: MessageContextResolver | undefined
  }) => (
    <div data-testid="mock-chat-image-viewer" data-has-messages={props.messages ? 'yes' : 'no'}>
      {`${props.workerId}:${props.agentId}:${props.seq}:${props.imageIndex}:${props.title ?? ''}`}
    </div>
  ),
}))

afterEach(() => {
  preferences.diffView = 'unified'
  capturedFileViewerProps.length = 0
  vi.restoreAllMocks()
})

describe('ArchivedPreviewDialog', () => {
  it('compares a file of a branch with the chosen base, and offers no review', () => {
    resetReviewBases()
    const store = createRepoGitStore()
    const checkout = repoKey('w-1', '/repo')
    store.upsert(checkout, { workerId: 'w-1', toplevel: '/repo', repoRoot: '/repo' })
    render(() => (
      <ArchivedPreviewDialog
        repoGitStore={store}
        preview={{
          kind: 'file',
          workerId: 'w-1',
          workspaceId: 'ws-arch',
          filePath: '/repo/src/main.ts',
          workingDir: '/repo',
          openSource: 'branch',
        }}
        onClose={vi.fn()}
      />
    ))
    const viewer = capturedFileViewerProps[0]!
    expect(viewer.fileDiffBase).toBe('merge-base-vs-working')
    expect(viewer.baseRef).toBe('')
    setReviewBase(checkout, 'refs/heads/release/1.4')
    expect(viewer.baseRef).toBe('refs/heads/release/1.4')
    expect(viewer.review).toBeUndefined()
  })

  it('renders read-only FileViewer with live-disk notice and staged diff mode', () => {
    const online = createWorkerOnlineStore()
    render(() => (
      <ArchivedPreviewDialog
        isViewerWorkerOnline={online.isOnline}
        preview={{
          kind: 'file',
          workerId: 'w-1',
          workspaceId: 'ws-arch',
          filePath: '/repo/src/main.ts',
          workingDir: '/repo',
          openSource: 'staged',
        }}
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByTestId('archived-file-preview-dialog')).toBeVisible()
    expect(screen.getByTestId('archived-file-preview-notice')).toHaveTextContent('Live file on disk (read-only) — archived workspace')
    expect(screen.getByTestId('mock-file-viewer')).toHaveTextContent('/repo/src/main.ts')
    const viewer = capturedFileViewerProps[0]!
    expect(viewer.workerOnline).toBe(true)
    online.setOnline('other', false)
    expect(viewer.workerOnline).toBe(true)
    online.setOnline('w-1', false)
    expect(viewer.workerOnline).toBe(false)
    expect(capturedFileViewerProps).toHaveLength(1)
    expect(capturedFileViewerProps[0]).toMatchObject({
      workerId: 'w-1',
      workspaceId: 'ws-arch',
      filePath: '/repo/src/main.ts',
      workspaceArchived: true,
      allowMention: false,
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-staged',
    })
  })

  it('opens a diff in the preferred layout', () => {
    preferences.diffView = 'split'
    render(() => (
      <ArchivedPreviewDialog
        preview={{
          kind: 'file',
          workerId: 'w-1',
          workspaceId: 'ws-arch',
          filePath: '/repo/src/main.ts',
          workingDir: '/repo',
          openSource: 'changed',
        }}
        onClose={vi.fn()}
      />
    ))

    expect(capturedFileViewerProps[0]).toMatchObject({ fileViewMode: 'split-diff', fileDiffBase: 'head-vs-working' })
  })

  it('prefers explicit forceModes over openSource defaults when previewing an archived file', () => {
    render(() => (
      <ArchivedPreviewDialog
        preview={{
          kind: 'file',
          workerId: 'w-1',
          workspaceId: 'ws-arch',
          filePath: '/repo/src/main.ts',
          workingDir: '/repo',
          forceModes: { fileViewMode: 'unified-diff', fileDiffBase: 'merge-base-vs-working' },
          navigationTarget: { lineRange: { startLine: 8, endLine: 12 }, nonce: 1 },
        }}
        onClose={vi.fn()}
      />
    ))

    expect(capturedFileViewerProps[0]).toMatchObject({
      fileViewMode: 'unified-diff',
      fileDiffBase: 'merge-base-vs-working',
      navigationTarget: { lineRange: { startLine: 8, endLine: 12 }, nonce: 1 },
    })
  })

  it('renders ChatImageViewer for transcript images in an archived workspace', () => {
    const resolver = {} as MessageContextResolver
    const messageContext = vi.fn(() => resolver)

    render(() => (
      <ArchivedPreviewDialog
        preview={{
          kind: 'image',
          workerId: 'w-1',
          workspaceId: 'ws-arch',
          agentId: 'ag-1',
          seq: 12n,
          imageIndex: 1,
          title: 'Screenshot',
        }}
        messageContext={messageContext}
        onClose={vi.fn()}
      />
    ))

    expect(screen.getByTestId('archived-image-preview-dialog')).toBeVisible()
    expect(screen.getByTestId('mock-chat-image-viewer')).toHaveTextContent('w-1:ag-1:12:1:Screenshot')
    expect(messageContext).toHaveBeenCalledWith('w-1', 'ag-1')
  })

  it('switches artifact revisions in-place and closes modal before revealing origin message', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'a-1', revisionId: 'r-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const rev2 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'a-1', revisionId: 'r-2' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const getSpy = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_wId, req) => {
      const revId = req.address?.ref?.revisionId ?? 'r-2'
      const chunk = new TextEncoder().encode(`# ${revId}`)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: { artifactId: 'a-1', revisionId: revId },
            title: revId === 'r-1'
              ? 'Plan v1'
              : 'Plan v2',
            kind: ArtifactKind.MARKDOWN,
            ordinal: revId === 'r-1'
              ? 1n
              : 2n,
            sourceSize: BigInt(chunk.length),
          },
          source: {
            reference: { case: 'library', value: true },
          },
          origin: { agentId: 'ag-1', messageId: 'msg-1', messageSeq: 5n },
        },
        representation: ArtifactRepresentation.SOURCE,
        totalSize: BigInt(chunk.length),
        chunk,
      })
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: { artifactId: 'a-1', revisionId: 'r-2' },
            title: 'Plan v2',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 2n,
          },
          source: {
            reference: { case: 'library', value: true },
          },
        },
        {
          revision: {
            ref: { artifactId: 'a-1', revisionId: 'r-1' },
            title: 'Plan v1',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
          },
          source: {
            reference: { case: 'library', value: true },
          },
        },
      ],
    }))

    const onClose = vi.fn()
    const onRevealOrigin = vi.fn()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true)
    render(() => (
      <ArchivedPreviewDialog
        preview={{
          kind: 'artifact',
          workerId: 'w-1',
          workspaceId: 'ws-arch',
          address: rev2,
          title: 'Plan v2',
        }}
        onClose={onClose}
        onRevealOrigin={onRevealOrigin}
      />
    ))

    await screen.findByTestId('artifact-preview-dialog')
    await waitFor(() => expect(getSpy).toHaveBeenCalledWith('w-1', expect.objectContaining({ address: rev2 }), expect.anything()))

    // Switch revision to v1 in-place via ArtifactVersionMenu without closing the modal.
    fireEvent.click(await screen.findByTestId('artifact-version-trigger'))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: /Version 1/u }))
    await waitFor(() => expect(getSpy).toHaveBeenCalledWith('w-1', expect.objectContaining({ address: rev1 }), expect.anything()))
    await screen.findAllByRole('heading', { name: 'Plan v1' })
    expect(onClose).not.toHaveBeenCalled()

    // Failed origin reveal keeps the preview dialog open so the unavailable notice stays visible.
    fireEvent.click(screen.getByRole('button', { name: 'Back to Message' }))
    await waitFor(() => expect(onRevealOrigin).toHaveBeenCalledWith('w-1', 'ag-1', 5n, 'msg-1', expect.any(AbortSignal)))
    expect(onClose).not.toHaveBeenCalled()

    // Successful origin reveal closes the preview dialog.
    fireEvent.click(screen.getByRole('button', { name: 'Back to Message' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
  })

  it('shows the gallery of an artifact group, or the artifact that the user clicked', async () => {
    fakeArtifactGroupWorker({ files: { 'notes.md': { kind: ArtifactKind.MARKDOWN }, 'desktop/cart.png': { kind: ArtifactKind.IMAGE } } })
    const preview = {
      kind: 'artifactGroup' as const,
      workerId: 'w-1',
      workspaceId: 'ws-arch',
      address: artifactGroupAddress(fakeGroupId(''), { case: 'library', value: true }),
      title: 'Verification',
    }
    const view = render(() => <ArchivedPreviewDialog preview={preview} onClose={vi.fn()} />)
    expect(screen.getByTestId('artifact-preview-dialog')).toHaveTextContent('Verification')
    expect(await screen.findByTestId('artifact-group-overview')).toBeInTheDocument()
    view.unmount()

    const initialSelection = { artifactId: fakeArtifactId('desktop/cart.png'), revisionId: 'desktop-cart-png-v1', relativePath: 'desktop/cart.png' }
    render(() => <ArchivedPreviewDialog preview={{ ...preview, initialSelection }} onClose={vi.fn()} />)
    await waitFor(() => expect(document.querySelector('[data-artifact-revision="desktop-cart-png-v1"]')).not.toBeNull())
  })
})
