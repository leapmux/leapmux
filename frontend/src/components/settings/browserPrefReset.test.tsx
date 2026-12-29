import type { JSX } from 'solid-js'
import { render } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider, usePreferences } from '~/context/PreferencesContext'
import { loadBrowserPrefs } from '~/lib/browserPreferences'
import { KEY_BROWSER_PREFS, KEY_PREFERRED_EXTERNAL_APP, localStorageClearForTests, localStorageGet } from '~/lib/browserStorage'

import { buildBrowserReset } from './registry/settings'

const listUserSettings = vi.hoisted(() => vi.fn().mockResolvedValue({ descriptors: [], values: [] }))
vi.mock('~/api/clients', () => ({
  userClient: {
    listUserSettings,
    updateUserSetting: vi.fn(),
    resetUserSetting: vi.fn(),
  },
  authClient: {},
}))

type Prefs = ReturnType<typeof usePreferences>

function captureContext(): { get: () => Prefs } {
  let captured: Prefs | undefined
  function Capture(): JSX.Element {
    captured = usePreferences()
    return null
  }
  render(() => (
    <PreferencesProvider>
      <Capture />
    </PreferencesProvider>
  ))
  return {
    get: () => {
      if (!captured)
        throw new Error('Preferences context not yet captured')
      return captured
    },
  }
}

beforeEach(() => {
  localStorageClearForTests()
})

afterEach(() => {
  localStorageClearForTests()
})

describe('browserPrefReset', () => {
  it('returns every browser override to its sentinel default through the real context', () => {
    const ctx = captureContext()
    // One override per sentinel shape, plus dual habit toggles and a singleton-key override.
    ctx.get().dual.theme.setBrowser({ name: 'nord', mode: 'dark' }) // nullable
    ctx.get().dual.expandAgentThoughts.setBrowser(false) // nullable dual toggle
    ctx.get().dual.showHiddenMessages.setBrowser(true) // nullable dual toggle
    ctx.get().dual.steerOnSend.setBrowser(false) // nullable dual toggle
    ctx.get().dual.showDevtoolsReminders.setBrowser(false)
    ctx.get().dual.showComposerStatusBar.setBrowser(false) // nullable dual toggle
    ctx.get().dual.directoryPickerShowHidden.setBrowser(false) // nullable dual toggle
    ctx.get().dual.confirmUntrustedLinks.setBrowser(false) // nullable dual toggle
    ctx.get().dual.trustedLinkDomains.setBrowser([]) // nullable dual custom list
    ctx.get().setRevealAfterDownload(false) // default-on opt-out (browser-only)
    ctx.get().setDesktopNotifications(true) // default-off opt-in (browser-only)
    ctx.get().setPreferredExternalAppId('zed') // nullable, own key
    ctx.get().setDataAtLogOut('delete') // nullable, browser-only
    // A Desktop override too. These rows are hidden outside the desktop app,
    // but "Reset overrides" clears them all the same -- the reset walks the
    // registry rather than the visible rows, so a preference set on a desktop
    // install and then reset from a browser must still go.
    ctx.get().dual.trayEnabled.setBrowser(true)
    ctx.get().dual.trayOnClose.setBrowser('quit')
    ctx.get().dual.terminalSeeThrough.setBrowser(false)
    expect(loadBrowserPrefs().theme).toEqual({ name: 'nord', mode: 'dark' })
    expect(loadBrowserPrefs().trayOnClose).toBe('quit')
    expect(loadBrowserPrefs().directoryPickerShowHidden).toBe(false)
    expect(loadBrowserPrefs().confirmUntrustedLinks).toBe(false)
    expect(loadBrowserPrefs().trustedLinkDomains).toEqual([])
    expect(loadBrowserPrefs().revealAfterDownload).toBe(false)
    expect(loadBrowserPrefs().desktopNotifications).toBe(true)
    expect(loadBrowserPrefs().dataAtLogOut).toBe('delete')

    for (const action of buildBrowserReset(ctx.get()))
      action.reset()

    // Nullable / default-off / default-on keys are all DELETED, never set to
    // their default value explicitly.
    expect('theme' in loadBrowserPrefs()).toBe(false)
    expect('expandAgentThoughts' in loadBrowserPrefs()).toBe(false)
    expect('showHiddenMessages' in loadBrowserPrefs()).toBe(false)
    expect('steerOnSend' in loadBrowserPrefs()).toBe(false)
    expect(loadBrowserPrefs()).not.toHaveProperty('showDevtoolsReminders')
    expect('showComposerStatusBar' in loadBrowserPrefs()).toBe(false)
    expect('directoryPickerShowHidden' in loadBrowserPrefs()).toBe(false)
    expect('confirmUntrustedLinks' in loadBrowserPrefs()).toBe(false)
    expect('trustedLinkDomains' in loadBrowserPrefs()).toBe(false)
    expect('revealAfterDownload' in loadBrowserPrefs()).toBe(false)
    expect('desktopNotifications' in loadBrowserPrefs()).toBe(false)
    expect('dataAtLogOut' in loadBrowserPrefs()).toBe(false)
    expect('trayEnabled' in loadBrowserPrefs()).toBe(false)
    expect('trayOnClose' in loadBrowserPrefs()).toBe(false)
    expect('terminalSeeThrough' in loadBrowserPrefs()).toBe(false)
    expect(localStorageGet<string>(KEY_PREFERRED_EXTERNAL_APP)).toBeUndefined()

    // The signals fall back to their defaults.
    expect(ctx.get().theme()).toEqual({ name: 'default', mode: 'system' })
    expect(ctx.get().expandAgentThoughts()).toBe(true)
    expect(ctx.get().showHiddenMessages()).toBe(false)
    expect(ctx.get().steerOnSend()).toBe(true)
    expect(ctx.get().showDevtoolsReminders()).toBe(true)
    expect(ctx.get().showComposerStatusBar()).toBe(true)
    expect(ctx.get().directoryPickerShowHidden()).toBe(true)
    expect(ctx.get().confirmUntrustedLinks()).toBe(true)
    expect(ctx.get().trustedLinkDomains().length).toBeGreaterThan(0)
    expect(ctx.get().revealAfterDownload()).toBe(true)
    expect(ctx.get().desktopNotifications()).toBe(false)
    expect(ctx.get().dataAtLogOut()).toBe('ask')
    expect(ctx.get().preferredExternalAppId()).toBeUndefined()
    expect(ctx.get().trayEnabled()).toBe(false)
    expect(ctx.get().trayOnClose()).toBe('tray')

    // The consolidated blob itself survives (other fields would be kept).
    expect(localStorageGet(KEY_BROWSER_PREFS)).toBeDefined()
  })
})
