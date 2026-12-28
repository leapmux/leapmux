import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact, workerFile, workerGit } from '~/api/workerRpc'
import { invalidateArtifactHistory } from '~/components/artifacts/artifactHistory'
import { MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import {
  ArtifactKind,
  ArtifactRevisionViewSchema,
  ArtifactSummarySchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { FileInfoSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GitFileRef, ReadGitFileResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import * as readGitBlobModule from '~/lib/readGitBlob'
import { artifactListPage } from '~/test-support/artifactListPage'
import { deferred } from '~/test-support/async'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { previewResp } from '~/test-support/workerRpcMocks'
import { FileViewer } from './FileViewer'

const showWarnToastMock = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerArtifact: {
    listArtifacts: vi.fn(),
    listArtifactRevisions: vi.fn(),
    publishArtifact: vi.fn(),
  },
  workerFile: {
    statFile: vi.fn(),
    readFile: vi.fn(),
  },
  workerGit: {
    readGitFile: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => showWarnToastMock(...args),
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
    setRevealAfterDownload: () => {},
  }),
}))

vi.mock('~/api/platformBridge', () => ({
  desktopHub: () => null,
  isTauriApp: () => false,
  platformBridge: {
    revealInFileManager: () => Promise.resolve(),
    ...platformBridgeFileSaveStubs(),
  },
}))

vi.mock('~/components/fileviewer/MarkdownFileView', () => ({
  MarkdownFileView: (props: { filePath: string }) => <div data-testid="markdown-view">{props.filePath}</div>,
}))

vi.mock('~/components/fileviewer/TextFileView', () => ({
  TextFileView: (props: { filePath: string }) => <div data-testid="text-view">{props.filePath}</div>,
}))

function makeSummary(id: string, title: string, ordinal: bigint, sourcePath: string) {
  return create(ArtifactSummarySchema, {
    latest: {
      revision: {
        ref: { artifactId: id, revisionId: `${id}-r${ordinal}` },
        ordinal,
        kind: ArtifactKind.MARKDOWN,
        title,
        mediaType: 'text/markdown',
      },
      source: {
        reference: { case: 'library', value: true },
      },
    },
    revisionCount: ordinal,
    sourcePath,
  })
}

function makePublishResponse(id: string, revId: string, ordinal: bigint, title: string) {
  return create(ArtifactRevisionViewSchema, {
    revision: {
      ref: { artifactId: id, revisionId: revId },
      ordinal,
      kind: ArtifactKind.MARKDOWN,
      title,
      mediaType: 'text/markdown',
    },
    source: {
      reference: { case: 'library', value: true },
    },
  })
}

