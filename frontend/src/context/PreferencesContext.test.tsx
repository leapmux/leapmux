import type { JSX } from 'solid-js'
import type { GoldenKey } from '~/test-support/accountSchema'
import { Code, ConnectError } from '@connectrpc/connect'
import { render, waitFor } from '@solidjs/testing-library'
import { createEffect, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider, usePreferences } from '~/context/PreferencesContext'
import { START_MINIMIZED_MINIMIZED, START_MINIMIZED_WINDOW, TRAY_ON_CLOSE_QUIT, TRAY_ON_CLOSE_TRAY, TRAY_ON_MINIMIZE_TASKBAR, TRAY_ON_MINIMIZE_TRAY } from '~/generated/contracts/desktop'
import { MAX_TRUSTED_LINK_DOMAINS } from '~/generated/contracts/trusted-links'
import {
  SETTING_DIFF_VIEW_DEFAULT,
  SETTING_QUAKE_ANIMATION_MS_DEFAULT,
  SETTING_QUAKE_ORIENTATION_DEFAULT,
  SETTING_QUAKE_SIZE_PERCENT_DEFAULT,
  SETTING_TERMINAL_BACKGROUND_OPACITY_DEFAULT,
  SETTING_TERMINAL_FONT_SIZE_DEFAULT,
  SETTING_TURN_END_SOUND_DEFAULT,
  SETTING_TURN_END_SOUND_VOLUME_DEFAULT,
} from '~/generated/contracts/user-settings'
import { loadBrowserPrefs } from '~/lib/browserPreferences'
import { accountStorageKey, deleteAccountData, deliverStorageChangeForTests, KEY_BROWSER_PREFS, KEY_PREFERRED_EXTERNAL_APP, localStorageClearForTests, localStorageGet, localStorageRemove, localStorageSet, resetStorageAccountForTests, setStorageAccountForTests, storageAccountFor, storedKeyFor, TEST_HUB } from '~/lib/browserStorage'
import { kvWriteEpoch } from '~/lib/browserStorageDb'
import { buildFontFamily } from '~/lib/fontStack'
import { clearAccountStateBusForTest, emitUserSettingsPush } from '~/lib/sync/accountStateBus'
import { laneClientId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { applyTheme, DEFAULT_THEME_VALUE, themeStore } from '~/lib/themeStore'
import { goldenAccountSchema } from '~/test-support/accountSchema'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'

// Mock the user settings API: ListUserSettings returns no values (every
// account key stays at its default), and the write RPCs succeed with an echo
// of the effective value unless a test overrides them.
const listUserSettings = vi.hoisted(() => vi.fn().mockResolvedValue({ descriptors: [], values: [] }))
const updateUserSetting = vi.hoisted(() => vi.fn().mockResolvedValue({}))
const resetUserSetting = vi.hoisted(() => vi.fn().mockResolvedValue({}))
const showWarnToast = vi.hoisted(() => vi.fn())

vi.mock('~/api/clients', () => ({
  userClient: {
    listUserSettings,
    updateUserSetting,
    resetUserSetting,
  },
  authClient: {},
}))

vi.mock('~/components/common/Toast', () => ({
  showWarnToast,
}))

/** Let every already-settled promise chain run to completion. */
function flushMicrotasks(): Promise<void> {
  return new Promise(resolve => setTimeout(resolve, 0))
}

/** A SettingValue-shaped object for seeding listUserSettings responses. */
function settingValue(key: string, effectiveJson: string, customized = false) {
  return {
    key,
    effectiveJson,
    customized,
    valueJson: effectiveJson,
    secretSet: {},
  }
}

type Prefs = ReturnType<typeof usePreferences>

function captureContext(): { get: () => Prefs } {
  let prefs: Prefs | undefined
  function Capture(): JSX.Element {
    prefs = usePreferences()
    return null
  }
  render(() => (
    <PreferencesProvider>
      <Capture />
    </PreferencesProvider>
  ))
  return {
    get: () => {
      if (!prefs)
        throw new Error('Preferences context not yet captured')
      return prefs
    },
  }
}

beforeEach(() => {
  resetTabInstanceIdForTest()
  localStorageClearForTests()
  listUserSettings.mockClear().mockResolvedValue({ descriptors: [], values: [] })
  updateUserSetting.mockClear().mockResolvedValue({})
  resetUserSetting.mockClear().mockResolvedValue({})
  showWarnToast.mockClear()
  // Return the live theme store to its default, so one case's device write
  // cannot decide what the next case starts from.
  applyTheme({ name: 'default', mode: 'system' })
})

afterEach(() => {
  clearAccountStateBusForTest()
  localStorageClearForTests()
})

describe('PreferencesContext — browser-level theme override', () => {
  const DARK_NORD = { name: 'nord', mode: 'dark' } as const
  const DEFAULTS = { name: 'default', mode: 'system' } as const

  it('starts with no browser-level override when nothing is stored', () => {
    const ctx = captureContext()
    expect(ctx.get().dual.theme.browser()).toBeNull()
    // Theme should resolve to the hardcoded account default.
    expect(ctx.get().theme()).toEqual(DEFAULTS)
  })

  it('persists a browser-level theme to storage', () => {
    const ctx = captureContext()
    ctx.get().dual.theme.setBrowser({ ...DARK_NORD })

    expect(ctx.get().dual.theme.browser()).toEqual(DARK_NORD)
    expect(ctx.get().theme()).toEqual(DARK_NORD)
    expect(loadBrowserPrefs().theme).toEqual(DARK_NORD)
  })

  it('persists the palette and the mode together, as one document', () => {
    // The two halves are one override unit. Storing them apart would let a
    // device pin the palette while the account still decided the mode, which
    // no control in the app can express.
    const ctx = captureContext()
    ctx.get().dual.theme.setBrowser({ name: 'catppuccin', mode: 'light' })

    expect(loadBrowserPrefs().theme).toEqual({ name: 'catppuccin', mode: 'light' })
  })

  it('clearing the browser theme removes the key from the consolidated prefs blob', () => {
    const ctx = captureContext()
    ctx.get().dual.theme.setBrowser({ ...DARK_NORD })
    expect(loadBrowserPrefs().theme).toEqual(DARK_NORD)

    ctx.get().dual.theme.setBrowser(null)
    expect(ctx.get().dual.theme.browser()).toBeNull()
    // The serialized blob should not have a `theme` field after clearing.
    expect('theme' in loadBrowserPrefs()).toBe(false)
  })

  it('falls back to account default once the browser override is cleared', () => {
    const ctx = captureContext()
    ctx.get().dual.theme.setBrowser({ ...DARK_NORD })
    expect(ctx.get().theme()).toEqual(DARK_NORD)

    ctx.get().dual.theme.setBrowser(null)
    expect(ctx.get().theme()).toEqual(DEFAULTS)
  })

  it('hydrates the browser theme from storage on provider mount (simulated reload)', () => {
    // Pre-seed the store with a preference and mount fresh.
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { ...DARK_NORD },
    })
    const ctx = captureContext()
    expect(ctx.get().dual.theme.browser()).toEqual(DARK_NORD)
    expect(ctx.get().theme()).toEqual(DARK_NORD)
  })

  it('degrades a stored theme per FIELD, keeping the half that is still valid', () => {
    // A palette written by a NEWER build is the ordinary way this happens. The
    // mode beside it is untouched and must survive, or downgrading costs the
    // user their dark mode as well as their palette.
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'not-a-theme-in-this-build', mode: 'dark' },
    })
    const ctx = captureContext()
    expect(ctx.get().theme()).toEqual({ name: 'default', mode: 'dark' })
  })

  it('treats a non-document stored theme as no override at all', () => {
    // The shape `theme` held before it carried a palette name. It must read as
    // "nothing stored here", so the account tier can still win -- not as an
    // override that pins the theme to a default nobody chose.
    localStorageSet(KEY_BROWSER_PREFS, { theme: 'dark' as unknown as { name: string } })
    const ctx = captureContext()
    expect(ctx.get().dual.theme.browser()).toBeNull()
    expect(ctx.get().theme()).toEqual(DEFAULTS)
  })

  it('paints the resolved theme as soon as a device write lands', () => {
    // ~/lib/themeStore owns the live palette, and a device-tier write must
    // reach it at once rather than waiting for the next render pass.
    const ctx = captureContext()
    ctx.get().dual.theme.setBrowser({ ...DARK_NORD })
    expect(themeStore.theme()).toEqual(DARK_NORD)
    expect(themeStore.resolvedMode()).toBe('dark')

    ctx.get().dual.theme.setBrowser(null)
    // Clearing falls back to the account default, which is "system".
    expect(themeStore.theme()).toEqual(DEFAULTS)
  })
})

// The terminal theme is a SECOND appearance choice. It defaults to Default Dark
// while still letting the user choose `match-ui` to follow the app.
describe('PreferencesContext — terminal theme override', () => {
  const DEFAULT_DARK = { name: 'default', mode: 'dark' } as const
  const MATCH_BOTH = { name: 'match-ui', mode: 'match-ui' } as const

  it('defaults terminals to Default Dark and syntax highlighting to Match UI', () => {
    const ctx = captureContext()
    expect(ctx.get().terminalTheme()).toEqual(DEFAULT_DARK)
    expect(ctx.get().syntaxTheme()).toEqual(MATCH_BOTH)
  })

  it('stores a palette and a mode that differ from the UI, or Match UI', () => {
    const ctx = captureContext()
    ctx.get().dual.theme.setBrowser({ name: 'catppuccin', mode: 'light' })
    ctx.get().dual.terminalTheme.setBrowser({ name: 'nord', mode: 'dark' })

    expect(ctx.get().theme()).toEqual({ name: 'catppuccin', mode: 'light' })
    expect(ctx.get().terminalTheme()).toEqual({ name: 'nord', mode: 'dark' })
    expect(loadBrowserPrefs().terminalTheme).toEqual({ name: 'nord', mode: 'dark' })

    ctx.get().dual.terminalTheme.setBrowser(MATCH_BOTH)
    expect(ctx.get().terminalTheme()).toEqual(MATCH_BOTH)
    expect(loadBrowserPrefs().terminalTheme).toEqual(MATCH_BOTH)
  })

  it('reads a stored mixed document back as one decision', () => {
    // The two halves are ONE choice -- one entry in one palette list -- so a
    // document carrying the sentinel in one half only is repaired on the way
    // in. The name decides, because it is the half a user picks deliberately.
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'gruvbox', mode: 'match-ui' },
    })
    expect(captureContext().get().terminalTheme()).toEqual({ name: 'gruvbox', mode: 'system' })

    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'match-ui', mode: 'dark' },
    })
    expect(captureContext().get().terminalTheme()).toEqual(MATCH_BOTH)
  })

  it('degrades an unresolvable palette to match-ui, not to one nobody chose', () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'from-the-future', mode: 'sepia' },
    })
    const ctx = captureContext()
    expect(ctx.get().terminalTheme()).toEqual(MATCH_BOTH)
  })

  it('treats the pre-split scalar shape as no override at all', () => {
    // `terminal_theme` used to be the bare string 'match-ui' | 'dark' | 'light'.
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: 'dark' as unknown as { name: string },
      syntaxTheme: 'dark' as unknown as { name: string },
    })
    const ctx = captureContext()
    expect(ctx.get().dual.terminalTheme.browser()).toBeNull()
    expect(ctx.get().terminalTheme()).toEqual(DEFAULT_DARK)
    expect(ctx.get().dual.syntaxTheme.browser()).toBeNull()
    expect(ctx.get().syntaxTheme()).toEqual(MATCH_BOTH)
  })

  it('hydrates an account Match UI terminal theme and resets back to Default Dark', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('terminal_theme', JSON.stringify(MATCH_BOTH), true),
      ],
    })
    resetUserSetting.mockResolvedValue({
      value: settingValue('terminal_theme', JSON.stringify(DEFAULT_DARK), false),
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().terminalTheme()).toEqual(MATCH_BOTH))
    expect(ctx.get().dual.terminalTheme.customized()).toBe(true)

    await ctx.get().dual.terminalTheme.reset()
    await waitFor(() => expect(ctx.get().terminalTheme()).toEqual(DEFAULT_DARK))
    expect(ctx.get().dual.terminalTheme.customized()).toBe(false)
  })
})

describe('PreferencesContext — browser-level diff view override', () => {
  it('starts with no browser-level override and resolves to the account default', () => {
    const ctx = captureContext()
    expect(ctx.get().dual.diffView.browser()).toBeNull()
    expect(ctx.get().diffView()).toBe('unified')
  })

  it('round-trips browser-level "unified" through storage', () => {
    const ctx = captureContext()
    ctx.get().dual.diffView.setBrowser('unified')
    expect(ctx.get().dual.diffView.browser()).toBe('unified')
    expect(loadBrowserPrefs().diffView).toBe('unified')
    expect(ctx.get().diffView()).toBe('unified')
  })

  it('round-trips browser-level "split" through storage', () => {
    const ctx = captureContext()
    ctx.get().dual.diffView.setBrowser('split')
    expect(ctx.get().dual.diffView.browser()).toBe('split')
    expect(loadBrowserPrefs().diffView).toBe('split')
    expect(ctx.get().diffView()).toBe('split')
  })

  it('clearing the browser diff view removes the key from the consolidated prefs blob', () => {
    const ctx = captureContext()
    ctx.get().dual.diffView.setBrowser('split')
    expect(loadBrowserPrefs().diffView).toBe('split')

    ctx.get().dual.diffView.setBrowser(null)
    expect(ctx.get().dual.diffView.browser()).toBeNull()
    expect('diffView' in loadBrowserPrefs()).toBe(false)
  })

  it('hydrates the browser diff view from storage on provider mount', () => {
    localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
    const ctx = captureContext()
    expect(ctx.get().dual.diffView.browser()).toBe('split')
    expect(ctx.get().diffView()).toBe('split')
  })
})

