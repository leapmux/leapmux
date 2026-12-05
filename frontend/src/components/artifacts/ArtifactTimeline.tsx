import type { JSX } from 'solid-js'
import type { ArtifactPlayback } from './artifactViewState'
import type { ArtifactTimelineStep } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { createEffect, createUniqueId, onCleanup, Show } from 'solid-js'
import { artifactToolbar } from './artifacts.css'

export function ArtifactTimeline(props: {
  steps: readonly ArtifactTimelineStep[]
  index: number
  visible: boolean
  reducedMotion: boolean
  playback: ArtifactPlayback
  onStep: (index: number) => void
}): JSX.Element {
  const id = createUniqueId()
  const playing = () => props.playback.owns(id)
  const pause = () => props.playback.release(id)
  onCleanup(pause)
  const step = () => props.steps[props.index]

  createEffect(() => {
    if (!props.visible || props.reducedMotion)
      pause()
    const current = step()
    if (!playing() || current === undefined)
      return
    const timer = globalThis.setTimeout(() => {
      if (!playing())
        return
      if (props.index + 1 < props.steps.length)
        props.onStep(props.index + 1)
      else
        pause()
    }, current.durationMs)
    onCleanup(() => globalThis.clearTimeout(timer))
  })

  const choose = (index: number) => {
    pause()
    props.onStep(Math.max(0, Math.min(props.steps.length - 1, index)))
  }

  return (
    <Show when={step()}>
      {current => (
        <>
          <div class={artifactToolbar}>
            <button type="button" disabled={props.index === 0} onClick={() => choose(props.index - 1)}>Previous</button>
            <button
              type="button"
              disabled={props.reducedMotion}
              onClick={() => {
                if (playing()) {
                  pause()
                  return
                }
                if (props.index + 1 === props.steps.length)
                  props.onStep(0)
                props.playback.claim(id)
              }}
            >
              {playing()
                ? 'Pause'
                : 'Play'}
            </button>
            <button type="button" disabled={props.index + 1 === props.steps.length} onClick={() => choose(props.index + 1)}>Next</button>
            <button type="button" onClick={() => choose(0)}>Restart</button>
            <span>
              Step
              {props.index + 1}
              {' '}
              of
              {props.steps.length}
            </span>
          </div>
          <p role="status" data-artifact-element={current().label}>
            <strong>{current().label}</strong>
            {' '}
            {current().description}
          </p>
        </>
      )}
    </Show>
  )
}
