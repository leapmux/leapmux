import type { Component } from 'solid-js'
import type { ArtifactPdfSurfaceProps } from './ArtifactPdfSurface'
import { createEffect, createSignal, Show } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { useDocumentVisibility } from '~/lib/documentVisibility'

const [surface, setSurface] = createSignal<Component<ArtifactPdfSurfaceProps>>()
let loading: Promise<unknown> | undefined

function loadSurface() {
  loading ??= import('./ArtifactPdfSurface').then((module) => {
    setSurface(() => module.ArtifactPdfSurface)
  }).finally(() => {
    loading = undefined
  })
  return loading
}

export function ArtifactPdf(props: ArtifactPdfSurfaceProps) {
  const [failed, setFailed] = createSignal(false)
  const pageVisible = useDocumentVisibility()
  const isVisible = () => props.visible && pageVisible()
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
              ? 'The PDF preview is unavailable.'
              : 'Loading PDF preview…'}
          </p>
        )}
      >
        {component => (
          <Dynamic
            component={component()}
            bytes={props.bytes}
            title={props.title}
            visible={isVisible()}
          />
        )}
      </Show>
    </Show>
  )
}