describe('PreferencesContext — multiple prefs in one blob', () => {
  it('writes multiple browser overrides to a single consolidated key', () => {
    const ctx = captureContext()
    ctx.get().dual.turnEndSound.setBrowser('none')
    ctx.get().dual.diffView.setBrowser('split')
    ctx.get().dual.turnEndSound.setBrowser('none')

    const prefs = loadBrowserPrefs()
    expect(prefs.turnEndSound).toBe('none')
    expect(prefs.diffView).toBe('split')
    expect(prefs.turnEndSound).toBe('none')
  })

  it('clearing one pref does not clear the others', () => {
    const ctx = captureContext()
    ctx.get().dual.turnEndSound.setBrowser('none')
    ctx.get().dual.diffView.setBrowser('split')

    ctx.get().dual.diffView.setBrowser(null)
    const prefs = loadBrowserPrefs()
    expect(prefs.turnEndSound).toBe('none')
    expect('diffView' in prefs).toBe(false)
  })
})

describe('PreferencesContext — revealAfterDownload (default-on)', () => {
  // The save flow asks the OS to "reveal in Finder/Explorer" after
  // writing. Most users want it; we only persist an explicit `false`
  // when the user opts out — `undefined` is implicit consent.
  it('defaults to true when nothing is stored', () => {
    const ctx = captureContext()
    expect(ctx.get().revealAfterDownload()).toBe(true)
    // Nothing serialized while no opt-out has happened.
    expect('revealAfterDownload' in loadBrowserPrefs()).toBe(false)
  })

  it('opts out by persisting `false` to the consolidated prefs blob', () => {
    const ctx = captureContext()
    ctx.get().setRevealAfterDownload(false)
    expect(ctx.get().revealAfterDownload()).toBe(false)
    expect(loadBrowserPrefs().revealAfterDownload).toBe(false)
  })

  it('opts back in by clearing the key from the blob (not storing `true`)', () => {
    const ctx = captureContext()
    ctx.get().setRevealAfterDownload(false)
    expect(loadBrowserPrefs().revealAfterDownload).toBe(false)

    ctx.get().setRevealAfterDownload(true)
    expect(ctx.get().revealAfterDownload()).toBe(true)
    // Default-on prefs round-trip the absence of the key, not `true`.
    expect('revealAfterDownload' in loadBrowserPrefs()).toBe(false)
  })

  it('hydrates a stored `false` from storage on provider mount', () => {
    localStorageSet(KEY_BROWSER_PREFS, { revealAfterDownload: false })
    const ctx = captureContext()
    expect(ctx.get().revealAfterDownload()).toBe(false)
  })

  it('does not interact with other persisted prefs in the same blob', () => {
    const ctx = captureContext()
    ctx.get().dual.turnEndSound.setBrowser('none')
    ctx.get().setRevealAfterDownload(false)
    expect(loadBrowserPrefs().turnEndSound).toBe('none')
    expect(loadBrowserPrefs().revealAfterDownload).toBe(false)

    // Opting back in must not clobber the turn-end sound.
    ctx.get().setRevealAfterDownload(true)
    expect(loadBrowserPrefs().turnEndSound).toBe('none')
    expect('revealAfterDownload' in loadBrowserPrefs()).toBe(false)
  })

  it('round-trips desktopNotifications in browser prefs', () => {
    const ctx = captureContext()
    expect(ctx.get().desktopNotifications()).toBe(false)
    ctx.get().setDesktopNotifications(true)
    expect(loadBrowserPrefs().desktopNotifications).toBe(true)
    ctx.get().setDesktopNotifications(false)
    expect('desktopNotifications' in loadBrowserPrefs()).toBe(false)
  })

  it('defaults showComposerStatusBar to true and supports browser overrides', () => {
    const ctx = captureContext()
    expect(ctx.get().showComposerStatusBar()).toBe(true)
    expect(ctx.get().dual.showComposerStatusBar.browser()).toBeNull()

    ctx.get().dual.showComposerStatusBar.setBrowser(false)
    expect(ctx.get().showComposerStatusBar()).toBe(false)
    expect(loadBrowserPrefs().showComposerStatusBar).toBe(false)

    ctx.get().dual.showComposerStatusBar.setBrowser(null)
    expect(ctx.get().showComposerStatusBar()).toBe(true)
    expect('showComposerStatusBar' in loadBrowserPrefs()).toBe(false)
  })

  it('turns see-through terminals on by default, and lets a device turn them off', () => {
    const ctx = captureContext()
    expect(ctx.get().terminalSeeThrough()).toBe(true)

    ctx.get().dual.terminalSeeThrough.setBrowser(false)
    expect(ctx.get().terminalSeeThrough()).toBe(false)
    expect(loadBrowserPrefs().terminalSeeThrough).toBe(false)
    expect(captureContext().get().terminalSeeThrough()).toBe(false)

    ctx.get().dual.terminalSeeThrough.setBrowser(null)
    expect(ctx.get().terminalSeeThrough()).toBe(true)
    expect('terminalSeeThrough' in loadBrowserPrefs()).toBe(false)
  })

  it('indents the trees less for the account, and lets a device keep the usual indent', async () => {
    expect(captureContext().get().compactIndentation(), 'the default').toBe(false)
    listUserSettings.mockResolvedValue({ descriptors: [], values: [settingValue('compact_indentation', 'true', true)] })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().compactIndentation()).toBe(true))
    ctx.get().dual.compactIndentation.setBrowser(false)
    expect(ctx.get().compactIndentation()).toBe(false)
    expect(loadBrowserPrefs().compactIndentation).toBe(false)
    ctx.get().dual.compactIndentation.setBrowser(null)
    expect(ctx.get().compactIndentation()).toBe(true)
    expect('compactIndentation' in loadBrowserPrefs()).toBe(false)
  })

  it('turns see-through terminals off for the account, and lets a device turn them on', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('terminal_see_through', 'false', true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().terminalSeeThrough()).toBe(false))
    ctx.get().dual.terminalSeeThrough.setBrowser(true)
    expect(ctx.get().terminalSeeThrough()).toBe(true)
  })

  it('hydrates a stored `false` override for showComposerStatusBar from storage', () => {
    localStorageSet(KEY_BROWSER_PREFS, { showComposerStatusBar: false })
    const ctx = captureContext()
    expect(ctx.get().dual.showComposerStatusBar.browser()).toBe(false)
    expect(ctx.get().showComposerStatusBar()).toBe(false)
  })

  it('defaults steerOnSend to true and supports browser overrides', () => {
    const ctx = captureContext()
    expect(ctx.get().steerOnSend()).toBe(true)
    expect(ctx.get().dual.steerOnSend.browser()).toBeNull()

    ctx.get().dual.steerOnSend.setBrowser(false)
    expect(ctx.get().steerOnSend()).toBe(false)
    expect(loadBrowserPrefs().steerOnSend).toBe(false)

    ctx.get().dual.steerOnSend.setBrowser(null)
    expect(ctx.get().steerOnSend()).toBe(true)
    expect('steerOnSend' in loadBrowserPrefs()).toBe(false)
  })

  it('hydrates a stored `false` override for steerOnSend from storage', () => {
    localStorageSet(KEY_BROWSER_PREFS, { steerOnSend: false })
    const ctx = captureContext()
    expect(ctx.get().dual.steerOnSend.browser()).toBe(false)
    expect(ctx.get().steerOnSend()).toBe(false)
  })
})

describe('PreferencesContext — reload from API', () => {
  it('runs reload() on mount without throwing when the API returns no values', async () => {
    // The default mock returns empty lists. Provider should tolerate that
    // without throwing and signal values should remain at defaults.
    const ctx = captureContext()
    await waitFor(() => {
      expect(ctx.get().turnEndSound()).toBe('ding-dong')
    })
  })

  it('parses each SettingValue.effectiveJson into per-key account signals', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('theme', '{"name":"nord","mode":"dark"}'),
        settingValue('turn_end_sound', '"none"'),
        settingValue('ui_fonts', '{"enabled":true,"fonts":["Inter"]}'),
        settingValue('mono_fonts', '{"enabled":false,"fonts":[]}'),
        settingValue('diff_view', '"split"'),
        settingValue('turn_end_sound', '"none"'),
        settingValue('turn_end_sound_volume', '42'),
        settingValue('debug_logging', 'true'),
        settingValue('keybindings', '[{"key":"$mod+k","command":"chat.sendMessage"}]', true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => {
      expect(ctx.get().dual.theme.account()).toEqual({ name: 'nord', mode: 'dark' })
    })
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')
    expect(ctx.get().dual.uiFonts.account()).toEqual({
      enabled: true,
      fonts: ['Inter'],
    })
    expect(ctx.get().dual.monoFonts.account()).toEqual({ enabled: false, fonts: [] })
    expect(ctx.get().dual.diffView.account()).toBe('split')
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')
    expect(ctx.get().dual.turnEndSoundVolume.account()).toBe(42)
    expect(ctx.get().dual.debugLogging.account()).toBe(true)
    expect(ctx.get().customKeybindings()).toEqual([
      { key: '$mod+k', command: 'chat.sendMessage' },
    ])
    expect(ctx.get().accountCustomized().keybindings).toBe(true)
    expect(ctx.get().accountCustomized().turn_end_sound).toBe(false)
  })

  it('keeps defaults for values whose effectiveJson is empty or malformed', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', ''),
        settingValue('debug_logging', 'not-json{'),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => {
      expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')
    })
    expect(ctx.get().dual.debugLogging.account()).toBe(false)
  })
})

describe('PreferencesContext — per-key account writes', () => {
  it.each([false, true])('restores the confirmed value and customization after overlapping writes: %s', async (firstSucceeds) => {
    const key = 'terminal_font_size'
    const firstReply = deferred<{ value: ReturnType<typeof settingValue> }>()
    const secondReply = deferred<{ value: ReturnType<typeof settingValue> }>()
    updateUserSetting.mockReturnValueOnce(firstReply.promise).mockReturnValueOnce(secondReply.promise)
    const size = captureContext().get().dual.terminalFontSize
    const first = size.setAccount(15).catch((error: unknown) => error)
    const second = size.setAccount(16)
    if (firstSucceeds) {
      firstReply.resolve({
        value: settingValue(key, '15', true),
      })
    }
    else {
      firstReply.reject(new Error('First write refused'))
    }
    await first
    const duringSecond = size.account()
    secondReply.reject(new Error('Second write refused'))
    await expect(second).rejects.toThrow('Second write refused')

    expect(duringSecond).toBe(16)
    expect(size.account()).toBe(firstSucceeds ? 15 : 14)
    expect(size.customized()).toBe(firstSucceeds)
  })

  it('writes the partial as JSON and applies the server effective value on success', async () => {
    updateUserSetting.mockResolvedValue({
      value: settingValue('turn_end_sound', '"none"', true),
    })
    const ctx = captureContext()

    await expect(ctx.get().updateUserSetting('turn_end_sound', 'none')).resolves.toBeUndefined()
    expect(updateUserSetting).toHaveBeenCalledWith({
      key: 'turn_end_sound',
      partialJson: '"none"',
      clientId: laneClientId('prefs'),
      clientSeq: 1n,
    })
    await waitFor(() => expect(ctx.get().dual.turnEndSound.account()).toBe('none'))
    await waitFor(() => expect(ctx.get().accountCustomized().turn_end_sound).toBe(true))
  })

  // The setter REJECTS rather than resolving false: SettingRow catches a
  // rejected `set` and renders the reason under the control, so a refused
  // write no longer reverts with nothing said.
  it('reverts the optimistic value AND rejects when the write is refused', async () => {
    updateUserSetting.mockRejectedValue(new Error('network down'))
    const ctx = captureContext()

    const pending = ctx.get().dual.turnEndSound.setAccount('none')
    // The optimistic value shows immediately, then the rejection reverts it.
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')
    await expect(pending).rejects.toThrow(/network down|Failed to save/)
    expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')
  })

  it('stringifies object partials and whole arrays verbatim', async () => {
    const ctx = captureContext()
    await ctx.get().updateUserSetting('ui_fonts', { enabled: true })
    expect(updateUserSetting).toHaveBeenLastCalledWith({
      key: 'ui_fonts',
      partialJson: '{"enabled":true}',
      clientId: laneClientId('prefs'),
      clientSeq: 1n,
    })

    await ctx.get().updateUserSetting('keybindings', [
      { key: '$mod+k', command: 'chat.sendMessage' },
    ])
    expect(updateUserSetting).toHaveBeenLastCalledWith({
      key: 'keybindings',
      partialJson: '[{"key":"$mod+k","command":"chat.sendMessage"}]',
      clientId: laneClientId('prefs'),
      clientSeq: 2n,
    })
  })

  it('writes the whole array through the keybindings key when setCustomKeybindings runs', async () => {
    updateUserSetting.mockResolvedValue({
      value: settingValue('keybindings', '[{"key":"F9","command":"app.newAgent"}]', true),
    })
    const ctx = captureContext()
    void ctx.get().setCustomKeybindings([
      { key: 'F9', command: 'app.newAgent' },
    ])
    await waitFor(() => {
      expect(ctx.get().customKeybindings()).toEqual([
        { key: 'F9', command: 'app.newAgent' },
      ])
    })
    expect(updateUserSetting).toHaveBeenCalledWith({
      key: 'keybindings',
      partialJson: '[{"key":"F9","command":"app.newAgent"}]',
      clientId: laneClientId('prefs'),
      clientSeq: 1n,
    })
  })

  it('applies the returned default in resetUserSetting and rejects without changing the value', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"none"', true),
      ],
    })
    resetUserSetting.mockResolvedValue({
      value: settingValue('turn_end_sound', '"ding-dong"', false),
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.turnEndSound.account()).toBe('none'))

    await expect(ctx.get().resetUserSetting('turn_end_sound')).resolves.toBeUndefined()
    await waitFor(() => expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong'))

    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"none"', true),
      ],
    })
    resetUserSetting.mockRejectedValue(new Error('reset refused'))
    const failing = captureContext()
    await waitFor(() => expect(failing.get().dual.turnEndSound.account()).toBe('none'))
    await expect(failing.get().resetUserSetting('turn_end_sound')).rejects.toThrow(/reset refused|Failed to reset/)
    expect(failing.get().dual.turnEndSound.account()).toBe('none')
  })
})

