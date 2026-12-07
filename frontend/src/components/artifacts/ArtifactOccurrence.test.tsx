import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ArtifactKind, DiscoveredArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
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
  it('shows Turn into artifact and Add as version… in unarchived workspaces and opens the tab after saving on demand', async () => {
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

    expect(screen.getByRole('button', { name: 'Turn into artifact' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add as version…' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Turn into artifact' }))
    await waitFor(() => expect(open).toHaveBeenCalledOnce())
    expect(save).toHaveBeenCalledWith('md:v1:0:0:20')
    expect(screen.getByRole('button', { name: 'Open in tab' })).toBeVisible()
  })

  it('shows contextual Add as version… when a saved sibling of the same kind exists', () => {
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

    expect(screen.getByRole('button', { name: 'Add as version…' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Turn into artifact' })).toBeVisible()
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
    expect(within(header).getByRole('button', { name: 'Turn into artifact' })).toBeVisible()
    expect(within(header).getByRole('button', { name: 'Add as version…' })).toBeVisible()
    expect(screen.getAllByRole('button', { name: 'Turn into artifact' })).toHaveLength(1)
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

    expect(screen.queryByRole('button', { name: 'Turn into artifact' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add as version…' })).toBeNull()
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
    expect(placeholderFooter?.textContent).toContain('Turn into artifact')
    expect(placeholderFooter?.textContent).toContain('Add as version…')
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
})