describe('FileViewer artifact promotion', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(workerArtifact.listArtifacts).mockResolvedValue(artifactListPage({
      artifacts: [],
      nextCursor: '',
    }))
    vi.mocked(workerArtifact.listArtifactRevisions).mockResolvedValue({ revisions: [] } as never)
    vi.mocked(workerArtifact.publishArtifact).mockResolvedValue(
      makePublishResponse('art-new', 'rev-1', 1n, 'notes.md'),
    )
    vi.mocked(workerFile.readFile).mockResolvedValue(previewResp(new TextEncoder().encode('# Hello\n')))
  })

  it('delegates working-copy saves via sourcePath without sending truncated content bytes', async () => {
    // Working file is larger than FILE_READ_LIMIT_BYTES (1 MiB), so FileViewer only loads the first chunk.
    const truncatedChunk = new TextEncoder().encode('# Partial preview\n')
    const selectedPrefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x61)
    selectedPrefix.set(truncatedChunk)
    vi.mocked(workerFile.readFile).mockResolvedValue(
      previewResp(truncatedChunk, FILE_READ_LIMIT_BYTES + 120_000, selectedPrefix),
    )
    const onOpenArtifact = vi.fn()

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
        onOpenArtifact={onOpenArtifact}
      />
    ))

    const trigger = await screen.findByTestId('file-save-artifact-trigger')
    expect(trigger).toBeEnabled()
    expect(trigger).toHaveAttribute('aria-label', 'Save as Artifact')
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Save as New Artifact' }))

    await waitFor(() => expect(workerArtifact.publishArtifact).toHaveBeenCalledOnce())
    const [, req] = vi.mocked(workerArtifact.publishArtifact).mock.calls[0]!
    expect(req.kind).toBe(ArtifactKind.MARKDOWN)
    expect(req.title).toBe('notes.md')
    expect(req.sourcePath).toBe('/repo/docs/notes.md')
    expect(req.workingDir).toBe('/repo')
    expect(req.source).toBeUndefined()
    expect(req.requestId).toBeTruthy()
    expect(onOpenArtifact).toHaveBeenCalledOnce()
  })

  it('clears a match immediately on a Worker change with the same path', async () => {
    const [worker, move] = createSignal('one')
    vi.mocked(workerArtifact.listArtifacts).mockResolvedValueOnce(artifactListPage({
      artifacts: [
        makeSummary('art-1', 'Architecture Plan', 2n, '/repo/docs/notes.md'),
      ],
    })).mockImplementationOnce(() => new Promise(() => {}))
    render(() => <FileViewer workerId={worker()} filePath="/repo/docs/notes.md" workspaceId="ws1" />)
    fireEvent.click(await screen.findByTestId('file-save-artifact-trigger'))
    const name = /Save as v3/
    expect(await screen.findByRole('menuitem', { name })).toBeVisible()
    move('two')
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(2))
    fireEvent.click(await screen.findByTestId('file-save-artifact-trigger'))
    expect(screen.queryByRole('menuitem', { name })).toBeNull()
  })

  it('offers Save as v(N+1) when an existing family matches sourcePath', async () => {
    vi.mocked(workerArtifact.listArtifacts).mockResolvedValue(artifactListPage({
      artifacts: [
        makeSummary('art-1', 'Architecture Plan', 2n, '/repo/docs/notes.md'),
      ],
      nextCursor: '',
    }))
    vi.mocked(workerArtifact.publishArtifact).mockResolvedValue(
      makePublishResponse('art-1', 'art-1-r3', 3n, 'Architecture Plan'),
    )
    const onOpenArtifact = vi.fn()

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
        onOpenArtifact={onOpenArtifact}
      />
    ))

    const trigger = await screen.findByTestId('file-save-artifact-trigger')
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledWith(
      'w1',
      { sourcePath: '/repo/docs/notes.md', limit: 1 },
      expect.objectContaining({
        signal: expect.any(AbortSignal),
      }),
    ))
    fireEvent.click(trigger)

    const nextItem = await screen.findByRole('menuitem', { name: 'Save as v3 of "Architecture Plan"' })
    fireEvent.click(nextItem)

    await waitFor(() => expect(workerArtifact.publishArtifact).toHaveBeenCalledOnce())
    const [, req] = vi.mocked(workerArtifact.publishArtifact).mock.calls[0]!
    expect(req.base?.ref).toEqual(expect.objectContaining({
      artifactId: 'art-1',
      revisionId: 'art-1-r2',
    }))
    expect(req.sourcePath).toBe('/repo/docs/notes.md')
    expect(req.source).toBeUndefined()
    expect(onOpenArtifact).toHaveBeenCalledOnce()
  })

  it('opens ArtifactRevisionPicker on Add as Version… and publishes with the chosen base', async () => {
    const family = makeSummary('art-9', 'Spec Draft', 1n, '/repo/docs/notes.md')
    vi.mocked(workerArtifact.listArtifacts).mockResolvedValue(artifactListPage({
      artifacts: [family],
      nextCursor: '',
    }))
    vi.mocked(workerArtifact.listArtifactRevisions).mockResolvedValue({
      revisions: [family.latest!],
    } as never)
    vi.mocked(workerArtifact.publishArtifact).mockResolvedValue(
      makePublishResponse('art-9', 'art-9-r2', 2n, 'Spec Draft'),
    )

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
      />
    ))

    const trigger = await screen.findByTestId('file-save-artifact-trigger')
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Add as Version…' }))

    const pickerDropdown = await screen.findByRole('button', { name: 'Choose a base version' })
    fireEvent.click(pickerDropdown)
    const option = await screen.findByRole('menuitemradio', { name: /Spec Draft v1 \(same file\)/u })
    fireEvent.click(option)

    const saveBtn = await screen.findByRole('button', { name: 'Save Version' })
    await waitFor(() => expect(saveBtn).toBeEnabled())
    fireEvent.click(saveBtn)

    await waitFor(() => expect(workerArtifact.publishArtifact).toHaveBeenCalledOnce())
    const [, req] = vi.mocked(workerArtifact.publishArtifact).mock.calls[0]!
    expect(req.base?.ref).toEqual(expect.objectContaining({
      artifactId: 'art-9',
      revisionId: 'art-9-r1',
    }))
    expect(req.source).toBeUndefined()
  })

  it('reads full blob via readSelectedGitBlob in head/staged git-ref mode and sends source bytes', async () => {
    const headBytes = new TextEncoder().encode('# From HEAD full blob')
    vi.mocked(workerGit.readGitFile).mockResolvedValue(create(ReadGitFileResponseSchema, {
      exists: true,
      content: headBytes.subarray(0, 8),
      totalSize: BigInt(headBytes.length),
      blobOid: 'deadbeef',
    }))
    const readBlobSpy = vi.spyOn(readGitBlobModule, 'readSelectedGitBlob').mockResolvedValue(headBytes)

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
        fileViewMode="head"
      />
    ))

    const trigger = await screen.findByTestId('file-save-artifact-trigger')
    await waitFor(() => expect(trigger).toBeEnabled())
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Save as New Artifact' }))

    await waitFor(() => expect(readBlobSpy).toHaveBeenCalledWith(expect.objectContaining({
      maxBytes: MAX_ARTIFACT_SOURCE_BYTES,
      selection: expect.objectContaining({
        workerId: 'w1',
        path: '/repo/docs/notes.md',
        ref: GitFileRef.HEAD,
        oid: 'deadbeef',
      }),
    })))
    await waitFor(() => expect(workerArtifact.publishArtifact).toHaveBeenCalledOnce())
    const [, req] = vi.mocked(workerArtifact.publishArtifact).mock.calls[0]!
    expect(new TextDecoder().decode(req.source)).toBe('# From HEAD full blob')
    expect(req.sourcePath).toBe('/repo/docs/notes.md')
    readBlobSpy.mockRestore()
  })

  it('shows a warning toast when publishArtifact fails', async () => {
    vi.mocked(workerArtifact.publishArtifact).mockRejectedValue(new Error('disk unreadable'))

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
      />
    ))

    const trigger = await screen.findByTestId('file-save-artifact-trigger')
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Save as New Artifact' }))

    await waitFor(() => expect(showWarnToastMock).toHaveBeenCalledWith('Could not save artifact.', expect.any(Error)))
  })

  it('disables Save as Artifact in archived workspaces, diff mode, and files exceeding 10 MiB', async () => {
    const archivedRender = render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        workspaceArchived
      />
    ))
    expect(await archivedRender.findByTestId('file-save-artifact-trigger')).toBeDisabled()
    archivedRender.unmount()

    vi.mocked(workerGit.readGitFile).mockResolvedValue(create(ReadGitFileResponseSchema, {
      exists: true,
      content: new TextEncoder().encode('# head'),
      totalSize: 6n,
      blobOid: 'abc',
    }))
    const diffRender = render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        fileViewMode="unified-diff"
        gitFileStatus={{ path: 'docs/notes.md' } as never}
      />
    ))
    const diffTrigger = await diffRender.findByTestId('file-save-artifact-trigger')
    expect(diffTrigger).toBeDisabled()
    expect(diffTrigger).toHaveAttribute('aria-label', 'Save as Artifact')
    const topBar = diffRender.getByTestId('file-viewer-top-bar')
    expect(topBar).toContainElement(diffRender.getByTestId('diff-mode-toolbar'))
    expect(topBar).toContainElement(diffTrigger)
    diffRender.unmount()

    const chunk = new TextEncoder().encode('# huge\n')
    const selectedPrefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x61)
    selectedPrefix.set(chunk)
    vi.mocked(workerFile.readFile).mockResolvedValue(
      previewResp(chunk, MAX_ARTIFACT_SOURCE_BYTES + 1, selectedPrefix),
    )
    const hugeRender = render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
      />
    ))
    expect(await hugeRender.findByTestId('file-save-artifact-trigger')).toBeDisabled()
    hugeRender.unmount()
  })

  it('infers ArtifactKind.PDF for a binary working file and warns when staged git blob read fails', async () => {
    vi.mocked(workerFile.statFile).mockResolvedValue(create(StatFileResponseSchema, {
      info: create(FileInfoSchema, { size: 4096n, modTime: '2026-01-01T00:00:00Z' }),
    }))
    vi.mocked(workerArtifact.publishArtifact).mockResolvedValue(create(ArtifactRevisionViewSchema, {
      revision: {
        ref: { artifactId: 'pdf-1', revisionId: 'rev-1' },
        ordinal: 1n,
        kind: ArtifactKind.PDF,
        title: 'manual.pdf',
        mediaType: 'application/pdf',
      },
      source: {
        reference: { case: 'library', value: true },
      },
    }))

    const pdfView = render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/manual.pdf"
        rootPath="/repo"
      />
    ))

    const pdfTrigger = await pdfView.findByTestId('file-save-artifact-trigger')
    fireEvent.click(pdfTrigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Save as New Artifact' }))
    await waitFor(() => expect(workerArtifact.publishArtifact).toHaveBeenCalledOnce())
    const [, pdfReq] = vi.mocked(workerArtifact.publishArtifact).mock.calls[0]!
    expect(pdfReq.kind).toBe(ArtifactKind.PDF)
    expect(pdfReq.source).toBeUndefined()
    expect(pdfReq.sourcePath).toBe('/repo/docs/manual.pdf')
    pdfView.unmount()

    vi.mocked(workerGit.readGitFile).mockResolvedValue(create(ReadGitFileResponseSchema, {
      exists: true,
      content: new TextEncoder().encode('# Staged'),
      totalSize: 8n,
      blobOid: 'cafebabe',
    }))
    const readBlobSpy = vi.spyOn(readGitBlobModule, 'readSelectedGitBlob').mockRejectedValue(new Error('git blob moved'))

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
        fileViewMode="staged"
      />
    ))

    const stagedTrigger = await screen.findByTestId('file-save-artifact-trigger')
    await waitFor(() => expect(stagedTrigger).toBeEnabled())
    fireEvent.click(stagedTrigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Save as New Artifact' }))

    await waitFor(() => expect(showWarnToastMock).toHaveBeenCalledWith('Could not save artifact.', expect.any(Error)))
    readBlobSpy.mockRestore()
  })

  it('skips artifact lookup while hidden, preserves base family title in Add as version, and aborts publish on unmount', async () => {
    const hiddenView = render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/notes.md"
        rootPath="/repo"
        visible={false}
      />
    ))
    await Promise.resolve()
    expect(workerArtifact.listArtifacts).not.toHaveBeenCalled()
    hiddenView.unmount()

    vi.mocked(workerArtifact.listArtifacts).mockResolvedValue(artifactListPage({
      artifacts: [
        makeSummary('fam-target', 'Architecture Spec', 2n, '/repo/docs/spec.md'),
      ],
      nextCursor: '',
    }))
    vi.mocked(workerArtifact.listArtifactRevisions).mockResolvedValue({
      revisions: [
        makePublishResponse('fam-target', 'fam-target-r2', 2n, 'Architecture Spec'),
      ],
    } as never)
    let resolvePublish!: (view: ReturnType<typeof makePublishResponse>) => void
    let capturedSignal: AbortSignal | undefined
    vi.mocked(workerArtifact.publishArtifact).mockImplementation((_wId, _req, opts) => {
      capturedSignal = opts?.signal
      return new Promise((resolve) => {
        resolvePublish = resolve
      })
    })
    const onOpenArtifact = vi.fn()

    const activeView = render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath="/repo/docs/second.md"
        rootPath="/repo"
        onOpenArtifact={onOpenArtifact}
      />
    ))

    const trigger = await activeView.findByTestId('file-save-artifact-trigger')
    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Add as Version…' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Choose a base version' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: /Architecture Spec v2/u }))
    const saveRevBtn = screen.getByRole('button', { name: 'Save Version' })
    await waitFor(() => expect(saveRevBtn).toBeEnabled())
    fireEvent.click(saveRevBtn)

    await waitFor(() => expect(workerArtifact.publishArtifact).toHaveBeenCalledOnce())
    const [, req] = vi.mocked(workerArtifact.publishArtifact).mock.calls[0]!
    expect(req.title).toBe('Architecture Spec')
    expect(capturedSignal?.aborted).toBe(false)

    activeView.unmount()
    expect(capturedSignal?.aborted).toBe(true)
    resolvePublish(makePublishResponse('fam-target', 'fam-target-r3', 3n, 'Architecture Spec'))
    await Promise.resolve()
    expect(onOpenArtifact).not.toHaveBeenCalled()
  })

  it('retains matchedFamily across clean hide/show, refreshes on invalidation/mode/online changes, and clears immediately on filePath or account switch', async () => {
    setStorageAccountForTests('fv-user-1')
    const [visible, setVisible] = createSignal(true)
    const [workerOnline, setWorkerOnline] = createSignal(true)
    const [fileViewMode, setFileViewMode] = createSignal<'working' | 'unified-diff'>('working')
    const [filePath, setFilePath] = createSignal('/repo/docs/notes.md')
    vi.mocked(workerArtifact.listArtifacts).mockResolvedValue(artifactListPage({
      artifacts: [
        makeSummary('art-1', 'Design Doc', 2n, '/repo/docs/notes.md'),
      ],
      nextCursor: '',
    }))

    render(() => (
      <FileViewer
        workerId="w1"
        workspaceId="ws1"
        filePath={filePath()}
        rootPath="/repo"
        visible={visible()}
        workerOnline={workerOnline()}
        fileViewMode={fileViewMode()}
      />
    ))

    const openSaveArtifactMenu = async () => {
      const trigger = await screen.findByTestId('file-save-artifact-trigger')
      await waitFor(() => expect(trigger).toBeEnabled())
      if (trigger.getAttribute('aria-expanded') !== 'true')
        fireEvent.click(trigger)
      await screen.findByRole('menuitem', { name: 'Save as New Artifact' })
      return trigger
    }

    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(1))
    const initialTrigger = await openSaveArtifactMenu()
    expect(await screen.findByRole('menuitem', { name: 'Save as v3 of "Design Doc"' })).toBeVisible()
    fireEvent.click(initialTrigger)

    // Clean online hide -> show retains matchedFamily and skips redundant listArtifacts RPC.
    setVisible(false)
    await Promise.resolve()
    setVisible(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(1)
    const revealTrigger = await openSaveArtifactMenu()
    expect(screen.getByRole('menuitem', { name: 'Save as v3 of "Design Doc"' })).toBeVisible()
    fireEvent.click(revealTrigger)

    // Artifact history invalidation while hidden does not RPC while hidden, and refreshes on reveal.
    setVisible(false)
    await Promise.resolve()
    invalidateArtifactHistory('w1')
    await Promise.resolve()
    expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(1)
    setVisible(true)
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(2))

    // Working -> Diff -> Working clears and re-fetches.
    setFileViewMode('unified-diff')
    await Promise.resolve()
    setFileViewMode('working')
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(3))

    // Online -> Offline -> Online skips while offline and re-fetches on recovery.
    setWorkerOnline(false)
    await Promise.resolve()
    expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(3)
    setWorkerOnline(true)
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(4))
    const recoveredTrigger = await openSaveArtifactMenu()
    expect(await screen.findByRole('menuitem', { name: 'Save as v3 of "Design Doc"' })).toBeVisible()
    fireEvent.click(recoveredTrigger)

    // File path change clears the prior match immediately while the replacement lookup is pending.
    const nextFileLookup = deferred<ReturnType<typeof artifactListPage>>()
    vi.mocked(workerArtifact.listArtifacts).mockReturnValueOnce(nextFileLookup.promise)
    setFilePath('/repo/docs/other.md')
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(5))
    expect(workerArtifact.listArtifacts).toHaveBeenLastCalledWith(
      'w1',
      { sourcePath: '/repo/docs/other.md', limit: 1 },
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    )
    const pendingFileTrigger = await openSaveArtifactMenu()
    expect(screen.queryByRole('menuitem', { name: 'Save as v3 of "Design Doc"' })).toBeNull()
    nextFileLookup.resolve(artifactListPage({
      artifacts: [
        makeSummary('art-2', 'Other Doc', 1n, '/repo/docs/other.md'),
      ],
      nextCursor: '',
    }))
    expect(await screen.findByRole('menuitem', { name: 'Save as v2 of "Other Doc"' })).toBeVisible()
    fireEvent.click(pendingFileTrigger)

    // Account switch clears the prior account's match immediately while the replacement lookup is pending.
    const nextAccountLookup = deferred<ReturnType<typeof artifactListPage>>()
    vi.mocked(workerArtifact.listArtifacts).mockReturnValueOnce(nextAccountLookup.promise)
    setStorageAccountForTests('fv-user-2')
    await waitFor(() => expect(workerArtifact.listArtifacts).toHaveBeenCalledTimes(6))
    await openSaveArtifactMenu()
    expect(screen.queryByRole('menuitem', { name: 'Save as v2 of "Other Doc"' })).toBeNull()
    nextAccountLookup.resolve(artifactListPage({
      artifacts: [],
      nextCursor: '',
    }))
    await Promise.resolve()
    expect(screen.queryByRole('menuitem', { name: /Save as v/ })).toBeNull()
  })
})