describe('PreferencesContext — font tiers', () => {
  it('resolves fonts from the browser whole-object override before the account value', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('mono_fonts', '{"enabled":true,"fonts":["Account Mono"]}'),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.monoFonts.account()).toEqual({
      enabled: true,
      fonts: ['Account Mono'],
    }))

    // No override: account value resolves through.
    expect(ctx.get().monoFonts()).toEqual({
      enabled: true,
      fonts: ['Account Mono'],
    })
    expect(ctx.get().monoFonts().enabled).toBe(true)

    // Whole-object override wins; null restores the account value.
    ctx.get().dual.monoFonts.setBrowser({
      enabled: true,
      fonts: ['Browser Mono'],
    })
    expect(ctx.get().monoFonts()).toEqual({
      enabled: true,
      fonts: ['Browser Mono'],
    })
    expect(loadBrowserPrefs().monoFontOverride).toEqual({
      enabled: true,
      fonts: ['Browser Mono'],
    })

    ctx.get().dual.monoFonts.setBrowser(null)
    expect(ctx.get().monoFonts()).toEqual({
      enabled: true,
      fonts: ['Account Mono'],
    })
    expect('monoFontOverride' in loadBrowserPrefs()).toBe(false)
  })

  // uiFontFamily has no default stack behind it: a disabled or empty tier
  // must yield undefined, so the caller leaves the CSS property off rather
  // than writing an empty font-family.
  it('yields no uiFontFamily until the tier is enabled and holds a font', async () => {
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().uiFontFamily()).toBeUndefined())

    ctx.get().dual.uiFonts.setBrowser({
      enabled: false,
      fonts: ['Inter'],
    })
    expect(ctx.get().uiFontFamily()).toBeUndefined()

    ctx.get().dual.uiFonts.setBrowser({ enabled: true, fonts: [] })
    expect(ctx.get().uiFontFamily()).toBeUndefined()

    ctx.get().dual.uiFonts.setBrowser({
      enabled: true,
      fonts: ['Inter'],
    })
    expect(ctx.get().uiFontFamily()).toBe('"Inter"')
  })

  it('derives monoFontFamily from the resolved tier with the default fallback', async () => {
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().monoFontFamily()).toContain('monospace'))

    ctx.get().dual.monoFonts.setBrowser({
      enabled: true,
      fonts: ['Custom Mono'],
    })
    expect(ctx.get().monoFontFamily()).toContain('"Custom Mono"')

    // An enabled tier with an empty stack falls back to the default family.
    ctx.get().dual.monoFonts.setBrowser({ enabled: true, fonts: [] })
    expect(ctx.get().monoFontFamily()).not.toContain('"Custom Mono"')
  })
})

// One parse guards BOTH tiers of a preference. A stored browser value that
// the hub would refuse must not reach the screen either: a stored value is
// editable by hand, survives a downgrade, and outlives the value set it was
// written against.
describe('PreferencesContext — a stored browser value passes the same parse', () => {
  it('refuses a browser value outside the allowed set and keeps the account value', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { turnEndSound: 'chartreuse' })
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"none"'),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.turnEndSound.account()).toBe('none'))

    expect(ctx.get().dual.turnEndSound.browser()).toBeNull()
    expect(ctx.get().turnEndSound()).toBe('none')
  })

  it('refuses a browser font tier whose enabled flag is not a boolean', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      monoFontOverride: {
        enabled: 'yes',
        fonts: ['Bad'],
      },
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().monoFonts()).toEqual({ enabled: false, fonts: [] }))

    expect(ctx.get().dual.monoFonts.browser()).toBeNull()
    expect(ctx.get().monoFontFamily()).not.toContain('"Bad"')
  })

  it('keeps only the two declared fields of a font tier', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      uiFontOverride: {
        enabled: true,
        fonts: ['Inter'],
        stale: 'dropped',
      },
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().uiFonts().enabled).toBe(true))

    expect(ctx.get().dual.uiFonts.browser()).toEqual({
      enabled: true,
      fonts: ['Inter'],
    })
  })

  it('refuses a browser turn-end sound outside the allowed set', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { turnEndSound: 'fanfare' })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().turnEndSound()).toBe('ding-dong'))

    expect(ctx.get().dual.turnEndSound.browser()).toBeNull()
  })
})

// The five Desktop keys, at the DEVICE tier. The enum walk below drives their
// account halves off the golden file; this is the other parse, and it is the
// one that reads a document a person can edit by hand. A value that got past
// it would reach a `set_desktop_behavior` payload the Rust shell then refuses.
describe('PreferencesContext — the Desktop device tier', () => {
  it('resolves the device value over the account one, and clears back', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { trayOnClose: TRAY_ON_CLOSE_QUIT, trayEnabled: true })
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('tray_on_close', `"${TRAY_ON_CLOSE_TRAY}"`, true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.trayOnClose.account()).toBe(TRAY_ON_CLOSE_TRAY))

    expect(ctx.get().dual.trayOnClose.browser()).toBe(TRAY_ON_CLOSE_QUIT)
    expect(ctx.get().trayOnClose()).toBe(TRAY_ON_CLOSE_QUIT)
    expect(ctx.get().trayEnabled()).toBe(true)

    // Clearing the override falls back to the account value, not to the
    // built-in default.
    ctx.get().dual.trayOnClose.setBrowser(null)
    await waitFor(() => expect(ctx.get().trayOnClose()).toBe(TRAY_ON_CLOSE_TRAY))
    expect('trayOnClose' in loadBrowserPrefs()).toBe(false)
  })

  it('refuses a stored value the contract does not declare', async () => {
    // "minimize" is a real word for a window action and not one of this key's
    // two tokens; a boolean key with a string is the hand-edit that a bare
    // `string` field type cannot prevent.
    localStorageSet(KEY_BROWSER_PREFS, {
      trayOnClose: 'minimize',
      trayOnMinimize: 'quit',
      startMinimized: 'hidden',
      trayEnabled: 'yes',
      startOnLogin: 1,
    })
    const ctx = captureContext()
    await flushMicrotasks()

    for (const key of [
      'trayEnabled',
      'trayOnClose',
      'trayOnMinimize',
      'startOnLogin',
      'startMinimized',
    ] as const)
      expect(ctx.get().dual[key].browser(), key).toBeNull()
    expect(ctx.get().trayOnClose()).toBe(TRAY_ON_CLOSE_TRAY)
    expect(ctx.get().trayOnMinimize()).toBe(TRAY_ON_MINIMIZE_TASKBAR)
    expect(ctx.get().startMinimized()).toBe(START_MINIMIZED_WINDOW)
    expect(ctx.get().trayEnabled()).toBe(false)
    expect(ctx.get().startOnLogin()).toBe(false)
  })

  // Signing out must leave nothing of the departing account in either tier.
  // `useDesktopWindowBehavior` stops pushing at the same moment, so a stale
  // value here would be what the NEXT account's first push started from.
  it('returns all five to their defaults after a sign-out', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      trayEnabled: true,
      trayOnClose: TRAY_ON_CLOSE_QUIT,
      trayOnMinimize: TRAY_ON_MINIMIZE_TRAY,
      startOnLogin: true,
      startMinimized: START_MINIMIZED_MINIMIZED,
    })
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('start_minimized', `"${START_MINIMIZED_MINIMIZED}"`, true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.startMinimized.account()).toBe(START_MINIMIZED_MINIMIZED))
    expect(ctx.get().trayEnabled()).toBe(true)

    ctx.get().resetForSignOut()

    expect(ctx.get().trayEnabled()).toBe(false)
    expect(ctx.get().trayOnClose()).toBe(TRAY_ON_CLOSE_TRAY)
    expect(ctx.get().trayOnMinimize()).toBe(TRAY_ON_MINIMIZE_TASKBAR)
    expect(ctx.get().startOnLogin()).toBe(false)
    expect(ctx.get().startMinimized()).toBe(START_MINIMIZED_WINDOW)
  })
})

// A key that no setting declares must not be counted as customized: the
// badge would then sit over a value that no signal holds. A known key on
// the same path records it, which is what makes the drop observable.
describe('PreferencesContext — an undeclared account key', () => {
  it('is not recorded as customized when a write returns it', async () => {
    updateUserSetting.mockResolvedValue({
      value: settingValue('a_key_from_a_newer_hub', '"x"', true),
    })
    const ctx = captureContext()

    await ctx.get().updateUserSetting('a_key_from_a_newer_hub', 'x')
    expect(ctx.get().accountCustomized().a_key_from_a_newer_hub).toBeUndefined()
  })

  // Keybindings are the one key whose malformed document CLEARS the value
  // instead of keeping it. Stale bindings left in force after the stored
  // override became unreadable would fire commands the user cannot see.
  it('clears the keybindings when the stored document is unreadable', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('keybindings', '[{"key":"F9","command":"app.newAgent"}]'),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().customKeybindings()).toHaveLength(1))

    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('keybindings', 'not-json{'),
      ],
    })
    await ctx.get().reload()
    expect(ctx.get().customKeybindings()).toEqual([])
  })

  // One reply carries EVERY account key, so an un-batched apply flushed the
  // effect queue once per key and every consumer of a resolved preference ran
  // that often, each time over a partly-updated set. That is what made a hook
  // with a side effect outside the app -- `useDesktopWindowBehavior`, which
  // registers the OS login item -- need a debounce to be correct rather than
  // only to be economical.
  it('applies one reload as a single update', async () => {
    listUserSettings.mockResolvedValue({ descriptors: [], values: [] })
    const ctx = captureContext()
    await waitFor(() => expect(listUserSettings).toHaveBeenCalled())

    let runs = 0
    createRoot(() => {
      createEffect(() => {
        ctx.get().trayEnabled()
        ctx.get().trayOnClose()
        ctx.get().startOnLogin()
        ctx.get().diffView()
        runs++
      })
    })
    await flushMicrotasks()
    const base = runs

    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('tray_enabled', 'true'),
        settingValue('tray_on_close', '"quit"'),
        settingValue('start_on_login', 'true'),
        settingValue('diff_view', '"split"'),
      ],
    })
    await ctx.get().reload()
    await flushMicrotasks()

    expect(ctx.get().trayEnabled()).toBe(true)
    expect(ctx.get().startOnLogin()).toBe(true)
    expect(runs - base).toBe(1)
  })

  it('leaves every declared key at its value', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"none"'),
        settingValue('a_key_from_a_newer_hub', '"x"', true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.turnEndSound.account()).toBe('none'))

    expect(ctx.get().turnEndSound()).toBe('none')
  })
})

