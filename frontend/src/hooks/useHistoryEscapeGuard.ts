import type { HistoryHostGuardCallbacks } from './historyHostGuard'
import { onCleanup } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { isAltGrPress } from '~/lib/shortcuts/altGraph'
import { getContext } from '~/lib/shortcuts/context'
import { getStaticShortcutContext } from '~/lib/shortcuts/keybindings'
import { isFirefox } from '~/lib/shortcuts/platform'
import { isTypingContext, isTypingElement } from '~/lib/textInputBehavior'
import { dispatchHostHistoryStep } from './historyHostGuard'

function isTerminalFocused(e: KeyboardEvent): boolean {
  if (getContext('terminalFocused'))
    return true
  if (e.target instanceof Element && e.target.closest('.xterm') !== null)
    return true
  if (document.activeElement instanceof Element && document.activeElement.closest('.xterm') !== null)
    return true
  return false
}

function isTypingEventTarget(e: KeyboardEvent): boolean {
  return isTypingContext() || (e.target instanceof Element && isTypingElement(e.target))
}

function resolveEnv() {
  const ctx = getStaticShortcutContext()
  const isFirefoxWeb = typeof ctx.isFirefoxWeb === 'boolean'
    ? ctx.isFirefoxWeb
    : !isTauriApp() && isFirefox()
  return {
    mac: ctx.platform === 'mac',
    isFirefoxWeb,
  }
}

function matchUnhandledHostHistoryChord(e: KeyboardEvent): 'back' | 'forward' | null {
  const { mac, isFirefoxWeb } = resolveEnv()

  if ((e.key === 'BrowserBack' || e.key === 'BrowserForward') && !isFirefoxWeb)
    return e.key === 'BrowserBack' ? 'back' : 'forward'

  if (!mac) {
    if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight') && !isTerminalFocused(e))
      return e.key === 'ArrowLeft' ? 'back' : 'forward'
    return null
  }

  // macOS host browser history chords: Cmd+[/] and Cmd+Left/Right outside typing/terminal.
  if (e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey) {
    if (e.code === 'BracketLeft' || e.key === '[')
      return 'back'
    if (e.code === 'BracketRight' || e.key === ']')
      return 'forward'
    if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && !isTypingEventTarget(e) && !isTerminalFocused(e))
      return e.key === 'ArrowLeft' ? 'back' : 'forward'
  }
  return null
}

/**
 * Bubble-phase `window` keydown guard that prevents unhandled host navigation chords
 * from leaving `/` while preserving dialog/editor first refusal, handles narrow
 * non-printing `AltGr+ArrowLeft/Right` on non-macOS layouts, and closes topmost
 * Preferences on Back.
 */
export function useHistoryEscapeGuard(opts: HistoryHostGuardCallbacks<KeyboardEvent>): void {
  if (typeof window === 'undefined')
    return

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.defaultPrevented || isImeKeyEvent(e))
      return

    // Narrow AltGr+ArrowLeft/Right handler on non-macOS keyboards where Chromium
    // maps EF_ALTGR_DOWN + Arrow to browser history navigation.
    if (!resolveEnv().mac && isAltGrPress(e) && !e.shiftKey && !e.metaKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
      e.preventDefault()
      const dir = e.key === 'ArrowLeft' ? 'back' : 'forward'
      const canNavigate = !isTypingEventTarget(e) && !isTerminalFocused(e)
      dispatchHostHistoryStep(dir, e, opts, { allowNavigate: canNavigate })
      return
    }

    const hostDir = matchUnhandledHostHistoryChord(e)
    if (!hostDir)
      return
    e.preventDefault()
    dispatchHostHistoryStep(hostDir, e, opts, { allowNavigate: false })
  }

  window.addEventListener('keydown', onKeyDown, false)
  onCleanup(() => window.removeEventListener('keydown', onKeyDown, false))
}
