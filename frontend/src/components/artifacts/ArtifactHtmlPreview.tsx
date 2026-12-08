import type { Component } from 'solid-js'
import { createEffect, createSignal, onCleanup, Show } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { useDocumentVisibility } from '~/lib/documentVisibility'

export type HtmlPreviewAnchorHandle
  = | { readonly status: 'loading' }
    | { readonly status: 'failed' }
    | {
      readonly status: 'ready'
      scrollToId: (fragment: string, clearancePx?: number) => boolean
    }

export interface HtmlPreviewProps {
  bytes: Uint8Array
  visible: boolean
  onAnchorHandle?: ((handle: HtmlPreviewAnchorHandle) => void) | undefined
  onOpenInOfflineBrowserTab?: (() => void) | undefined
}

export const LOADING_HTML_PREVIEW_ANCHOR_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'loading',
}

export const FAILED_HTML_PREVIEW_ANCHOR_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'failed',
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
      setFailed(false)
      void loadSurface().then(() => setFailed(false), () => setFailed(true))
    }
  })
  createEffect(() => {
    if (!isVisible()) {
      props.onAnchorHandle?.(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    if (surface() !== undefined)
      return
    if (failed()) {
      props.onAnchorHandle?.(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    props.onAnchorHandle?.(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
  })
  onCleanup(() => {
    props.onAnchorHandle?.(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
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
            onOpenInOfflineBrowserTab={props.onOpenInOfflineBrowserTab}
          />
        )}
      </Show>
    </Show>
  )
}
