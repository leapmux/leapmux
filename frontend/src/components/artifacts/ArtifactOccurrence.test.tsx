import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { FloatingCommentOverlayContext } from '~/components/review/floatingCommentOverlayContext'
import { ArtifactKind, DiscoveredArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { workspaceArtifactDiscovery } from './artifactDiscovery'
import { ArtifactOccurrence } from './ArtifactOccurrence'
import {
  artifactOccurrenceActions,
  artifactOccurrenceBar,
  artifactOccurrenceFooter,
  artifactOccurrenceFrame,
} from './artifacts.css'

afterEach(() => vi.restoreAllMocks())

describe('ArtifactOccurrence', () => {
  it('shows Turn into artifact and Add as Version… in unarchived workspaces and opens the tab after saving on demand', async () => {
    const workspaceId = 'ws-occ-single'
    const open = vi.fn()
    const [saved, setSaved] = createSignal<ReturnType<typeof create<typeof DiscoveredArtifactRevisionSchema>>>()
    const save = vi.fn(async (locator: string) => {
      const result = create(DiscoveredArtifactRevisionSchema, {
        blockLocator: locator,
        result: {
          case: 'view',
          value: {
            revision: {
              ref: { artifactId: 'tbl-1', revisionId: 'rev-1' },
              title: 'Table',
              kind: ArtifactKind.TABLE,
              ordinal: 1n,
            },
            source: {
              reference: { case: 'messageId', value: 'msg-1' },
            },
          },
        },
      })
      setSaved(result)
      return result
    })

    render(() => (
      <ArtifactOccurrence
        candidate={{
          kind: 'table',
          startByte: 0,
          endByte: 20,
          source: '| A |\n| --- |\n| 1 |',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId,
          messageId: 'msg-1',
          messageSeq: 1n,
          lookup: () => saved(),
          canSave: () => true,
          save,
          open,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      >
        <table>
          <tbody>
            <tr><td>1</td></tr>
          </tbody>
        </table>
      </ArtifactOccurrence>
    ))

    expect(screen.getByRole('button', { name: 'Turn into Artifact' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add as Version…' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Turn into Artifact' }))
    await waitFor(() => expect(open).toHaveBeenCalledOnce())
    expect(save).toHaveBeenCalledWith('md:v1:0:0:20')
    expect(screen.getByRole('button', { name: 'Open in Tab' })).toBeVisible()
  })

  it('shows contextual Add as Version… when a saved sibling of the same kind exists', () => {
    const workspaceId = 'ws-occ-sibling'
    const queue = workspaceArtifactDiscovery(workspaceId)
    vi.spyOn(queue, 'candidates').mockReturnValue([
      {
        ref: { artifactId: 'existing-table', revisionId: 'existing-rev' },
        messageId: 'msg-0',
        seq: 1n,
        title: 'Table',
        kind: ArtifactKind.TABLE,
        ordinal: 1n,
      },
    ])

    render(() => (
      <ArtifactOccurrence
        candidate={{
          kind: 'table',
          startByte: 0,
          endByte: 20,
          source: '| A |\n| --- |\n| 2 |',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId,
          messageId: 'msg-2',
          messageSeq: 2n,
          lookup: () => undefined,
          canSave: () => true,
          save: vi.fn(),
          open: vi.fn(),
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      >
        <table>
          <tbody>
            <tr><td>2</td></tr>
          </tbody>
        </table>
      </ArtifactOccurrence>
    ))

    expect(screen.getByRole('button', { name: 'Add as Version…' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Turn into Artifact' })).toBeVisible()
  })

  it('renders artifact actions inside a host header without adding a second footer bar', () => {
    render(() => (
      <ArtifactOccurrence
        candidate={{
          kind: 'mermaid',
          startByte: 0,
          endByte: 24,
          source: 'graph LR\n  A --> B',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'ws-occ-mermaid',
          messageId: 'msg-3',
          messageSeq: 3n,
          lookup: () => undefined,
          canSave: () => true,
          save: vi.fn(),
          open: vi.fn(),
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
        renderHost={actions => (
          <div data-testid="mermaid-host-card">
            <div data-testid="mermaid-host-header">{actions}</div>
          </div>
        )}
      />
    ))

    const header = screen.getByTestId('mermaid-host-header')
    expect(within(header).getByRole('button', { name: 'Turn into Artifact' })).toBeVisible()
    expect(within(header).getByRole('button', { name: 'Add as Version…' })).toBeVisible()
    expect(screen.getAllByRole('button', { name: 'Turn into Artifact' })).toHaveLength(1)
  })

  it('hides save and promotion actions when the workspace is archived', () => {
    render(() => (
      <ArtifactOccurrence
        candidate={{
          kind: 'table',
          startByte: 0,
          endByte: 20,
          source: '| A |\n| --- |\n| 1 |',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'ws-archived',
          workspaceArchived: true,
          messageId: 'msg-archived',
          messageSeq: 4n,
          lookup: () => undefined,
          canSave: () => true,
          save: vi.fn(),
          open: vi.fn(),
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      >
        <table>
          <tbody>
            <tr><td>1</td></tr>
          </tbody>
        </table>
      </ArtifactOccurrence>
    ))

    expect(screen.queryByRole('button', { name: 'Turn into Artifact' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add as Version…' })).toBeNull()
  })

  it('reserves the framed footer slot during premeasurement without rendering interactive buttons', () => {
    const { container } = render(() => (
      <ArtifactOccurrence
        measure
        candidate={{
          kind: 'table',
          startByte: 0,
          endByte: 20,
          source: '| A |\n| --- |\n| 1 |',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'ws-measure',
          messageId: 'msg-measure',
          messageSeq: 5n,
          lookup: () => undefined,
          canSave: () => true,
          save: vi.fn(),
          open: vi.fn(),
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      >
        <table>
          <tbody>
            <tr><td>1</td></tr>
          </tbody>
        </table>
      </ArtifactOccurrence>
    ))

    expect(container.querySelector(`.${artifactOccurrenceFrame}`)).not.toBeNull()
    const placeholderFooter = container.querySelector(`.${artifactOccurrenceFooter}`)
    expect(placeholderFooter).not.toBeNull()
    expect(placeholderFooter?.getAttribute('aria-hidden')).toBe('true')
    expect(placeholderFooter?.querySelector(`.${artifactOccurrenceActions}`)).not.toBeNull()
    expect(placeholderFooter?.textContent).toContain('Turn into Artifact')
    expect(placeholderFooter?.textContent).toContain('Add as Version…')
    expect(screen.queryAllByRole('button')).toHaveLength(0)
  })

  it('renders delimited CSV tables and non-framed occurrence bars non-interactively during premeasurement', () => {
    const ctx = {
      workerId: 'worker-1',
      workspaceId: 'ws-measure-2',
      messageId: 'msg-measure-2',
      messageSeq: 6n,
      lookup: () => undefined,
      canSave: () => true,
      save: vi.fn(),
      open: vi.fn(),
      failed: () => false,
      retry: vi.fn(),
      visible: () => true,
    }
    const { unmount } = render(() => (
      <ArtifactOccurrence
        measure
        candidate={{
          kind: 'csv',
          startByte: 0,
          endByte: 15,
          source: 'ColA,ColB\n1,2\n',
        }}
        context={ctx}
      >
        <pre>ColA,ColB</pre>
      </ArtifactOccurrence>
    ))
    expect(screen.getByRole('table')).toBeInTheDocument()
    expect(screen.queryByText('ColA,ColB')).toBeNull()
    expect(screen.queryAllByRole('button')).toHaveLength(0)
    unmount()

    const { container } = render(() => (
      <ArtifactOccurrence measure locator="chart:v1:0" context={ctx}>
        <div data-testid="chart-body" />
      </ArtifactOccurrence>
    ))
    const bar = container.querySelector(`.${artifactOccurrenceBar}`)
    expect(bar).not.toBeNull()
    expect(bar?.getAttribute('aria-hidden')).toBe('true')
    expect(bar?.querySelector(`.${artifactOccurrenceActions}`)).not.toBeNull()
    expect(screen.queryAllByRole('button')).toHaveLength(0)
  })

  it('mounts FloatingCommentOverlay on a position:relative wrapper when measure is false and skips it when measure is true', () => {
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(10, 12, 80, 16)],
    })
    const discovered = create(DiscoveredArtifactRevisionSchema, {
      blockLocator: 'chart:v1:0',
      result: {
        case: 'view',
        value: {
          revision: {
            ref: { artifactId: 'occ-art-1', revisionId: 'occ-rev-1' },
            title: 'Latency Chart',
            kind: ArtifactKind.CHART,
            ordinal: 1n,
          },
          source: { reference: { case: 'messageId', value: 'msg-occ' } },
        },
      },
    })
    const comment = create(ReviewDraftCommentSchema, {
      id: 'c-occ-1',
      workspaceId: 'ws-occ-overlay',
      body: 'Check peak spike.',
      quotedHunk: 'Peak 420ms',
      anchor: {
        target: {
          case: 'artifact',
          value: {
            artifactId: 'occ-art-1',
            artifactRevisionId: 'occ-rev-1',
            artifactOrdinal: 1n,
            artifactTitle: 'Latency Chart',
            quoteExact: 'Peak 420ms',
          },
        },
      },
    })
    const fakeStore = {
      draftsForArtifact: (workerId: string, artifactId: string, revisionId?: string) => (
        workerId === 'worker-1' && artifactId === 'occ-art-1' && revisionId === 'occ-rev-1'
          ? [{ workerId, comment }]
          : []
      ),
      reportOverlayAnchors: vi.fn(),
      clearOverlayAnchors: vi.fn(),
    } as unknown as DraftCommentsStore
    const ctx = {
      workerId: 'worker-1',
      workspaceId: 'ws-occ-overlay',
      messageId: 'msg-occ',
      messageSeq: 7n,
      lookup: () => discovered,
      canSave: () => false,
      failed: () => false,
      retry: vi.fn(),
      visible: () => true,
    }

    try {
      const live = render(() => (
        <FloatingCommentOverlayContext.Provider value={FloatingCommentOverlay}>
          <DraftCommentsContext.Provider value={fakeStore}>
            <ArtifactOccurrence locator="chart:v1:0" context={ctx}>
              <div data-testid="occ-body">Peak 420ms</div>
            </ArtifactOccurrence>
          </DraftCommentsContext.Provider>
        </FloatingCommentOverlayContext.Provider>
      ))
      const wrapper = live.container.querySelector<HTMLElement>('[data-artifact-id="occ-art-1"]')!
      expect(wrapper).not.toBeNull()
      expect(wrapper).toHaveAttribute('data-artifact-revision', 'occ-rev-1')
      expect(wrapper.style.position).toBe('relative')
      expect(live.getByTestId('floating-comment-pin')).toBeInTheDocument()
      expect(live.getByTestId('floating-comment-rect')).toBeInTheDocument()
      live.unmount()

      const measured = render(() => (
        <FloatingCommentOverlayContext.Provider value={FloatingCommentOverlay}>
          <DraftCommentsContext.Provider value={fakeStore}>
            <ArtifactOccurrence measure locator="chart:v1:0" context={ctx}>
              <div data-testid="occ-body">Peak 420ms</div>
            </ArtifactOccurrence>
          </DraftCommentsContext.Provider>
        </FloatingCommentOverlayContext.Provider>
      ))
      expect(measured.queryByTestId('floating-comment-pin')).toBeNull()
      expect(measured.queryByTestId('floating-comment-rect')).toBeNull()
      measured.unmount()
    }
    finally {
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    }
  })
})
