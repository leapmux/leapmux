import type { Component } from 'solid-js'
import { createEffect, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { Dynamic } from 'solid-js/web'

interface HtmlPreviewProps {
  bytes: Uint8Array
  visible: boolean
}

const [surface, setSurface] = createSignal<Component<HtmlPreviewProps>>()
let loading: Promise<unknown> | undefined

function loadSurface() {
  loading ??= import('./ArtifactHtmlPreviewSurface').then((module) => {
    setSurface(() => module.ArtifactHtmlPreviewSurface)
  }).finally(() => {
    loading = undefined
  })
  return loading
}

export function ArtifactHtmlPreview(props: HtmlPreviewProps) {
  const [failed, setFailed] = createSignal(false)
  const [pageVisible, setPageVisible] = createSignal(true)
  const isVisible = () => props.visible && pageVisible()
  onMount(() => {
    const update = () => setPageVisible(document.visibilityState !== 'hidden')
    update()
    document.addEventListener('visibilitychange', update)
    onCleanup(() => document.removeEventListener('visibilitychange', update))
  })
  createEffect(() => {
    if (isVisible() && surface() === undefined) {
      void loadSurface().catch(() => setFailed(true))
    }
  })
  return (
    <Show when={isVisible()}>
      <Show
        when={surface()}
        fallback={(
          <p role="status">
            {failed()
              ? 'The isolated HTML preview is unavailable.'
              : 'Loading HTML preview…'}
          </p>
        )}
      >
        {component => <Dynamic component={component()} bytes={props.bytes} visible={isVisible()} />}
      </Show>
    </Show>
  )
}
