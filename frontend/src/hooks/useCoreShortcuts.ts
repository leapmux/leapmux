import type { Accessor } from 'solid-js'
import type { UserKeybindingOverride } from '~/lib/shortcuts/types'
import { createEffect, onCleanup } from 'solid-js'
import { isTauriApp, openWebInspector, quitApp, resetWebviewZoom, zoomInWebview, zoomOutWebview } from '~/api/platformBridge'
import { registerCommand } from '~/lib/shortcuts/commands'
import { setContext } from '~/lib/shortcuts/context'
import { activateBindings, slotKeybindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { getPlatform, isFirefox } from '~/lib/shortcuts/platform'
import { syncMacMenuAccelerator } from '~/lib/shortcuts/tauriAccelerator'

// FFI contract: must match OPEN_WEB_INSPECTOR_MENU_ID in desktop/rust/src/main.rs.
const OPEN_WEB_INSPECTOR_MENU_ID = 'open-web-inspector'
// FFI contract: must match QUIT_APP_MENU_ID in desktop/rust/src/main.rs.
const QUIT_APP_MENU_ID = 'quit-app'

function bindCoreShortcuts(overrides: readonly UserKeybindingOverride[]): void {
  const bindings = slotKeybindings('core', overrides)
  activateBindings(bindings, 'core')
  syncMacMenuAccelerator(OPEN_WEB_INSPECTOR_MENU_ID, 'app.openWebInspector', bindings)
  syncMacMenuAccelerator(QUIT_APP_MENU_ID, 'app.quit', bindings)
}

/**
 * Mounted at the App root so quit / web inspector / webview zoom work on
 * every route — including launcher and auth/setup routes that don't mount
 * AppShell. Owns the 'core' binding slot, disjoint from the 'workspace'
 * slot bound by useShortcuts.
 *
 * It binds the default keys. The App root is outside PreferencesProvider, so
 * the keys of the user come from `useCoreShortcutOverrides`.
 */
export function useCoreShortcuts(): void {
  const cleanups: (() => void)[] = []
  const cmd = (id: string, title: string, handler: () => void | Promise<void>) => {
    cleanups.push(registerCommand({ id, title, handler, category: 'App' }))
  }
  cmd('app.quit', 'Quit Application', () => quitApp())
  cmd('app.openWebInspector', 'Open Web Inspector', () => openWebInspector())
  cmd('app.zoomOutWebview', 'Zoom Out', () => zoomOutWebview())
  cmd('app.zoomInWebview', 'Zoom In', () => zoomInWebview())
  cmd('app.resetWebviewZoom', 'Actual Size', () => resetWebviewZoom())

  // Owned here (not in useShortcuts) because this hook always mounts first
  // and is needed for CORE_KEYBINDINGS' isDesktop when-clauses to evaluate.
  const desktop = isTauriApp()
  setContext('isDesktop', desktop)
  setContext('platform', getPlatform())
  setContext('isFirefoxWeb', !desktop && isFirefox())

  bindCoreShortcuts([])

  onCleanup(() => {
    unbindAll('core')
    for (const cleanup of cleanups)
      cleanup()
  })
}

/**
 * Applies the user's keys to the shortcuts of `useCoreShortcuts`, and brings
 * the default keys back when the preferences unmount, as in the launcher of
 * LeapMux Desktop. Call it inside PreferencesProvider.
 */
export function useCoreShortcutOverrides(customKeybindings: Accessor<readonly UserKeybindingOverride[]>): void {
  createEffect(() => bindCoreShortcuts(customKeybindings()))
  onCleanup(() => bindCoreShortcuts([]))
}
