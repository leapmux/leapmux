import type { Accessor } from 'solid-js'
import { batch, createEffect, createRenderEffect, createSignal } from 'solid-js'

/**
 * Shared overlay readiness and version controller for hosts that render `<ArtifactDocument>`
 * (`ArtifactTabView` and `ArtifactInline`). Tracks async Markdown worker application and
 * HTML preview ShadowRoot mount state so `FloatingCommentOverlay` waits until anchors exist.
 */
export function createArtifactOverlayReadiness(opts: {
  loaded: Accessor<unknown>
  documentKind: Accessor<string | undefined>
  resetKey?: Accessor<unknown> | undefined
  onStaticRegion?: ((region: HTMLElement | undefined) => void) | undefined
}) {
  const [overlayVersion, setOverlayVersion] = createSignal(0)
  const [markdownApplied, setMarkdownApplied] = createSignal(false)
  const [htmlMounted, setHtmlMounted] = createSignal(false)

  createRenderEffect(() => {
    void opts.loaded()
    void opts.documentKind()
    void opts.resetKey?.()
    setMarkdownApplied(false)
    setHtmlMounted(false)
  })

  createEffect(() => {
    void opts.loaded()
    void opts.resetKey?.()
    setOverlayVersion(v => v + 1)
  })

  const onStaticMount = (region: HTMLElement | undefined) => {
    batch(() => {
      opts.onStaticRegion?.(region)
      setHtmlMounted(Boolean(region))
      setOverlayVersion(v => v + 1)
    })
  }

  const onContentApplied = () => {
    batch(() => {
      setMarkdownApplied(true)
      setOverlayVersion(v => v + 1)
    })
  }

  const contentReady = (): boolean => {
    if (!opts.loaded())
      return false
    const kind = opts.documentKind()
    if (kind === 'markdown')
      return markdownApplied()
    if (kind === 'html')
      return htmlMounted()
    return true
  }

  return {
    overlayVersion,
    contentReady,
    onStaticMount,
    onContentApplied,
  }
}
