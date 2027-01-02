import { createMemo, For, Show } from 'solid-js'
import { parseBacktickSegments } from '~/lib/agentReadiness'

export function HintText(props: { text: string }) {
  const segments = createMemo(() => parseBacktickSegments(props.text))
  return (
    <For each={segments()}>
      {seg => (
        <Show when={seg.code} fallback={seg.text}>
          <code>{seg.text}</code>
        </Show>
      )}
    </For>
  )
}