// Dual settings store optional device overrides in KEY_BROWSER_PREFS.
describe('PreferencesContext — dual settings and writeActiveTier', () => {
  it('syncs setup reminders with the account and restores them if saving fails', async () => {
    const ctx = captureContext().get()
    const key = 'show_devtools_reminders'
    expect(ctx.showDevtoolsReminders()).toBe(true)
    listUserSettings.mockResolvedValueOnce({ descriptors: [], values: [settingValue(key, 'false', true)] })
    await ctx.reload()
    expect(ctx.showDevtoolsReminders()).toBe(false)
    await ctx.dual.showDevtoolsReminders.setAccount(true)
    expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({ key, partialJson: 'true' }))
    expect(ctx.showDevtoolsReminders()).toBe(true)
    updateUserSetting.mockRejectedValueOnce(new ConnectError('Save failed', Code.PermissionDenied))
    await expect(ctx.updateUserSetting(key, false)).rejects.toThrow('Save failed')
    expect(ctx.showDevtoolsReminders()).toBe(true)
  })

  it('keeps reminder dismissal local while this device overrides the account', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { showDevtoolsReminders: true })
    const ctx = captureContext().get()
    const pref = ctx.dual.showDevtoolsReminders
    listUserSettings.mockResolvedValueOnce({ descriptors: [], values: [settingValue(pref.protoKey, 'false', true)] })
    await ctx.reload()
    expect(pref.account()).toBe(false)
    expect(ctx.showDevtoolsReminders()).toBe(true)
    pref.setBrowser(false)
    expect(updateUserSetting).not.toHaveBeenCalled()
    expect(loadBrowserPrefs().showDevtoolsReminders).toBe(false)
    const restored = captureContext().get()
    expect(restored.showDevtoolsReminders()).toBe(false)
    restored.dual.showDevtoolsReminders.setBrowser(null)
    expect(restored.showDevtoolsReminders()).toBe(true)
    expect(loadBrowserPrefs()).not.toHaveProperty('showDevtoolsReminders')
  })

  it('defaults all five promoted toggles and hydrates browser overrides on mount', () => {
    const ctx = captureContext()
    expect(ctx.get().expandAgentThoughts()).toBe(true)
    expect(ctx.get().showHiddenMessages()).toBe(false)
    expect(ctx.get().steerOnSend()).toBe(true)
    expect(ctx.get().showComposerStatusBar()).toBe(true)
    expect(ctx.get().directoryPickerShowHidden()).toBe(true)
    expect('expandAgentThoughts' in loadBrowserPrefs()).toBe(false)
    expect('showHiddenMessages' in loadBrowserPrefs()).toBe(false)
    expect('steerOnSend' in loadBrowserPrefs()).toBe(false)
    expect('showComposerStatusBar' in loadBrowserPrefs()).toBe(false)
    expect('directoryPickerShowHidden' in loadBrowserPrefs()).toBe(false)

    localStorageSet(KEY_BROWSER_PREFS, {
      expandAgentThoughts: false,
      showHiddenMessages: true,
      steerOnSend: false,
      showComposerStatusBar: false,
      directoryPickerShowHidden: false,
    })
    const hydrated = captureContext()
    expect(hydrated.get().expandAgentThoughts()).toBe(false)
    expect(hydrated.get().showHiddenMessages()).toBe(true)
    expect(hydrated.get().steerOnSend()).toBe(false)
    expect(hydrated.get().showComposerStatusBar()).toBe(false)
    expect(hydrated.get().directoryPickerShowHidden()).toBe(false)
  })

  it('updates live on remote UserSettingsDelta push when not overridden and preserves local override when active', async () => {
    const accountKey = storageAccountFor(TEST_HUB, TEST_USER_ID)
    const ctx = captureContext()
    await flushMicrotasks()

    // Without override: remote push updates expandAgentThoughts live.
    emitUserSettingsPush({
      accountKey,
      ackedClientSeq: 0,
      values: [
        settingValue('expand_agent_thoughts', 'false', true) as never,
      ],
    })
    expect(ctx.get().dual.expandAgentThoughts.account()).toBe(false)
    expect(ctx.get().expandAgentThoughts()).toBe(false)

    // With local override: remote push updates account() while resolved() stays on the local override.
    ctx.get().dual.expandAgentThoughts.setBrowser(true)
    expect(ctx.get().expandAgentThoughts()).toBe(true)

    emitUserSettingsPush({
      accountKey,
      ackedClientSeq: 0,
      values: [
        settingValue('expand_agent_thoughts', 'false', true) as never,
      ],
    })
    expect(ctx.get().dual.expandAgentThoughts.account()).toBe(false)
    expect(ctx.get().dual.expandAgentThoughts.browser()).toBe(true)
    expect(ctx.get().expandAgentThoughts()).toBe(true)

    // Clearing the local override reverts immediately to the synced account default.
    ctx.get().dual.expandAgentThoughts.setBrowser(null)
    expect(ctx.get().expandAgentThoughts()).toBe(false)
  })

  it('writes to account when not overridden and to browser when overridden via writeActiveTier', async () => {
    updateUserSetting.mockImplementation(async ({ key, partialJson }: { key: string, partialJson: string }) => ({
      value: settingValue(key, partialJson, true),
    }))
    const ctx = captureContext()
    await flushMicrotasks()

    // No browser override: quick toggle updates the Hub account default and creates no browser override.
    await ctx.get().setExpandAgentThoughts(false)
    expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'expand_agent_thoughts',
      partialJson: 'false',
    }))
    expect(ctx.get().dual.expandAgentThoughts.account()).toBe(false)
    expect(ctx.get().dual.expandAgentThoughts.browser()).toBeNull()
    expect('expandAgentThoughts' in loadBrowserPrefs()).toBe(false)

    // With browser override active: quick toggle updates only the browser override and sends no RPC.
    updateUserSetting.mockClear()
    ctx.get().dual.expandAgentThoughts.setBrowser(true)
    await ctx.get().setExpandAgentThoughts(false)
    expect(updateUserSetting).not.toHaveBeenCalled()
    expect(ctx.get().dual.expandAgentThoughts.browser()).toBe(false)
    expect(loadBrowserPrefs().expandAgentThoughts).toBe(false)
    expect(ctx.get().expandAgentThoughts()).toBe(false)
  })

  it('rolls back and shows a warning toast when the writeActiveTier account write RPC fails', async () => {
    updateUserSetting.mockRejectedValueOnce(new Error('hub unavailable'))
    const ctx = captureContext()
    await flushMicrotasks()
    expect(ctx.get().showHiddenMessages()).toBe(false)

    await ctx.get().setShowHiddenMessages(true)

    expect(ctx.get().showHiddenMessages()).toBe(false)
    expect(showWarnToast).toHaveBeenCalledWith('Failed to save preference', expect.any(Error))
  })
})

describe('PreferencesContext — superseded account write replies', () => {
  // Each write takes its sequence when the user ASKS, and the per-key
  // queue holds the newer request until the older one settles. So the
  // reply to the older write arrives while the newer write is still in
  // flight. Every response applies the server's effective value onto the
  // signal, so that stale reply puts the OLDER value back on screen for
  // the whole window: two fast clicks on a toggle, and it snaps back.
  it('ignores a superseded response and keeps the newest value', async () => {
    const first = deferred<{ value: unknown }>()
    const second = deferred<{ value: unknown }>()
    updateUserSetting
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)
    const ctx = captureContext()

    // Both writes are issued in one burst, so the second takes its
    // sequence while the first is still in flight and the first reply is
    // stale before it arrives.
    const a = ctx.get().updateUserSetting('turn_end_sound', 'none')
    const b = ctx.get().updateUserSetting('turn_end_sound', 'ding-dong')

    first.resolve({
      value: settingValue('turn_end_sound', '"none"', true),
    })
    await a
    // The stale reply must not put its value on screen even for the time
    // the newer write is still in flight.
    expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')

    second.resolve({
      value: settingValue('turn_end_sound', '"ding-dong"', true),
    })
    await b
    expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')
  })

  // A superseded FAILURE must not roll back either: the value it would
  // restore predates a write the user has since made.
  it('does not roll back a superseded failed write over a newer value', async () => {
    const first = deferred<{ value: unknown }>()
    const second = deferred<{ value: unknown }>()
    updateUserSetting
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)
    const ctx = captureContext()

    const stale = ctx.get().dual.turnEndSound.setAccount('none')
    const later = ctx.get().dual.turnEndSound.setAccount('ding-dong')
    expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')

    first.reject(new Error('network down'))
    await expect(stale).rejects.toThrow('network down')
    // The value the rollback would restore is the built-in default, captured
    // before the FIRST write and already replaced by a write the user made
    // since.
    expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')

    second.resolve({
      value: settingValue('turn_end_sound', '"ding-dong"', true),
    })
    await later
  })

  // A write to a DIFFERENT key is independent and must still apply.
  it('keeps per-key sequences independent', async () => {
    updateUserSetting.mockImplementation(async ({ key }: { key: string }) => ({
      value: key === 'turn_end_sound'
        ? settingValue('turn_end_sound', '"none"', true)
        : settingValue('diff_view', '"split"', true),
    }))
    const ctx = captureContext()

    await Promise.all([
      ctx.get().updateUserSetting('turn_end_sound', 'none'),
      ctx.get().updateUserSetting('diff_view', 'split'),
    ])
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')
    expect(ctx.get().dual.diffView.account()).toBe('split')
  })
})

