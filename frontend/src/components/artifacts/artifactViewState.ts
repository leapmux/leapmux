import type { ArtifactSort } from './ArtifactTable'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { ZoomMode } from '~/components/common/panZoomMath'
import { createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { onStorageAccountChange, storageAccountId } from '~/lib/browserStorage'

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
  inlinePreviewHeight: number | undefined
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
    inlinePreviewHeight: undefined,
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
const states = new Map<string, ReturnType<typeof createArtifactViewState>>()
let statesAccount = storageAccountId()

function clearViewStates(): void {
  states.clear()
  statesAccount = storageAccountId()
}

function syncViewStateAccount(): void {
  const current = storageAccountId()
  if (current !== statesAccount)
    clearViewStates()
}

onStorageAccountChange(clearViewStates)

function viewStateKey(workerId: string, revisionId: string): string {
  return JSON.stringify([workerId, revisionId])
}

export function artifactViewState(workerId: string, revisionId: string) {
  syncViewStateAccount()
  const key = viewStateKey(workerId, revisionId)
  let view = states.get(key)
  if (view !== undefined) {
    // Refresh recency for LRU eviction.
    states.delete(key)
    states.set(key, view)
    return view
  }
  view = createArtifactViewState()
  if (states.size >= MAX_VIEW_STATES) {
    const oldest = states.keys().next().value
    if (oldest !== undefined)
      states.delete(oldest)
  }
  states.set(key, view)
  return view
}

/** Read a previously measured inline preview border-box height without allocating view state. */
export function peekInlinePreviewHeight(workerId: string, revisionId: string): number | undefined {
  syncViewStateAccount()
  if (!workerId || !revisionId)
    return undefined
  return states.get(viewStateKey(workerId, revisionId))?.state.inlinePreviewHeight
}

/** Persist a measured inline preview border-box height across virtualizer unmount/remount cycles. */
export function rememberInlinePreviewHeight(workerId: string, revisionId: string, height: number): void {
  if (!workerId || !revisionId || !(height > 0) || !Number.isFinite(height))
    return
  artifactViewState(workerId, revisionId).setState('inlinePreviewHeight', height)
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
