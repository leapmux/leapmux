import type { Component } from 'solid-js'
import { createSignal, For, Show } from 'solid-js'
import { MoreChoices } from '~/components/common/MoreChoices'
import { shellDefault } from '~/components/common/NewTabMenuItems.css'
import { split, splitLabel } from '~/components/common/splitButton.css'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { menuSectionHeader } from '~/styles/shared.css'

/**
 * Restarts a terminal that failed to start. The menu starts it with another
 * shell, for a failure that the shell itself causes.
 */
export const RestartTerminalButton: Component<{
  workerId: string
  onRestart: (shell?: string) => Promise<void>
}> = (props) => {
  let element: HTMLDivElement | undefined
  const [pending, setPending] = createSignal(false)
  // The Worker of this terminal, which can differ from the one of the active tab.
  const { shells, defaultShell } = useAvailableShells(() => props.workerId, () => true)
  const restart = async (shell?: string) => {
    if (pending())
      return
    setPending(true)
    try {
      await props.onRestart(shell)
    }
    finally {
      setPending(false)
    }
  }
  return (
    <div ref={(div) => { element = div }} class={split} role="group" aria-label="Restart Terminal">
      <button
        type="button"
        class="outline"
        classList={{ [splitLabel]: shells().length > 0 }}
        disabled={pending()}
        onClick={() => void restart()}
      >
        Restart Terminal
      </button>
      <Show when={shells().length > 0}>
        <MoreChoices
          label="Choose Another Shell"
          class="outline"
          disabled={pending()}
          testId="terminal-restart"
          anchor={() => element}
          align="start"
        >
          <li class={menuSectionHeader}>Restart With</li>
          <For each={shells()}>
            {shell => (
              <button type="button" role="menuitem" onClick={() => void restart(shell)}>
                <code>{shell}</code>
                <Show when={shell === defaultShell()}>
                  <span class={shellDefault}>(default)</span>
                </Show>
              </button>
            )}
          </For>
        </MoreChoices>
      </Show>
    </div>
  )
}
