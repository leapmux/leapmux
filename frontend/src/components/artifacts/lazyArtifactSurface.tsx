import type { Component } from 'solid-js'
import { createComponent, createEffect, createSignal, mergeProps, Show } from 'solid-js'
import { useDocumentVisibility } from '~/lib/documentVisibility'

export interface LazyArtifactSurfaceOptions<P extends { visible: boolean }> {
  load: () => Promise<Component<P>>
  loadingMessage: string
  unavailableMessage: string
  /** Keep the loaded surface mounted while hidden so document state survives tab switches. */
  keepMounted?: boolean
}

export function createLazyArtifactSurface<P extends { visible: boolean }>(
  options: LazyArtifactSurfaceOptions<P>,
): Component<P> {
  const [surface, setSurface] = createSignal<Component<P>>()
  let loading: Promise<unknown> | undefined

  function loadSurface() {
    loading ??= options.load().then((component) => {
      setSurface(() => component)
    }).finally(() => {
      loading = undefined
    })
    return loading
  }

  return function LazyArtifactSurface(props: P) {
    const [failed, setFailed] = createSignal(false)
    const [activated, setActivated] = createSignal(false)
    const pageVisible = useDocumentVisibility()
    const isVisible = () => props.visible && pageVisible()
    const surfaceProps = mergeProps(props, {
      get visible() {
        return isVisible()
      },
    }) as P

    createEffect(() => {
      if (isVisible()) {
        setActivated(true)
        if (surface() === undefined) {
          void loadSurface().catch(() => setFailed(true))
        }
      }
    })

    const shouldMount = () => options.keepMounted
      ? activated()
      : isVisible()

    return (
      <Show when={shouldMount()}>
        <div
          style={{
            display: 'contents',
            ...(isVisible()
              ? {}
              : {
                  'visibility': 'hidden',
                  'pointer-events': 'none',
                }),
          }}
          inert={!isVisible() || undefined}
        >
          <Show
            when={surface()}
            fallback={(
              <p role="status">
                {failed()
                  ? options.unavailableMessage
                  : options.loadingMessage}
              </p>
            )}
          >
            {component => createComponent(component(), surfaceProps)}
          </Show>
        </div>
      </Show>
    )
  }
}
