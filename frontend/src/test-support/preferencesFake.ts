import type { DualPreference } from '~/context/PreferencesContext'
import { vi } from 'vitest'
import { TRUSTED_LINK_DEFAULT_DOMAINS } from '~/generated/contracts/trusted-links'
import {
  SETTING_CONFIRM_UNTRUSTED_LINKS_DEFAULT,
  SETTING_DIRECTORY_PICKER_SHOW_HIDDEN_DEFAULT,
  SETTING_EXPAND_AGENT_THOUGHTS_DEFAULT,
  SETTING_KEY_CONFIRM_UNTRUSTED_LINKS,
  SETTING_KEY_DIRECTORY_PICKER_SHOW_HIDDEN,
  SETTING_KEY_EXPAND_AGENT_THOUGHTS,
  SETTING_KEY_SHOW_COMPOSER_STATUS_BAR,
  SETTING_KEY_SHOW_DEVTOOLS_REMINDERS,
  SETTING_KEY_SHOW_HIDDEN_MESSAGES,
  SETTING_KEY_STEER_ON_SEND,
  SETTING_KEY_TERMINAL_BACKGROUND_OPACITY,
  SETTING_KEY_TERMINAL_FONT_SIZE,
  SETTING_KEY_TERMINAL_SEE_THROUGH,
  SETTING_KEY_TRUSTED_LINK_DOMAINS,
  SETTING_SHOW_COMPOSER_STATUS_BAR_DEFAULT,
  SETTING_SHOW_DEVTOOLS_REMINDERS_DEFAULT,
  SETTING_SHOW_HIDDEN_MESSAGES_DEFAULT,
  SETTING_STEER_ON_SEND_DEFAULT,
  SETTING_TERMINAL_BACKGROUND_OPACITY_DEFAULT,
  SETTING_TERMINAL_FONT_SIZE_DEFAULT,
  SETTING_TERMINAL_SEE_THROUGH_DEFAULT,
} from '~/generated/contracts/user-settings'

/**
 * A dual-tier preference double: every writer is a spy, both readers
 * return the seed, and no browser override is set.
 */
function fakeDual<T>(protoKey: string, value: T): DualPreference<T> & {
  setBrowser: ReturnType<typeof vi.fn>
  setAccount: ReturnType<typeof vi.fn>
  reset: ReturnType<typeof vi.fn>
} {
  return {
    protoKey,
    resolved: () => value,
    browser: () => null,
    account: () => value,
    setBrowser: vi.fn(),
    setAccount: vi.fn(),
    customized: () => false,
    reset: vi.fn(async () => {}),
  } as never
}

/**
 * A preference-context double for the settings tests: every setter the reset
 * and binding paths can reach is a spy. Cast to PreferencesState at the
 * call site; only the members under test need to behave.
 *
 * The dual preferences are NESTED, matching the context: one entry per key
 * instead of four spies each. A test that needs a real value overrides the
 * whole entry.
 */