// The hub declares each account key ONCE, in Go, and the golden file is
// what both sides read. A parse here that is narrower than the hub is a
// live defect -- it refuses the hub's own stored document -- and a parse
// that is wider puts a value on screen the hub would refuse.
describe('PreferencesContext — parses exactly what the hub declares', () => {
  // Read through the ONE helper that knows where the golden file lives and
  // what shape it holds. A second reader here re-declared both, so the
  // widening that added `unit` and `customId` to the file reached the
  // registry tests and not this one.
  const golden = goldenAccountSchema()

  /** How to read one enum key's account signal, and its built-in default. */
  const enumReaders: Record<string, { read: (p: Prefs) => unknown, fallback: string }> = {
    // `theme` is absent here on purpose: it is no longer an enum key. It is an
    // object key with a custom editor, and its parse is covered by the
    // browser-level theme override block above.
    // `terminal_theme` is absent for the same reason `theme` is: it is an
    // object key with a custom editor, not an enum. Its parse is covered by
    // the terminal-theme describe block below.
    diff_view: {
      read: p => p.dual.diffView.account(),
      fallback: SETTING_DIFF_VIEW_DEFAULT,
    },
    turn_end_sound: {
      read: p => p.dual.turnEndSound.account(),
      fallback: SETTING_TURN_END_SOUND_DEFAULT,
    },
    quake_orientation: {
      read: p => p.dual.quakeOrientation.account(),
      fallback: SETTING_QUAKE_ORIENTATION_DEFAULT,
    },
    // The three Desktop enums. Their tokens come from contracts/desktop.json,
    // which the hub's catalogue also reads, so the golden file and these
    // fallbacks are two views of one source.
    tray_on_close: {
      read: p => p.dual.trayOnClose.account(),
      fallback: TRAY_ON_CLOSE_TRAY,
    },
    tray_on_minimize: {
      read: p => p.dual.trayOnMinimize.account(),
      fallback: TRAY_ON_MINIMIZE_TASKBAR,
    },
    start_minimized: {
      read: p => p.dual.startMinimized.account(),
      fallback: START_MINIMIZED_WINDOW,
    },
  }

  const enumKeys = golden.filter(k => k.fields.some(f => (f.enumValues?.length ?? 0) > 0))

  // Without this, a key the hub adds later gets no parse coverage and
  // nothing says so.
  it('drives every enum key the hub declares', () => {
    expect(enumKeys.length).toBeGreaterThan(0)
    expect(enumKeys.map(k => k.key).sort()).toEqual(Object.keys(enumReaders).sort())
  })

  /**
   * How to read one numeric key's account signal, and the default it keeps
   * when a value is refused.
   *
   * Both come from contracts/user-settings.json, which is also where the hub's
   * validator and the browser's parse read their limits -- so this table
   * cannot drift from either side. Before the contract, the limits were
   * written once in usersettings/keys.go and again in PreferencesContext, and
   * nothing compared them: a hub that accepted 20..100 while the browser
   * accepted 25..100 stored a 22 the browser then discarded for its fallback,
   * and the user saw the default beside a Customized badge with no way out but
   * Reset.
   */
  const numericReaders: Record<string, { read: (p: Prefs) => unknown, fallback: number }> = {
    terminal_font_size: {
      read: p => p.dual.terminalFontSize.account(),
      fallback: SETTING_TERMINAL_FONT_SIZE_DEFAULT,
    },
    turn_end_sound_volume: {
      read: p => p.dual.turnEndSoundVolume.account(),
      fallback: SETTING_TURN_END_SOUND_VOLUME_DEFAULT,
    },
    quake_size_percent: {
      read: p => p.dual.quakeSizePercent.account(),
      fallback: SETTING_QUAKE_SIZE_PERCENT_DEFAULT,
    },
    quake_animation_ms: {
      read: p => p.dual.quakeAnimationMs.account(),
      fallback: SETTING_QUAKE_ANIMATION_MS_DEFAULT,
    },
    terminal_background_opacity: {
      read: p => p.dual.terminalBackgroundOpacity.account(),
      fallback: SETTING_TERMINAL_BACKGROUND_OPACITY_DEFAULT,
    },
  }

  /** The golden's limits for one numeric key, whichever pair its kind uses. */
  const boundsOf = (key: GoldenKey) => {
    const field = key.fields[0]
    if (field === undefined)
      throw new Error(`golden key ${key.key} declares no fields`)
    return { min: field.min ?? field.minF!, max: field.max ?? field.maxF! }
  }

  const numericKeys = golden.filter(k =>
    k.fields.some(f => f.min !== undefined || f.minF !== undefined))

  // The sibling of the enum case above: a numeric key the hub adds later gets
  // no parse coverage, and nothing says so.
  it('drives every numeric key the hub declares', () => {
    expect(numericKeys.length).toBeGreaterThan(0)
    expect(numericKeys.map(k => k.key).sort()).toEqual(Object.keys(numericReaders).sort())
  })

  it('accepts both limits the hub declares, and refuses just outside them', async () => {
    for (const key of numericKeys) {
      const reader = numericReaders[key.key]
      if (reader === undefined)
        throw new Error(`no reader for ${key.key}`)
      const { min, max } = boundsOf(key)
      // A step that is small enough to land outside a 0.05-wide float limit
      // and large enough to be a different integer.
      const step = Number.isInteger(min) && Number.isInteger(max)
        ? 1
        : 0.01
      const accepted: number[] = [min, max]
      const refused: number[] = [min - step, max + step]

      for (const value of accepted) {
        localStorageClearForTests()
        listUserSettings.mockResolvedValue({
          descriptors: [],
          values: [
            settingValue(key.key, JSON.stringify(value), true),
          ],
        })
        const ctx = captureContext()
        await waitFor(() => expect(reader.read(ctx.get()), `${key.key} = ${value}`).toBe(value))
      }

      for (const value of refused) {
        localStorageClearForTests()
        listUserSettings.mockResolvedValue({
          descriptors: [],
          values: [
            settingValue(key.key, JSON.stringify(value), true),
            settingValue('debug_logging', 'true', true),
          ],
        })
        const ctx = captureContext()
        await waitFor(() => expect(ctx.get().dual.debugLogging.account()).toBe(true))
        expect(reader.read(ctx.get()), `${key.key} refused ${value}`).toBe(reader.fallback)
        // A refused value is not customized either, for the reason the enum
        // case gives: the badge and the Reset would sit over nothing.
        expect(ctx.get().accountCustomized()[key.key]).toBeUndefined()
      }
    }
  })

  it('accepts every enum value the hub declares', async () => {
    for (const key of enumKeys) {
      const reader = enumReaders[key.key]
      if (reader === undefined)
        throw new Error(`no reader for ${key.key}`)
      for (const option of key.fields[0]?.enumValues ?? []) {
        localStorageClearForTests()
        listUserSettings.mockResolvedValue({
          descriptors: [],
          values: [
            settingValue(key.key, JSON.stringify(option.value), true),
          ],
        })
        const ctx = captureContext()
        await waitFor(() => expect(reader.read(ctx.get()), `${key.key} = ${option.value}`).toBe(option.value))
      }
    }
  })

  it('refuses a value outside the declared set and keeps the default', async () => {
    for (const key of enumKeys) {
      const reader = enumReaders[key.key]
      if (reader === undefined)
        throw new Error(`no reader for ${key.key}`)
      localStorageClearForTests()
      listUserSettings.mockResolvedValue({
        descriptors: [],
        values: [
          settingValue(key.key, '"a-value-from-a-newer-hub"', true),
          settingValue('debug_logging', 'true', true),
        ],
      })
      const ctx = captureContext()
      await waitFor(() => expect(ctx.get().dual.debugLogging.account()).toBe(true))
      expect(reader.read(ctx.get()), `${key.key} refused`).toBe(reader.fallback)
      // A refused value must not be recorded as customized either: the
      // badge and the Reset would sit over a value no signal holds.
      expect(ctx.get().accountCustomized()[key.key]).toBeUndefined()
    }
  })

  // The hub refuses `v < 0 || v > 100`, and `useAgentSettled` assigns
  // `volume / 100` to an HTMLAudioElement, which throws IndexSizeError
  // synchronously for anything outside 0..1 -- no sound, and no turn-end
  // event either, because the rate limiter already recorded the play.
  it('accepts the turn-end volume bounds and refuses outside them', async () => {
    for (const [stored, expected] of [
      [0, 0],
      [100, 100],
      [-1, 100],
      [101, 100],
      [42, 42],
    ] as const) {
      localStorageClearForTests()
      localStorageSet(KEY_BROWSER_PREFS, { turnEndSoundVolume: stored })
      const ctx = captureContext()
      await waitFor(() => expect(ctx.get().turnEndSoundVolume(), `stored ${stored}`).toBe(expected))
    }
  })

  it('refuses a stored enter-key mode outside the two declared modes', () => {
    localStorageSet(KEY_BROWSER_PREFS, { enterKeyMode: 'x' })
    expect(captureContext().get().enterKeyMode()).toBe('cmd-enter-sends')
  })

  it('hydrates a declared enter-key mode', () => {
    localStorageSet(KEY_BROWSER_PREFS, { enterKeyMode: 'enter-sends' })
    expect(captureContext().get().enterKeyMode()).toBe('enter-sends')
  })

  it('stores what Log Out does with the data, and stores nothing for a question', () => {
    const ctx = captureContext()
    expect(ctx.get().dataAtLogOut()).toBe('ask')
    for (const choice of ['delete', 'keep'] as const) {
      ctx.get().setDataAtLogOut(choice)
      expect(ctx.get().dataAtLogOut()).toBe(choice)
      expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({ dataAtLogOut: choice })
    }
    ctx.get().setDataAtLogOut('ask')
    expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({})
  })

  it.each([
    ['delete', 'delete'],
    ['keep', 'keep'],
    ['x', 'ask'],
    [true, 'ask'],
  ])('reads a stored %j at Log Out as %s', (stored, expected) => {
    localStorageSet(KEY_BROWSER_PREFS, { dataAtLogOut: stored })
    expect(captureContext().get().dataAtLogOut()).toBe(expected)
  })

  // Two readers of ONE field must not disagree. `~/lib/terminal` guards it
  // and resolves 'auto'; an unguarded accessor here handed the settings
  // row an enum value absent from its three options.
  it('refuses a stored terminal renderer outside the three options', () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'x' })
    expect(captureContext().get().terminalRenderer()).toBe('auto')
  })

  it('hydrates a declared terminal renderer', () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })
    expect(captureContext().get().terminalRenderer()).toBe('canvas')
  })
})

describe('PreferencesContext — terminalFontSize', () => {
  it('keeps a device size of 14 px until the user restores the account default', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalRenderer: 'canvas' })
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('terminal_font_size', '15.26', true),
      ],
    })
    const prefs = captureContext().get()
    const size = prefs.dual.terminalFontSize
    await waitFor(() => expect(prefs.terminalFontSize()).toBe(15.26))

    size.setBrowser(14.07)
    expect(prefs.terminalFontSize()).toBe(14.07)
    expect(loadBrowserPrefs()).toEqual({ terminalRenderer: 'canvas', terminalFontSize: 14.07 })

    size.setBrowser(14)
    expect(prefs.terminalFontSize()).toBe(14)
    expect(loadBrowserPrefs()).toEqual({ terminalRenderer: 'canvas', terminalFontSize: 14 })

    size.setBrowser(null)
    expect(prefs.terminalFontSize()).toBe(15.26)
    expect(loadBrowserPrefs()).toEqual({ terminalRenderer: 'canvas' })
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it.each([6, 100, 14.01])('hydrates a stored size of %s px', (size) => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalFontSize: size })
    expect(captureContext().get().terminalFontSize()).toBe(size)
  })

  it('uses the saved account size when the stored device override has too many decimal places', async () => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalFontSize: 16.125 })
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('terminal_font_size', '18.25', true),
      ],
    })
    const prefs = captureContext().get()
    await waitFor(() => expect(prefs.terminalFontSize()).toBe(18.25))
    expect(prefs.dual.terminalFontSize.browser()).toBeNull()
  })

  const rangeError = 'Enter a size from 6 to 100 px.'
  it.each([
    [0, rangeError],
    [-1, rangeError],
    [5.99, rangeError],
    [100.01, rangeError],
    [1e6, rangeError],
    [Infinity, rangeError],
    [NaN, rangeError],
    [13.005, 'Use at most 2 decimal places.'],
  ] as const)('rejects a size of %s px in either scope', async (size, message) => {
    const prefs = captureContext().get()
    const fontSize = prefs.dual.terminalFontSize
    fontSize.setBrowser(14.25)
    expect(() => fontSize.setBrowser(size)).toThrow(message)
    await expect(fontSize.setAccount(size)).rejects.toThrow(message)
    expect(prefs.terminalFontSize()).toBe(14.25)
    expect(loadBrowserPrefs().terminalFontSize).toBe(14.25)
    expect(fontSize.account()).toBe(14)
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it.each([0, -1, 100.01, 13.005, '13.25', null])('uses 14 px when the stored size is %s', (size) => {
    localStorageSet(KEY_BROWSER_PREFS, { terminalFontSize: size })
    expect(captureContext().get().terminalFontSize()).toBe(14)
  })
})

// `FontFamilyValue.Fonts` is `json:"fonts,omitempty"`, so the hub's own
// document for an enabled tier with no families is `{"enabled":true}` --
// and that is the MANDATORY first state, because the stack row stays
// hidden until the tier is on.
describe('PreferencesContext — font tier parse', () => {
  it('accepts the hub document for an enabled tier whose fonts key is absent', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('ui_fonts', '{"enabled":true}', true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().uiFonts()).toEqual({ enabled: true, fonts: [] }))
    expect(ctx.get().accountCustomized().ui_fonts).toBe(true)
  })

  it('accepts an explicit empty list the same way', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('mono_fonts', '{"enabled":true,"fonts":[]}', true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().monoFonts()).toEqual({ enabled: true, fonts: [] }))
  })

  // `usersettings.validateFontFamily` refuses each of these on the write
  // path. One parse guards BOTH tiers, so a hand-edited stored
  // document must not put on screen what the hub would refuse.
  it.each([
    ['a control character', '{"enabled":true,"fonts":["My\\nFont"]}'],
    ['an invisible format character', '{"enabled":true,"fonts":["Fi\\u200bra"]}'],
    ['a byte order mark', '{"enabled":true,"fonts":["\\ufeffInter"]}'],
    ['a repeated space', '{"enabled":true,"fonts":["Fira  Code"]}'],
    ['a leading space', '{"enabled":true,"fonts":[" Inter"]}'],
    ['an empty name', '{"enabled":true,"fonts":[""]}'],
    ['a non-string element', '{"enabled":true,"fonts":[7]}'],
  ])('refuses a font name carrying %s', async (_label, effectiveJson) => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"none"'),
        settingValue('ui_fonts', effectiveJson, true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().dual.turnEndSound.account()).toBe('none'))

    expect(ctx.get().uiFonts()).toEqual({ enabled: false, fonts: [] })
    // A refused document leaves the flag alone: a "Customized" badge over
    // a value the row is not showing is worse than no badge.
    expect(ctx.get().accountCustomized().ui_fonts).toBeUndefined()
  })

  // The name rule relaxed, and this parse relaxed with it, because the two must
  // agree: a value this parse refuses and the hub stores leaves the row showing
  // a font the account does not have. The CSS stays safe because
  // `buildFontFamily` escapes a quote and a backslash at the emitter, which is
  // the guard that covers a hand-edited document like this one.
  // `family` is a LITERAL, not `buildFontFamily([name])`. `uiFontFamily()` is
  // defined as `buildFontFamily(tier.fonts)`, so comparing the two calls
  // asserts `buildFontFamily(x) === buildFontFamily(x)`, which holds for every
  // possible body — including one with the escape deleted. This commit makes
  // that escape the ONLY guard on a quote and a backslash, so the expected CSS
  // has to be spelled out.
  it.each([
    [
      'a quote',
      '{"enabled":true,"fonts":["Ev\\"il"]}',
      'Ev"il',
      '"Ev\\"il"',
    ],
    [
      'a backslash',
      '{"enabled":true,"fonts":["back\\\\slash"]}',
      'back\\slash',
      '"back\\\\slash"',
    ],
    [
      'a dollar',
      '{"enabled":true,"fonts":["Fira$Code"]}',
      'Fira$Code',
      '"Fira$Code"',
    ],
    [
      'a percent',
      '{"enabled":true,"fonts":["Fira%Code"]}',
      'Fira%Code',
      '"Fira%Code"',
    ],
  ])('keeps a font name carrying %s, and escapes it at the emitter', async (_label, effectiveJson, name, family) => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('ui_fonts', effectiveJson, true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().uiFonts()).toEqual({
      enabled: true,
      fonts: [name],
    }))
    expect(ctx.get().uiFontFamily()).toBe(family)
    // …and the same string is what the emitter produces on its own, so the two
    // stay one rule rather than two.
    expect(buildFontFamily([name])).toBe(family)
  })

  it('keeps a font name the hub would store', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('ui_fonts', '{"enabled":true,"fonts":["Noto Sans KR","Inter"]}', true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().uiFonts().fonts).toEqual(['Noto Sans KR', 'Inter']))
  })

  // One name the hub would REFUSE refuses the WHOLE tier, which is what
  // `parseFontTier` states: a document that carries a name the account cannot
  // hold is not a document this side renders half of.
  //
  // The rule now FOLDS, so a repeated space is refused where it used to pass,
  // and each of these reaches the parse from a hand-edited stored
  // document that never passes the hub's validator at all.
  it.each([
    ['a repeated space', 'Fira  Code'],
    ['surrounding whitespace', '  Fira Code  '],
    ['an invisible format character', 'Fira\u200BCode'],
    ['a control character', 'Fira\u0000Code'],
    [
      'a name over the byte limit',
      'a'.repeat(129),
    ],
    [
      'a CJK name over the BYTE limit but under a character count',
      '\u4E00'.repeat(43),
    ],
    // The length guard in `isStorableFontName` runs BEFORE `sanitizeName`, so
    // a hand-edited document cannot make every page load run three regex
    // passes over a megabyte. It must not change the ANSWER, only the work.
    [
      'a name of a megabyte',
      'x'.repeat(1_000_000),
    ],
  ])('refuses the whole tier when one name carries %s', async (_label, bad) => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('ui_fonts', JSON.stringify({
          enabled: true,
          fonts: [bad, 'Inter'],
        }), true),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().uiFonts()).toEqual({ enabled: false, fonts: [] }))
  })
})

