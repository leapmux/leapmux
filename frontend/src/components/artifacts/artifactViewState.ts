import type { ArtifactSort } from './ArtifactTable'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { ZoomMode } from '~/components/common/panZoomMath'
import { createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { onStorageAccountChange } from '~/lib/browserStorage'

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

const states = new Map<string, ReturnType<typeof createArtifactViewState>>()
onStorageAccountChange(() => states.clear())

export function artifactViewState(workerId: string, revisionId: string) {
  const key = JSON.stringify([workerId, revisionId])
  let view = states.get(key)
  if (view === undefined) {
    view = createArtifactViewState()
    states.set(key, view)
  }
  return view
}

export function artifactMarkdownViewContext(view: ReturnType<typeof artifactViewState>, blockId: string): MarkdownRenderContext {
  return {
    blockKeyPrefix: `${blockId}:`,
    getBlockUiState: key => view.state.markdownBlocks[artifactViewKey(key)],
    setBlockUiState: (key, value) => view.setState('markdownBlocks', artifactViewKey(key), value),
  }
}
