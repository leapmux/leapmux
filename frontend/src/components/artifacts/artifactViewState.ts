import type { ArtifactSort } from './ArtifactTable'
import type { PanState } from '~/components/common/panZoomController'
import type { ZoomMode } from '~/components/common/panZoomMath'
import type { ViewerPosition } from '~/components/common/viewerPosition'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { createAccountScopedCache } from '~/lib/accountScopedCache'
import { lruGet, lruSet } from '~/lib/mapLru'

type ArtifactViewKey = `id:${string}`

function artifactViewKey(id: string): ArtifactViewKey {
  return `id:${id}`
}

export interface ArtifactScrollPosition {
  top: number
  left: number
}

export interface ArtifactPdfViewState {
  pageNumber?: number | undefined
  scale?: number | undefined
  fitMode?: boolean | undefined
  scroll?: ArtifactScrollPosition | undefined
}

interface ViewState {
  tableSort: ArtifactSort | undefined
  markdownBlocks: Record<ArtifactViewKey, string | undefined>
  rasterZoom: ZoomMode
}

export function createArtifactViewState() {
  const [playbackOwner, setPlaybackOwner] = createSignal<string>()
  const [state, setState] = createStore<ViewState>({
    tableSort: undefined,
    markdownBlocks: {},
    rasterZoom: 'fit',
  })
  const scroll: Partial<Record<ArtifactViewMode, ArtifactScrollPosition>> = {}
  const pdf: ArtifactPdfViewState = {}
  const previewPan: PanState = {}
  return {
    state,
    setState,
    previewPan,
    getMarkdownBlockState: (key: string) => state.markdownBlocks[artifactViewKey(key)],
    setMarkdownBlockState: (key: string, value: string) => setState('markdownBlocks', artifactViewKey(key), value),
    scroll,
    pdf,
    playback: {
      owns: (owner: string) => playbackOwner() === owner,
      claim: (owner: string) => setPlaybackOwner(owner),
      release: (owner: string) => setPlaybackOwner(current => current === owner
        ? undefined
        : current),
    },
  }
}

interface FamilyViewState {
  rasterZoom: ZoomMode
  compareZoom: ZoomMode
}

export function createArtifactFamilyViewState() {
  const [state, setState] = createStore<FamilyViewState>({
    rasterZoom: 'fit',
    compareZoom: 'fit',
  })
  const scroll: Partial<Record<ArtifactViewMode, ViewerPosition>> = {}
  const pdf: ArtifactPdfViewState = {}
  const previewPan: PanState = {}
  const comparePan: PanState = {}
  return {
    state,
    setState,
    previewPan,
    comparePan,
    compareBaseId: '',
    scroll,
    pdf,
  }
}

const MAX_VIEW_STATES = 256
const MAX_INLINE_PREVIEW_HEIGHTS = 256
const states = new Map<string, ReturnType<typeof createArtifactViewState>>()
const familyStates = new Map<string, ReturnType<typeof createArtifactFamilyViewState>>()
const inlinePreviewHeights = new Map<string, number>()

const viewStateAccount = createAccountScopedCache(() => {
  states.clear()
  familyStates.clear()
  inlinePreviewHeights.clear()
})

function viewStateKey(workerId: string, revisionId: string): string {
  return JSON.stringify([workerId, revisionId])
}

function familyViewStateKey(workerId: string, artifactId: string): string {
  return JSON.stringify([workerId, artifactId])
}

function inlinePreviewHeightKey(workerId: string, revisionId: string, widthPx?: number): string {
  const widthKey = widthPx !== undefined && widthPx > 0 && Number.isFinite(widthPx)
    ? Math.round(widthPx)
    : 0
  return JSON.stringify([workerId, revisionId, widthKey])
}

export function peekArtifactViewState(workerId: string, revisionId: string) {
  viewStateAccount.sync()
  if (!workerId || !revisionId)
    return undefined
  return lruGet(states, viewStateKey(workerId, revisionId))
}

export function artifactViewState(workerId: string, revisionId: string) {
  viewStateAccount.sync()
  const key = viewStateKey(workerId, revisionId)
  const existing = lruGet(states, key)
  if (existing !== undefined)
    return existing
  const view = createArtifactViewState()
  lruSet(states, key, view, MAX_VIEW_STATES)
  return view
}

/** Read shared viewport state (scroll, PDF page/zoom/scroll, raster zoom) for an artifact family without allocating. */
export function peekArtifactFamilyViewState(workerId: string, artifactId: string) {
  viewStateAccount.sync()
  if (!workerId || !artifactId)
    return undefined
  return lruGet(familyStates, familyViewStateKey(workerId, artifactId))
}

/** Read or create shared viewport state across revisions of one artifact family. */
export function artifactFamilyViewState(workerId: string, artifactId: string) {
  viewStateAccount.sync()
  const key = familyViewStateKey(workerId, artifactId)
  const existing = lruGet(familyStates, key)
  if (existing !== undefined)
    return existing
  const view = createArtifactFamilyViewState()
  lruSet(familyStates, key, view, MAX_VIEW_STATES)
  return view
}

/** Read a previously measured inline preview border-box height for the given container width without allocating view state. */
export function peekInlinePreviewHeight(workerId: string, revisionId: string, widthPx?: number): number | undefined {
  viewStateAccount.sync()
  if (!workerId || !revisionId)
    return undefined
  return lruGet(inlinePreviewHeights, inlinePreviewHeightKey(workerId, revisionId, widthPx))
}

/** Persist a measured inline preview border-box height for the given container width across virtualizer unmount/remount cycles. */
export function rememberInlinePreviewHeight(workerId: string, revisionId: string, height: number, widthPx?: number): void {
  viewStateAccount.sync()
  if (!workerId || !revisionId || !(height > 0) || !Number.isFinite(height))
    return
  lruSet(inlinePreviewHeights, inlinePreviewHeightKey(workerId, revisionId, widthPx), height, MAX_INLINE_PREVIEW_HEIGHTS)
}