// Dual-tier directoryPickerShowHidden stores its optional device override in
// KEY_BROWSER_PREFS rather than the retired standalone key.
describe('PreferencesContext — directoryPickerShowHidden', () => {
  it('defaults to true with nothing stored', () => {
    const ctx = captureContext()
    expect(ctx.get().directoryPickerShowHidden()).toBe(true)
    expect(ctx.get().dual.directoryPickerShowHidden.browser()).toBeNull()
    expect('directoryPickerShowHidden' in loadBrowserPrefs()).toBe(false)
  })

  it('stores and clears a device override in KEY_BROWSER_PREFS', () => {
    const ctx = captureContext()
    ctx.get().dual.directoryPickerShowHidden.setBrowser(false)
    expect(ctx.get().directoryPickerShowHidden()).toBe(false)
    expect(loadBrowserPrefs().directoryPickerShowHidden).toBe(false)

    ctx.get().dual.directoryPickerShowHidden.setBrowser(null)
    expect(ctx.get().directoryPickerShowHidden()).toBe(true)
    expect('directoryPickerShowHidden' in loadBrowserPrefs()).toBe(false)
  })

  it('hydrates a stored false override from KEY_BROWSER_PREFS', () => {
    localStorageSet(KEY_BROWSER_PREFS, { directoryPickerShowHidden: false })
    expect(captureContext().get().directoryPickerShowHidden()).toBe(false)
  })

  // A stored string read as truthy everywhere except the toggle bound to
  // it, which compares against `true` and rendered OFF over a picker that
  // was showing hidden files.
  it('refuses a non-boolean stored value and keeps the default', () => {
    localStorageSet(KEY_BROWSER_PREFS, { directoryPickerShowHidden: 'true' as unknown as boolean })
    const ctx = captureContext()
    expect(ctx.get().dual.directoryPickerShowHidden.browser()).toBeNull()
    expect(ctx.get().directoryPickerShowHidden()).toBe(true)
  })

  it('routes setDirectoryPickerShowHidden through writeActiveTier', async () => {
    updateUserSetting.mockImplementation(async ({ key, partialJson }: { key: string, partialJson: string }) => ({
      value: settingValue(key, partialJson, true),
    }))
    const ctx = captureContext()
    await flushMicrotasks()

    await ctx.get().setDirectoryPickerShowHidden(false)
    expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'directory_picker_show_hidden',
      partialJson: 'false',
    }))
    expect(ctx.get().directoryPickerShowHidden()).toBe(false)
    expect('directoryPickerShowHidden' in loadBrowserPrefs()).toBe(false)

    updateUserSetting.mockClear()
    ctx.get().dual.directoryPickerShowHidden.setBrowser(true)
    await ctx.get().setDirectoryPickerShowHidden(false)
    expect(updateUserSetting).not.toHaveBeenCalled()
    expect(loadBrowserPrefs().directoryPickerShowHidden).toBe(false)
  })
})

describe('PreferencesContext — batchBrowserPrefWrites', () => {
  it('applies every write in the body to one document', () => {
    const ctx = captureContext()
    ctx.get().batchBrowserPrefWrites(() => {
      ctx.get().dual.turnEndSound.setBrowser('none')
      ctx.get().dual.diffView.setBrowser('split')
      ctx.get().dual.showHiddenMessages.setBrowser(true)
    })
    const prefs = loadBrowserPrefs()
    expect(prefs.turnEndSound).toBe('none')
    expect(prefs.diffView).toBe('split')
    expect(prefs.showHiddenMessages).toBe(true)
  })

  it('stores nothing until the body returns', () => {
    const ctx = captureContext()
    ctx.get().batchBrowserPrefWrites(() => {
      ctx.get().dual.turnEndSound.setBrowser('none')
      expect('theme' in loadBrowserPrefs()).toBe(false)
    })
    expect(loadBrowserPrefs().turnEndSound).toBe('none')
  })

  // The `finally` is what closes the batch. Without it every later write
  // in the page accumulates into a document nothing ever stores.
  it('closes the batch when the body throws, keeping what it wrote', () => {
    const ctx = captureContext()
    expect(() => ctx.get().batchBrowserPrefWrites(() => {
      ctx.get().dual.turnEndSound.setBrowser('none')
      throw new Error('mid-batch failure')
    })).toThrow('mid-batch failure')
    expect(loadBrowserPrefs().turnEndSound).toBe('none')

    ctx.get().dual.diffView.setBrowser('split')
    expect(loadBrowserPrefs().diffView).toBe('split')
  })

  // A nested call must not adopt a second document and store it over the
  // outer one, which would lose every write the outer batch made first.
  it('lets a nested batch run inside the outer one without storing', () => {
    const ctx = captureContext()
    ctx.get().batchBrowserPrefWrites(() => {
      ctx.get().dual.turnEndSound.setBrowser('none')
      ctx.get().batchBrowserPrefWrites(() => {
        ctx.get().dual.diffView.setBrowser('split')
      })
      expect('diffView' in loadBrowserPrefs()).toBe(false)
    })
    const prefs = loadBrowserPrefs()
    expect(prefs.turnEndSound).toBe('none')
    expect(prefs.diffView).toBe('split')
  })
})

// Two writes to ONE key must reach the hub in the order the user made
// them. The reply guard above decides which ANSWER is applied; it cannot
// decide which REQUEST the hub commits first, and `mutateUserPrefs` merges
// the partial under a row lock, so the request that COMMITS LAST is the
// one the hub keeps.
describe('PreferencesContext — per-key request ordering', () => {
  it('does not issue a second write for a key while the first is in flight', async () => {
    const first = deferred<{ value: unknown }>()
    const sent: string[] = []
    updateUserSetting.mockImplementation(({ partialJson }: { partialJson: string }) => {
      sent.push(partialJson)
      if (sent.length === 1)
        return first.promise
      return Promise.resolve({
        value: settingValue('ui_fonts', '{"enabled":true,"fonts":["A","B"]}', true),
      })
    })
    const ctx = captureContext()

    const a = ctx.get().updateUserSetting('ui_fonts', {
      fonts: ['A'],
    })
    const b = ctx.get().updateUserSetting('ui_fonts', {
      fonts: ['A', 'B'],
    })

    // Two fast clicks on "+" in a font stack. The hub must not receive the
    // second document while it is still committing the first: it would
    // otherwise be free to store the ONE-font document last, leaving the
    // screen showing two fonts the account does not hold.
    await Promise.resolve()
    expect(sent).toEqual(['{"fonts":["A"]}'])

    first.resolve({
      value: settingValue('ui_fonts', '{"enabled":true,"fonts":["A"]}', true),
    })
    await a
    await b
    expect(sent).toEqual(['{"fonts":["A"]}', '{"fonts":["A","B"]}'])
    expect(ctx.get().dual.uiFonts.account()).toEqual({
      enabled: true,
      fonts: ['A', 'B'],
    })
  })

  // A refused write must not stall its key: the user's next edit is the one
  // thing that can repair the failure they just saw.
  it('issues the next write for a key after the previous one fails', async () => {
    const first = deferred<{ value: unknown }>()
    const sent: string[] = []
    updateUserSetting.mockImplementation(({ partialJson }: { partialJson: string }) => {
      sent.push(partialJson)
      if (sent.length === 1)
        return first.promise
      return Promise.resolve({
        value: settingValue('turn_end_sound', '"ding-dong"', true),
      })
    })
    const ctx = captureContext()

    const a = ctx.get().updateUserSetting('turn_end_sound', 'none').catch(() => {})
    const b = ctx.get().updateUserSetting('turn_end_sound', 'ding-dong')
    first.reject(new Error('network down'))
    await a
    await b

    expect(sent).toEqual(['"none"', '"ding-dong"'])
    expect(ctx.get().dual.turnEndSound.account()).toBe('ding-dong')
  })

  // Writes on the `prefs` SyncEngine lane share one monotonic `clientSeq`
  // watermark per tab (`laneClientId('prefs')`), so they dispatch single-flight
  // FIFO even across distinct keys to prevent a higher `clientSeq` from
  // advancing the Hub ack watermark past an earlier in-flight write.
  it('serializes writes across two keys in FIFO order on the prefs lane', async () => {
    const held = deferred<{ value: unknown }>()
    const sent: Array<{ key: string, clientSeq: bigint }> = []
    updateUserSetting.mockImplementation(({ key, clientSeq }: { key: string, clientSeq: bigint }) => {
      sent.push({ key, clientSeq })
      if (key === 'turn_end_sound')
        return held.promise
      return Promise.resolve({
        value: settingValue('diff_view', '"split"', true),
      })
    })
    const ctx = captureContext()

    const a = ctx.get().updateUserSetting('turn_end_sound', 'none')
    const b = ctx.get().updateUserSetting('diff_view', 'split')
    await Promise.resolve()
    expect(sent).toEqual([
      { key: 'turn_end_sound', clientSeq: 1n },
    ])

    held.resolve({
      value: settingValue('turn_end_sound', '"none"', true),
    })
    await Promise.all([a, b])
    expect(sent).toEqual([
      { key: 'turn_end_sound', clientSeq: 1n },
      { key: 'diff_view', clientSeq: 2n },
    ])
  })
})

// A reload carries a snapshot of the WHOLE account, so two reloads with no
// write between them carry identical per-key write stamps: those stamps
// cannot separate them, and both replies applied in arrival order.
describe('PreferencesContext — superseded reloads', () => {
  it.each([false, true])('keeps the confirmed size when an older reload arrives after a reset: %s', async (reset) => {
    const key = 'terminal_font_size'
    const before = reset ? 14.25 : 13
    const after = reset ? 13 : 14.25
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue(key, String(before), reset),
      ],
    })
    const ctx = captureContext().get()
    await ctx.reload()

    const mutation = deferred<{ value: ReturnType<typeof settingValue> }>()
    if (reset)
      resetUserSetting.mockReturnValueOnce(mutation.promise)
    else
      updateUserSetting.mockReturnValueOnce(mutation.promise)
    const size = ctx.dual.terminalFontSize
    const write = reset
      ? size.reset()
      : size.setAccount(after)
    const stale = deferred<{ descriptors: never[], values: unknown[] }>()
    listUserSettings.mockReturnValueOnce(stale.promise)
    const reload = ctx.reload()

    mutation.resolve({
      value: settingValue(key, String(after), !reset),
    })
    await write
    stale.resolve({
      descriptors: [],
      values: [
        settingValue(key, String(before), reset),
        settingValue('turn_end_sound', '"none"'),
      ],
    })
    await reload

    expect(size.account()).toBe(after)
    expect(size.customized()).toBe(!reset)
    expect(ctx.dual.turnEndSound.account()).toBe('none')
  })

  it('drops a stale reload reply over the newer one', async () => {
    const stale = deferred<{ descriptors: never[], values: unknown[] }>()
    listUserSettings.mockReturnValueOnce(stale.promise)
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"none"'),
      ],
    })
    const ctx = captureContext()
    await ctx.get().reload()
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')

    stale.resolve({
      descriptors: [],
      values: [
        settingValue('turn_end_sound', '"ding-dong"'),
      ],
    })
    await flushMicrotasks()
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')
  })

  it('does not record a stale load failure over a newer success', async () => {
    const stale = deferred<{ descriptors: never[], values: unknown[] }>()
    listUserSettings.mockReturnValueOnce(stale.promise)
    listUserSettings.mockResolvedValue({ descriptors: [], values: [] })
    const ctx = captureContext()
    await ctx.get().reload()
    expect(ctx.get().accountLoadError()).toBeNull()

    // Nothing on the page clears `accountLoadError` a second time, so a
    // stale failure recorded here would state a load error for the rest of
    // the session over settings that loaded correctly.
    stale.reject(new Error('network down'))
    await flushMicrotasks()
    expect(ctx.get().accountLoadError()).toBeNull()
  })

  it('records a load failure that IS the newest', async () => {
    listUserSettings.mockRejectedValue(new Error('network down'))
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().accountLoadError()).toContain('network down'))
  })
})

/** A promise plus its resolvers, for pinning completion order. */
function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  // The rejection is asserted by the test that arms it; without this a
  // rejection scheduled before its `await` trips vitest's unhandled check.
  promise.catch(() => {})
  return { promise, resolve, reject }
}

