import type { Accessor } from 'solid-js'
import { createEffect, createSignal, on } from 'solid-js'
import { resolveStack } from '~/lib/resolveStack'
import { createGuardedFetch } from './createGuardedFetch'

/** Show the current raw stack until its source locations have resolved. */
export function useResolvedStack(rawStack: Accessor<string | undefined>, onError?: (err: unknown) => void) {
  const [resolved, setResolved] = createSignal<{ raw: string, text: string }>()
  const resolver = createGuardedFetch<string, string>({
    fetch: resolveStack,
    applySuccess: (text, raw) => setResolved({ raw, text }),
    ...(onError
      ? { onError }
      : {}),
  })
  createEffect(on(rawStack, (raw) => {
    setResolved(undefined)
    void resolver.run(raw || null)
  }))
  return () => {
    const raw = rawStack()
    const current = resolved()
    return current && current.raw === raw
      ? current.text
      : raw
  }
}
