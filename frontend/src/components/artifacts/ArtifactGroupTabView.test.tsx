import type { ArtifactGroupLeafSelection } from './artifactGroupData'
import type { ArtifactGroupTabViewProps } from './ArtifactGroupTabView'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ArtifactGroupHistoryHandle } from '~/stores/navigationHistory.types'
import type { ArtifactGroupLeafTarget } from '~/stores/tabMetadata.store'
import type { FakeGroupFiles } from '~/test-support/artifactGroupTree'
import { create, toJsonString } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { stubElementBox } from '~/components/chat/markdownToc/markdownToc.test-support'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { ArtifactChartShape, ArtifactChartSnapshotSchema, ArtifactKind, ArtifactRepresentation, GetArtifactGroupTreeResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import * as mobileLayout from '~/hooks/useIsMobileLayout'
import * as artifactHtmlWorker from '~/lib/artifactHtmlWorkerClient'
import { KEY_ARTIFACT_GROUP_TREE_WIDTH, localStorageGet, localStorageRemove, localStorageSet } from '~/lib/browserStorage'
import * as clipboard from '~/lib/clipboard'
import * as fileDownload from '~/lib/fileDownload'
import { MARKDOWN_ANCHOR_TARGET_ATTRIBUTE } from '~/lib/linkFragments'
import { getContext, setContext } from '~/lib/shortcuts/context'
import * as systemInfo from '~/lib/systemInfo'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { fakeArtifactGroupWorker, fakeArtifactId, fakeGroupId } from '~/test-support/artifactGroupTree'
import { deferred } from '~/test-support/async'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { installControllableIntersectionObserver, removeControllableIntersectionObserver, revealObservedElements } from '~/test-support/intersectionObserverStub'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { clearArtifactBodyCache } from './artifactData'
import { artifactGroupAddress } from './artifactGroupData'
import * as artifactGroupData from './artifactGroupData'
import { ArtifactGroupTabView } from './ArtifactGroupTabView'
import { invalidateArtifactHistory } from './artifactHistory'
import { parseArtifactGroupLinkHash } from './artifactLinks'
import { artifactDocumentContent } from './artifacts.css'

const TAB_ID = 'group-tab'

const FILES: FakeGroupFiles = {
  'summary.md': { kind: ArtifactKind.MARKDOWN, ordinal: 2, text: '# Audit result\n\nAll captures **passed**.\n\n- Desktop is fast\n' },
  'timings.csv': { kind: ArtifactKind.CSV, text: 'viewport,p95_ms\n1440x900,142\n390x844,189\n' },
  'desktop/cart.png': { kind: ArtifactKind.IMAGE, ordinal: 2 },
  'desktop/payment.png': { kind: ArtifactKind.IMAGE },
  'mobile/cart.png': { kind: ArtifactKind.IMAGE },
}

let workerCount = 0
let workerId = ''

function groupAddress(path = '') {
  return artifactGroupAddress(fakeGroupId(path), { case: 'tabId', value: TAB_ID })
}

function renderTab(overrides: Partial<ArtifactGroupTabViewProps> = {}) {
  const handlers = {
    onOpenGroupInTab: vi.fn(),
    onOpenStandaloneTab: vi.fn(),
    onGroupMeta: vi.fn(),
    onRevisionMeta: vi.fn(),
  }
  const [visible, setVisible] = createSignal(true)
  const [leafTarget, setLeafTarget] = createSignal<ArtifactGroupLeafTarget | null>(overrides.leafTarget ?? null)
  let leafNonce = overrides.leafTarget?.nonce ?? 0
  const requestLeaf = (selection: ArtifactGroupLeafSelection) => {
    setLeafTarget({ selection, nonce: ++leafNonce })
  }
  const view = render(() => (
    <ArtifactGroupTabView
      tabId={TAB_ID}
      workerId={workerId}
      workspaceId="workspace-1"
      address={groupAddress()}
      visible={visible()}
      {...handlers}
      {...overrides}
      leafTarget={leafTarget()}
      onLeafTargetConsumed={(nonce) => {
        if (leafTarget()?.nonce === nonce)
          setLeafTarget(null)
        overrides.onLeafTargetConsumed?.(nonce)
      }}
    />
  ))
  return { ...view, ...handlers, setVisible, leafTarget, requestLeaf }
}

const overview = () => screen.findByTestId('artifact-group-overview')
const treeItem = (name: string) => screen.getByRole('treeitem', { name })
const leafCards = () => [...document.querySelectorAll<HTMLElement>('[data-artifact-group-leaf]')]
const leafCardIds = () => leafCards().map(card => card.dataset.artifactGroupLeaf)
const leafCard = (path: string) => document.querySelector<HTMLElement>(`[data-artifact-group-leaf="${fakeArtifactId(path)}"]`)!
const folderCard = (path: string) => document.querySelector<HTMLElement>(`[data-artifact-group-folder="${fakeGroupId(path)}"]`)!
const currentName = () => document.querySelector('[aria-current="page"]')?.textContent
const viewer = () => document.querySelector<HTMLElement>('[data-artifact-revision]')
const rootTab = () => screen.getByTestId('artifact-group-tab')

beforeEach(() => {
  workerId = `worker-${++workerCount}`
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:image'), revokeObjectURL: vi.fn() }))
  vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('https://hub.example')
})

afterEach(() => {
  cleanup()
  clearArtifactBodyCache()
  localStorageRemove(KEY_ARTIFACT_GROUP_TREE_WIDTH)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('ArtifactGroupTabView', () => {
  describe('the overview', () => {
    it('opens on the gallery of this folder, with its subgroups and its own artifacts', async () => {
      fakeArtifactGroupWorker({ files: FILES, summary: 'Post-fix audit' })
      const { onGroupMeta } = renderTab()
      await overview()
      expect(screen.getByRole('radio', { name: 'Gallery' })).toHaveAttribute('aria-checked', 'true')
      expect(screen.getByRole('radio', { name: 'This Folder' })).toHaveAttribute('aria-checked', 'true')
      expect(screen.getByText('Post-fix audit · 5.0 KiB')).toBeInTheDocument()
      expect(folderCard('desktop')).toHaveTextContent('2 items')
      expect(folderCard('mobile')).toHaveTextContent('1 item')
      expect(leafCardIds()).toEqual(['summary-md', 'timings-csv'])
      expect(leafCard('summary.md')).toHaveTextContent('v2')
      expect(viewer()).toBeNull()
      expect(onGroupMeta).toHaveBeenCalledWith({ title: 'Checkout Flow Verification', originAgentId: '' })
    })

    it('shows the matching artifacts of all subgroups for one kind, and restores the folder after that', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      const images = screen.getByRole('button', { name: '3 Images' })
      fireEvent.click(images)
      expect(images).toHaveAttribute('aria-pressed', 'true')
      expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png', 'mobile-cart-png'])
      expect(leafCard('desktop/cart.png')).toHaveTextContent('desktop/')
      expect(screen.getByRole('radio', { name: 'All Items' })).toHaveAttribute('aria-checked', 'true')
      expect(screen.getByText(/^Showing 3 Images across all subgroups/u)).toBeInTheDocument()

      fireEvent.click(screen.getByRole('button', { name: 'All (5)' }))
      expect(leafCardIds()).toEqual(['summary-md', 'timings-csv'])
      expect(folderCard('desktop')).toBeInTheDocument()
    })

    it('flattens every subgroup for All Items, and This Folder ends a kind filter', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(screen.getByRole('radio', { name: 'All Items' }))
      expect(leafCardIds()).toEqual(['summary-md', 'timings-csv', 'desktop-cart-png', 'desktop-payment-png', 'mobile-cart-png'])
      expect(document.querySelector('[data-artifact-group-folder]')).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: '1 CSV' }))
      expect(leafCardIds()).toEqual(['timings-csv'])
      fireEvent.click(screen.getByRole('radio', { name: 'This Folder' }))
      expect(screen.getByRole('button', { name: 'All (5)' })).toHaveAttribute('aria-pressed', 'true')
      expect(folderCard('mobile')).toBeInTheDocument()
    })

    it('shows rows without a preview in the List layout', async () => {
      const { getArtifact } = fakeArtifactGroupWorker({ files: { 'notes.md': { kind: ArtifactKind.MARKDOWN }, 'sub/a.csv': { kind: ArtifactKind.CSV } } })
      installControllableIntersectionObserver()
      try {
        renderTab()
        await overview()
        fireEvent.click(screen.getByRole('radio', { name: 'List' }))
        expect(leafCard('notes.md').closest('li')).toHaveTextContent('notes.mdv1Markdown · 1.0 KiB')
        expect(folderCard('sub')).toHaveTextContent('1 item')
        revealObservedElements()
        await Promise.resolve()
        expect(getArtifact).not.toHaveBeenCalled()
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })

    it('offers no scope for a group without subgroups, and says when a group is empty', async () => {
      const { worker } = fakeArtifactGroupWorker({ files: { 'a.md': { kind: ArtifactKind.MARKDOWN } } })
      renderTab()
      await overview()
      expect(screen.queryByRole('radio', { name: 'All Items' })).not.toBeInTheDocument()
      worker.files = {}
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      expect(await screen.findByText('This group has no artifacts.')).toBeInTheDocument()
      expect(screen.queryByRole('group', { name: 'Filter by kind' })).not.toBeInTheDocument()
    })

    it('draws a mosaic of the images of a subgroup without another request for the tree', async () => {
      const { getTree, getArtifact } = fakeArtifactGroupWorker({
        files: {
          'four/1.png': { kind: ArtifactKind.IMAGE },
          'four/2.png': { kind: ArtifactKind.IMAGE },
          'four/deep/3.svg': { kind: ArtifactKind.SVG },
          'four/deep/4.png': { kind: ArtifactKind.IMAGE },
          'one/1.png': { kind: ArtifactKind.IMAGE },
          'svgonly/1.svg': { kind: ArtifactKind.SVG },
          'svgonly/2.svg': { kind: ArtifactKind.SVG },
          'text/a.md': { kind: ArtifactKind.MARKDOWN },
        },
      })
      installControllableIntersectionObserver()
      try {
        renderTab()
        await overview()
        revealObservedElements()
        await waitFor(() => expect(folderCard('four').querySelectorAll('img')).toHaveLength(4))
        await waitFor(() => expect(folderCard('one').querySelectorAll('img')).toHaveLength(1))
        expect(folderCard('one')).toHaveTextContent('1 Image')
        await waitFor(() => expect(folderCard('svgonly').querySelectorAll('img')).toHaveLength(2))
        expect(folderCard('svgonly')).toHaveTextContent('2 SVGs')
        expect(folderCard('text').querySelector('img')).toBeNull()
        expect(getTree).toHaveBeenCalledTimes(1)
        expect(getArtifact.mock.calls.every(([, request]) => request.representation === ArtifactRepresentation.THUMBNAIL)).toBe(true)
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })
  })

  describe('the previews of the cards', () => {
    const chart = toJsonString(ArtifactChartSnapshotSchema, create(ArtifactChartSnapshotSchema, {
      shape: ArtifactChartShape.BAR,
      labels: ['a', 'b'],
      series: [{ id: 'latency', label: 'Latency', data: { case: 'values', value: { values: [3, 5] } } }],
    }))

    it('shows the start of each file near the viewport and mounts no document viewer', async () => {
      const createHtmlWorker = vi.spyOn(artifactHtmlWorker, 'createArtifactHtmlWorkerClient')
      const PageWorker = vi.fn()
      vi.stubGlobal('Worker', PageWorker)
      const { getArtifact } = fakeArtifactGroupWorker({
        files: {
          'a.md': { kind: ArtifactKind.MARKDOWN, text: '# Heading one\n\nSome **bold** words.\n' },
          'b.csv': { kind: ArtifactKind.CSV, text: 'viewport,p95\nwide,142\nnarrow,189\n' },
          'c.mmd': { kind: ArtifactKind.MERMAID, text: 'graph TD\n  A --> B\n' },
          'd.json': { kind: ArtifactKind.CHART, text: chart, size: 200 },
          'e.html': { kind: ArtifactKind.HTML, text: '<p>Page</p>' },
          'f.pdf': { kind: ArtifactKind.PDF },
          'g.bin': { kind: ArtifactKind.BINARY, size: 4096 },
          'h.png': { kind: ArtifactKind.IMAGE },
          'i.svg': { kind: ArtifactKind.SVG },
          'j.json': { kind: ArtifactKind.CHART, text: chart, size: 65 * 1024 },
          'k.table.md': { kind: ArtifactKind.TABLE, text: '| Name | Count |\n| --- | --- |\n| cart | 7 |\n' },
        },
      })
      installControllableIntersectionObserver()
      try {
        renderTab()
        await overview()
        expect(getArtifact).not.toHaveBeenCalled()
        revealObservedElements()
        await waitFor(() => expect(leafCard('a.md')).toHaveTextContent('Heading oneSome bold words.'))
        await waitFor(() => expect(leafCard('b.csv')).toHaveTextContent('viewportp95wide142narrow189'))
        await waitFor(() => expect(leafCard('c.mmd')).toHaveTextContent('Diagramgraph TD'))
        await waitFor(() => expect(leafCard('d.json').querySelector('svg[viewBox="0 0 100 40"] rect')).not.toBeNull())
        expect(leafCard('d.json')).toHaveTextContent('Latency')
        await waitFor(() => expect(leafCard('h.png').querySelector('img')).not.toBeNull())
        await waitFor(() => expect(leafCard('i.svg').querySelector('img')).not.toBeNull())
        await waitFor(() => expect(leafCard('k.table.md')).toHaveTextContent('NameCountcart7'))
        expect(leafCard('g.bin')).toHaveTextContent('Binary · 4.0 KiB')
        const read = getArtifact.mock.calls.map(([, request]) => request.address?.ref?.artifactId)
        for (const id of ['e-html', 'f-pdf', 'g-bin', 'j-json'])
          expect(read).not.toContain(id)
        expect(createHtmlWorker).not.toHaveBeenCalled()
        expect(PageWorker).not.toHaveBeenCalled()
        expect(document.querySelector('iframe')).toBeNull()
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })

    it('previews a large CSV from a size-capped source slice without its truncated row', async () => {
      const largeCsv = `metric,value\nalpha,10\nbeta,${'z'.repeat(4200)}\n`
      expect(new TextEncoder().encode(largeCsv).length).toBeGreaterThan(4096)
      const { getArtifact } = fakeArtifactGroupWorker({
        files: {
          'metrics.csv': { kind: ArtifactKind.CSV, text: largeCsv, size: largeCsv.length },
        },
      })
      installControllableIntersectionObserver()
      try {
        renderTab()
        await overview()
        revealObservedElements()
        await waitFor(() => expect(leafCard('metrics.csv')).toHaveTextContent('metricvaluealpha10'))
        expect(leafCard('metrics.csv')).not.toHaveTextContent('beta')
        expect(getArtifact).toHaveBeenCalledExactlyOnceWith(workerId, expect.objectContaining({
          representation: ArtifactRepresentation.SOURCE,
          offset: 0n,
          limit: 4096,
        }), expect.anything())
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })

    it('keeps the metadata of a file that it cannot read', async () => {
      const { getArtifact } = fakeArtifactGroupWorker({ files: { 'a.md': { kind: ArtifactKind.MARKDOWN, title: 'Notes' } } })
      getArtifact.mockRejectedValue(new Error('offline'))
      installControllableIntersectionObserver()
      try {
        renderTab()
        await overview()
        revealObservedElements()
        await waitFor(() => expect(getArtifact).toHaveBeenCalled())
        expect(leafCard('a.md')).toHaveTextContent('Notes')
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })

    it('reads a preview once, also after a live change of another file', async () => {
      const { worker, getArtifact } = fakeArtifactGroupWorker({ files: { 'a.md': { kind: ArtifactKind.MARKDOWN, text: '# One' }, 'b.bin': { kind: ArtifactKind.BINARY } } })
      installControllableIntersectionObserver()
      try {
        renderTab()
        await overview()
        revealObservedElements()
        await waitFor(() => expect(leafCard('a.md')).toHaveTextContent('One'))
        const card = leafCard('a.md')
        worker.files = { ...worker.files, 'b.bin': { kind: ArtifactKind.BINARY, ordinal: 2 } }
        invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
        await waitFor(() => expect(leafCard('b.bin')).toHaveTextContent('v2'))
        expect(leafCard('a.md')).toBe(card)
        expect(getArtifact).toHaveBeenCalledTimes(1)
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })
  })

  describe('subgroups', () => {
    it('shows a subgroup in place, and opens a tab only on request', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const { onOpenGroupInTab } = renderTab()
      await overview()
      fireEvent.click(folderCard('desktop'))
      expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png'])
      expect(currentName()).toBe('desktop')
      expect(treeItem('desktop')).toHaveAttribute('aria-selected', 'true')
      expect(onOpenGroupInTab).not.toHaveBeenCalled()

      const headerOpen = within(rootTab()).getAllByRole('button', { name: 'Open Group in Tab' }).find(element => element.closest('header'))!
      expect(headerOpen).toHaveTextContent('')
      fireEvent.click(headerOpen)
      expect(onOpenGroupInTab).toHaveBeenCalledWith(groupAddress('desktop'), 'desktop')
      fireEvent.click(screen.getByRole('button', { name: 'Gallery' }))
      expect(folderCard('desktop')).toBeInTheDocument()
      expect(treeItem('Overview')).toHaveAttribute('aria-selected', 'true')
    })

    it('opens a subgroup in a tab from its card and from the tree without selecting it', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const { onOpenGroupInTab } = renderTab()
      await overview()
      const card = folderCard('mobile').parentElement!
      fireEvent.click(within(card).getByRole('button', { name: 'Open Group in Tab' }))
      expect(onOpenGroupInTab).toHaveBeenLastCalledWith(groupAddress('mobile'), 'mobile')
      fireEvent.click(within(treeItem('desktop')).getByRole('button', { name: 'Open Group in Tab' }))
      expect(onOpenGroupInTab).toHaveBeenLastCalledWith(groupAddress('desktop'), 'desktop')
      expect(treeItem('Overview')).toHaveAttribute('aria-selected', 'true')
    })

    it('expands a subgroup in the tree with its chevron and keeps the selection', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      expect(treeItem('desktop')).toHaveAttribute('aria-expanded', 'false')
      fireEvent.click(treeItem('desktop').querySelector('[data-tree-toggle]')!)
      expect(treeItem('desktop')).toHaveAttribute('aria-expanded', 'true')
      expect(within(treeItem('desktop')).getByRole('treeitem', { name: 'cart.png' })).toHaveAttribute('aria-level', '3')
      expect(treeItem('Overview')).toHaveAttribute('aria-selected', 'true')
    })

    it('ends a kind filter when the user goes to another subgroup', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(screen.getByRole('button', { name: '1 CSV' }))
      fireEvent.click(treeItem('desktop').firstElementChild!)
      expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png'])
    })
  })

  describe('an artifact in the tab', () => {
    it('steps through the filtered gallery and returns to it with the filter', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(screen.getByRole('button', { name: '3 Images' }))
      fireEvent.click(leafCard('desktop/payment.png'))
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-payment-png-v1'))
      expect(currentName()).toBe('payment.png')
      expect(screen.getByText('2 / 3')).toBeInTheDocument()
      expect(screen.queryByTestId('artifact-group-overview')).not.toBeInTheDocument()
      // One header: the group shows none of its own above the header of the viewer.
      expect(rootTab().querySelectorAll('header')).toHaveLength(1)

      fireEvent.click(screen.getByRole('button', { name: 'Next Item' }))
      expect(viewer()?.dataset.artifactRevision).toBe('mobile-cart-png-v1')
      expect(screen.getByRole('button', { name: 'Next Item' })).toBeDisabled()
      expect(within(treeItem('mobile')).getByRole('treeitem', { name: 'cart.png' })).toHaveAttribute('aria-selected', 'true')
      fireEvent.click(screen.getByRole('button', { name: 'Previous Item' }))
      fireEvent.click(screen.getByRole('button', { name: 'Previous Item' }))
      expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v2')
      expect(screen.getByRole('button', { name: 'Previous Item' })).toBeDisabled()

      fireEvent.click(screen.getByRole('button', { name: 'Gallery' }))
      expect(leafCardIds()).toHaveLength(3)
      expect(screen.getByRole('button', { name: '3 Images' })).toHaveAttribute('aria-pressed', 'true')
      expect(leafCard('desktop/cart.png')).toHaveFocus()
    })

    it('steps through the whole tree after a click in the tree', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(treeItem('timings.csv').firstElementChild!)
      expect(await screen.findByText('2 / 5')).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Next Item' }))
      expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v2')
      expect(treeItem('desktop')).toHaveAttribute('aria-expanded', 'true')
      fireEvent.click(within(screen.getByRole('navigation', { name: 'Path in the group' })).getByRole('button', { name: 'desktop' }))
      expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png'])
    })

    it('steps with the keyboard, but not from a field, a menu or the tree', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(screen.getByRole('button', { name: '3 Images' }))
      fireEvent.click(leafCard('desktop/cart.png'))
      const pane = document.activeElement!
      expect(rootTab()).toContainElement(pane as HTMLElement)
      expect(pane).not.toBe(document.body)
      const shown = () => viewer()?.dataset.artifactRevision

      fireEvent.keyDown(pane, { key: ']' })
      expect(shown()).toBe('desktop-payment-png-v1')
      // Alt+ArrowLeft/Right are yielded to global history in ArtifactGroupTabView (allowAltArrows = false).
      expect(fireEvent.keyDown(pane, { key: 'ArrowRight', altKey: true })).toBe(true)
      expect(shown()).toBe('desktop-payment-png-v1')
      fireEvent.keyDown(pane, { key: ']' })
      expect(shown()).toBe('mobile-cart-png-v1')
      expect(fireEvent.keyDown(pane, { key: 'ArrowLeft', altKey: true })).toBe(true)
      expect(shown()).toBe('mobile-cart-png-v1')
      fireEvent.keyDown(pane, { key: '[' })
      fireEvent.keyDown(pane, { key: '[' })
      expect(shown()).toBe('desktop-cart-png-v2')

      for (const event of [{ key: 'ArrowRight' }, { key: ']', ctrlKey: true }, { key: ']', metaKey: true }, { key: 'ArrowRight', altKey: true, shiftKey: true }])
        fireEvent.keyDown(pane, event)
      const field = document.createElement('input')
      pane.append(field)
      fireEvent.keyDown(field, { key: ']' })
      fireEvent.keyDown(treeItem('Overview'), { key: ']' })
      const menu = document.createElement('div')
      menu.setAttribute('role', 'menu')
      pane.append(menu)
      fireEvent.keyDown(menu, { key: 'ArrowRight', altKey: true })
      expect(shown()).toBe('desktop-cart-png-v2')
      field.remove()
      menu.remove()

      fireEvent.keyDown(pane, { key: 'Escape' })
      expect(leafCardIds()).toHaveLength(3)
      expect(leafCard('desktop/cart.png')).toHaveFocus()
    })

    it('opens the artifact in a tab of its own through the source of the group tab', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const { onOpenStandaloneTab } = renderTab()
      await overview()
      fireEvent.click(leafCard('summary.md'))
      const button = await screen.findByRole('button', { name: 'Open in Tab' })
      await waitFor(() => expect(screen.getByText('Audit result')).toBeInTheDocument())
      fireEvent.click(button)
      expect(onOpenStandaloneTab).toHaveBeenCalledWith(expect.objectContaining({
        ref: expect.objectContaining({ artifactId: 'summary-md', revisionId: 'summary-md-v2' }),
        source: expect.objectContaining({ reference: { case: 'groupTabId', value: TAB_ID } }),
      }), 'summary.md')
    })

    it('keeps the version that the user selected when a newer version arrives', async () => {
      const { worker } = fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(leafCard('summary.md'))
      await screen.findByText('Audit result')
      worker.files = { ...worker.files, 'summary.md': { ...worker.files['summary.md']!, ordinal: 3 } }
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId(''), artifactIds: ['summary-md'] })
      await waitFor(() => expect(treeItem('summary.md')).toHaveTextContent('v3'))
      expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v2')
      fireEvent.click(screen.getByRole('button', { name: 'Gallery' }))
      fireEvent.click(leafCard('summary.md'))
      expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v3')
    })

    it.each([
      ['the directory of the version', '/repo-wt', '/repo-wt'],
      ['the directory of the tab for a version without one', '', '/fallback'],
    ])('resolves a relative link against %s', async (_, workingDir, expected) => {
      fakeArtifactGroupWorker({ files: { 'notes.md': { kind: ArtifactKind.MARKDOWN, text: 'See [the source](src/app.ts).', workingDir } } })
      const onActivate = vi.fn()
      render(() => {
        const links = createMarkdownLocalLinkContext({
          workerId: () => workerId,
          baseDir: () => '/fallback',
          workingDir: () => '/fallback',
          homeDir: () => '/home/alice',
          workerOs: () => 'linux',
          getOnActivate: () => onActivate,
        })
        return (
          <MarkdownLocalLinkProvider value={links}>
            <ArtifactGroupTabView tabId={TAB_ID} workerId={workerId} workspaceId="workspace-1" address={groupAddress()} visible />
          </MarkdownLocalLinkProvider>
        )
      })
      await overview()
      fireEvent.click(leafCard('notes.md'))
      await waitFor(() => {
        onActivate.mockClear()
        fireEvent.click(screen.getByText('the source'))
        expect(onActivate).toHaveBeenCalledWith('src/app.ts', expect.objectContaining({ workingDir: expected, baseDir: expected }))
      })
    })
  })

  describe('a requested artifact', () => {
    const selection = { artifactId: 'desktop-cart-png', revisionId: 'desktop-cart-png-v1', relativePath: 'desktop/cart.png' }

    it('shows the exact version of the request first, and consumes the request', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const { leafTarget } = renderTab({ leafTarget: { selection, nonce: 1 } })
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v1'))
      expect(leafTarget()).toBeNull()
      expect(treeItem('desktop')).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getByText('3 / 5')).toBeInTheDocument()
    })

    it('follows a later request in a tab that is open, also for the same artifact', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const { requestLeaf } = renderTab()
      await overview()
      requestLeaf(selection)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v1'))
      fireEvent.click(screen.getByRole('button', { name: 'Gallery' }))
      requestLeaf(selection)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v1'))
    })

    it('waits while the tab is hidden', async () => {
      const { getTree } = fakeArtifactGroupWorker({ files: FILES })
      const { setVisible, leafTarget, requestLeaf } = renderTab()
      await overview()
      setVisible(false)
      requestLeaf(selection)
      await Promise.resolve()
      expect(leafTarget()).not.toBeNull()
      setVisible(true)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v1'))
      expect(getTree).toHaveBeenCalledTimes(2)
    })

    it('loads the subgroups on the path when the Worker shortened the tree', async () => {
      const { getTree } = fakeArtifactGroupWorker({
        files: { 'a/b/c/deep.png': { kind: ArtifactKind.IMAGE }, 'z/other.png': { kind: ArtifactKind.IMAGE } },
        wholeTreeDepth: 1,
      })
      renderTab({ leafTarget: { selection: { artifactId: 'a-b-c-deep-png', revisionId: 'a-b-c-deep-png-v1', relativePath: 'a/b/c/deep.png' }, nonce: 1 } })
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('a-b-c-deep-png-v1'))
      const read = getTree.mock.calls.map(([, request]) => request.address?.ref?.groupId)
      expect(read).toEqual([fakeGroupId(''), fakeGroupId('a'), fakeGroupId('a/b'), fakeGroupId('a/b/c')])
      expect(getTree.mock.calls.slice(1).every(([, request]) => request.maxDepth === 1)).toBe(true)
    })

    it('shows the overview with a message when the artifact is gone', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const { leafTarget } = renderTab({ leafTarget: { selection: { artifactId: 'gone', revisionId: 'gone-v1', relativePath: 'desktop/gone.png' }, nonce: 1 } })
      await overview()
      expect(screen.getByText('The artifact is no longer in this group.')).toBeInTheDocument()
      expect(leafTarget()).toBeNull()
    })
  })

  describe('a live change', () => {
    it('updates the badges and the cards of a tab for a nested subgroup', async () => {
      const { worker } = fakeArtifactGroupWorker({ files: FILES })
      renderTab({ address: groupAddress('desktop') })
      await overview()
      expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png'])
      worker.files = { ...worker.files, 'desktop/payment.png': { kind: ArtifactKind.IMAGE, ordinal: 4 }, 'desktop/new.png': { kind: ArtifactKind.IMAGE } }
      // The Worker reports the root group, also for a change below a subgroup.
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      await waitFor(() => expect(leafCard('desktop/payment.png')).toHaveTextContent('v4'))
      expect(leafCardIds()).toContain('desktop-new-png')
    })

    it.each([
      ['artifact', () => fireEvent.click(leafCard('desktop/cart.png'))],
      ['subgroup', () => {}],
    ])('returns to the overview when it removes the selected %s', async (_, open) => {
      const { worker } = fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(folderCard('desktop'))
      open()
      worker.files = Object.fromEntries(Object.entries(worker.files).filter(([path]) => !path.startsWith('desktop/')))
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      expect(await screen.findByText('The item that you viewed is no longer in this group.')).toBeInTheDocument()
      expect(treeItem('Overview')).toHaveAttribute('aria-selected', 'true')
      expect(folderCard('mobile')).toBeInTheDocument()
    })

    it('keeps the selection in a shortened tree, because it loads the path again', async () => {
      const { worker, getTree } = fakeArtifactGroupWorker({
        files: { 'a/b/deep.png': { kind: ArtifactKind.IMAGE }, 'z/other.png': { kind: ArtifactKind.IMAGE } },
        wholeTreeDepth: 1,
      })
      renderTab()
      await overview()
      fireEvent.click(folderCard('a'))
      await waitFor(() => expect(folderCard('a/b')).not.toBeNull())
      fireEvent.click(folderCard('a/b'))
      await waitFor(() => expect(leafCard('a/b/deep.png')).not.toBeNull())
      fireEvent.click(leafCard('a/b/deep.png'))
      getTree.mockClear()
      worker.files = { ...worker.files, 'a/b/deep.png': { kind: ArtifactKind.IMAGE, ordinal: 2 } }
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      await waitFor(() => expect(treeItem('deep.png')).toHaveTextContent('v2'))
      expect(viewer()?.dataset.artifactRevision).toBe('a-b-deep-png-v1')
      expect(getTree.mock.calls.map(([, request]) => request.address?.ref?.groupId)).toEqual([fakeGroupId(''), fakeGroupId('a'), fakeGroupId('a/b')])
    })

    it('keeps the tree and the selection when the refresh fails', async () => {
      const { getTree } = fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(folderCard('desktop'))
      getTree.mockRejectedValueOnce(new Error('offline'))
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      await waitFor(() => expect(getTree).toHaveBeenCalledTimes(2))
      await Promise.resolve()
      expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png'])
    })
  })

  describe('a group that does not load', () => {
    it('offers a retry after a temporary failure', async () => {
      const { getTree } = fakeArtifactGroupWorker({ files: FILES })
      getTree.mockRejectedValueOnce(new Error('offline'))
      renderTab()
      expect(await screen.findByText('Could not load this artifact group.')).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
      expect(await overview()).toBeInTheDocument()
    })

    it('says that a removed group is not available', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab({ address: artifactGroupAddress('missing', { case: 'library', value: true }) })
      expect(await screen.findByText('This artifact group is not available anymore.')).toBeInTheDocument()
    })

    it('loads the subgroups of a shortened tree for All Items, and offers a retry for the ones that fail', async () => {
      const { getTree } = fakeArtifactGroupWorker({
        files: { 'a/1.png': { kind: ArtifactKind.IMAGE }, 'b/2.png': { kind: ArtifactKind.IMAGE } },
        wholeTreeDepth: 1,
      })
      renderTab()
      await overview()
      expect(getTree).toHaveBeenCalledTimes(1)
      const answer = getTree.getMockImplementation()!
      let offline = true
      getTree.mockImplementation((worker, request, ...rest) => offline && request.address?.ref?.groupId === fakeGroupId('b')
        ? Promise.reject(new Error('offline'))
        : answer(worker, request, ...rest))
      fireEvent.click(screen.getByRole('radio', { name: 'All Items' }))
      expect(await screen.findByText(/^Could not load all items\./u)).toBeInTheDocument()
      expect(leafCardIds()).toEqual(['a-1-png'])
      offline = false
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
      await waitFor(() => expect(leafCardIds()).toEqual(['a-1-png', 'b-2-png']))
      expect(screen.queryByText(/^Could not load all items\./u)).not.toBeInTheDocument()
    })

    it('says when the group is too large for one reply', async () => {
      const { getTree } = fakeArtifactGroupWorker({ files: FILES })
      const answer = getTree.getMockImplementation()!
      getTree.mockImplementation(async (...call) => {
        const reply = await answer(...call)
        return { ...reply, truncated: true, directChildrenTruncated: true, nodes: reply.nodes.slice(1) }
      })
      renderTab()
      await overview()
      expect(screen.getByText('This group is too large to show every item here.')).toBeInTheDocument()
    })
  })

  describe('the actions of the header', () => {
    it('goes back to the message of the group, and says when the message is gone', async () => {
      fakeArtifactGroupWorker({ files: FILES, origin: { agentId: 'agent-1', messageId: 'agent-1:7', messageSeq: 7n } })
      const backToMessage = vi.fn().mockResolvedValueOnce(true).mockResolvedValueOnce(false)
      renderTab({ backToMessage })
      await overview()
      const button = screen.getByRole('button', { name: 'Back to Message' })
      expect(button).toHaveTextContent('Message')
      fireEvent.click(button)
      await waitFor(() => expect(backToMessage).toHaveBeenCalledWith(workerId, 'agent-1', 7n, 'agent-1:7', expect.any(AbortSignal)))
      expect(screen.queryByText(/^The source message is unavailable/u)).not.toBeInTheDocument()
      fireEvent.click(button)
      expect(await screen.findByText('The source message is unavailable. The group is still here.')).toBeInTheDocument()
    })

    it('copies a link to the group that the overview shows', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
      renderTab()
      await overview()
      expect(screen.queryByRole('button', { name: 'Back to Message' })).not.toBeInTheDocument()
      fireEvent.click(folderCard('desktop'))
      const copyButton = screen.getByRole('button', { name: 'Copy Group Link' })
      expect(copyButton).toHaveTextContent('')
      fireEvent.click(copyButton)
      await waitFor(() => expect(copy).toHaveBeenCalled())
      expect(parseArtifactGroupLinkHash(new URL(copy.mock.calls[0]![0]).hash)).toEqual({
        workspaceId: 'workspace-1',
        workerId,
        groupId: fakeGroupId('desktop'),
        sourceKind: 'tab',
        sourceId: TAB_ID,
      })
    })

    it('downloads the archive once at a time, and reports a failure', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
      const failure = deferred<void>()
      const download = vi.spyOn(artifactGroupData, 'downloadArtifactGroupArchive').mockReturnValue(failure.promise)
      renderTab()
      await overview()
      const button = screen.getByRole('button', { name: 'Download Archive' })
      expect(button).toHaveTextContent('')
      fireEvent.click(button)
      expect(button).toBeDisabled()
      expect(download).toHaveBeenCalledExactlyOnceWith(workerId, groupAddress(), expect.any(AbortSignal))
      failure.reject(new Error('offline'))
      expect(await screen.findByText('The archive download failed. Try again.')).toBeInTheDocument()
      expect(button).toBeEnabled()
    })
  })

  describe('the tree', () => {
    it('moves with the arrow keys, Home and End, and selects with Enter and Space', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      const press = (key: string) => fireEvent.keyDown(document.activeElement!, { key })
      treeItem('Overview').focus()
      press('ArrowDown')
      expect(treeItem('summary.md')).toHaveFocus()
      press('End')
      expect(treeItem('mobile')).toHaveFocus()
      press('ArrowDown')
      expect(treeItem('mobile')).toHaveFocus()
      press('ArrowUp')
      expect(treeItem('desktop')).toHaveFocus()
      press('ArrowRight')
      expect(treeItem('desktop')).toHaveAttribute('aria-expanded', 'true')
      press('ArrowRight')
      expect(treeItem('cart.png')).toHaveFocus()
      press('Enter')
      expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v2')
      expect(treeItem('cart.png')).toHaveFocus()
      press('ArrowLeft')
      expect(treeItem('desktop')).toHaveFocus()
      press('ArrowLeft')
      expect(treeItem('desktop')).toHaveAttribute('aria-expanded', 'false')
      press(' ')
      expect(currentName()).toBe('desktop')
      press('Home')
      expect(treeItem('Overview')).toHaveFocus()
      press('ArrowUp')
      expect(treeItem('Overview')).toHaveFocus()
    })

    it('has one tab stop, and keeps the focus on a live change', async () => {
      const { worker } = fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      const stops = () => screen.getAllByRole('treeitem').filter(item => item.tabIndex === 0)
      expect(stops()).toEqual([treeItem('Overview')])
      treeItem('Overview').focus()
      fireEvent.keyDown(treeItem('Overview'), { key: 'ArrowDown' })
      expect(stops()).toEqual([treeItem('summary.md')])
      worker.files = { ...worker.files, 'summary.md': { kind: ArtifactKind.MARKDOWN, ordinal: 5 } }
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      await waitFor(() => expect(treeItem('summary.md')).toHaveTextContent('v5'))
      expect(treeItem('summary.md')).toHaveFocus()
    })

    it('hides and shows its pane', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(screen.getByRole('button', { name: 'Hide Contents' }))
      expect(screen.queryByRole('tree')).not.toBeInTheDocument()
      fireEvent.click(leafCard('summary.md'))
      fireEvent.click(await screen.findByRole('button', { name: 'Show Contents' }))
      expect(treeItem('summary.md')).toHaveAttribute('aria-selected', 'true')
    })

    it('starts at the saved width, and saves a new width within the limits', async () => {
      localStorageSet(KEY_ARTIFACT_GROUP_TREE_WIDTH, 300)
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      const separator = screen.getByRole('separator')
      expect(separator).toHaveAttribute('aria-valuenow', '300')
      fireEvent.keyDown(separator, { key: 'ArrowRight' })
      expect(localStorageGet(KEY_ARTIFACT_GROUP_TREE_WIDTH)).toBe(316)
      fireEvent.keyDown(separator, { key: 'End' })
      fireEvent.keyDown(separator, { key: 'ArrowRight' })
      expect(separator).toHaveAttribute('aria-valuenow', '480')
      fireEvent.keyDown(separator, { key: 'Home' })
      expect(localStorageGet(KEY_ARTIFACT_GROUP_TREE_WIDTH)).toBe(180)
      fireEvent.pointerDown(separator, { clientX: 100 })
      fireEvent.pointerMove(document, { clientX: 150 })
      fireEvent.pointerUp(document, { clientX: 150 })
      expect(localStorageGet(KEY_ARTIFACT_GROUP_TREE_WIDTH)).toBe(230)
    })

    it.each(['wide', Number.NaN, -1])('ignores the saved width %s', async (saved) => {
      localStorageSet(KEY_ARTIFACT_GROUP_TREE_WIDTH, saved)
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      expect(Number(screen.getByRole('separator').getAttribute('aria-valuenow'))).toBeGreaterThanOrEqual(180)
    })
  })

  // The app builds a tab again when the window changes between the wide and the narrow
  // layout, and when the tab moves to another tile.
  describe('after the app builds the tab again', () => {
    it('shows the same artifact, and returns to the same filtered gallery', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const first = renderTab()
      await overview()
      fireEvent.click(screen.getByRole('button', { name: '3 Images' }))
      fireEvent.click(leafCard('desktop/payment.png'))
      expect(viewer()?.dataset.artifactRevision).toBe('desktop-payment-png-v1')
      fireEvent.click(screen.getByRole('button', { name: 'Hide Contents' }))
      first.unmount()

      renderTab()
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-payment-png-v1'))
      expect(screen.getByText('2 / 3')).toBeInTheDocument()
      expect(screen.queryByRole('tree')).not.toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Gallery' }))
      expect(screen.getByRole('button', { name: '3 Images' })).toHaveAttribute('aria-pressed', 'true')
    })

    it('keeps the unsaved comment of each artifact apart', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const store = fakeDraftCommentsStore()
      const mount = () => render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={store}>
            <ArtifactGroupTabView tabId={TAB_ID} workerId={workerId} workspaceId="workspace-1" address={groupAddress()} visible />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))
      const commentOn = (path: string) => store.unsavedComments.acquire<SelectionCommentTarget>({ kind: 'new', tabId: TAB_ID, subject: fakeArtifactId(path) })
      const first = mount()
      await overview()
      fireEvent.click(leafCard('summary.md'))
      await screen.findByText('Audit result')
      commentOn('summary.md').open({
        anchor: create(ReviewCommentAnchorSchema, { target: { case: 'artifact', value: { artifactId: fakeArtifactId('summary.md'), artifactOrdinal: 2n, quoteExact: 'Audit result' } } }),
        quotedHunk: 'Audit result',
      } as SelectionCommentTarget, { body: 'Name the audit.' })
      await waitFor(() => expect(screen.getByTestId('draft-comment-editor')).toHaveTextContent('Name the audit.'))
      first.unmount()

      mount()
      await waitFor(() => expect(screen.getByTestId('draft-comment-editor')).toHaveTextContent('Name the audit.'))
      fireEvent.click(treeItem('timings.csv').firstElementChild!)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('timings-csv-v1'))
      expect(screen.queryByTestId('draft-comment-editor')).not.toBeInTheDocument()
      fireEvent.click(treeItem('summary.md').firstElementChild!)
      await waitFor(() => expect(screen.getByTestId('draft-comment-editor')).toHaveTextContent('Name the audit.'))
    })

    it('returns to the overview when the artifact is gone in the meantime', async () => {
      const { worker } = fakeArtifactGroupWorker({ files: FILES })
      const first = renderTab()
      await overview()
      fireEvent.click(leafCard('timings.csv'))
      first.unmount()
      worker.files = { 'summary.md': FILES['summary.md']! }
      renderTab()
      expect(await screen.findByText('The item that you viewed is no longer in this group.')).toBeInTheDocument()
      expect(leafCardIds()).toEqual(['summary-md'])
    })

    it('clears the active kind filter when a live revision removes every item of that kind', async () => {
      const { worker } = fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      fireEvent.click(screen.getByRole('button', { name: '1 CSV' }))
      expect(leafCardIds()).toEqual(['timings-csv'])

      worker.files = { 'summary.md': FILES['summary.md']! }
      invalidateArtifactHistory(workerId, { groupId: fakeGroupId('') })
      await waitFor(() => expect(leafCardIds()).toEqual(['summary-md']))
      expect(screen.queryByRole('button', { name: /CSV/ })).not.toBeInTheDocument()
    })

    it('loads an empty unloaded subgroup cleanly without showing a retry error', async () => {
      const { getTree } = fakeArtifactGroupWorker({
        files: { 'a/b/deep.png': { kind: ArtifactKind.IMAGE } },
        wholeTreeDepth: 1,
      })
      const baseImpl = getTree.getMockImplementation()!
      getTree.mockImplementation(async (wId, req, opts) => {
        if (req.address?.ref?.groupId === fakeGroupId('a')) {
          return create(GetArtifactGroupTreeResponseSchema, {
            group: { groupId: fakeGroupId('a'), rootGroupId: fakeGroupId(''), relativePath: 'a', title: 'a', itemCount: 0 },
            nodes: [],
          })
        }
        return baseImpl(wId, req, opts)
      })
      renderTab()
      await overview()
      fireEvent.click(folderCard('a'))
      await waitFor(() => expect(getTree).toHaveBeenCalledTimes(2))
      expect(screen.queryByText(/Could not load all items/)).not.toBeInTheDocument()
      expect(screen.getByText('This group has no artifacts.')).toBeInTheDocument()
    })

    it('labels an SVG-only subgroup as SVGs in its folder mosaic tile', async () => {
      fakeArtifactGroupWorker({
        files: {
          'diagrams/arch.svg': { kind: ArtifactKind.SVG, title: 'Arch' },
          'diagrams/flow.svg': { kind: ArtifactKind.SVG, title: 'Flow' },
        },
      })
      renderTab()
      await overview()
      expect(folderCard('diagrams')).toHaveTextContent('2 SVGs')
      expect(folderCard('diagrams')).not.toHaveTextContent('Images')
    })

    it('resets reader state cleanly when address changes in place', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const [address, setAddress] = createSignal(groupAddress())
      render(() => (
        <ArtifactGroupTabView
          tabId={TAB_ID}
          workerId={workerId}
          workspaceId="workspace-1"
          address={address()}
          visible
        />
      ))
      await overview()
      fireEvent.click(leafCard('summary.md'))
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v2'))

      setAddress(groupAddress('desktop'))
      await waitFor(() => expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png']))
      expect(screen.queryByText('The item that you viewed is no longer in this group.')).not.toBeInTheDocument()
    })

    it('starts on the overview in another tab, in another group and in a preview without a tab', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const first = renderTab()
      await overview()
      fireEvent.click(leafCard('summary.md'))
      first.unmount()
      // The empty ID stands for a preview, because Solid ignores an undefined override.
      for (const other of [{ tabId: 'another-tab' }, { address: groupAddress('desktop') }, { tabId: '' }]) {
        const view = renderTab(other)
        expect(await overview()).toBeInTheDocument()
        view.unmount()
      }
    })
  })

  describe('on a narrow screen', () => {
    beforeEach(() => {
      vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => true)
    })

    it('replaces the tree with a picker and steps with Prev and Next', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      renderTab()
      await overview()
      expect(screen.queryByRole('tree')).not.toBeInTheDocument()
      const picker = screen.getByTestId('artifact-group-picker')
      expect(screen.getByRole('button', { name: 'Overview' })).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
      fireEvent.click(await within(picker).findByText('desktop / cart.png'))
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v2'))
      expect(screen.getByRole('button', { name: 'desktop / cart.png' })).toBeInTheDocument()
      expect(screen.getByText('Checkout Flow Verification › desktop (3 of 5)')).toBeInTheDocument()
      expect(screen.queryByRole('navigation', { name: 'Path in the group' })).not.toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Next Item' }))
      expect(viewer()?.dataset.artifactRevision).toBe('desktop-payment-png-v1')
      fireEvent.click(screen.getByRole('button', { name: 'Previous Item' }))
      expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v2')
    })

    it('keeps the actions of the group as icon buttons in the bar', async () => {
      fakeArtifactGroupWorker({ files: FILES, origin: { agentId: 'agent-1', messageId: 'agent-1:7', messageSeq: 7n } })
      renderTab({ backToMessage: vi.fn().mockResolvedValue(true) })
      await overview()
      expect(screen.getByRole('button', { name: 'Back to Message' })).toHaveTextContent('')
      expect(screen.getByRole('button', { name: 'Download Archive' })).toHaveTextContent('')
      expect(screen.getByRole('button', { name: 'Copy Group Link' })).toHaveTextContent('')
      expect(rootTab().querySelector('header')).toBeNull()
    })

    it('switches to a subgroup and back to Overview from the picker, and trims nested subgroup prefixes', async () => {
      fakeArtifactGroupWorker({ files: FILES })
      const first = renderTab()
      await overview()
      const picker = screen.getByTestId('artifact-group-picker')
      fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
      fireEvent.click(await within(picker).findByText('desktop'))
      await waitFor(() => expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png']))
      expect(screen.getByRole('button', { name: 'desktop' })).toBeInTheDocument()

      fireEvent.click(screen.getByRole('button', { name: 'desktop' }))
      fireEvent.click(await within(picker).findByText('Overview'))
      await waitFor(() => expect(folderCard('mobile')).toBeInTheDocument())
      first.unmount()

      // Inside a nested subgroup tab, picker labels omit the tab's own subgroup prefix.
      renderTab({ address: groupAddress('desktop'), tabId: 'mobile-sub' })
      await overview()
      const nestedPicker = screen.getByTestId('artifact-group-picker')
      fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
      expect(await within(nestedPicker).findByText('cart.png')).toBeInTheDocument()
      expect(within(nestedPicker).queryByText('desktop / cart.png')).not.toBeInTheDocument()
    })
  })

  it('emits visit and cycle sub-location callbacks and restores revision, folder, and heading locally without mutating Worker tab revision', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const updateTabRevisionSpy = vi.spyOn(workerArtifact, 'updateArtifactTabRevision')
    const markdownFiles: FakeGroupFiles = {
      ...FILES,
      'summary.md': {
        kind: ArtifactKind.MARKDOWN,
        ordinal: 2,
        text: '# Audit result\n\nAll captures **passed**.\n\n## Details\n\nDetailed numbers.\n\n## Benchmarks\n\nFast.\n',
      },
    }
    try {
      fakeArtifactGroupWorker({ files: markdownFiles })
      const onSubLocationChange = vi.fn()
      let handle: ArtifactGroupHistoryHandle | undefined
      renderTab({
        onSubLocationChange,
        onRegisterHistoryHandle: (h) => { handle = h },
      })
      await overview()

      // Folder switch emits 'visit'.
      fireEvent.click(folderCard('desktop'))
      expect(onSubLocationChange).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: 'artifact-group',
          selection: expect.objectContaining({ kind: 'folder', groupId: fakeGroupId('desktop') }),
        }),
        'visit',
      )
      const capturedFolder = handle?.capture()
      expect(capturedFolder?.selection).toMatchObject({ kind: 'folder', groupId: fakeGroupId('desktop') })

      // Leaf click emits 'visit'.
      onSubLocationChange.mockClear()
      fireEvent.click(await waitFor(() => {
        const card = leafCard('desktop/cart.png')
        expect(card).toBeTruthy()
        return card!
      }))
      expect(onSubLocationChange).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: 'artifact-group',
          selection: expect.objectContaining({
            kind: 'leaf',
            artifactId: 'desktop-cart-png',
            revisionId: 'desktop-cart-png-v2',
          }),
        }),
        'visit',
      )
      const capturedLeaf = handle?.capture()
      expect(capturedLeaf?.kind).toBe('artifact-group')

      // Stepping via ']' emits 'cycle'.
      onSubLocationChange.mockClear()
      const pane = rootTab()
      fireEvent.keyDown(pane, { key: ']' })
      expect(onSubLocationChange).toHaveBeenCalledWith(
        expect.objectContaining({ kind: 'artifact-group' }),
        'cycle',
      )

      // Open summary.md (Markdown with multiple headings and 2 revisions).
      onSubLocationChange.mockClear()
      fireEvent.click(treeItem('summary.md').firstElementChild!)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v2'))
      await screen.findByText('Audit result')
      expect(onSubLocationChange).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: 'artifact-group',
          selection: expect.objectContaining({
            kind: 'leaf',
            artifactId: 'summary-md',
            revisionId: 'summary-md-v2',
          }),
        }),
        'visit',
      )

      // Click a Markdown TOC heading on summary.md and assert 'visit' with headingId.
      const docContent = rootTab().querySelector<HTMLElement>(`.${artifactDocumentContent}`)!
      const scrollPane = docContent.parentElement as HTMLElement
      stubElementBox(scrollPane, { width: 900, height: 600, scrollHeight: 1200 })
      stubElementBox(docContent, { width: 900, height: 1200 })
      await triggerResizeObserverFor(docContent)
      await triggerResizeObserverFor(scrollPane)
      const detailsHeadingButton = await waitFor(() => {
        const btn = screen.getAllByTestId('markdown-toc-item').find(b => b.textContent?.includes('Details'))
        expect(btn).toBeTruthy()
        return btn!
      })
      onSubLocationChange.mockClear()
      fireEvent.click(detailsHeadingButton)
      expect(onSubLocationChange).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: 'artifact-group',
          headingId: 'details',
          selection: expect.objectContaining({
            kind: 'leaf',
            artifactId: 'summary-md',
            revisionId: 'summary-md-v2',
          }),
        }),
        'visit',
      )
      const capturedHeading = handle?.capture()
      expect(capturedHeading?.headingId).toBe('details')

      // Switch revision via the version menu (openRevision) and assert 'visit'.
      onSubLocationChange.mockClear()
      fireEvent.click(await screen.findByRole('button', { name: 'Version 2' }))
      fireEvent.click(await screen.findByRole('menuitemradio', { name: /Version 1/u }))
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v1'))
      expect(onSubLocationChange).toHaveBeenCalledWith(
        expect.objectContaining({
          kind: 'artifact-group',
          selection: expect.objectContaining({
            kind: 'leaf',
            artifactId: 'summary-md',
            revisionId: 'summary-md-v1',
          }),
        }),
        'visit',
      )

      // Restore revision + heading locally without re-emitting onSubLocationChange or mutating Worker tab revision.
      onSubLocationChange.mockClear()
      updateTabRevisionSpy.mockClear()
      handle?.restore(capturedHeading!)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v2'))
      await waitFor(() => {
        expect(rootTab().querySelector(`h2[data-md-anchor="details"][${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).not.toBeNull()
      })
      expect(onSubLocationChange).not.toHaveBeenCalled()
      expect(updateTabRevisionSpy).not.toHaveBeenCalled()

      // Restore image leaf locally without re-emitting onSubLocationChange or mutating Worker tab revision.
      handle?.restore(capturedLeaf!)
      await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('desktop-cart-png-v2'))
      expect(onSubLocationChange).not.toHaveBeenCalled()
      expect(updateTabRevisionSpy).not.toHaveBeenCalled()

      // Restore folder locally without re-emitting onSubLocationChange or mutating Worker tab revision.
      handle?.restore(capturedFolder!)
      await waitFor(() => expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png']))
      expect(onSubLocationChange).not.toHaveBeenCalled()
      expect(updateTabRevisionSpy).not.toHaveBeenCalled()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })

  it('captures departing selection before mutating state on folder/leaf/heading/revision jumps and preserves nested folders before tree load without stealing focus', async () => {
    const delayedTree = deferred<void>()
    const { getTree } = fakeArtifactGroupWorker({ files: FILES })
    const origGetTree = getTree.getMockImplementation()!
    getTree.mockImplementationOnce(async (...args) => {
      await delayedTree.promise
      return origGetTree(...args)
    })
    const departingCaptures: Array<ReturnType<NonNullable<ArtifactGroupHistoryHandle>['capture']>> = []
    let handle: ArtifactGroupHistoryHandle | undefined
    const onSubLocationChange = vi.fn(() => {
      departingCaptures.push(handle?.capture())
    })

    const externalFocusBtn = document.createElement('button')
    document.body.append(externalFocusBtn)
    externalFocusBtn.focus()
    try {
      renderTab({
        onSubLocationChange,
        onRegisterHistoryHandle: (h) => { handle = h },
      })

      // Restore nested folder before tree loads: must keep nested folder and not steal focus.
      handle?.restore({
        kind: 'artifact-group',
        selection: { kind: 'folder', groupId: fakeGroupId('desktop'), relativePath: 'desktop' },
      })
      expect(document.activeElement).toBe(externalFocusBtn)
      expect(handle?.capture()?.selection).toEqual({
        kind: 'folder',
        groupId: fakeGroupId('desktop'),
        relativePath: 'desktop',
      })

      // Now deliver tree load and verify nested folder survives.
      delayedTree.resolve()
      await waitFor(() => expect(leafCardIds()).toEqual(['desktop-cart-png', 'desktop-payment-png']))

      // Clicking a leaf emits onSubLocationChange while capture() still reads the departing folder.
      departingCaptures.length = 0
      fireEvent.click(leafCard('desktop/cart.png')!)
      expect(departingCaptures[0]?.selection).toEqual({
        kind: 'folder',
        groupId: fakeGroupId('desktop'),
        relativePath: 'desktop',
      })
      expect(handle?.capture()?.selection).toMatchObject({ kind: 'leaf', artifactId: 'desktop-cart-png' })

      // Switching back to root folder emits while capture() still reads the departing leaf.
      departingCaptures.length = 0
      fireEvent.click(treeItem('Overview').firstElementChild!)
      expect(departingCaptures[0]?.selection).toMatchObject({ kind: 'leaf', artifactId: 'desktop-cart-png' })
    }
    finally {
      externalFocusBtn.remove()
    }
  })

  it('clears queued history scroll/heading restore when switching away before target revision loads', async () => {
    const v1Hold = deferred<void>()
    const markdownFiles: FakeGroupFiles = {
      ...FILES,
      'summary.md': {
        kind: ArtifactKind.MARKDOWN,
        ordinal: 2,
        text: '# Audit result\n\nAll captures **passed**.\n\n## Details\n\nDetailed numbers.\n',
      },
    }
    const { getArtifact } = fakeArtifactGroupWorker({ files: markdownFiles })
    const origGetArtifact = getArtifact.getMockImplementation()!
    getArtifact.mockImplementation(async (...args) => {
      if (args[1].address?.ref?.revisionId === 'summary-md-v1')
        await v1Hold.promise
      return origGetArtifact(...args)
    })
    let handle: ArtifactGroupHistoryHandle | undefined
    renderTab({
      onRegisterHistoryHandle: (h) => { handle = h },
    })
    await overview()

    // Queue a history restore targeting summary-md-v1 heading 'details' while v1 is still loading.
    handle?.restore({
      kind: 'artifact-group',
      selection: { kind: 'leaf', artifactId: 'summary-md', revisionId: 'summary-md-v1', relativePath: 'summary.md' },
      headingId: 'details',
    })
    // Before v1 resolves, user manually opens summary-md-v2.
    fireEvent.click(treeItem('summary.md').firstElementChild!)
    await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v2'))

    // Now v1 finishes loading and user manually switches to v1 via version menu: stale queued heading must NOT fire.
    v1Hold.resolve()
    fireEvent.click(await screen.findByRole('button', { name: 'Version 2' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: /Version 1/u }))
    await waitFor(() => expect(viewer()?.dataset.artifactRevision).toBe('summary-md-v1'))
    expect(rootTab().querySelector(`[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).toBeNull()
  })

  it('keeps Option+Arrow artifact stepping enabled on macOS while keeping Alt+Arrow disabled on non-macOS', async () => {
    const prevPlatform = getContext('platform')
    try {
      // macOS: Option+ArrowRight steps to the next artifact (notes.md -> plan.md).
      setContext('platform', 'mac')
      fakeArtifactGroupWorker({
        files: {
          'notes.md': { kind: ArtifactKind.MARKDOWN, text: '# Notes' },
          'plan.md': { kind: ArtifactKind.MARKDOWN, text: '# Plan' },
        },
      })
      renderTab()
      await overview()
      fireEvent.click(treeItem('notes.md').firstElementChild!)
      await waitFor(() => expect(viewer()?.dataset.artifactId).toBe('notes-md'))

      fireEvent.keyDown(rootTab(), { key: 'ArrowRight', altKey: true })
      await waitFor(() => expect(viewer()?.dataset.artifactId).toBe('plan-md'))

      // Linux: Alt+ArrowLeft does NOT step artifacts (reserved for global navigation history).
      setContext('platform', 'linux')
      fireEvent.keyDown(rootTab(), { key: 'ArrowLeft', altKey: true })
      expect(viewer()?.dataset.artifactId).toBe('plan-md')
    }
    finally {
      setContext('platform', prevPlatform)
    }
  })
})
