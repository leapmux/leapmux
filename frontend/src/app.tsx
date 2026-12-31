import type { ParentComponent } from 'solid-js'
import { Router } from '@solidjs/router'
import { FileRoutes } from '@solidjs/start/router'
import { createEffect, createSignal, ErrorBoundary, getOwner, Match, onCleanup, onMount, runWithOwner, Show, Switch } from 'solid-js'
import { getRuntimeState, isTauriApp, platformBridge, refreshRuntimeState } from '~/api/platformBridge'
import { channelManager } from '~/api/workerRpc'
import { MentionActivationProvider } from '~/components/chat/markdownMentionChips'
import { ElevationPromptHost } from '~/components/common/ElevationPromptHost'
import { renderErrorFallback } from '~/components/common/ErrorFallback'
import { SetupGate } from '~/components/common/SetupGate'
import { SignInRecoveryGate } from '~/components/common/SignInRecoveryGate'
import { LauncherView } from '~/components/desktop/LauncherView'
import { LocalStopConfirmHost } from '~/components/desktop/LocalStopConfirmHost'
import { SshAuthDialogHost } from '~/components/desktop/SshAuthDialogHost'
import { AboutDialog } from '~/components/shell/AboutDialog'
import { DesktopMinimalChrome, DesktopRouteChrome } from '~/components/shell/DesktopChrome'
import { LogOutDialogHost } from '~/components/shell/LogOutDialogHost'
import { TroubleshootingDialog } from '~/components/shell/TroubleshootingDialog'
import { UserMenuDialogs } from '~/components/shell/UserMenu'
import {
  openDevtoolsFromNativeMenu,
  openPreferences,
  PreferencesAddress,
  setShowAboutDialog,
  setShowTroubleshootingDialog,
  showAboutDialog,
  showTroubleshootingDialog,
} from '~/components/shell/UserMenuState'
import { AuthProvider } from '~/context/AuthContext'
import { PreferencesProvider, usePreferences } from '~/context/PreferencesContext'
import {
  TAURI_EVENT_MENU_GO_BACK,
  TAURI_EVENT_MENU_GO_FORWARD,
  TAURI_EVENT_MENU_SHOW_ABOUT,
  TAURI_EVENT_MENU_SHOW_DEVELOPER_TOOLS,
  TAURI_EVENT_MENU_SHOW_PREFERENCES,
  TAURI_EVENT_MENU_SHOW_TROUBLESHOOTING,
} from '~/generated/contracts/desktop'
import { useCoreShortcutOverrides, useCoreShortcuts } from '~/hooks/useCoreShortcuts'
import { useDesktopLocalWorker } from '~/hooks/useDesktopLocalWorker'
import { useDesktopWindowBehavior } from '~/hooks/useDesktopWindowBehavior'
import { usePreferencesForIdentity } from '~/hooks/usePreferencesForIdentity'
import { initStorageCleanup, installStorageFlushListeners } from '~/lib/browserStorage'
import { resolveUiFontStack, setDiagramFonts } from '~/lib/diagramFontStore'
import { createLogger } from '~/lib/logger'
import { installStorageResetListener } from '~/lib/resetLocalStorage'
import { executeCommand, getCommand } from '~/lib/shortcuts/commands'
import { resolveSyntaxSelection, setSyntaxTheme } from '~/lib/syntaxThemeStore'
import { disableTextSubstitutions } from '~/lib/textInputBehavior'
// Importing this module is what starts the live theme: it builds its store in a
// root of its own, which paints <html> with the default palette at the OS
// polarity before any component renders, and owns the prefers-color-scheme
// subscription that keeps that answer live.
import { applyTheme, themeStore } from '~/lib/themeStore'
import { heightFull } from '~/styles/shared.css'
import { compactTreeIndentPx, TREE_INDENT_VAR } from '~/styles/tokens'
import { fileRoutesWithModuleLoading } from './routeModuleLoading'
import '~/lib/oat'
import '@knadh/oat/oat.min.css'
import '@knadh/oat/oat.min.js'
import './styles/dropdown-flip.css'
import './styles/global.css'

