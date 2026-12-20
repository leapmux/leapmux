import type { Accessor } from 'solid-js'
import type { createArtifactViewState } from './artifactViewState'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import { batch, createEffect, createMemo, createUniqueId, onCleanup } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import * as panZoomStyles from '~/components/common/PanZoomViewport.css'
import { usePrefersReducedMotion } from '~/lib/prefersReducedMotion'

type RevisionPlayback = ReturnType<typeof createArtifactViewState>['playback']

// A comparison claims both animated revisions together. Changing either
// revision, hiding the viewer or enabling reduced motion ends the session.
export function createRasterPlayback(revisions: Accessor<readonly RevisionPlayback[]>) {
  const reducedMotion = usePrefersReducedMotion()
  const session = createMemo(() => {
    const targets = revisions()
    if (!targets.length || reducedMotion())
      return undefined
    return {
      targets,
      owner: createUniqueId(),
    }
  })
  createEffect(() => {
    const current = session()
    if (current)
      onCleanup(() => current.targets.forEach(target => target.release(current.owner)))
  })
  const playing = createMemo(() => {
    const current = session()
    return !!current && current.targets.every(target => target.owns(current.owner))
  })
  function toggle() {
    const current = session()
    if (!current)
      return
    const pause = playing()
    batch(() => {
      for (const target of current.targets) {
        if (pause)
          target.release(current.owner)
        else
          target.claim(current.owner)
      }
    })
  }
  return {
    playing,
    toggle,
    enabled: () => !!session(),
  }
}

export function RasterPlaybackButton(props: {
  playback: ReturnType<typeof createRasterPlayback>
  disabled?: boolean
}) {
  return (
    <button
      type="button"
      class={panZoomStyles.toolbarTextButton}
      disabled={props.disabled || !props.playback.enabled()}
      onClick={() => props.playback.toggle()}
    >
      <Icon
        icon={props.playback.playing()
          ? Pause
          : Play}
        size="xs"
        aria-hidden="true"
      />
      <span>
        {props.playback.playing()
          ? 'Pause'
          : 'Play'}
      </span>
    </button>
  )
}
