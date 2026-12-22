import type { Platform } from '~/lib/shortcuts/types'
import { afterEach, beforeEach } from 'vitest'
import { registerCommand, resetCommands } from '~/lib/shortcuts/commands'
import { resetContext, setContext } from '~/lib/shortcuts/context'
import { CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { activateBindings, unbindAll } from '~/lib/shortcuts/keybindings'

export interface KeyPressResult {
  /** The commands that the key press ran. */
  ran: string[]
  /** Whether a shortcut took the key from the page. */
  prevented: boolean
}

/**
 * Activate every default shortcut for each test of the calling file, over an
 * agent tab of LeapMux Desktop. Return a function that sends one `keydown`.
 *
 * Call `stubKeyboardPlatform(platform)` from `vi.hoisted` first.
 */
export function withDefaultShortcuts(platform: Platform): (init: KeyboardEventInit) => KeyPressResult {
  let ran: string[] = []

  beforeEach(() => {
    setContext('platform', platform)
    setContext('isDesktop', true)
    setContext('activeTabType', 'agent')
    for (const { command } of [CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS].flat()) {
      registerCommand({
        id: command,
        title: command,
        handler: () => void ran.push(command),
      })
    }
    activateBindings(CORE_KEYBINDINGS, 'core')
    activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
  })

  afterEach(() => {
    unbindAll()
    resetCommands()
    resetContext()
  })

  return (init) => {
    ran = []
    const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
    document.body.dispatchEvent(event)
    return { ran, prevented: event.defaultPrevented }
  }
}
