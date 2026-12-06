import type { JSX } from 'solid-js'
import type { ArtifactPlayback } from './artifactViewState'
import type { ArtifactTimelineStep } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import ListChecks from 'lucide-solid/icons/list-checks'
import { createEffect, createUniqueId, onCleanup, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { selectElement } from '~/components/common/selectionIntent'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { artifactActionOutline, artifactToolbar, artifactToolbarMeta } from './artifacts.css'

export function ArtifactTimeline(props: {
  steps: readonly ArtifactTimelineStep[]
  index: number
  visible: boolean
  reducedMotion: boolean
  playback: ArtifactPlayback
  onStep: (index: number) => void
}): JSX.Element {
  const id = createUniqueId()
  const documentVisible = useDocumentVisibility()
  const visible = () => props.visible && documentVisible()
  const playing = () => props.playback.owns(id)
  const pause = () => props.playback.release(id)
  onCleanup(pause)
  const step = () => props.steps[props.index]
  let stepElement!: HTMLParagraphElement

  createEffect(() => {
    if (!visible() || props.reducedMotion)
      pause()
    const current = step()
    if (!playing() || current === undefined)
      return
    const timer = globalThis.setTimeout(() => {
      if (!playing() || !visible() || props.reducedMotion)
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
            <button type="button" class={artifactActionOutline} disabled={props.index === 0} onClick={() => choose(props.index - 1)}>Previous</button>
            <button
              type="button"
              class={artifactActionOutline}
              disabled={props.reducedMotion || !visible()}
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
            <button type="button" class={artifactActionOutline} disabled={props.index + 1 === props.steps.length} onClick={() => choose(props.index + 1)}>Next</button>
            <button type="button" class={artifactActionOutline} onClick={() => choose(0)}>Restart</button>
            <span class={artifactToolbarMeta}>{`Step ${props.index + 1} of ${props.steps.length}`}</span>
          </div>
          <p ref={stepElement} role="status" data-artifact-element={current().label} data-artifact-element-id={current().id}>
            <strong>{current().label}</strong>
            {' '}
            <IconButton
              icon={ListChecks}
              title={`Select timeline step ${current().label}`}
              data-selection-skip
              onClick={(event) => {
                pause()
                const selected = current()
                selectElement(event.currentTarget, stepElement, selected.description || selected.label)
              }}
            />
            {' '}
            {current().description}
          </p>
        </>
      )}
    </Show>
  )
}
