import type { ArtifactSort } from './ArtifactTable'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { ZoomMode } from '~/components/common/panZoomMath'
import { createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { lruGet, lruSet } from '~/lib/mapLru'
import { createAccountScopedCache } from './accountScopedCache'

type ArtifactViewKey = `id:${string}`

export function artifactViewKey(id: string): ArtifactViewKey {
  return `id:${id}`
}

interface ViewState {
  filters: Record<ArtifactViewKey, string | undefined>
  sorts: Record<ArtifactViewKey, ArtifactSort | undefined>
  steps: Record<ArtifactViewKey, number | undefined>
  markdownBlocks: Record<ArtifactViewKey, string | undefined>
  rasterZoom: ZoomMode
  selected: { tableId: string, rowId: string } | undefined
}

export function createArtifactViewState() {
  const [playbackOwner, setPlaybackOwner] = createSignal<string>()
  const [state, setState] = createStore<ViewState>({
    filters: {},
    sorts: {},
    steps: {},
    markdownBlocks: {},
    rasterZoom: 'fit',
    selected: undefined,
  })
  return {
    state,
    setState,
    playback: {
      owns: (owner: string) => playbackOwner() === owner,
      claim: (owner: string) => setPlaybackOwner(owner),
      release: (owner: string) => setPlaybackOwner(current => current === owner
        ? undefined
        : current),
    },
  }
}

export type ArtifactPlayback = ReturnType<typeof createArtifactViewState>['playback']

const MAX_VIEW_STATES = 256
const MAX_INLINE_PREVIEW_HEIGHTS = 256
const states = new Map<string, ReturnType<typeof createArtifactViewState>>()
const inlinePreviewHeights = new Map<string, number>()

const viewStateAccount = createAccountScopedCache(() => {
  states.clear()
  inlinePreviewHeights.clear()
})

function viewStateKey(workerId: string, revisionId: string): string {
  return JSON.stringify([workerId, revisionId])
}

function inlinePreviewHeightKey(workerId: string, revisionId: string, widthPx?: number): string {
  const widthKey = widthPx !== undefined && widthPx > 0 && Number.isFinite(widthPx)
    ? Math.round(widthPx)
    : 0
  return JSON.stringify([workerId, revisionId, widthKey])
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

export function artifactMarkdownViewContext(
  view: ReturnType<typeof artifactViewState>,
  blockId: string,
  readiness?: RenderReadiness | undefined,
): MarkdownRenderContext {
  return {
    blockKeyPrefix: `${blockId}:`,
    getBlockUiState: key => view.state.markdownBlocks[artifactViewKey(key)],
    setBlockUiState: (key, value) => view.setState('markdownBlocks', artifactViewKey(key), value),
    readiness,
  }
}
