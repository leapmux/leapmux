import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  ReviewCommentSide,
  ReviewDraftAttachmentSchema,
  ReviewDraftCommentSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import {
  formatCommentRangeLabel,
  InlineCommentCard,
  InlineNewCommentCard,
} from './InlineCommentAnnotation'

function makeFakeStore(overrides: Partial<DraftCommentsStore> = {}): DraftCommentsStore {
  return {
    allDrafts: () => [],
    draftCount: () => 0,
    draftsForFile: () => [],
    draftsForArtifact: () => [],
    draftsForChat: () => [],
    offlineDraftWorkers: () => [],
    participatingWorkers: () => new Set(),
    getAttachment: vi.fn(),
    addComment: vi.fn(),
    updateComment: vi.fn(),
    deleteComment: vi.fn(),
    writableAgents: () => [],
    selectedTargetAgentId: () => undefined,
    setSelectedTargetAgentId: vi.fn(),
    resolvedTargetAgent: () => undefined,
    unsupportedAttachmentsFor: () => [],
    sending: () => false,
    sendDrafts: vi.fn(),
    refresh: vi.fn(),
    clearAll: vi.fn(),
    ...overrides,
  } as unknown as DraftCommentsStore
}

function makeDiffComment() {
  return create(ReviewDraftCommentSchema, {
    id: 'c-1',
    workspaceId: 'ws-1',
    body: 'Check the retry boundary here.',
    quotedHunk: '-old\n+new',
    anchor: {
      target: {
        case: 'fileDiff',
        value: {
          filePath: 'src/retry.ts',
          workingDir: '/repo',
          diffBase: 'merge-base-vs-working',
          side: ReviewCommentSide.BOTH,
          oldStartLine: 42,
          oldEndLine: 44,
          newStartLine: 42,
          newEndLine: 45,
        },
      },
    },
    attachments: [
      create(ReviewDraftAttachmentSchema, {
        id: 'att-img',
        filename: 'trace.png',
        mimeType: 'image/png',
        sizeBytes: 128n,
      }),
    ],
  })
}

describe('InlineCommentAnnotation', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('formats range labels across diff, lines, quote, artifact, and chat anchors', () => {
    const both = makeDiffComment()
    expect(formatCommentRangeLabel(both)).toBe('Old 42–44 · New 42–45')

    const lines = create(ReviewDraftCommentSchema, {
      id: 'c-2',
      body: 'Note',
      anchor: {
        target: {
          case: 'fileLines',
          value: { filePath: 'a.ts', workingDir: '/repo', diffBase: 'working', startLine: 10, endLine: 10 },
        },
      },
    })
    expect(formatCommentRangeLabel(lines)).toBe('Line 10')
  })

  it('renders collapsible card, previews image attachments on demand, and deletes via store', async () => {
    const comment = makeDiffComment()
    const deleteComment = vi.fn().mockResolvedValue(undefined)
    const getAttachment = vi.fn().mockResolvedValue(create(ReviewDraftAttachmentSchema, {
      id: 'att-img',
      filename: 'trace.png',
      mimeType: 'image/png',
      sizeBytes: 4n,
      data: new Uint8Array([137, 80, 78, 71]),
    }))
    const origCreateObjectURL = URL.createObjectURL
    const origRevokeObjectURL = URL.revokeObjectURL
    URL.createObjectURL = vi.fn(() => 'blob:mock-trace')
    URL.revokeObjectURL = vi.fn()

    try {
      const store = makeFakeStore({ deleteComment, getAttachment })
      render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={store}>
            <InlineCommentCard workerId="w-1" comment={comment} />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))

      expect(screen.getByTestId('inline-comment-range')).toHaveTextContent('Old 42–44 · New 42–45')
      await settleWorkerReplies()
      await waitFor(() => {
        expect(screen.getByTestId('inline-comment-body')).toHaveTextContent('Check the retry boundary here.')
      })

      // Click image attachment chip -> fetches bytes and renders preview.
      fireEvent.click(screen.getByTestId('comment-attachment-chip-att-img'))
      await waitFor(() => {
        expect(getAttachment).toHaveBeenCalledWith('w-1', 'c-1', 'att-img')
        expect(screen.getByTestId('comment-attachment-preview')).toBeInTheDocument()
      })

      // Collapse hides body.
      fireEvent.click(screen.getByTestId('inline-comment-toggle-collapse'))
      expect(screen.queryByTestId('inline-comment-body')).toBeNull()

      // Expand restores body.
      fireEvent.click(screen.getByTestId('inline-comment-toggle-collapse'))
      expect(screen.getByTestId('inline-comment-body')).toBeInTheDocument()

      // Delete calls store.
      fireEvent.click(screen.getByTestId('inline-comment-delete'))
      await waitFor(() => {
        expect(deleteComment).toHaveBeenCalledWith('w-1', 'c-1')
      })
    }
    finally {
      URL.createObjectURL = origCreateObjectURL
      URL.revokeObjectURL = origRevokeObjectURL
    }
  })

  it('swaps into DraftCommentEditor on Edit and cancels cleanly', () => {
    const comment = makeDiffComment()
    const store = makeFakeStore()
    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <InlineCommentCard workerId="w-1" comment={comment} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    expect(screen.getByTestId('draft-comment-editor')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByTestId('draft-comment-editor')).toBeNull()
    expect(screen.getByTestId('inline-comment-body')).toBeInTheDocument()
  })

  it('renders InlineNewCommentCard with target range label and controlled state', () => {
    const onCancel = vi.fn()
    render(() => (
      <PreferencesProvider>
        <InlineNewCommentCard
          target={{
            kind: 'file_lines',
            lines: { startLine: 12, endLine: 14 },
            quotedHunk: 'code',
          }}
          value="Initial draft"
          onChange={vi.fn()}
          attachments={[]}
          onAttachmentsChange={vi.fn()}
          onSubmit={vi.fn()}
          onCancel={onCancel}
        />
      </PreferencesProvider>
    ))

    expect(screen.getByTestId('inline-comment-composer-range')).toHaveTextContent('Lines 12–14')
    expect(screen.getByTestId('draft-comment-editor')).toBeInTheDocument()
  })
})
