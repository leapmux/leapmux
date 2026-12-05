import type { ArtifactSort } from './ArtifactTable'
import { createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { onStorageAccountChange } from '~/lib/browserStorage'

interface ViewState {
  filters: Record<string, string | undefined>
  sorts: Record<string, ArtifactSort | undefined>
  steps: Record<string, number | undefined>
  selected: { tableId: string, rowId: string } | undefined
}

function createViewState() {
  const [playbackOwner, setPlaybackOwner] = createSignal<string>()
  const [state, setState] = createStore<ViewState>({
    filters: {},
    sorts: {},
    steps: {},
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

export type ArtifactPlayback = ReturnType<typeof createViewState>['playback']

const states = new Map<string, ReturnType<typeof createViewState>>()
onStorageAccountChange(() => states.clear())

export function artifactViewState(workerId: string, revisionId: string) {
  const key = JSON.stringify([workerId, revisionId])
  let view = states.get(key)
  if (view === undefined) {
    view = createViewState()
    states.set(key, view)
  }
  return view
}