// Moved here from `themeStore.test.ts`. The listener cannot live in that module
// any more: it runs before any identity exists, so it cannot know which
// account's key an event belongs to, and following the wrong one is the
// cross-tab shape of the leak account scoping exists to close. Here it also
// covers every dual preference rather than the theme alone.
describe('PreferencesContext — cross-tab sync', () => {
  /**
   * Announce that another tab rewrote this account's prefs document.
   *
   * Delivered through the gateway's test hook rather than a real
   * BroadcastChannel: the subject here is what `syncFromOtherTabs` does with a
   * change set, and the transport that produces one is covered in
   * `browserStorage.test.ts`. A `null` set is the whole-store case.
   */
  function announceWrite(key: string | null = storedKeyFor(KEY_BROWSER_PREFS)) {
    deliverStorageChangeForTests(key === null
      ? null
      : new Set([key]))
  }

  it('keeps a 24-hour pause across reloads without changing either reminder preference', () => {
    vi.useFakeTimers()
    try {
      const day = 24 * 60 * 60 * 1000
      const prefs = captureContext().get()
      prefs.dual.showDevtoolsReminders.setBrowser(true)
      prefs.snoozeDevtoolsReminders()
      expect(prefs.showDevtoolsReminders()).toBe(false)
      expect(prefs.dual.showDevtoolsReminders.browser()).toBe(true)
      expect(updateUserSetting).not.toHaveBeenCalled()
      vi.advanceTimersByTime(day / 2)
      const reloaded = captureContext().get()
      expect(reloaded.showDevtoolsReminders()).toBe(false)
      vi.advanceTimersByTime(day / 2 - 1)
      expect(reloaded.showDevtoolsReminders()).toBe(false)
      vi.advanceTimersByTime(1)
      expect(reloaded.showDevtoolsReminders()).toBe(true)
      expect(prefs.showDevtoolsReminders()).toBe(true)
      expect(captureContext().get().showDevtoolsReminders()).toBe(true)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('adopts a later pause from another tab and respects a disabled preference at expiry', () => {
    vi.useFakeTimers()
    try {
      const prefs = captureContext().get()
      localStorageSet(KEY_BROWSER_PREFS, { devtoolsRemindersPausedUntil: Date.now() + 500 })
      announceWrite()
      expect(prefs.showDevtoolsReminders()).toBe(false)
      localStorageSet(KEY_BROWSER_PREFS, { devtoolsRemindersPausedUntil: Date.now() + 1000 })
      announceWrite()
      vi.advanceTimersByTime(500)
      expect(prefs.showDevtoolsReminders()).toBe(false)
      prefs.dual.showDevtoolsReminders.setBrowser(false)
      vi.advanceTimersByTime(500)
      expect(prefs.showDevtoolsReminders()).toBe(false)
      prefs.dual.showDevtoolsReminders.setBrowser(null)
      expect(prefs.showDevtoolsReminders()).toBe(true)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it.each([0, -1, Number.MAX_SAFE_INTEGER, 'tomorrow'])('ignores an invalid or expired pause of %s', (until) => {
    localStorageSet(KEY_BROWSER_PREFS, { devtoolsRemindersPausedUntil: until })
    expect(captureContext().get().showDevtoolsReminders()).toBe(true)
  })

  it('syncs a terminal font size change and reset from another tab', () => {
    const prefs = captureContext().get()
    localStorageSet(KEY_BROWSER_PREFS, { terminalFontSize: 16.75 })
    announceWrite()
    expect(prefs.terminalFontSize()).toBe(16.75)

    localStorageSet(KEY_BROWSER_PREFS, {})
    announceWrite()
    expect(prefs.terminalFontSize()).toBe(14)
  })

  it('re-reads the stored value when another tab rewrites the prefs document', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'tokyo-night', mode: 'dark' },
    })
    announceWrite()

    expect(ctx.get().theme()).toEqual({ name: 'tokyo-night', mode: 'dark' })
    // The applier runs too, so the palette actually repaints rather than only
    // the signal moving.
    expect(themeStore.theme()).toEqual({ name: 'tokyo-night', mode: 'dark' })
  })

  it('ignores a storage event for an unrelated key', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'ayu', mode: 'light' },
    })
    announceWrite('leapmux:something-else')

    expect(ctx.get().theme()).toEqual(DEFAULT_THEME_VALUE)
  })

  // ANOTHER ACCOUNT's document changing says nothing about this one. Following
  // it would put the other user's palette on this user's screen -- the exact
  // leak scoping the keys exists to prevent, arriving through the side door.
  it('ignores a write to a different account, however well formed', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    // Written through the gateway UNDER THAT ACCOUNT, so the row is as
    // well-formed as one of this account's own. Moving the namespace back
    // leaves it in place and merely out of reach, which is what the disk does
    // too.
    setStorageAccountForTests('someoneelse')
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'nord', mode: 'dark' },
    })
    setStorageAccountForTests(TEST_USER_ID)
    // The row lives under the COMPOSED account `setStorageAccountForTests`
    // wrote, so the announcement identifies that key. The bare spelling would identify
    // a key no writer produces, and the ignore would hold for the wrong reason.
    announceWrite(accountStorageKey(storageAccountFor(TEST_HUB, 'someoneelse'), KEY_BROWSER_PREFS))

    expect(ctx.get().theme()).toEqual(DEFAULT_THEME_VALUE)
  })

  // The document holds EVERY device preference, so this event fires for a diff
  // view or an Enter-key mode written next door. A user whose theme lives at
  // account scope has no `theme` field in it, and answering with the default
  // used to repaint them from their palette to Default on any unrelated write.
  it('leaves an account-tier value alone when another tab writes an unrelated preference', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: goldenAccountSchema(),
      values: [
        settingValue('theme', JSON.stringify({ name: 'nord', mode: 'dark' })),
      ],
    })
    const ctx = captureContext()
    await waitFor(() => expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' }))

    localStorageSet(KEY_BROWSER_PREFS, { diffView: 'split' })
    announceWrite()

    expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' })
    expect(ctx.get().diffView()).toBe('split')
  })

  it('does not write back, so two tabs cannot ping-pong', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'github', mode: 'light' },
    })

    const before = kvWriteEpoch()
    announceWrite()

    expect(ctx.get().theme()).toEqual({ name: 'github', mode: 'light' })
    expect(kvWriteEpoch()).toBe(before)
  })

  // EVERY device-tier signal follows, not only the ones that have an account
  // half. The browser-only fields share the same document and the same event,
  // so a set they were missing from meant a diff view or an Enter-key mode
  // changed next door stayed stale here until the tab was reloaded.
  it('follows a browser-only preference in the same document', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    localStorageSet(KEY_BROWSER_PREFS, { enterKeyMode: 'enter-sends', showHiddenMessages: true })
    announceWrite()

    expect(ctx.get().enterKeyMode()).toBe('enter-sends')
    expect(ctx.get().showHiddenMessages()).toBe(true)
  })

  // The preference that lives in a key of its OWN. A listener that
  // matched the consolidated document alone could never see its event.
  it('follows a preference stored under its own key', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    localStorageSet(KEY_PREFERRED_EXTERNAL_APP, 'vscode')
    announceWrite(storedKeyFor(KEY_PREFERRED_EXTERNAL_APP))
    expect(ctx.get().preferredExternalAppId()).toBe('vscode')

    localStorageSet(KEY_BROWSER_PREFS, { directoryPickerShowHidden: false })
    announceWrite(storedKeyFor(KEY_BROWSER_PREFS))
    expect(ctx.get().directoryPickerShowHidden()).toBe(false)
  })

  // An event for one key must not re-read the others. The signals would land on
  // the same values today, but the appliers would run -- repainting the palette
  // and re-highlighting every code block on an unrelated write.
  it('applies only the entries the changed key belongs to', async () => {
    const ctx = captureContext()
    await flushMicrotasks()
    ctx.get().dual.theme.setBrowser({ name: 'nord', mode: 'dark' })

    const applied = vi.spyOn(themeStore, 'applyTheme')
    localStorageSet(KEY_PREFERRED_EXTERNAL_APP, 'vscode')
    announceWrite(storedKeyFor(KEY_PREFERRED_EXTERNAL_APP))

    expect(ctx.get().preferredExternalAppId()).toBe('vscode')
    expect(applied).not.toHaveBeenCalled()
    applied.mockRestore()
  })

  // A whole-store change next door names NO key at all -- a clear, or a
  // database the scaffold had to rebuild. Dropping it left every signal showing a value whose document
  // was gone, and the next write in this tab merged onto the empty document and
  // silently discarded the rest.
  it('returns every signal to its default when another tab clears the store', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'nord', mode: 'dark' },
      enterKeyMode: 'enter-sends',
    })
    announceWrite()
    expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' })

    // A whole-store change next door -- a clear, or a database the scaffold had
    // to rebuild. It names no key, so every entry has to answer for it.
    localStorageRemove(KEY_BROWSER_PREFS)
    announceWrite(null)

    expect(ctx.get().theme()).toEqual(DEFAULT_THEME_VALUE)
    expect(ctx.get().enterKeyMode()).toBe('cmd-enter-sends')
  })

  // A `storage` event can arrive on a page with no identity -- another tab
  // signed out, or a device-scoped key moved. Every account-scoped read throws
  // there, and this handler fires on ANY tab's write, so a throw would take the
  // listener down for the rest of the session.
  it('does not throw for an event that arrives before an identity resolves', async () => {
    const ctx = captureContext()
    await flushMicrotasks()

    resetStorageAccountForTests()
    expect(() => announceWrite('leapmux:channel-relay-seq')).not.toThrow()
    expect(() => announceWrite(null)).not.toThrow()
    setStorageAccountForTests(TEST_USER_ID)
    expect(ctx.get().theme()).toEqual(DEFAULT_THEME_VALUE)
  })
})

describe('PreferencesContext — the device tier follows the account', () => {
  const OTHER = 'otheraccount'

  afterEach(() => {
    setStorageAccountForTests(TEST_USER_ID)
  })

  it('keeps a temporary setup reminder pause with its account', () => {
    const prefs = captureContext().get()
    prefs.snoozeDevtoolsReminders()
    setStorageAccountForTests(OTHER)
    expect(prefs.showDevtoolsReminders()).toBe(true)
    setStorageAccountForTests(TEST_USER_ID)
    expect(prefs.showDevtoolsReminders()).toBe(false)
  })

  it('seeds every device-tier family from the signed-in account', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'nord', mode: 'dark' },
      diffView: 'split',
      enterKeyMode: 'enter-sends',
      terminalRenderer: 'canvas',
      terminalFontSize: 16.75,
      showHiddenMessages: true,
      directoryPickerShowHidden: false,
    })
    localStorageSet(KEY_PREFERRED_EXTERNAL_APP, 'vscode')

    const ctx = captureContext()
    await flushMicrotasks()

    expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' })
    expect(ctx.get().diffView()).toBe('split')
    expect(ctx.get().enterKeyMode()).toBe('enter-sends')
    expect(ctx.get().terminalRenderer()).toBe('canvas')
    expect(ctx.get().terminalFontSize()).toBe(16.75)
    expect(ctx.get().showHiddenMessages()).toBe(true)
    expect(ctx.get().preferredExternalAppId()).toBe('vscode')
    expect(ctx.get().directoryPickerShowHidden()).toBe(false)
  })

  // Nobody is signed in when the data is deleted. The settings of the device stay
  // stored, but the sign-in page must not take the theme of the account that left.
  it('does not seed again when the data of the account is deleted', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'nord', mode: 'dark' },
    })
    const ctx = captureContext()
    await flushMicrotasks()
    ctx.get().resetForSignOut()

    await deleteAccountData(TEST_ACCOUNT)

    expect(ctx.get().theme()).toEqual(DEFAULT_THEME_VALUE)
    expect(localStorageGet(KEY_BROWSER_PREFS)).toEqual({
      theme: { name: 'nord', mode: 'dark' },
    })
  })

  // THE REGRESSION THIS CHANGE EXISTS FOR. The device tier used to be read once,
  // at the provider's mount, and never again -- so after a user switch with no
  // page reload every one of these signals still held the PREVIOUS user's
  // values, and the dialog reported them as "This device" over the new user's
  // own account settings.
  it('drops the previous account values on a switch, without a reload', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'nord', mode: 'dark' },
      diffView: 'split',
      enterKeyMode: 'enter-sends',
      terminalRenderer: 'canvas',
      terminalFontSize: 16.75,
      showHiddenMessages: true,
      directoryPickerShowHidden: false,
    })
    localStorageSet(KEY_PREFERRED_EXTERNAL_APP, 'vscode')

    const ctx = captureContext()
    await flushMicrotasks()
    expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' })

    // No manual re-seed: moving the namespace is what drives it, through the
    // provider's `onStorageAccountChange` subscription. A test that called a
    // re-seed by hand would pass with that subscription deleted.
    setStorageAccountForTests(OTHER)

    // Every family is back at its built-in default, holding nothing of the
    // account that just left.
    expect(ctx.get().theme()).toEqual(DEFAULT_THEME_VALUE)
    expect(ctx.get().diffView()).toBe('unified')
    expect(ctx.get().enterKeyMode()).toBe('cmd-enter-sends')
    expect(ctx.get().terminalRenderer()).toBe('auto')
    expect(ctx.get().terminalFontSize()).toBe(14)
    expect(ctx.get().showHiddenMessages()).toBe(false)
    expect(ctx.get().preferredExternalAppId()).toBeUndefined()
    expect(ctx.get().directoryPickerShowHidden()).toBe(true)
  })

  it('writes under the new account and leaves the previous one intact', async () => {
    localStorageSet(KEY_BROWSER_PREFS, {
      theme: { name: 'nord', mode: 'dark' },
    })
    const ctx = captureContext()
    await flushMicrotasks()

    setStorageAccountForTests(OTHER)
    ctx.get().dual.theme.setBrowser({ name: 'ayu', mode: 'light' })

    expect(loadBrowserPrefs().theme).toEqual({ name: 'ayu', mode: 'light' })
    setStorageAccountForTests(TEST_USER_ID)
    expect(loadBrowserPrefs().theme).toEqual({ name: 'nord', mode: 'dark' })
  })
})