const log = createLogger('app')

/**
 * Syncs the resolved theme and font preferences from PreferencesContext
 * to the DOM.
 *
 * It is also the ONE component that sits inside both AuthProvider and
 * PreferencesProvider, so it hosts the work that needs the identity: seeding
 * the account-scoped device tier, and reloading the account settings after an
 * identity change. That trigger cannot live in PreferencesProvider itself:
 * `useAuth` throws without an AuthProvider, and the component tests that render
 * PreferencesProvider alone supply none.
 */
const PreferencesApplier: ParentComponent = (props) => {
  const preferences = usePreferences()

  usePreferencesForIdentity()

  useCoreShortcutOverrides(preferences.customKeybindings)

  // Keep the desktop shell's tray, window and login-item behaviour in step
  // with the resolved preferences. A no-op in a browser.
  useDesktopWindowBehavior()

  // Reconcile Desktop Distributed mode's opt-in local Worker once the user
  // account is adopted. A no-op in Solo mode and web browsers.
  useDesktopLocalWorker()

  // Push the resolved theme into the store that owns the live palette, so a
  // value arriving from either tier repaints. Until this runs, ~/lib/themeStore
  // shows the default palette at the OS polarity: it reads no storage, because
  // every stored theme is scoped to an account and this component is the first
  // point at which the app knows one.
  createEffect(() => {
    applyTheme(preferences.theme())
  })

  const resolvedUiFont = () => resolveUiFontStack(preferences.uiFontFamily())

  // Write `--ui-font-family` and `--mono-font-family` onto `<html>` alongside
  // `applyTheme` so `--font-sans`, `--font-mono`, `--pele-font`, and
  // `--pele-font-mono` (declared on `html` in `~/styles/global.css.ts`)
  // compute against the live user font preferences across `AppShell`, portaled
  // dialogs, and SVG export hosts, matching Pele's `OffscreenCanvas` metrics.
  createEffect(() => {
    const uiFont = preferences.uiFontFamily()
    const monoFont = preferences.monoFontFamily()
    const uiStack = resolveUiFontStack(uiFont)
    if (typeof document !== 'undefined') {
      const rootStyle = document.documentElement.style
      if (uiStack)
        rootStyle.setProperty('--ui-font-family', uiStack)
      else
        rootStyle.removeProperty('--ui-font-family')
      rootStyle.setProperty('--mono-font-family', monoFont)
    }
    setDiagramFonts(uiFont, monoFont)
  })

  // Every tree reads this value: the workspaces, the files, and the folder picker.
  createEffect(() => {
    if (typeof document === 'undefined')
      return
    if (preferences.compactIndentation())
      document.documentElement.style.setProperty(TREE_INDENT_VAR, `${compactTreeIndentPx}px`)
    else
      document.documentElement.style.removeProperty(TREE_INDENT_VAR)
  })

  onCleanup(() => {
    if (typeof document === 'undefined')
      return
    const rootStyle = document.documentElement.style
    rootStyle.removeProperty(TREE_INDENT_VAR)
    rootStyle.removeProperty('--ui-font-family')
    rootStyle.removeProperty('--mono-font-family')
  })

  // The syntax theme, which CSS alone cannot apply: syntax tokens carry per-theme
  // CSS variables from the active Zed themes, so a change loads the new themes,
  // commits `data-code-variant` and `data-code-polarity` atomically inside
  // `setSyntaxTheme`, drops token caches, updates the Pierre worker pool, and
  // triggers re-renders.
  createEffect(() => {
    const selection = resolveSyntaxSelection(
      preferences.syntaxTheme(),
      preferences.theme(),
      themeStore.systemMode(),
      themeStore.resolvedMode(),
    )
    void setSyntaxTheme(selection).catch((err: unknown) => {
      console.error('[app] the syntax theme failed to load; the code surface keeps the previous one:', err)
    })
  })

  return (
    <div style={{
      'height': '100%',
      'font-family': resolvedUiFont(),
    }}
    >
      {props.children}
    </div>
  )
}