export function makeFakePrefs() {
  return {
    dual: {
      theme: fakeDual('theme', { name: 'default', mode: 'system' }),
      terminalTheme: fakeDual('terminal_theme', { name: 'default', mode: 'dark' }),
      syntaxTheme: fakeDual('syntax_theme', { name: 'match-ui', mode: 'match-ui' }),
      diffView: fakeDual('diff_view', 'unified'),
      compactIndentation: fakeDual('compact_indentation', false),
      turnEndSound: fakeDual('turn_end_sound', 'ding-dong'),
      turnEndSoundVolume: fakeDual('turn_end_sound_volume', 100),
      terminalFontSize: fakeDual(SETTING_KEY_TERMINAL_FONT_SIZE, SETTING_TERMINAL_FONT_SIZE_DEFAULT),
      terminalBackgroundOpacity: fakeDual(SETTING_KEY_TERMINAL_BACKGROUND_OPACITY, SETTING_TERMINAL_BACKGROUND_OPACITY_DEFAULT),
      terminalSeeThrough: fakeDual(SETTING_KEY_TERMINAL_SEE_THROUGH, SETTING_TERMINAL_SEE_THROUGH_DEFAULT),
      quakeOrientation: fakeDual('quake_orientation', 'top'),
      quakeSizePercent: fakeDual('quake_size_percent', 65),
      quakeAnimationMs: fakeDual('quake_animation_ms', 200),
      debugLogging: fakeDual('debug_logging', false),
      uiFonts: fakeDual('ui_fonts', { enabled: false, fonts: [] as string[] }),
      monoFonts: fakeDual('mono_fonts', { enabled: false, fonts: [] as string[] }),
      trayEnabled: fakeDual('tray_enabled', false),
      trayOnClose: fakeDual('tray_on_close', 'tray'),
      trayOnMinimize: fakeDual('tray_on_minimize', 'taskbar'),
      startOnLogin: fakeDual('start_on_login', false),
      startMinimized: fakeDual('start_minimized', 'window'),
      expandAgentThoughts: fakeDual(SETTING_KEY_EXPAND_AGENT_THOUGHTS, SETTING_EXPAND_AGENT_THOUGHTS_DEFAULT),
      showHiddenMessages: fakeDual(SETTING_KEY_SHOW_HIDDEN_MESSAGES, SETTING_SHOW_HIDDEN_MESSAGES_DEFAULT),
      steerOnSend: fakeDual(SETTING_KEY_STEER_ON_SEND, SETTING_STEER_ON_SEND_DEFAULT),
      showComposerStatusBar: fakeDual(SETTING_KEY_SHOW_COMPOSER_STATUS_BAR, SETTING_SHOW_COMPOSER_STATUS_BAR_DEFAULT),
      showDevtoolsReminders: fakeDual(SETTING_KEY_SHOW_DEVTOOLS_REMINDERS, SETTING_SHOW_DEVTOOLS_REMINDERS_DEFAULT),
      directoryPickerShowHidden: fakeDual(SETTING_KEY_DIRECTORY_PICKER_SHOW_HIDDEN, SETTING_DIRECTORY_PICKER_SHOW_HIDDEN_DEFAULT),
      confirmUntrustedLinks: fakeDual(SETTING_KEY_CONFIRM_UNTRUSTED_LINKS, SETTING_CONFIRM_UNTRUSTED_LINKS_DEFAULT),
      trustedLinkDomains: fakeDual(SETTING_KEY_TRUSTED_LINK_DOMAINS, [...TRUSTED_LINK_DEFAULT_DOMAINS]),
    },
    accountCustomized: () => ({} as Record<string, boolean>),
    resetUserSetting: vi.fn(async () => {}),
    // The real one opens a batch and stores one document at the end. The
    // double runs the body straight through, so a test observes the writes
    // it made rather than the batching.
    batchBrowserPrefWrites: vi.fn((body: () => void) => body()),
    setEnterKeyMode: vi.fn(),
    setTerminalRenderer: vi.fn(),
    setPreferredExternalAppId: vi.fn(),
    setExpandAgentThoughts: vi.fn(),
    setRevealAfterDownload: vi.fn(),
    setShowComposerStatusBar: vi.fn(),
    setSteerOnSend: vi.fn(),
    setDirectoryPickerShowHidden: vi.fn(),
    confirmUntrustedLinks: () => SETTING_CONFIRM_UNTRUSTED_LINKS_DEFAULT,
    setConfirmUntrustedLinks: vi.fn(),
    trustedLinkDomains: () => [...TRUSTED_LINK_DEFAULT_DOMAINS],
    setTrustedLinkDomains: vi.fn(),
    addTrustedLinkDomains: vi.fn(),
    showDevtoolsReminders: () => true,
    snoozeDevtoolsReminders: vi.fn(),
    setDesktopNotifications: vi.fn(),
    setShowHiddenMessages: vi.fn(),
    doubleTapShiftCommandPalette: () => true,
    setDoubleTapShiftCommandPalette: vi.fn(),
    autoReplaceShortcodes: () => true,
    setAutoReplaceShortcodes: vi.fn(),
    showSidebarUsageStrip: () => true,
    setShowSidebarUsageStrip: vi.fn(),
    usagePaceMode: () => 'workday' as const,
    setUsagePaceMode: vi.fn(),
    usageRedactPii: () => false,
    setUsageRedactPii: vi.fn(),
    dataAtLogOut: () => 'ask' as const,
    setDataAtLogOut: vi.fn(),
  }
}