describe('PreferencesContext — SyncEngine prefs lane and pushed user settings', () => {
  afterEach(() => {
    setStorageAccountForTests(TEST_USER_ID)
  })

  it('sends laneClientId("prefs") and strictly monotonic clientSeq on updateUserSetting and resetUserSetting', async () => {
    updateUserSetting.mockImplementation(async ({ key, partialJson }: { key: string, partialJson: string }) => ({
      value: settingValue(key, partialJson, true),
    }))
    resetUserSetting.mockResolvedValue({
      value: settingValue('diff_view', '"unified"', false),
    })

    const ctx = captureContext()
    await ctx.get().dual.diffView.setAccount('split')
    await ctx.get().dual.turnEndSound.setAccount('none')
    await ctx.get().dual.diffView.reset()

    const expectedClientId = laneClientId('prefs')
    expect(updateUserSetting).toHaveBeenNthCalledWith(1, {
      key: 'diff_view',
      partialJson: '"split"',
      clientId: expectedClientId,
      clientSeq: 1n,
    })
    expect(updateUserSetting).toHaveBeenNthCalledWith(2, {
      key: 'turn_end_sound',
      partialJson: '"none"',
      clientId: expectedClientId,
      clientSeq: 2n,
    })
    expect(resetUserSetting).toHaveBeenCalledExactlyOnceWith({
      key: 'diff_view',
      clientId: expectedClientId,
      clientSeq: 3n,
    })
  })

  it('applies emitUserSettingsPush immediately to account() while preserving local browser overrides', async () => {
    const accountKey = storageAccountFor(TEST_HUB, TEST_USER_ID)
    const ctx = captureContext()
    await flushMicrotasks()

    // Set a device-local override on theme, leave diffView following the account default.
    ctx.get().dual.theme.setBrowser({ name: 'nord', mode: 'dark' })
    expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' })

    emitUserSettingsPush({
      accountKey,
      ackedClientSeq: 0,
      values: [
        settingValue('theme', JSON.stringify({ name: 'ayu', mode: 'light' }), true) as never,
        settingValue('diff_view', '"split"', true) as never,
      ],
    })

    // Remote account defaults update immediately...
    expect(ctx.get().dual.theme.account()).toEqual({ name: 'ayu', mode: 'light' })
    expect(ctx.get().dual.diffView.account()).toBe('split')
    expect(ctx.get().diffView()).toBe('split')
    // ...while the local device override on theme remains untouched.
    expect(ctx.get().dual.theme.browser()).toEqual({ name: 'nord', mode: 'dark' })
    expect(ctx.get().theme()).toEqual({ name: 'nord', mode: 'dark' })

    // Clearing the device override exposes the newly synced account default.
    ctx.get().dual.theme.setBrowser(null)
    expect(ctx.get().theme()).toEqual({ name: 'ayu', mode: 'light' })
  })

  it('resets the prefs SyncEngine on storageAccount switch and ignores stale pushes for another accountKey', async () => {
    const accountA = storageAccountFor(TEST_HUB, TEST_USER_ID)
    const accountB = storageAccountFor(TEST_HUB, 'otheraccount')
    const ctx = captureContext()
    await flushMicrotasks()

    emitUserSettingsPush({
      accountKey: accountA,
      ackedClientSeq: 0,
      values: [
        settingValue('diff_view', '"split"', true) as never,
      ],
    })
    expect(ctx.get().dual.diffView.account()).toBe('split')
    expect(ctx.get().accountCustomized().diff_view).toBe(true)

    // Switch storageAccount to accountB: account settings must reset cleanly.
    setStorageAccountForTests('otheraccount')
    expect(ctx.get().dual.diffView.account()).toBe('unified')
    expect(ctx.get().accountCustomized()).toEqual({})

    // A stale push for accountA must be ignored under accountB.
    emitUserSettingsPush({
      accountKey: accountA,
      ackedClientSeq: 0,
      values: [
        settingValue('diff_view', '"split"', true) as never,
      ],
    })
    expect(ctx.get().dual.diffView.account()).toBe('unified')

    // A push for accountB applies cleanly.
    emitUserSettingsPush({
      accountKey: accountB,
      ackedClientSeq: 0,
      values: [
        settingValue('turn_end_sound', '"none"', true) as never,
      ],
    })
    expect(ctx.get().dual.turnEndSound.account()).toBe('none')
  })

  it('retries transient unavailable errors once on resetUserSetting instead of classifying every RPC error as rejected', async () => {
    resetUserSetting
      .mockRejectedValueOnce(new ConnectError('temporary outage', Code.Unavailable))
      .mockResolvedValueOnce({
        value: settingValue('diff_view', '"unified"', false),
      })
    const ctx = captureContext()
    await flushMicrotasks()

    await ctx.get().dual.diffView.reset()
    expect(resetUserSetting).toHaveBeenCalledTimes(2)
    expect(ctx.get().dual.diffView.account()).toBe('unified')
  })

  it('prevents an in-flight HTTP reload from clobbering a mid-flight WS push', async () => {
    const accountA = storageAccountFor(TEST_HUB, TEST_USER_ID)
    let resolveReload!: (value: unknown) => void
    listUserSettings.mockImplementationOnce(() => new Promise((resolve) => {
      resolveReload = resolve
    }))

    const ctx = captureContext()
    await flushMicrotasks()

    // While HTTP reload() is in flight, a WS push updates diff_view to split.
    emitUserSettingsPush({
      accountKey: accountA,
      ackedClientSeq: 0,
      values: [
        settingValue('diff_view', '"split"', true) as never,
      ],
    })
    expect(ctx.get().dual.diffView.account()).toBe('split')

    // Now the earlier HTTP reload resolves with stale values + descriptors:
    // descriptors must still adopt, while stale HTTP values must NOT overwrite the WS push.
    const desc = { key: 'diff_view', category: 'appearance', label: 'Diff view' }
    resolveReload({
      descriptors: [desc],
      values: [
        settingValue('diff_view', '"unified"', false),
      ],
    })
    await flushMicrotasks()
    expect(ctx.get().dual.diffView.account()).toBe('split')
    expect(ctx.get().accountDescriptors()).toEqual([desc])
  })

  it('clears lastRawValues when updateUserSetting commits without resp.value so a later WS revert is not dropped', async () => {
    const accountA = storageAccountFor(TEST_HUB, TEST_USER_ID)
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('diff_view', '"unified"', false),
      ],
    })
    updateUserSetting.mockResolvedValueOnce({})

    const ctx = captureContext()
    await flushMicrotasks()
    expect(ctx.get().dual.diffView.account()).toBe('unified')

    // Optimistic update commits with omitted resp.value.
    await ctx.get().dual.diffView.setAccount('split')
    expect(ctx.get().dual.diffView.account()).toBe('split')

    // A later WS push restores the prior raw JSON '"unified"': it must NOT be
    // deduplicated against stale lastRawValues.
    emitUserSettingsPush({
      accountKey: accountA,
      ackedClientSeq: 1,
      values: [
        settingValue('diff_view', '"unified"', false) as never,
      ],
    })
    expect(ctx.get().dual.diffView.account()).toBe('unified')
  })

  it('reverts optimistic value when updateUserSetting returns an unparseable resp.value', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('diff_view', '"unified"', false),
      ],
    })
    updateUserSetting.mockResolvedValueOnce({
      value: settingValue('diff_view', '"not-a-valid-diff-view"', true),
    })

    const ctx = captureContext()
    await flushMicrotasks()
    expect(ctx.get().dual.diffView.account()).toBe('unified')

    await ctx.get().dual.diffView.setAccount('split')
    // Server value failed local parse: must keep the previous authoritative
    // value instead of committing the unvalidated optimistic value.
    expect(ctx.get().dual.diffView.account()).toBe('unified')
    expect(ctx.get().dual.diffView.customized()).toBe(false)
  })

  it('does not revert to stale holdEntry when non-optimistic updateUserSetting commits without resp.value', async () => {
    const accountA = storageAccountFor(TEST_HUB, TEST_USER_ID)
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('diff_view', '"unified"', false),
      ],
    })
    const write = deferred<Record<string, never>>()
    updateUserSetting.mockReturnValueOnce(write.promise)

    const ctx = captureContext()
    await flushMicrotasks()
    expect(ctx.get().dual.diffView.account()).toBe('unified')

    // Non-optimistic update captures holdEntry='unified'.
    const pending = ctx.get().updateUserSetting('diff_view', 'split')

    // Before RPC returns, a WS push moves authoritative diff_view to 'split'.
    emitUserSettingsPush({
      accountKey: accountA,
      ackedClientSeq: 0,
      values: [
        settingValue('diff_view', '"split"', true) as never,
      ],
    })

    // RPC commits without resp.value: must preserve authoritative 'split',
    // not roll back to the stale captured holdEntry 'unified'.
    write.resolve({})
    await pending
    expect(ctx.get().dual.diffView.account()).toBe('split')
  })
})

describe('PreferencesContext — untrusted links dual settings', () => {
  it('resolves an explicit empty browser override for trustedLinkDomains instead of falling back to defaults', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('confirm_untrusted_links', 'true', false),
        settingValue('trusted_link_domains', '["github.com"]', false),
      ],
    })

    const ctx = captureContext()
    await flushMicrotasks()
    expect(ctx.get().confirmUntrustedLinks()).toBe(true)
    expect(ctx.get().trustedLinkDomains()).toEqual(['github.com'])

    ctx.get().dual.trustedLinkDomains.setBrowser([])
    expect(ctx.get().trustedLinkDomains()).toEqual([])
    expect(loadBrowserPrefs().trustedLinkDomains).toEqual([])

    ctx.get().dual.trustedLinkDomains.setBrowser(null)
    expect(ctx.get().trustedLinkDomains()).toEqual(['github.com'])
  })

  it('merges domains through addTrustedLinkDomains onto the active tier without duplicates', async () => {
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('trusted_link_domains', '["github.com"]', false),
      ],
    })
    updateUserSetting.mockResolvedValueOnce({
      value: settingValue('trusted_link_domains', '["github.com","*.acme.example"]', true),
    })

    const ctx = captureContext()
    await flushMicrotasks()

    await ctx.get().addTrustedLinkDomains(['github.com', '*.acme.example', '*.acme.example'])
    expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'trusted_link_domains',
      partialJson: '["github.com","*.acme.example"]',
    }))
    expect(ctx.get().trustedLinkDomains()).toEqual(['github.com', '*.acme.example'])

    // When a device override is active, addTrustedLinkDomains updates the device tier instead of calling the hub.
    updateUserSetting.mockClear()
    ctx.get().dual.trustedLinkDomains.setBrowser(['github.com'])
    await ctx.get().addTrustedLinkDomains(['linear.app'])
    expect(updateUserSetting).not.toHaveBeenCalled()
    expect(ctx.get().trustedLinkDomains()).toEqual(['github.com', 'linear.app'])
    expect(loadBrowserPrefs().trustedLinkDomains).toEqual(['github.com', 'linear.app'])
  })

  it('ignores invalid or already-present patterns and refuses adding past the cap in addTrustedLinkDomains', async () => {
    const full = Array.from({ length: MAX_TRUSTED_LINK_DOMAINS }, (_, i) => `host-${i}.example`)
    listUserSettings.mockResolvedValue({
      descriptors: [],
      values: [
        settingValue('trusted_link_domains', JSON.stringify(full), true),
      ],
    })

    const ctx = captureContext()
    await flushMicrotasks()
    updateUserSetting.mockClear()

    // Invalid and duplicate entries are no-ops.
    await ctx.get().addTrustedLinkDomains(['*.com', 'host-0.example'])
    expect(updateUserSetting).not.toHaveBeenCalled()

    // Adding a new valid domain at capacity is refused without issuing an RPC.
    await ctx.get().addTrustedLinkDomains(['overflow.example'])
    expect(updateUserSetting).not.toHaveBeenCalled()
    expect(ctx.get().trustedLinkDomains()).toHaveLength(MAX_TRUSTED_LINK_DOMAINS)
  })
})
