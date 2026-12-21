import type { Component } from 'solid-js'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { readPreviewTree } from '~/lib/artifactHtmlValidation'
import { createEffect, createSignal, onCleanup, Show } from 'solid-js'
import { Dynamic } from 'solid-js/web'
import { useRenderReadiness } from '~/components/chat/renderReadiness'
import { useDocumentVisibility } from '~/lib/documentVisibility'

export type HtmlPreviewAnchorHandle
  = | { readonly status: 'loading' }
    | { readonly status: 'failed' }
    | {
      readonly status: 'ready'
      scrollToId: (fragment: string, clearancePx?: number) => boolean
    }

export interface FilePreviewState {
  readonly retired: boolean
  staticTree?: NonNullable<ReturnType<typeof readPreviewTree>>
}

export interface HtmlPreviewProps {
  onStaticMount?: ((element: HTMLElement | undefined) => void) | undefined
  filePreview?: FilePreviewState | undefined
  waitForImageLayout?: boolean | undefined
  onFragmentNavigation?: (() => void) | undefined
  bytes: Uint8Array
  visible: boolean
  readiness?: RenderReadiness | undefined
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
  const [pending, setPending] = createSignal(true)
  const pageVisible = useDocumentVisibility()
  const isVisible = () => props.visible && pageVisible()
  useRenderReadiness(() => ({ readiness: props.readiness }), () => isVisible() && !props.filePreview?.retired && pending())

  const reportAnchorHandle = (handle: HtmlPreviewAnchorHandle) => {
    setPending(handle.status === 'loading')
    props.onAnchorHandle?.(handle)
  }

  createEffect(() => {
    void props.bytes
    setPending(true)
  })
  createEffect(() => {
    if (isVisible() && surface() === undefined) {
      setFailed(false)
      void loadSurface().then(() => setFailed(false), () => setFailed(true))
    }
  })
  createEffect(() => {
    if (!isVisible()) {
      reportAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    if (surface() !== undefined)
      return
    if (failed()) {
      reportAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    reportAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
  })
  onCleanup(() => {
    reportAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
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
            filePreview={props.filePreview}
            onStaticMount={props.onStaticMount}
            readiness={props.waitForImageLayout ? props.readiness : undefined}
            onFragmentNavigation={props.onFragmentNavigation}
            visible={isVisible()}
            onAnchorHandle={reportAnchorHandle}
            onOpenInOfflineBrowserTab={props.onOpenInOfflineBrowserTab}
          />
        )}
      </Show>
    </Show>
  )
}
