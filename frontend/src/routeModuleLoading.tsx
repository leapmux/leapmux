import type { RouteDefinition, RouteSectionProps } from '@solidjs/router'
import { createSignal, onMount, Show } from 'solid-js'
import { BootSplash } from '~/components/common/BootSplash'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'

type RouteComponent = NonNullable<RouteDefinition['component']>

type PreloadableRouteComponent = RouteComponent & {
  preload: () => Promise<{ default: RouteComponent }>
}

type SolidStartFileRoute = Omit<RouteDefinition, 'component' | 'children'> & {
  component?: PreloadableRouteComponent
  children?: SolidStartFileRoute | SolidStartFileRoute[]
}

/**
 * Resolve SolidStart's route module before mounting its view. The splash
 * depends only on the import, so pending data inside a mounted route cannot
 * remove it from the DOM.
 */
function withModuleLoading(component: PreloadableRouteComponent): RouteComponent {
  let loaded: RouteComponent | undefined

  const load = async () => {
    if (!loaded)
      loaded = (await component.preload()).default
    return loaded
  }

  const Route = (props: RouteSectionProps) => {
    const [resolved, setResolved] = createSignal(loaded)
    const [failure, setFailure] = createSignal<{ cause: unknown }>()
    const fetch = createGuardedFetch<void, RouteComponent>({
      fetch: load,
      applySuccess: view => setResolved(() => view),
      onError: cause => setFailure({ cause }),
    })
    onMount(() => {
      if (!resolved())
        void fetch.run()
    })

    const view = () => {
      const error = failure()
      if (error)
        throw error.cause
      return resolved()
    }

    return (
      <Show when={view()} keyed fallback={<BootSplash />}>
        {View => <View {...props} />}
      </Show>
    )
  }

  // The router also calls preload for navigation intent. The mounted route
  // reports import failures through its error boundary.
  const preload = () => {
    void load().catch(() => {})
  }
  return Object.assign(Route, { preload })
}

// SolidStart wraps every FileRoutes component in Solid lazy. Its preload
// already shares the import promise and lets a later call retry a failure.
export function fileRoutesWithModuleLoading(routes: readonly SolidStartFileRoute[]): RouteDefinition[] {
  return routes.map(({ component, children, ...route }) => ({
    ...route,
    ...(component && {
      component: withModuleLoading(component),
    }),
    ...(children && {
      children: fileRoutesWithModuleLoading(Array.isArray(children)
        ? children
        : [children]),
    }),
  }))
}