/**
 * Wraps app content in desktop mode to prevent a brief flash of
 * BootSplash from AuthGuard while auth resolves. Starts at
 * opacity 0 and fades in after a short delay.
 */
const DesktopFadeIn: ParentComponent = (props) => {
  const [opacity, setOpacity] = createSignal(isTauriApp()
    ? 0
    : 1)

  onMount(() => {
    if (!isTauriApp())
      return
    // Delay slightly to let auth resolve before fading in.
    const timer = setTimeout(setOpacity, 150, 1)
    onCleanup(() => clearTimeout(timer))
  })

  return (
    <div style={{
      height: '100%',
      opacity: opacity(),
      transition: 'opacity var(--transition)',
    }}
    >
      {props.children}
    </div>
  )
}

export default function App() {
  const disposeStorageCleanup = initStorageCleanup()
  onCleanup(disposeStorageCleanup)

  // Browser storage writes behind, so a write issued in the last moments before
  // a reload or tab hide may still sit in the queue. Both `pagehide` and
  // `visibilitychange` (`hidden`) trigger a flush that opens a native
  // `IDBTransaction` synchronously whenever the database is already open.
  onMount(() => {
    onCleanup(installStorageFlushListeners())
    onCleanup(installStorageResetListener())
  })

  useCoreShortcuts()

  type DesktopState = 'loading' | 'launcher' | 'connected'
  const [desktopState, setDesktopState] = createSignal<DesktopState>(isTauriApp()
    ? 'loading'
    : 'connected')
  // Expose so "Switch Mode..." in the menu can reset without page reload.
  window.__leapmux_disconnectDesktop = () => {
    channelManager.closeAll()
    refreshRuntimeState().catch((err: unknown) => log.warn('Failed to refresh the desktop state', err))
    setDesktopState('launcher')
  }

  onMount(() => {
    disableTextSubstitutions(document)

    const handleFocusIn = (event: FocusEvent) => {
      const target = event.target
      if (target instanceof HTMLElement)
        disableTextSubstitutions(target)
    }

    document.addEventListener('focusin', handleFocusIn, true)
    onCleanup(() => document.removeEventListener('focusin', handleFocusIn, true))

    if (isTauriApp()) {
      // Track disposal so listener subscriptions that resolve *after* unmount
      // run `unlisten` eagerly — otherwise the owner is already disposed,
      // `onCleanup` becomes a silent no-op, and the native listener leaks.
      let disposed = false
      onCleanup(() => {
        disposed = true
      })
      const owner = getOwner()
      const registerListener = (event: string, handler: () => void) => {
        platformBridge.onEvent(event, handler)
          .then((unlisten) => {
            if (disposed)
              unlisten()
            else
              runWithOwner(owner, () => onCleanup(unlisten))
          })
          .catch((err: unknown) => log.warn(`onEvent(${event}) failed`, err))
      }
      registerListener(TAURI_EVENT_MENU_GO_BACK, () => {
        if (getCommand('app.goBack'))
          executeCommand('app.goBack', { source: 'menu' })
      })
      registerListener(TAURI_EVENT_MENU_GO_FORWARD, () => {
        if (getCommand('app.goForward'))
          executeCommand('app.goForward', { source: 'menu' })
      })
      registerListener(TAURI_EVENT_MENU_SHOW_ABOUT, () => setShowAboutDialog(true))
      registerListener(TAURI_EVENT_MENU_SHOW_DEVELOPER_TOOLS, openDevtoolsFromNativeMenu)
      registerListener(TAURI_EVENT_MENU_SHOW_PREFERENCES, () => openPreferences())
      registerListener(TAURI_EVENT_MENU_SHOW_TROUBLESHOOTING, () => setShowTroubleshootingDialog(true))

      getRuntimeState()
        .then((state) => {
          setDesktopState(state.connected ? 'connected' : 'launcher')
        })
        .catch(() => setDesktopState('launcher'))
    }
  })

  return (
    // The outermost error boundary. A retry of anything it catches -- the
    // providers, the launcher, the desktop chrome -- must rebuild all of them,
    // so its reset does re-run the auth bootstrap. The boundary inside the
    // router below exists so that a *route* fault never forces that rebuild.
    <ErrorBoundary fallback={renderErrorFallback}>
      <div class={heightFull}>
        <Switch>
          <Match when={desktopState() === 'connected'}>
            <DesktopFadeIn>
              <AuthProvider>
                <PreferencesProvider>
                  <PreferencesApplier>
                    <Router root={props => (
                      <MentionActivationProvider>
                        <DesktopRouteChrome>
                          {/* A render error in the route can reset its view without
                              resetting authentication, preferences, or channels. */}
                          <ErrorBoundary fallback={renderErrorFallback}>
                            {/* Setup applies to every route. Sign-in recovery
                                takes priority while an account is being resolved. */}
                            <SignInRecoveryGate>
                              <SetupGate>
                                {props.children}
                              </SetupGate>
                            </SignInRecoveryGate>
                          </ErrorBoundary>
                        </DesktopRouteChrome>
                        {/*
                          The app-wide dialogs, INSIDE the router and beside the
                          outlet rather than inside it.

                          Inside, because a dialog may link to a route: the
                          account panel points an unverified address at
                          /verify-email, and `<A>` throws outright without a
                          router context. Mounted outside the Router, that link
                          took the whole app to the error boundary the moment
                          the panel rendered it -- reachable only on a hub with
                          SMTP configured and an unverified account, which is
                          why it sat here unnoticed.

                          The dialogs sit beside the outlet and its error boundary.
                          They stay mounted across route changes and route resets.
                        */}
                        {/*
                          Preferences reads its open state and its section
                          from the ADDRESS, and this is what gives that state
                          a router. It renders nothing.

                          Here rather than in the shell: `openPreferences` is
                          a module-level function, and one of its callers is
                          the desktop menu item registered above, which runs
                          outside every Router. See `PREFERENCES_PARAM`.
                        */}
                        <PreferencesAddress />
                        <UserMenuDialogs />
                        {/*
                          The step-up prompt the transport opens, mounted ONCE for
                          the whole app. Here rather than in the panel that first
                          needed it: the elevation interceptor refuses on an RPC
                          from any surface, so a host inside one panel answers only
                          that panel's refusals. Inside AuthProvider, because the
                          form it renders reads the account to decide which factors
                          to offer.
                        */}
                        <ElevationPromptHost />
                        {/* Beside the outlet for the same reason: the menu of
                            the app and the page of a recovery link both sign out. */}
                        <LogOutDialogHost />
                      </MentionActivationProvider>
                    )}
                    >
                      {fileRoutesWithModuleLoading(FileRoutes())}
                    </Router>
                  </PreferencesApplier>
                </PreferencesProvider>
              </AuthProvider>
            </DesktopFadeIn>
          </Match>
          <Match when={desktopState() === 'launcher'}>
            <DesktopMinimalChrome>
              <LauncherView onConnected={() => setDesktopState('connected')} />
            </DesktopMinimalChrome>
          </Match>
        </Switch>
        <Show when={showAboutDialog()}>
          <AboutDialog onClose={() => setShowAboutDialog(false)} />
        </Show>
        <Show when={showTroubleshootingDialog()}>
          <TroubleshootingDialog onClose={() => setShowTroubleshootingDialog(false)} />
        </Show>
        <LocalStopConfirmHost />
        <SshAuthDialogHost />
      </div>
    </ErrorBoundary>
  )
}
