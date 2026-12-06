import type { Component } from 'solid-js'
import { createEffect, createSignal, onCleanup, Show } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { useDocumentVisibility } from '~/lib/documentVisibility'

export interface HtmlPreviewAnchorHandle {
  status: 'loading' | 'ready' | 'failed'
  scrollToId: (fragment: string, clearancePx?: number) => boolean
}

export interface HtmlPreviewProps {
  bytes: Uint8Array
  visible: boolean
  onAnchorHandle?: ((handle: HtmlPreviewAnchorHandle) => void) | undefined
}

const LOADING_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'loading',
  scrollToId: () => false,
}

const FAILED_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'failed',
  scrollToId: () => false,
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
  const pageVisible = useDocumentVisibility()
  const isVisible = () => props.visible && pageVisible()
  createEffect(() => {
    if (isVisible() && surface() === undefined) {
      void loadSurface().catch(() => setFailed(true))
    }
  })
  createEffect(() => {
    if (!isVisible()) {
      props.onAnchorHandle?.(LOADING_HANDLE)
      return
    }
    if (failed()) {
      props.onAnchorHandle?.(FAILED_HANDLE)
      return
    }
    if (surface() === undefined)
      props.onAnchorHandle?.(LOADING_HANDLE)
  })
  onCleanup(() => {
    props.onAnchorHandle?.(LOADING_HANDLE)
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
        {component => (
          <Dynamic
            component={component()}
            bytes={props.bytes}
            visible={isVisible()}
            onAnchorHandle={props.onAnchorHandle}
          />
        )}
      </Show>
    </Show>
  )
}
