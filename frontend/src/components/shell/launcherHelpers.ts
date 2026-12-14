import type { Platform } from '~/lib/shortcuts/types'
import type { LaunchMode } from '~/stores/draftTabs.store'
import FileText from 'lucide-solid/icons/file-text'
import Globe from 'lucide-solid/icons/globe'
import Sparkles from 'lucide-solid/icons/sparkles'
import Terminal from 'lucide-solid/icons/terminal'
import { createEffect, onCleanup } from 'solid-js'
import { formatShortcut } from '~/lib/shortcuts/display'

/**
 * The prompt editor opens at 104px and grows to 320px before scrolling,
 * matching SetGoalDialog's ceiling while keeping the inline launcher compact.
 */
export const PROMPT_MIN_HEIGHT_PX = 104
export const PROMPT_MAX_HEIGHT_PX = 320

export const LAUNCH_MODE_ICONS = {
  agent: Sparkles,
  terminal: Terminal,
  browser: Globe,
  file: FileText,
} as const satisfies Record<LaunchMode, typeof Sparkles>

/** Format the Agent prompt shortcut hint for the active platform and Enter-key preference. */
export function formatLauncherSendHint(enterSends: boolean, platform?: Platform): string {
  const enter = formatShortcut('Enter', platform)
  return enterSends
    ? `${enter} to send · ${formatShortcut('Shift+Enter', platform)} for a new line`
    : `${formatShortcut('$mod+Enter', platform)} to send · ${enter} for a new line`
}

/** Format the Terminal initial-command shortcut hint for the active platform and command state. */
export function formatTerminalCommandHint(
  opts: { hasCommand: boolean, incomplete: boolean },
  platform?: Platform,
): string {
  const enter = formatShortcut('Enter', platform)
  if (opts.incomplete)
    return `${formatShortcut('$mod+Enter', platform)} to run · ${enter} for a new line`
  const action = opts.hasCommand
    ? 'to run'
    : 'to open'
  return `${enter} ${action} · ${formatShortcut('Shift+Enter', platform)} for a new line`
}

/** True when any non-tooltip popover (menu, picker, etc.) is currently open. */
export function hasOpenNonTooltipPopover(): boolean {
  return Boolean(document.querySelector('[popover]:popover-open:not([role="tooltip"])'))
}

/** Locate the active inline folder-selection cancel button inside a launcher container. */
export function findFolderCancelButton(container?: HTMLElement | null): HTMLButtonElement | null {
  return container?.querySelector<HTMLButtonElement>('[data-cancel-folder-selection]') ?? null
}

/** Register an imperative action callback with a parent ref prop and clear it on cleanup. */
export function useActionRef<T>(
  getRegister: () => ((fn: T | undefined) => void) | undefined,
  handler: T,
): void {
  createEffect(() => {
    const register = getRegister()
    if (!register)
      return
    register(handler)
    onCleanup(() => register(undefined))
  })
}
