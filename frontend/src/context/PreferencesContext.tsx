import type { Accessor, ParentComponent } from 'solid-js'
import type { WorkerTrustScope } from './AuthContext'
import type { SettingQuakeOrientation } from '~/generated/contracts/user-settings'
import type { SettingDescriptor, SettingValue } from '~/generated/proto/leapmux/v1/settings_pb'
import type { BrowserPreferences, BrowserPrefValue, DataAtLogOut, EnterKeyMode, TerminalRendererPreference, UsagePaceMode } from '~/lib/browserPreferences'
import type { StorageAccount } from '~/lib/browserStorage'
import type { UserKeybindingOverride } from '~/lib/shortcuts/types'
import type { SyncDispatchOutcome } from '~/lib/sync/syncEngine'
import type { TerminalThemeValue, ThemeValue } from '~/styles/themes'
import { batch, createComputed, createEffect, createMemo, createSignal, on, onCleanup, onMount, untrack, useContext } from 'solid-js'
import { userClient } from '~/api/clients'
import { showWarnToast } from '~/components/common/Toast'
import {
  START_MINIMIZED_MINIMIZED,
  START_MINIMIZED_WINDOW,
  TRAY_ON_CLOSE_QUIT,
  TRAY_ON_CLOSE_TRAY,
  TRAY_ON_MINIMIZE_TASKBAR,
  TRAY_ON_MINIMIZE_TRAY,
} from '~/generated/contracts/desktop'
import {
  MAX_TRUSTED_LINK_DOMAINS,
  TRUSTED_LINK_DEFAULT_DOMAINS,
} from '~/generated/contracts/trusted-links'
import {
  SETTING_COMPACT_INDENTATION_DEFAULT,
  SETTING_CONFIRM_UNTRUSTED_LINKS_DEFAULT,
  SETTING_DIFF_VIEW_DEFAULT,
  SETTING_DIFF_VIEW_VALUES,
  SETTING_DIRECTORY_PICKER_SHOW_HIDDEN_DEFAULT,
  SETTING_EXPAND_AGENT_THOUGHTS_DEFAULT,
  SETTING_KEY_COMPACT_INDENTATION,
  SETTING_KEY_CONFIRM_UNTRUSTED_LINKS,
  SETTING_KEY_DEBUG_LOGGING,
  SETTING_KEY_DIFF_VIEW,
  SETTING_KEY_DIRECTORY_PICKER_SHOW_HIDDEN,
  SETTING_KEY_EXPAND_AGENT_THOUGHTS,
  SETTING_KEY_KEYBINDINGS,
  SETTING_KEY_MONO_FONTS,
  SETTING_KEY_QUAKE_ANIMATION_MS,
  SETTING_KEY_QUAKE_ORIENTATION,
  SETTING_KEY_QUAKE_SIZE_PERCENT,
  SETTING_KEY_SHOW_COMPOSER_STATUS_BAR,
  SETTING_KEY_SHOW_DEVTOOLS_REMINDERS,
  SETTING_KEY_SHOW_HIDDEN_MESSAGES,
  SETTING_KEY_START_MINIMIZED,
  SETTING_KEY_START_ON_LOGIN,
  SETTING_KEY_STEER_ON_SEND,
  SETTING_KEY_SYNTAX_THEME,
  SETTING_KEY_TERMINAL_BACKGROUND_OPACITY,
  SETTING_KEY_TERMINAL_FONT_SIZE,
  SETTING_KEY_TERMINAL_SEE_THROUGH,
  SETTING_KEY_TERMINAL_THEME,
  SETTING_KEY_THEME,
  SETTING_KEY_TRAY_ENABLED,
  SETTING_KEY_TRAY_ON_CLOSE,
  SETTING_KEY_TRAY_ON_MINIMIZE,
  SETTING_KEY_TRUSTED_LINK_DOMAINS,
  SETTING_KEY_TURN_END_SOUND,
  SETTING_KEY_TURN_END_SOUND_VOLUME,
  SETTING_KEY_UI_FONTS,
  SETTING_QUAKE_ANIMATION_MS_DEFAULT,
  SETTING_QUAKE_ANIMATION_MS_MAX,
  SETTING_QUAKE_ANIMATION_MS_MIN,
  SETTING_QUAKE_ORIENTATION_DEFAULT,
  SETTING_QUAKE_ORIENTATION_VALUES,
  SETTING_QUAKE_SIZE_PERCENT_DEFAULT,
  SETTING_QUAKE_SIZE_PERCENT_MAX,
  SETTING_QUAKE_SIZE_PERCENT_MIN,
  SETTING_SHOW_COMPOSER_STATUS_BAR_DEFAULT,
  SETTING_SHOW_DEVTOOLS_REMINDERS_DEFAULT,
  SETTING_SHOW_HIDDEN_MESSAGES_DEFAULT,
  SETTING_STEER_ON_SEND_DEFAULT,
  SETTING_TERMINAL_BACKGROUND_OPACITY_DEFAULT,
  SETTING_TERMINAL_BACKGROUND_OPACITY_MAX,
  SETTING_TERMINAL_BACKGROUND_OPACITY_MIN,
  SETTING_TERMINAL_FONT_SIZE_DECIMAL_PLACES,
  SETTING_TERMINAL_FONT_SIZE_DEFAULT,
  SETTING_TERMINAL_FONT_SIZE_MAX,
  SETTING_TERMINAL_FONT_SIZE_MIN,
  SETTING_TERMINAL_SEE_THROUGH_DEFAULT,
  SETTING_TURN_END_SOUND_VOLUME_MAX,
  SETTING_TURN_END_SOUND_VOLUME_MIN,
} from '~/generated/contracts/user-settings'
import { NAME_BYTE_LIMIT } from '~/generated/contracts/validate'
import { batchBrowserPrefWrites, loadBrowserPrefs, updateBrowserPref } from '~/lib/browserPreferences'
import { hasStorageAccount, KEY_BROWSER_PREFS, KEY_PREFERRED_EXTERNAL_APP, localStorageGet, localStorageRemove, localStorageSet, onStorageAccountChange, onStorageChanged, storageAccountId, storedKeyFor } from '~/lib/browserStorage'
import { createStableContext } from '~/lib/createStableContext'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { formatErrorMessage } from '~/lib/errors'
import { buildFontFamily, DEFAULT_MONO_FONT_FAMILY } from '~/lib/fontStack'
import { createKeyedQueue } from '~/lib/keyedQueue'
import { createKeyedSeq } from '~/lib/keyedSeq'
import { createLogger, setDebugEnabled } from '~/lib/logger'
import { parseSettingJson } from '~/lib/settingJson'
import { subscribeUserSettingsPush } from '~/lib/sync/accountStateBus'
import { classifySyncRpcError } from '~/lib/sync/errorClassification'
import { createSyncEngine } from '~/lib/sync/syncEngine'
import { getTerminalRendererPreference } from '~/lib/terminal'
import { applyTheme, DEFAULT_SYNTAX_THEME_VALUE, DEFAULT_TERMINAL_THEME_VALUE, DEFAULT_THEME_VALUE, parseTerminalThemeValue, parseThemeValue } from '~/lib/themeStore'
import { parseTrustedDomainList, validateTrustedDomainPattern } from '~/lib/trustedLinkDomains'
import { sanitizeName } from '~/lib/validate'
import { useOptionalAuth } from './AuthContext'

const log = createLogger('PreferencesContext')
const DEVTOOLS_REMINDER_PAUSE_MS = 24 * 60 * 60 * 1000

export type DiffViewPreference = 'unified' | 'split'
export type TurnEndSoundPreference = 'none' | 'ding-dong'
/**
 * Which edge of the centre area the quake panel slides in from. The value picks
 * the slide axis and its sign together, so there is no separate direction.
 *
 * Derived from the contract rather than written again: the hub validates the
 * same four tokens, and a fifth added there must not need a second edit here.
 */
export type QuakeOrientation = SettingQuakeOrientation

/**
 * The three Desktop enums, DERIVED from the generated tokens rather than
 * retyped.
 *
 * The emitted constants carry `as const`, so `typeof X` is the literal type. A
 * token renamed in contracts/desktop.json therefore fails the type check here,
 * where a hand-written union would keep compiling and quietly narrow to a value
 * the hub no longer sends. These are the one setting family a third language
 * (the Rust shell) also spells, which is why they are contract-backed at all.
 */
export type TrayOnClosePreference = typeof TRAY_ON_CLOSE_TRAY | typeof TRAY_ON_CLOSE_QUIT
export type TrayOnMinimizePreference = typeof TRAY_ON_MINIMIZE_TRAY | typeof TRAY_ON_MINIMIZE_TASKBAR
export type StartMinimizedPreference = typeof START_MINIMIZED_WINDOW | typeof START_MINIMIZED_MINIMIZED

/**
 * One font-family tier: the enable switch plus the ordered stack. Mirrors the
 * backend's `FontFamilyValue` (usersettings keys `ui_fonts` / `mono_fonts`)
 * exactly — the whole object is the override unit on both tiers, because
 * overriding the toggle and the list independently gives incoherent states.
 */
export interface FontTier {
  enabled: boolean
  fonts: string[]
}

export interface PreferencesState {
  /** Resolved theme preference (browser override → account default → hardcoded default). */
  theme: () => ThemeValue
  /** Resolved terminal theme preference. */
  terminalTheme: () => TerminalThemeValue
  syntaxTheme: () => TerminalThemeValue
  /** Resolved UI font tier (browser override → account). */
  uiFonts: () => FontTier
  /** Resolved mono font tier (browser override → account). */
  monoFonts: () => FontTier
  /** CSS font-family for monospace contexts. Uses custom fonts if enabled, else default. */
  monoFontFamily: () => string
  /** CSS font-family for UI contexts. Only returns a value if custom fonts are enabled and non-empty. */
  uiFontFamily: () => string | undefined
  /** Resolved diff view preference. */
  diffView: () => DiffViewPreference
  /** Whether the levels of every tree stand closer to each other. `app.tsx` puts it on the page. */
  compactIndentation: () => boolean
  /** Resolved turn end sound preference. */
  turnEndSound: () => TurnEndSoundPreference
  /** Resolved turn end sound volume (0-100). */
  turnEndSoundVolume: () => number
  /** Resolved edge the quake terminal slides in from. */
  quakeOrientation: () => QuakeOrientation
  /** Resolved share of the centre area the quake terminal covers (20-100). */
  quakeSizePercent: () => number
  /** Resolved quake slide duration in milliseconds (0-2000). */
  quakeAnimationMs: () => number
  /** Resolved terminal background opacity (0.05-1). */
  terminalBackgroundOpacity: () => number
  /**
   * Resolved preference for showing what is behind the window through terminal
   * tabs (desktop app only). See `~/lib/seeThroughWindow`.
   */
  terminalSeeThrough: () => boolean
  /** Resolved debug logging preference. */
  debugLogging: () => boolean
  /** Resolved "show a tray / menu-bar icon" preference (desktop app only). */
  trayEnabled: () => boolean
  /** Resolved action for closing the window (desktop app only). */
  trayOnClose: () => TrayOnClosePreference
  /** Resolved action for minimizing the window (desktop app only). */
  trayOnMinimize: () => TrayOnMinimizePreference
  /** Resolved "start at login" preference (desktop app only). */
  startOnLogin: () => boolean
  /** Resolved window state for a login launch (desktop app only). */
  startMinimized: () => StartMinimizedPreference
  /** Resolved preference for starting thinking/reasoning bubbles expanded. */
  expandAgentThoughts: () => boolean
  setExpandAgentThoughts: (value: boolean) => Promise<void>
  /** Resolved preference for showing hidden messages in the chat view (developer feature). */
  showHiddenMessages: () => boolean
  setShowHiddenMessages: (value: boolean) => Promise<void>
  /**
   * Whether to reveal the saved file in the OS file manager after a
   * successful download (desktop only).
   */
  revealAfterDownload: () => boolean
  setRevealAfterDownload: (value: boolean) => void
  /** Resolved enter key mode. */
  enterKeyMode: () => EnterKeyMode
  setEnterKeyMode: (value: EnterKeyMode | null) => void
  /**
   * Resolved preference for showing the composer status bar
   * (branch/model/effort/mode + rate-limit/context chips) beneath the input box. Default on.
   */
  showComposerStatusBar: () => boolean
  setShowComposerStatusBar: (value: boolean) => Promise<void>
  /** Whether the banner may appear now, including any temporary pause on this device. */
  showDevtoolsReminders: () => boolean
  snoozeDevtoolsReminders: () => void
  /**
   * Resolved preference for whether the composer's primary send chord also
   * steers the message into a running turn ("Send and Steer"). Default on.
   */
  steerOnSend: () => boolean
  setSteerOnSend: (value: boolean) => Promise<void>
  /** Custom keybinding overrides (account-level, stored in Hub DB). */
  customKeybindings: () => UserKeybindingOverride[]
  setCustomKeybindings: (value: UserKeybindingOverride[]) => Promise<void>
  /** Effective terminal font size in CSS pixels. */
  terminalFontSize: () => number
  /** Terminal renderer preference (browser-only). */
  terminalRenderer: () => TerminalRendererPreference
  setTerminalRenderer: (value: TerminalRendererPreference | null) => void
  /** Preferred external application id (browser-only, desktop). */
  preferredExternalAppId: () => string | undefined
  setPreferredExternalAppId: (id: string | undefined) => void
  /** Resolved preference for showing hidden files in the directory picker (default on). */
  directoryPickerShowHidden: () => boolean
  setDirectoryPickerShowHidden: (value: boolean) => Promise<void>
  /** Resolved preference for confirming untrusted external links before opening (default on). */
  confirmUntrustedLinks: () => boolean
  setConfirmUntrustedLinks: (value: boolean) => Promise<void>
  /** Resolved list of canonical domains trusted to open `https:` links without prompting. */
  trustedLinkDomains: () => string[]
  setTrustedLinkDomains: (value: string[]) => Promise<void>
  /** Merge one or more canonical domain patterns into the active trusted-link-domains tier. */
  addTrustedLinkDomains: (patterns: readonly string[]) => Promise<void>

  /**
   * Browser-level desktop notifications (default off): terminal OSC alerts,
   * and `leapmux control notify` while the page is hidden.
   */
  desktopNotifications: () => boolean
  setDesktopNotifications: (value: boolean) => void
  /** Whether two quick taps of Shift open the command palette (browser-only, default on). */
  doubleTapShiftCommandPalette: () => boolean
  setDoubleTapShiftCommandPalette: (value: boolean) => void
  /** Whether closing-delimiter emoji/entity shortcodes auto-replace on typing `:` / `;` (browser-only, default on). */
  autoReplaceShortcodes: () => boolean
  setAutoReplaceShortcodes: (value: boolean) => void
  /** Whether the ambient Usage quota strip is shown in the left sidebar footer (browser-only, default on). */
  showSidebarUsageStrip: () => boolean
  setShowSidebarUsageStrip: (value: boolean) => void
  /** Quota pace-tick mode: workday (Mon–Fri) or continuous (24/7) (browser-only, default `'workday'`). */
  usagePaceMode: () => UsagePaceMode
  setUsagePaceMode: (value: UsagePaceMode) => void
  /** Whether account emails and org identifiers are redacted across Usage views (browser-only, default off). */
  usageRedactPii: () => boolean
  setUsageRedactPii: (value: boolean) => void
  /** What Log Out does with the data of the account in this browser (browser-only, default `'ask'`). */
  dataAtLogOut: () => DataAtLogOut
  setDataAtLogOut: (value: DataAtLogOut) => void

  /**
   * Every dual-tier preference, addressed by name.
   *
   * ONE member per key instead of one per TIER OPERATION (`browserX`,
   * `setBrowserX`, `accountX`, `setAccountX`, `resetX`, plus the resolved
   * accessor above). They are never useful apart — the settings registry
   * reads the resolved value, decides which tier a write lands on from
   * `browser()`, seeds an override from the other tier, and resets the
   * account tier by its own key — so naming them individually made a new
   * key cost an interface line, a provider line and a binding argument
   * EACH, every one of which could be wrong on its own.
   *
   * The RESOLVED accessors stay named above (`theme()`, `monoFonts()`,
   * …). They have consumers all over the app that care about the value and
   * nothing about its tiers.
   */
  dual: {
    theme: DualPreference<ThemeValue>
    terminalTheme: DualPreference<TerminalThemeValue>
    syntaxTheme: DualPreference<TerminalThemeValue>
    uiFonts: DualPreference<FontTier>
    monoFonts: DualPreference<FontTier>
    diffView: DualPreference<DiffViewPreference>
    compactIndentation: DualPreference<boolean>
    turnEndSound: DualPreference<TurnEndSoundPreference>
    turnEndSoundVolume: DualPreference<number>
    terminalFontSize: DualPreference<number>
    terminalBackgroundOpacity: DualPreference<number>
    terminalSeeThrough: DualPreference<boolean>
    quakeOrientation: DualPreference<QuakeOrientation>
    quakeSizePercent: DualPreference<number>
    quakeAnimationMs: DualPreference<number>
    debugLogging: DualPreference<boolean>
    trayEnabled: DualPreference<boolean>
    trayOnClose: DualPreference<TrayOnClosePreference>
    trayOnMinimize: DualPreference<TrayOnMinimizePreference>
    startOnLogin: DualPreference<boolean>
    startMinimized: DualPreference<StartMinimizedPreference>
    expandAgentThoughts: DualPreference<boolean>
    showHiddenMessages: DualPreference<boolean>
    steerOnSend: DualPreference<boolean>
    showComposerStatusBar: DualPreference<boolean>
    showDevtoolsReminders: DualPreference<boolean>
    directoryPickerShowHidden: DualPreference<boolean>
    confirmUntrustedLinks: DualPreference<boolean>
    trustedLinkDomains: DualPreference<string[]>
  }

  /** Which account keys carry a stored (customized) value, by proto key. */
  accountCustomized: () => Record<string, boolean>

  /**
   * The hub's SCHEMA for every account key, from the newest load that
   * succeeded. EMPTY until one does.
   *
   * The hub declares each account key's category, control kind, enum values
   * and numeric bounds (`usersettings/keys.go`), and the settings registry
   * joins its own presentation onto this rather than restating any of it.
   * So an account row cannot exist before the reply that describes it: a
   * failed load renders those rows not at all, which `accountLoadError`
   * beneath is what states to the user.
   *
   * The reply is kept here, and not in a second store, because this context
   * already fetches it once for the values and hands the result to every
   * reader. A second fetch is a second thing that can fail on its own.
   */
  accountDescriptors: () => SettingDescriptor[]

  /** Apply a group of device preference edits in one storage transaction. */
  batchBrowserPrefWrites: (body: () => void) => void

  /**
   * Merge a partial JSON document onto ONE account setting, server-first:
   * the server's effective value is applied to the signals on success.
   * REJECTS when the server refuses, so the row that made the write can
   * state the reason inline.
   */
  updateUserSetting: (key: string, partial: unknown) => Promise<void>
  /** Remove one account setting's stored value, returning it to its default. */
  resetUserSetting: (key: string) => Promise<void>
  /** The most recent account-settings load failure, or null. */
  accountLoadError: () => string | null
  /** Reload account settings from Hub. */
  reload: () => Promise<void>
  /**
   * Return every tier to its built-in default, for a page with no signed-in
   * account.
   *
   * A sign-out is client-side, so this provider and everything under it stay
   * mounted. Both tiers still hold the values of the account that LEFT -- the
   * device tier from its stored document, the account tier from its hub reply --
   * and `PreferencesApplier` keeps painting them. Without this the sign-in page
   * renders in the departed account's palette and fonts, which is the leak that
   * scoping the keys exists to close, in the window between sign-out and the
   * next sign-in.
   *
   * `usePreferencesForIdentity` calls it on the transition to no identity. The
   * SEEDING half needs no call: the provider subscribes to
   * `onStorageAccountChange`, so an account arriving re-reads the device tier on
   * its own.
   */
  resetForSignOut: () => void
  /** Clear the departing account’s settings before loading the next session. */
  resetAccountSettings: () => void
}

const PreferencesContext = createStableContext<PreferencesState>('context/PreferencesContext')

/** Accept one of a closed set of string values, and refuse anything else. */
function oneOf<T extends string>(...allowed: T[]): (raw: unknown) => T | undefined {
  return raw => (allowed.includes(raw as T)
    ? raw as T
    : undefined)
}

/**
 * Accept a stored number inside a closed range, and refuse anything else.
 *
 * The numeric sibling of {@link oneOf}, and the reason it exists is stricter
 * than symmetry: every value it guards is interpolated into a CSS custom
 * property, so a hand-edited entry such as `65%; position: fixed` must never
 * reach the style attribute. `Number.isFinite` is required, because
 * `typeof NaN === 'number'`, and it is also what refuses Infinity.
 */
function numberInRange(min: number, max: number): (raw: unknown) => number | undefined {
  return raw => (typeof raw === 'number' && Number.isFinite(raw) && raw >= min && raw <= max
    ? raw
    : undefined)
}

function terminalFontSizeError(size: number): string | undefined {
  const min = SETTING_TERMINAL_FONT_SIZE_MIN
  const max = SETTING_TERMINAL_FONT_SIZE_MAX
  if (!Number.isFinite(size) || size < min || size > max)
    return `Enter a size from ${min} to ${max} px.`

  const scale = 10 ** SETTING_TERMINAL_FONT_SIZE_DECIMAL_PLACES
  if (Math.round(size * scale) / scale !== size)
    return `Use at most ${SETTING_TERMINAL_FONT_SIZE_DECIMAL_PLACES} decimal places.`
  return undefined
}

/** Accept a stored boolean, and refuse anything else. */
function parseBoolean(raw: unknown): boolean | undefined {
  return typeof raw === 'boolean'
    ? raw
    : undefined
}

/**
 * Accept one font tier, normalized to exactly its two fields, so a stored
 * document cannot carry an extra key into the signal. Anything else is
 * refused, at both tiers.
 */
function parseFontTier(raw: unknown): FontTier | undefined {
  if (typeof raw !== 'object' || raw === null)
    return undefined
  const tier = raw as { enabled?: unknown, fonts?: unknown }
  if (typeof tier.enabled !== 'boolean')
    return undefined
  // `fonts` may be ABSENT, and an absent list is an EMPTY list. The Go
  // field is `json:"fonts,omitempty"`, so the hub's own document for an
  // enabled tier with no families is `{"enabled":true}` — and that is the
  // mandatory FIRST state, because the stack row stays hidden until the
  // tier is on. Refusing it turned the toggle back off on the next load,
  // under a "Customized" badge over a value the row never showed.
  // `protoRegistry` states the same omitempty rule for the numeric zeros.
  if (tier.fonts !== undefined && !Array.isArray(tier.fonts))
    return undefined
  const stored: unknown[] = tier.fonts ?? []
  // Every element must be a string the HUB would also store, for two
  // separate reasons. `buildFontFamily` calls `.replace` on each one, so a
  // non-string element throws a TypeError inside the synchronous font
  // accessors and breaks the whole reactive computation that renders the
  // UI and terminal font family. And one parse guards BOTH tiers, so a
  // name the hub's `validateFontFamily` refuses must not reach the screen
  // from a hand-edited stored document either.
  const fonts: string[] = []
  for (const name of stored) {
    if (typeof name !== 'string' || !isStorableFontName(name))
      return undefined
    fonts.push(name)
  }
  return { enabled: tier.enabled, fonts }
}

/**
 * Whether the hub would store this font name unchanged.
 *
 * `usersettings.validateFontFamily` runs `validate.SanitizeName` and
 * refuses the name when the sanitized form differs — no control
 * character, no invisible format character, no repeated space, no leading
 * or trailing space, non-empty, at most 128 UTF-8 bytes. `sanitizeName` is
 * that same rule on this side, so the two are asserted equal here rather
 * than re-typed as a fourth character class.
 *
 * Neither side refuses a quote, a backslash, a `$` or a `%` any more. The
 * guard against a name that ends a CSS declaration is the escape in
 * {@link buildFontFamily}, which holds for whatever the store holds —
 * including the hand-edited document this function reads, which never
 * passes through the hub's validator at all.
 */
function isStorableFontName(name: string): boolean {
  // The length guard runs FIRST, and it is what bounds the work on this path.
  // `parseFontTier` calls this for every entry of the stored document on
  // every mount, and a hand-edited document can carry a string of any size.
  // `sanitizeName` below runs three regex passes over the whole value, and the
  // Go copy stops appending at 129 bytes where this one has no such stop.
  //
  // The guard cannot reject a storable name: `String.length` counts UTF-16
  // units, which is never MORE than the UTF-8 byte count, so a name over the
  // limit here is over the limit in bytes too. A name that the clean would
  // SHRINK under the limit is not storable either, because the test below
  // demands the cleaned form equal the input.
  if (name.length > NAME_BYTE_LIMIT)
    return false
  const { value, error } = sanitizeName(name)
  return error === null && value === name
}

/**
 * One setting the hub stores against the account.
 *
 * A key is declared ONCE, as a call to one of the two factories below. The
 * signal, the parse that guards a stored value, the optimistic write, and
 * the dispatch of a server reply all come from that single declaration —
 * before, each key was written out in four places that could disagree.
 */
interface AccountSetting<T> {
  /** The `usersettings` key on the wire. */
  protoKey: string
  /** The hub's stored value, or the built-in default until it answers. */
  account: Accessor<T>
  /**
   * Show the edit immediately and replace it with the hub's effective value.
   * If the newest edit fails, restore the last confirmed value and reject.
   */
  setAccount: (value: T) => Promise<void>
  /** Whether the hub holds a stored value for this key. */
  customized: Accessor<boolean>
  /** Remove the stored value, returning this key to its built-in default. */
  reset: () => Promise<void>
  /** Parse one wire JSON value for this key, or return undefined to refuse it. */
  parse: (raw: unknown) => T | undefined
}

/**
 * An account setting that a browser override can shadow. The override
 * wins while it is set; null means "use the account value".
 */
interface DualSetting<T> extends AccountSetting<T> {
  browser: Accessor<T | null>
  setBrowser: (value: T | null) => void
  /** browser() ?? account(). */
  resolved: Accessor<T>
}

/**
 * One dual-tier preference, as a consumer addresses it.
 *
 * The members travel TOGETHER because a caller that has one almost always
 * needs the rest: the settings registry reads the resolved value, decides
 * which tier a write lands on from `browser()`, seeds an override from
 * the other tier, and states whether the account tier holds a stored value
 * it can remove. Naming them individually on the context meant one
 * interface member, one provider line and one binding argument EACH, all
 * of which a new key had to get right separately — and a `bind` that
 * wired one key's browser tier to another key's account tier compiled
 * cleanly.
 *
 * `applyServer` stays off this type: it is how the context talks to the
 * wire, not how a consumer edits a value. `protoKey` travels WITH the
 * preference, because a consumer that resets the account tier has to name
 * the key it removes — and re-stating that key at each binding is how a
 * row for one key came to reset another.
 */
export interface DualPreference<T> {
  /** The `usersettings` key this preference's account tier is stored under. */
  protoKey: string
  /** browser() ?? account(). */
  resolved: Accessor<T>
  /** The device-local override, or null while the account value applies. */
  browser: Accessor<T | null>
  setBrowser: (value: T | null) => void
  account: Accessor<T>
  /** REJECTS when the hub refuses, after restoring the pre-write value. */
  setAccount: (value: T) => Promise<void>
  /** Whether the hub holds a stored value for this key. */
  customized: Accessor<boolean>
  /** Remove the stored value, returning this key to its built-in default. */
  reset: () => Promise<void>
}

interface AccountSettingOptions<T> {
  protoKey: string
  /** The value in force before the hub answers. */
  fallback: T
  /**
   * Accept one stored value, or return undefined to refuse it and keep
   * what the signal holds.
   */
  parse: (raw: unknown) => T | undefined
  /** Return the validation message for a rejected edit. */
  validationError?: (value: T) => string | undefined
}

interface DualSettingOptions<T> extends AccountSettingOptions<T> {
  /** The field of the consolidated browser-preferences document. */
  browserPrefKey: keyof BrowserPreferences
  /** Runs after a browser write, with the newly resolved value. */
  onBrowserWrite?: (resolved: T) => void
}

interface AccountSettingEntry {
  readonly value: unknown
  readonly customized: boolean
}

type AccountSettingsMap = ReadonlyMap<string, AccountSettingEntry>

interface CapturedAccount {
  readonly scope: WorkerTrustScope | undefined
  readonly expectedUserId: string | undefined
  readonly current: () => boolean
}

type PrefsSyncCmd
  = | {
    readonly kind: 'update'
    readonly key: string
    readonly partialJson: string
    readonly hasOptimisticValue: boolean
    readonly optimisticValue?: unknown
    readonly holdEntry?: AccountSettingEntry | undefined
    readonly account: CapturedAccount
  }
  | {
    readonly kind: 'reset'
    readonly key: string
    readonly account: CapturedAccount
  }

function reducePrefsState(state: AccountSettingsMap, cmd: PrefsSyncCmd): AccountSettingsMap {
  if (cmd.kind !== 'update')
    return state
  const next = new Map(state)
  if (cmd.hasOptimisticValue) {
    const prev = state.get(cmd.key)
    next.set(cmd.key, {
      value: cmd.optimisticValue,
      customized: prev?.customized ?? false,
    })
    return next
  }
  // Non-optimistic updateUserSetting: hold the displayed entry that was in
  // force when this command was issued so an earlier write's reply cannot
  // flash a superseded value while this newer write is still in flight.
  if (cmd.holdEntry !== undefined)
    next.set(cmd.key, cmd.holdEntry)
  else
    next.delete(cmd.key)
  return next
}

// A confirmed account can outlive this provider when the app remounts after
// an error. Keep its in-flight mutations ordered across that remount.
const accountWriteQueue = createKeyedQueue()
const accountWrites = new Map<StorageAccount, Set<{
  scope: WorkerTrustScope
  settled: Promise<unknown>
}>>()

export const PreferencesProvider: ParentComponent = (props) => {
  const auth = useOptionalAuth()
  let accountEpoch = 0

  function captureAccount(): CapturedAccount {
    const epoch = accountEpoch
    const scope = auth?.workerTrustScope()
    return {
      scope,
      expectedUserId: scope?.userId ?? undefined,
      current: () => epoch === accountEpoch && (scope === undefined
        || (scope.userId !== null && !scope.signal.aborted && auth?.workerTrustScope() === scope)),
    }
  }

  const activeAccountKey = (): string | null =>
    auth !== undefined
      ? auth.storageAccount()
      : storageAccountId()

  /**
   * Every device-tier signal, and how it re-reads and re-applies itself.
   *
   * THE DEVICE TIER CANNOT BE READ AT MOUNT. This provider sits above the
   * Router and renders unconditionally, so it mounts while the auth bootstrap
   * is still in flight; every stored preference is scoped to an account, and a
   * read before one resolves throws. So each signal starts at its own default,
   * and the entry it registers here is how it catches up.
   *
   * ONE registry rather than one array per purpose. Seeding an account,
   * following another tab and returning to the defaults are three passes over
   * the same set, and a second array is a set a signal can be missing from: the
   * cross-tab pass covered the dual settings alone, so a diff view or an
   * Enter-key mode changed next door did not follow, and neither did the
   * preference that lives in a key of its own.
   */
  interface DeviceTierEntry {
    /**
     * The LOGICAL storage name a write to this signal changes. Most share the
     * consolidated document; one has a key of its own.
     */
    storageName: string
    /**
     * Re-read the signal. `null` means "no account" and takes the built-in
     * default -- an entry that reads its own key MUST honour it, because the
     * namespace still points at the account that left.
     */
    seed: (prefs: BrowserPreferences | null) => void
    /** Re-apply the resolved value, for a setting that paints something. */
    apply?: () => void
  }

  const deviceTier: DeviceTierEntry[] = []

  /** Re-read every device-tier signal from the account now in force. */
  const reseedBrowserTier = () => {
    const prefs = loadBrowserPrefs()
    batch(() => {
      for (const entry of deviceTier)
        entry.seed(prefs)
    })
  }

  /**
   * Copy committed storage changes into the device tier. Stored keys carry
   * the account, and a null set asks every entry to reread its value.
   */
  const syncBrowserTier = (stored: ReadonlySet<string> | null) => {
    // No account, no document to read: every account-scoped read throws, and
    // nothing another tab wrote can belong to a page that has no identity.
    if (!hasStorageAccount() || (auth !== undefined && auth.workerTrustScope().userId === null))
      return
    const prefs = loadBrowserPrefs()
    batch(() => {
      for (const entry of deviceTier) {
        if (stored !== null && !stored.has(storedKeyFor(entry.storageName) ?? ''))
          continue
        entry.seed(prefs)
        // The applier, WITHOUT the write that a `set` performs. Echoing the
        // value back would publish it again from the tab that received it, and
        // the two tabs would write to each other for as long as both are open.
        entry.apply?.()
      }
    })
  }

  /**
   * One browser-only boolean with a fixed default.
   *
   * The document stores only the value that DIFFERS from the default, so a
   * preference left alone costs no bytes and a changed default reaches
   * every browser that never touched it.
   */
  function createBrowserToggle(key: keyof BrowserPreferences, defaultOn: boolean) {
    const [value, setSignal] = createSignal(defaultOn)
    deviceTier.push({
      storageName: KEY_BROWSER_PREFS,
      seed: (prefs) => {
        const stored = prefs?.[key]
        setSignal(typeof stored === 'boolean'
          ? stored
          : defaultOn)
      },
    })
    const set = (next: boolean) => {
      setSignal(next)
      updateBrowserPref(key, next === defaultOn
        ? undefined
        : next)
    }
    return [value, set] as const
  }

  // --- Browser-only preferences ---
  const [revealAfterDownload, setRevealAfterDownload] = createBrowserToggle('revealAfterDownload', true)
  const [desktopNotifications, setDesktopNotifications] = createBrowserToggle('desktopNotifications', false)
  const [doubleTapShiftCommandPalette, setDoubleTapShiftCommandPalette] = createBrowserToggle('doubleTapShiftCommandPalette', true)
  const [autoReplaceShortcodes, setAutoReplaceShortcodes] = createBrowserToggle('autoReplaceShortcodes', true)
  const [showSidebarUsageStrip, setShowSidebarUsageStrip] = createBrowserToggle('showSidebarUsageStrip', true)
  const [usageRedactPii, setUsageRedactPii] = createBrowserToggle('usageRedactPii', false)

  const [remindersPausedUntil, setRemindersPausedUntil] = createSignal(0)
  deviceTier.push({
    storageName: KEY_BROWSER_PREFS,
    seed: (prefs) => {
      const until = prefs?.devtoolsRemindersPausedUntil
      const now = Date.now()
      setRemindersPausedUntil(typeof until === 'number' && until > now && until <= now + DEVTOOLS_REMINDER_PAUSE_MS
        ? until
        : 0)
    },
  })
  function snoozeDevtoolsReminders() {
    const until = Date.now() + DEVTOOLS_REMINDER_PAUSE_MS
    setRemindersPausedUntil(until)
    updateBrowserPref('devtoolsRemindersPausedUntil', until)
  }

  // A suspended page can miss the deadline. Recompute the delay on return.
  // Expiry needs no storage write, which could erase a newer pause from another tab.
  const visible = useDocumentVisibility()
  createEffect(() => {
    const until = remindersPausedUntil()
    if (!until || !visible())
      return
    const remaining = until - Date.now()
    if (remaining <= 0) {
      setRemindersPausedUntil(0)
      return
    }
    const timer = setTimeout(() => setRemindersPausedUntil(0), remaining)
    onCleanup(() => clearTimeout(timer))
  })

  const [usagePaceMode, setUsagePaceModeSignal] = createSignal<UsagePaceMode>('workday')
  deviceTier.push({
    storageName: KEY_BROWSER_PREFS,
    seed: prefs => setUsagePaceModeSignal(
      oneOf<UsagePaceMode>('workday', 'continuous')(prefs?.usagePaceMode) ?? 'workday',
    ),
  })
  const setUsagePaceMode = (value: UsagePaceMode) => {
    setUsagePaceModeSignal(value)
    updateBrowserPref('usagePaceMode', value === 'workday'
      ? undefined
      : value)
  }

  const [dataAtLogOut, setDataAtLogOutSignal] = createSignal<DataAtLogOut>('ask')
  deviceTier.push({
    storageName: KEY_BROWSER_PREFS,
    seed: prefs => setDataAtLogOutSignal(
      oneOf<DataAtLogOut>('keep', 'delete')(prefs?.dataAtLogOut) ?? 'ask',
    ),
  })
  const setDataAtLogOut = (value: DataAtLogOut) => {
    setDataAtLogOutSignal(value)
    updateBrowserPref('dataAtLogOut', value === 'ask'
      ? undefined
      : value)
  }

  // A stored value is UNTRUSTED. `localStorageGet` casts rather than
  // checks, and the document it reads is editable by hand and outlives the
  // value set it was written against. An unrecognised mode reaches the
  // composer, whose menu compares against 'cmd-enter-sends' and renders
  // neither entry as checked, so the first click appears to do nothing.
  const [enterKeyMode, setEnterKeyModeSignal] = createSignal<EnterKeyMode>('cmd-enter-sends')
  deviceTier.push({
    storageName: KEY_BROWSER_PREFS,
    seed: prefs => setEnterKeyModeSignal(
      oneOf<EnterKeyMode>('enter-sends', 'cmd-enter-sends')(prefs?.enterKeyMode) ?? 'cmd-enter-sends',
    ),
  })
  const setEnterKeyMode = (value: EnterKeyMode | null) => {
    setEnterKeyModeSignal(value ?? 'cmd-enter-sends')
    updateBrowserPref('enterKeyMode', value ?? undefined)
  }

  // `~/lib/terminal` reads this same field with its own guard, so the
  // guard is imported rather than re-typed: two readers of one field that
  // disagree is the whole defect. A stored 'x' resolved to 'auto' for the
  // terminal and to 'x' for the settings row, whose enum control then held
  // a value absent from its three options.
  const [terminalRenderer, setTerminalRendererSignal] = createSignal<TerminalRendererPreference>('auto')
  deviceTier.push({
    storageName: KEY_BROWSER_PREFS,
    seed: prefs => setTerminalRendererSignal(getTerminalRendererPreference(prefs ?? {})),
  })
  const setTerminalRenderer = (value: TerminalRendererPreference | null) => {
    setTerminalRendererSignal(value ?? 'auto')
    updateBrowserPref('terminalRenderer', value ?? undefined)
  }

  const [preferredExternalAppId, setPreferredExternalAppIdSignal] = createSignal<string | undefined>(undefined)
  deviceTier.push({
    storageName: KEY_PREFERRED_EXTERNAL_APP,
    seed: prefs => setPreferredExternalAppIdSignal(
      prefs === null
        ? undefined
        : localStorageGet<string>(KEY_PREFERRED_EXTERNAL_APP),
    ),
  })
  const setPreferredExternalAppId = (id: string | undefined) => {
    setPreferredExternalAppIdSignal(id)
    if (id === undefined)
      localStorageRemove(KEY_PREFERRED_EXTERNAL_APP)
    else
      localStorageSet(KEY_PREFERRED_EXTERNAL_APP, id)
  }

  /**
   * The most recent account-settings load failure, or null.
   *
   * The surface that renders account rows has to state it, and only this
   * context can know. It fetches the reply once and hands it to every
   * reader, so a reader has no request of its own that could fail.
   */
  const [accountLoadError, setAccountLoadError] = createSignal<string | null>(null)

  /**
   * The hub's account-key schema, from the newest load that succeeded.
   *
   * A FAILED load leaves the previous schema in place rather than clearing
   * it. The keys the hub declares do not change while a page is open, so
   * dropping them on a transient failure would empty the dialog's account
   * rows for a reload that changes nothing.
   */
  const [accountDescriptors, setAccountDescriptors] = createSignal<SettingDescriptor[]>([])

  const issuedWrites = createKeyedSeq()
  const acceptedWrites = createKeyedSeq()
  let settingsPushEpoch = 0
  const loadSeq = createKeyedSeq()
  const lastRawValues = new Map<string, { effectiveJson: string, customized: boolean }>()

  const prefsEngine = createSyncEngine<AccountSettingsMap, PrefsSyncCmd, SettingValue | undefined>({
    lane: 'prefs',
    initialState: new Map(),
    reducer: reducePrefsState,
    classifyError: classifySyncRpcError,
    applyCommittedValue: (prev, cmd, value) => {
      if (value === undefined) {
        if (cmd.kind === 'update' && cmd.hasOptimisticValue) {
          // The RPC committed without returning a SettingValue payload: keep
          // the optimistic value as the baseline and clear any cached raw JSON
          // so a later WS delta carrying the previous value is not skipped.
          lastRawValues.delete(cmd.key)
          return reducePrefsState(prev, cmd)
        }
        return prev
      }
      const parsed = parseAccountValue(cmd.key, value)
      if (parsed === undefined)
        return prev
      lastRawValues.set(cmd.key, { effectiveJson: value.effectiveJson, customized: value.customized })
      const next = new Map(prev)
      next.set(cmd.key, parsed)
      return next
    },
    send: async (entries) => {
      const outcomes: SyncDispatchOutcome<SettingValue | undefined>[] = []
      for (const entry of entries) {
        const { cmd } = entry
        if (!cmd.account.current()) {
          outcomes.push({
            kind: 'unknown',
            reason: new Error('Account changed'),
          })
          continue
        }

        const storageAccount = cmd.account.scope?.storageAccount
        const runRpc = async (): Promise<SettingValue | undefined> => {
          // The request may have waited behind an old session's write across remount.
          if (!cmd.account.current())
            return undefined
          const identity = cmd.account.expectedUserId === undefined
            ? {}
            : { expectedUserId: cmd.account.expectedUserId }
          if (cmd.kind === 'update') {
            const resp = await userClient.updateUserSetting({
              key: cmd.key,
              partialJson: cmd.partialJson,
              clientId: entry.clientId,
              clientSeq: BigInt(entry.clientSeq),
              ...identity,
            })
            return resp.value
          }
          const resp = await userClient.resetUserSetting({
            key: cmd.key,
            clientId: entry.clientId,
            clientSeq: BigInt(entry.clientSeq),
            ...identity,
          })
          return resp.value
        }

        const rpcPromise = storageAccount == null
          ? runRpc()
          : accountWriteQueue.run(storageAccount, runRpc)

        if (cmd.account.scope !== undefined && storageAccount != null) {
          const writes = accountWrites.get(storageAccount) ?? new Set()
          const tracked = { scope: cmd.account.scope, settled: rpcPromise }
          writes.add(tracked)
          accountWrites.set(storageAccount, writes)
          const release = () => {
            writes.delete(tracked)
            if (writes.size === 0)
              accountWrites.delete(storageAccount)
          }
          void rpcPromise.then(release, release)
        }

        try {
          const value = await rpcPromise
          if (!cmd.account.current()) {
            outcomes.push({
              kind: 'unknown',
              reason: new Error('Account changed'),
            })
            continue
          }
          // Even a response superseded on screen is the state to restore if
          // the newer request fails. Record it before dispatching that request.
          acceptedWrites.next(cmd.key)
          outcomes.push({ kind: 'committed', value, ackedClientSeq: entry.clientSeq })
        }
        catch (err) {
          const kind = classifySyncRpcError(err)
          outcomes.push(
            kind === 'rejected'
              ? { kind: 'rejected', reason: err }
              : { kind: 'unknown', reason: err },
          )
        }
      }
      return outcomes
    },
  })

  onCleanup(() => {
    accountEpoch++
    prefsEngine.reset(new Map())
    prefsEngine.dispose()
  })

  /** Which account keys carry a stored value, by proto key. */
  const accountCustomized = createMemo<Record<string, boolean>>(() => {
    const result: Record<string, boolean> = {}
    for (const [key, entry] of prefsEngine.speculative()) {
      result[key] = entry.customized
    }
    return result
  })

  const reload = async () => {
    const account = captureAccount()
    if (!account.current())
      return
    const load = loadSeq.next()
    const isCurrentLoad = () => account.current() && loadSeq.isNewest(undefined, load)
    const storageAccount = account.scope?.storageAccount
    if (storageAccount != null) {
      // A previous session for this account may have a request at the hub.
      // Read after those requests settle so the new session sees their effects.
      const retired = [
        ...(accountWrites.get(storageAccount) ?? []),
      ]
        .filter(write => write.scope !== account.scope)
        .map(write => write.settled)
      if (retired.length > 0)
        await Promise.allSettled(retired)
      if (!isCurrentLoad())
        return
    }

    const issuedAt = issuedWrites.snapshot()
    const acceptedAt = acceptedWrites.snapshot()
    const pushEpochAtStart = settingsPushEpoch
    let resp
    try {
      resp = await userClient.listUserSettings(account.expectedUserId === undefined
        ? {}
        : { expectedUserId: account.expectedUserId })
    }
    catch (err) {
      if (!isCurrentLoad())
        return
      setAccountLoadError(formatErrorMessage(err, 'Failed to load account settings'))
      throw err
    }
    if (!isCurrentLoad())
      return
    batch(() => {
      setAccountLoadError(null)
      setAccountDescriptors(resp.descriptors)
      // Do not clobber values pushed over `/ws/userevents` while this HTTP load
      // was in flight; descriptors still adopt above because WS deltas omit them.
      if (settingsPushEpoch !== pushEpochAtStart)
        return
      prefsEngine.updateAuthoritative((prev) => {
        let next: Map<string, AccountSettingEntry> | undefined
        for (const value of resp.values) {
          if (issuedWrites.isNewest(value.key, issuedAt.get(value.key) ?? 0)
            && acceptedWrites.isNewest(value.key, acceptedAt.get(value.key) ?? 0)) {
            lastRawValues.set(value.key, { effectiveJson: value.effectiveJson, customized: value.customized })
            const parsed = parseAccountValue(value.key, value)
            if (parsed !== undefined) {
              next ??= new Map(prev)
              next.set(value.key, parsed)
            }
          }
        }
        return next ?? prev
      }, prefsEngine.ackedClientSeq())
    })
  }

  async function mutateAccountSetting(
    cmd: PrefsSyncCmd,
    failureMessage: string,
    optimistic: boolean,
  ): Promise<void> {
    if (!cmd.account.current())
      return
    issuedWrites.next(cmd.key)
    const outcome = optimistic
      ? await prefsEngine.commit(cmd)
      : await prefsEngine.submitConfirmed(cmd)
    if (!cmd.account.current())
      return
    if (outcome.kind === 'committed')
      return
    log.warn(failureMessage, { key: cmd.key }, outcome.reason)
    throw new Error(formatErrorMessage(outcome.reason, failureMessage), { cause: outcome.reason })
  }

  const updateUserSetting = async (
    key: string,
    partial: unknown,
    optimistic?: { value: unknown },
  ): Promise<void> => {
    const account = captureAccount()
    const partialJson = JSON.stringify(partial)
    const hasOptimisticValue = optimistic !== undefined
    return mutateAccountSetting(
      {
        kind: 'update',
        key,
        partialJson,
        hasOptimisticValue,
        ...(hasOptimisticValue
          ? { optimisticValue: optimistic.value }
          : {
              holdEntry: untrack(() => prefsEngine.speculative().get(key)),
            }),
        account,
      },
      'Failed to save setting',
      true,
    )
  }

  const resetUserSetting = (key: string): Promise<void> => {
    const account = captureAccount()
    return mutateAccountSetting(
      {
        kind: 'reset',
        key,
        account,
      },
      'Failed to reset setting',
      false,
    )
  }

  function createAccountSetting<T>(opts: AccountSettingOptions<T>): AccountSetting<T> {
    const account = createMemo<T>(
      () => {
        const entry = prefsEngine.speculative().get(opts.protoKey)
        return entry !== undefined
          ? entry.value as T
          : opts.fallback
      },
      opts.fallback,
      {
        equals: (a, b) => a === b || JSON.stringify(a) === JSON.stringify(b),
      },
    )
    const customized = createMemo(() => prefsEngine.speculative().get(opts.protoKey)?.customized === true)
    return {
      protoKey: opts.protoKey,
      account,
      setAccount: (value: T) => {
        const error = opts.validationError?.(value)
        return error === undefined
          ? updateUserSetting(opts.protoKey, value, { value })
          : Promise.reject(new Error(error))
      },
      customized,
      reset: () => resetUserSetting(opts.protoKey),
      parse: opts.parse,
    }
  }

  function createDualSetting<T extends BrowserPrefValue>(opts: DualSettingOptions<T>): DualSetting<T> {
    const base = createAccountSetting<T>(opts)
    // `null` means "this device has no opinion, use the account value" -- the
    // same thing an absent field means on disk. Starting here rather than at a
    // parsed default is what lets the account tier win before any device
    // override is read.
    // A VALUE comparator, not the default reference one. Every device-tier
    // parse builds a fresh object, so an unchanged field still reads as a new
    // value: one unrelated preference written in another tab would notify
    // every dual setting and repaint the whole palette. The values all come
    // from JSON and each parse builds a fixed key order, so serializing is an
    // exact comparison here.
    const [browser, setSignal] = createSignal<T | null>(null, {
      equals: (a, b) => a === b || JSON.stringify(a) === JSON.stringify(b),
    })
    const resolved = () => browser() ?? base.account()
    deviceTier.push({
      storageName: KEY_BROWSER_PREFS,
      // The stored browser value passes the SAME parse as a server document,
      // so a corrupt stored entry cannot put a value on screen that the
      // hub would refuse.
      seed: prefs => setSignal(() => (prefs === null
        ? null
        : opts.parse(prefs[opts.browserPrefKey]) ?? null)),
      // Runs from the `storage` handler and the sign-out reset, never a tracked
      // scope. It re-applies the value WITHOUT the write that `setBrowser`
      // performs: echoing the value back to storage would raise a `storage`
      // event in the tab that wrote it, and the two tabs would write to each
      // other for as long as both are open.
      apply: () => opts.onBrowserWrite?.(resolved()),
    })
    const setBrowser = (value: T | null) => {
      const error = value === null
        ? undefined
        : opts.validationError?.(value)
      if (error !== undefined)
        throw new Error(error)
      setSignal(() => value)
      updateBrowserPref(opts.browserPrefKey, value ?? undefined)
      opts.onBrowserWrite?.(resolved())
    }
    return {
      ...base,
      browser,
      setBrowser,
      resolved,
    }
  }

  /**
   * Every account-backed setting that ALSO has a browser tier, declared
   * once.
   *
   * The dialog, the resolution order, the browser override, and the server
   * dispatch all read this one record, so a new dual key is one entry here
   * and nothing else. An account-only key is declared beneath it.
   */
  const dualSettings = {
    // The palette AND its light/dark mode, as one value: they are one
    // appearance choice, so they share one scope chip and one Reset. Splitting
    // them into two keys would let a device override the palette while the
    // account still decides the mode, which no control in the app can express.
    theme: createDualSetting<ThemeValue>({
      protoKey: SETTING_KEY_THEME,
      browserPrefKey: 'theme',
      fallback: DEFAULT_THEME_VALUE,
      parse: parseThemeValue,
      // ~/lib/themeStore owns the live palette, so tell it at once rather than
      // wait for the next render pass.
      onBrowserWrite: applyTheme,
    }),
    // The terminal's palette AND mode, which move together: `match-ui` fills
    // both halves or neither. One key for the same reason `theme` is one key:
    // it is one appearance choice with one scope chip, and the control states
    // it as one entry in one palette list. See ~/styles/themes/types.ts.
    terminalTheme: createDualSetting<TerminalThemeValue>({
      protoKey: SETTING_KEY_TERMINAL_THEME,
      browserPrefKey: 'terminalTheme',
      fallback: DEFAULT_TERMINAL_THEME_VALUE,
      parse: parseTerminalThemeValue,
    }),
    // Highlighted code, the third appearance surface. Same shape and same
    // sentinel as the terminal: it is a different surface with different
    // habits, and following the app is only the default.
    syntaxTheme: createDualSetting<TerminalThemeValue>({
      protoKey: SETTING_KEY_SYNTAX_THEME,
      browserPrefKey: 'syntaxTheme',
      fallback: DEFAULT_SYNTAX_THEME_VALUE,
      parse: parseTerminalThemeValue,
    }),
    // The font overrides are whole-object tiers: null means "use the
    // account value" and deletes the key; any object is a full override.
    uiFonts: createDualSetting<FontTier>({
      protoKey: SETTING_KEY_UI_FONTS,
      browserPrefKey: 'uiFontOverride',
      fallback: { enabled: false, fonts: [] },
      parse: parseFontTier,
    }),
    monoFonts: createDualSetting<FontTier>({
      protoKey: SETTING_KEY_MONO_FONTS,
      browserPrefKey: 'monoFontOverride',
      fallback: { enabled: false, fonts: [] },
      parse: parseFontTier,
    }),
    diffView: createDualSetting<DiffViewPreference>({
      protoKey: SETTING_KEY_DIFF_VIEW,
      browserPrefKey: 'diffView',
      fallback: SETTING_DIFF_VIEW_DEFAULT,
      parse: oneOf(...SETTING_DIFF_VIEW_VALUES),
    }),
    compactIndentation: createDualSetting<boolean>({
      protoKey: SETTING_KEY_COMPACT_INDENTATION,
      browserPrefKey: 'compactIndentation',
      fallback: SETTING_COMPACT_INDENTATION_DEFAULT,
      parse: parseBoolean,
    }),
    turnEndSound: createDualSetting<TurnEndSoundPreference>({
      protoKey: SETTING_KEY_TURN_END_SOUND,
      browserPrefKey: 'turnEndSound',
      fallback: 'ding-dong',
      parse: oneOf('none', 'ding-dong'),
    }),
    turnEndSoundVolume: createDualSetting<number>({
      protoKey: SETTING_KEY_TURN_END_SOUND_VOLUME,
      browserPrefKey: 'turnEndSoundVolume',
      fallback: 100,
      // The hub refuses `v < 0 || v > 100` (usersettings/keys.go), and the
      // consumer needs the same bound for its own reason: `useAgentSettled`
      // assigns `volume / 100` to an HTMLAudioElement, and a value outside
      // 0..1 throws IndexSizeError SYNCHRONOUSLY, after the rate limiter
      // already recorded the play. No sound, and no turn-end event.
      parse: numberInRange(SETTING_TURN_END_SOUND_VOLUME_MIN, SETTING_TURN_END_SOUND_VOLUME_MAX),
    }),
    terminalFontSize: createDualSetting<number>({
      protoKey: SETTING_KEY_TERMINAL_FONT_SIZE,
      browserPrefKey: 'terminalFontSize',
      fallback: SETTING_TERMINAL_FONT_SIZE_DEFAULT,
      parse: raw => (typeof raw === 'number' && terminalFontSizeError(raw) === undefined
        ? raw
        : undefined),
      validationError: terminalFontSizeError,
    }),
    // Every quake parse is at least as strict as the hub validator
    // (usersettings/keys.go). `oneOf` and `numberInRange` are what stop a
    // hand-edited value reaching the style attribute -- see `numberInRange`.
    quakeOrientation: createDualSetting<QuakeOrientation>({
      protoKey: SETTING_KEY_QUAKE_ORIENTATION,
      browserPrefKey: 'quakeOrientation',
      fallback: SETTING_QUAKE_ORIENTATION_DEFAULT,
      parse: oneOf(...SETTING_QUAKE_ORIENTATION_VALUES),
    }),
    quakeSizePercent: createDualSetting<number>({
      protoKey: SETTING_KEY_QUAKE_SIZE_PERCENT,
      browserPrefKey: 'quakeSizePercent',
      fallback: SETTING_QUAKE_SIZE_PERCENT_DEFAULT,
      parse: numberInRange(SETTING_QUAKE_SIZE_PERCENT_MIN, SETTING_QUAKE_SIZE_PERCENT_MAX),
    }),
    quakeAnimationMs: createDualSetting<number>({
      protoKey: SETTING_KEY_QUAKE_ANIMATION_MS,
      browserPrefKey: 'quakeAnimationMs',
      fallback: SETTING_QUAKE_ANIMATION_MS_DEFAULT,
      parse: numberInRange(SETTING_QUAKE_ANIMATION_MS_MIN, SETTING_QUAKE_ANIMATION_MS_MAX),
    }),
    terminalBackgroundOpacity: createDualSetting<number>({
      protoKey: SETTING_KEY_TERMINAL_BACKGROUND_OPACITY,
      browserPrefKey: 'terminalBackgroundOpacity',
      fallback: SETTING_TERMINAL_BACKGROUND_OPACITY_DEFAULT,
      parse: numberInRange(SETTING_TERMINAL_BACKGROUND_OPACITY_MIN, SETTING_TERMINAL_BACKGROUND_OPACITY_MAX),
    }),
    terminalSeeThrough: createDualSetting<boolean>({
      protoKey: SETTING_KEY_TERMINAL_SEE_THROUGH,
      browserPrefKey: 'terminalSeeThrough',
      fallback: SETTING_TERMINAL_SEE_THROUGH_DEFAULT,
      parse: parseBoolean,
    }),
    debugLogging: createDualSetting<boolean>({
      protoKey: SETTING_KEY_DEBUG_LOGGING,
      browserPrefKey: 'debugLogging',
      fallback: false,
      parse: parseBoolean,
    }),
    // The Desktop tier. Each `parse` is at least as strict as the hub's
    // validator (usersettings/keys.go), and both sides read the SAME generated
    // tokens, so the two cannot drift. A hand-edited stored document
    // therefore cannot put a value on screen -- or into a set_desktop_behavior
    // payload -- that the hub or the Rust shell would refuse.
    //
    // No `onBrowserWrite` on any of them: that hook fires on a DEVICE write
    // only, and the push to the shell has to happen on an account write too.
    // `useDesktopWindowBehavior` watches the resolved values instead.
    trayEnabled: createDualSetting<boolean>({
      protoKey: SETTING_KEY_TRAY_ENABLED,
      browserPrefKey: 'trayEnabled',
      fallback: false,
      parse: parseBoolean,
    }),
    trayOnClose: createDualSetting<TrayOnClosePreference>({
      protoKey: SETTING_KEY_TRAY_ON_CLOSE,
      browserPrefKey: 'trayOnClose',
      fallback: TRAY_ON_CLOSE_TRAY,
      parse: oneOf(TRAY_ON_CLOSE_TRAY, TRAY_ON_CLOSE_QUIT),
    }),
    trayOnMinimize: createDualSetting<TrayOnMinimizePreference>({
      protoKey: SETTING_KEY_TRAY_ON_MINIMIZE,
      browserPrefKey: 'trayOnMinimize',
      fallback: TRAY_ON_MINIMIZE_TASKBAR,
      parse: oneOf(TRAY_ON_MINIMIZE_TRAY, TRAY_ON_MINIMIZE_TASKBAR),
    }),
    startOnLogin: createDualSetting<boolean>({
      protoKey: SETTING_KEY_START_ON_LOGIN,
      browserPrefKey: 'startOnLogin',
      fallback: false,
      parse: parseBoolean,
    }),
    startMinimized: createDualSetting<StartMinimizedPreference>({
      protoKey: SETTING_KEY_START_MINIMIZED,
      browserPrefKey: 'startMinimized',
      fallback: START_MINIMIZED_WINDOW,
      parse: oneOf(START_MINIMIZED_WINDOW, START_MINIMIZED_MINIMIZED),
    }),
    expandAgentThoughts: createDualSetting<boolean>({
      protoKey: SETTING_KEY_EXPAND_AGENT_THOUGHTS,
      browserPrefKey: 'expandAgentThoughts',
      fallback: SETTING_EXPAND_AGENT_THOUGHTS_DEFAULT,
      parse: parseBoolean,
    }),
    showHiddenMessages: createDualSetting<boolean>({
      protoKey: SETTING_KEY_SHOW_HIDDEN_MESSAGES,
      browserPrefKey: 'showHiddenMessages',
      fallback: SETTING_SHOW_HIDDEN_MESSAGES_DEFAULT,
      parse: parseBoolean,
    }),
    steerOnSend: createDualSetting<boolean>({
      protoKey: SETTING_KEY_STEER_ON_SEND,
      browserPrefKey: 'steerOnSend',
      fallback: SETTING_STEER_ON_SEND_DEFAULT,
      parse: parseBoolean,
    }),
    showComposerStatusBar: createDualSetting<boolean>({
      protoKey: SETTING_KEY_SHOW_COMPOSER_STATUS_BAR,
      browserPrefKey: 'showComposerStatusBar',
      fallback: SETTING_SHOW_COMPOSER_STATUS_BAR_DEFAULT,
      parse: parseBoolean,
    }),
    showDevtoolsReminders: createDualSetting<boolean>({
      protoKey: SETTING_KEY_SHOW_DEVTOOLS_REMINDERS,
      browserPrefKey: 'showDevtoolsReminders',
      fallback: SETTING_SHOW_DEVTOOLS_REMINDERS_DEFAULT,
      parse: parseBoolean,
    }),
    directoryPickerShowHidden: createDualSetting<boolean>({
      protoKey: SETTING_KEY_DIRECTORY_PICKER_SHOW_HIDDEN,
      browserPrefKey: 'directoryPickerShowHidden',
      fallback: SETTING_DIRECTORY_PICKER_SHOW_HIDDEN_DEFAULT,
      parse: parseBoolean,
    }),
    confirmUntrustedLinks: createDualSetting<boolean>({
      protoKey: SETTING_KEY_CONFIRM_UNTRUSTED_LINKS,
      browserPrefKey: 'confirmUntrustedLinks',
      fallback: SETTING_CONFIRM_UNTRUSTED_LINKS_DEFAULT,
      parse: parseBoolean,
    }),
    trustedLinkDomains: createDualSetting<string[]>({
      protoKey: SETTING_KEY_TRUSTED_LINK_DOMAINS,
      browserPrefKey: 'trustedLinkDomains',
      fallback: [...TRUSTED_LINK_DEFAULT_DOMAINS],
      parse: parseTrustedDomainList,
    }),
  }

  /**
   * Write a dual-tier quick toggle to whichever tier currently governs this
   * device: update the browser override when one is set, or update the synced
   * account default otherwise. Account-write failures roll back in the engine
   * and surface as a warning toast instead of dropping rejections silently.
   */
  function writeActiveTier<T>(pref: DualPreference<T>, value: T): Promise<void> {
    if (pref.browser() !== null) {
      pref.setBrowser(value)
      return Promise.resolve()
    }
    return pref.setAccount(value).catch((err: unknown) => {
      showWarnToast('Failed to save preference', err)
    })
  }

  const setExpandAgentThoughts = (value: boolean) => writeActiveTier(dualSettings.expandAgentThoughts, value)
  const setShowHiddenMessages = (value: boolean) => writeActiveTier(dualSettings.showHiddenMessages, value)
  const setSteerOnSend = (value: boolean) => writeActiveTier(dualSettings.steerOnSend, value)
  const setShowComposerStatusBar = (value: boolean) => writeActiveTier(dualSettings.showComposerStatusBar, value)
  const setDirectoryPickerShowHidden = (value: boolean) => writeActiveTier(dualSettings.directoryPickerShowHidden, value)
  const setConfirmUntrustedLinks = (value: boolean) => writeActiveTier(dualSettings.confirmUntrustedLinks, value)
  const setTrustedLinkDomains = (value: string[]) => writeActiveTier(dualSettings.trustedLinkDomains, value)
  const addTrustedLinkDomains = (patterns: readonly string[]): Promise<void> => {
    const current = dualSettings.trustedLinkDomains.resolved()
    const next = [...current]
    const seen = new Set(current)
    let added = false
    for (const pattern of patterns) {
      if (validateTrustedDomainPattern(pattern) !== null)
        continue
      if (seen.has(pattern))
        continue
      if (next.length >= MAX_TRUSTED_LINK_DOMAINS) {
        showWarnToast(`Trusted link domains list is full (max ${MAX_TRUSTED_LINK_DOMAINS}). Remove an entry in Preferences first.`)
        return Promise.resolve()
      }
      seen.add(pattern)
      next.push(pattern)
      added = true
    }
    if (!added)
      return Promise.resolve()
    return writeActiveTier(dualSettings.trustedLinkDomains, next)
  }

  // Keybindings live at the account tier only: an override that follows
  // the person is the whole point, so there is no browser half. Declared
  // BESIDE the record rather than inside it, because `dualSettings` is
  // what the context publishes as `dual`, and every member of that record
  // must carry the browser tier its consumers address.
  const keybindings = createAccountSetting<UserKeybindingOverride[]>({
    protoKey: SETTING_KEY_KEYBINDINGS,
    fallback: [],
    // A malformed document is an EMPTY override set, not "keep what is
    // on screen": a stored value the client cannot read must not leave
    // stale bindings in force.
    parse: raw => (Array.isArray(raw)
      ? raw as UserKeybindingOverride[]
      : []),
  })

  const settingsByProtoKey = new Map(
    [
      ...Object.values(dualSettings),
      keybindings,
    ].map(setting => [setting.protoKey, setting] as const),
  )

  /** Validate one wire SettingValue against its local parser. */
  function parseAccountValue(key: string, value: SettingValue): AccountSettingEntry | undefined {
    const setting = settingsByProtoKey.get(key)
    if (!setting) {
      log.warn('account setting has no local signal; ignoring', { key })
      return undefined
    }
    // Update the customization flag only when the value passes validation.
    const parsed = setting.parse(parseSettingJson(value.effectiveJson))
    if (parsed === undefined) {
      log.warn('account setting value refused by the local parse; leaving the customized flag alone', { key })
      return undefined
    }
    return { value: parsed, customized: value.customized }
  }

  // --- Resolved values (browser override → account default → hardcoded) ---
  const uiFonts = dualSettings.uiFonts.resolved
  const monoFonts = dualSettings.monoFonts.resolved

  const monoFontFamily = () => {
    const tier = monoFonts()
    if (!tier.enabled || tier.fonts.length === 0) {
      return DEFAULT_MONO_FONT_FAMILY
    }
    return `${buildFontFamily(tier.fonts)}, ${DEFAULT_MONO_FONT_FAMILY}`
  }

  const uiFontFamily = () => {
    const tier = uiFonts()
    if (!tier.enabled || tier.fonts.length === 0) {
      return undefined
    }
    return buildFontFamily(tier.fonts)
  }

  const resetAccountSettings = () => {
    accountEpoch++
    settingsPushEpoch++
    lastRawValues.clear()
    batch(() => {
      prefsEngine.reset(new Map())
      setAccountLoadError(null)
    })
  }

  const resetForSignOut = () => batch(() => {
    resetAccountSettings()
    for (const entry of deviceTier) {
      entry.seed(null)
      entry.apply?.()
    }
  })

  // Always reset the prefs SyncEngine synchronously whenever auth.storageAccount()
  // changes (never raw hubUserId()), so no effect or consumer can observe the
  // previous account's settings or in-flight writes under the successor account.
  if (auth !== undefined) {
    createComputed(on(auth.storageAccount, () => {
      resetAccountSettings()
    }, { defer: true }))
  }

  // Apply authoritative Hub UserSettingsDelta pushes into the prefs SyncEngine,
  // filtering strictly by the active storage account so stale pushes for another
  // account are discarded while preserving local device overrides (`browser() ?? account()`).
  onCleanup(subscribeUserSettingsPush((event) => {
    const currentAccount = activeAccountKey()
    if (currentAccount === null || event.accountKey !== currentAccount)
      return
    settingsPushEpoch++
    let changed: SettingValue[] | undefined
    for (const value of event.values) {
      const prevRaw = lastRawValues.get(value.key)
      if (prevRaw && prevRaw.effectiveJson === value.effectiveJson && prevRaw.customized === value.customized)
        continue
      lastRawValues.set(value.key, { effectiveJson: value.effectiveJson, customized: value.customized })
      changed ??= []
      changed.push(value)
    }
    if (!changed) {
      prefsEngine.advanceAck(event.ackedClientSeq)
      return
    }
    prefsEngine.updateAuthoritative((prev) => {
      let next: Map<string, AccountSettingEntry> | undefined
      for (const value of changed) {
        const parsed = parseAccountValue(value.key, value)
        if (parsed !== undefined) {
          next ??= new Map(prev)
          next.set(value.key, parsed)
        }
      }
      return next ?? prev
    }, event.ackedClientSeq)
  }))

  // Seed from the account in force, and re-seed each time it moves.
  //
  // The subscription is what makes an unseeded device tier impossible: it fires
  // from inside `setStorageAccount`, which `AuthContext` calls SYNCHRONOUSLY as
  // it writes the identity, so the signals are correct before the render effect
  // that mounts the authenticated tree can read them. An effect-driven seed runs
  // after that render, and every consumer that reads once at mount would take
  // the built-in default.
  //
  // The eager call covers the account that resolved BEFORE this provider
  // mounted: the error boundary's reset remounts this subtree, and component
  // tests mount it directly, where waiting for a move that will never come
  // would leave every device-tier signal at its default.
  //
  // Placed after every signal is created, because that is what fills
  // `deviceTier`.
  if (hasStorageAccount())
    reseedBrowserTier()
  onCleanup(onStorageAccountChange((change) => {
    // A deletion of the account's data keeps every key that the device tier reads.
    // Nobody is signed in then, and `resetForSignOut` already restored the
    // defaults, so a seed would paint the sign-in page with the theme of the
    // account that left.
    if (change === 'deleted')
      return
    reseedBrowserTier()
    if (auth === undefined)
      resetAccountSettings()
  }))

  createEffect(() => {
    setDebugEnabled(dualSettings.debugLogging.resolved())
  })

  // The storage gateway reconciles the mirror before notifying subscribers.
  // This covers peer writes and local commits that incorporated newer fields.
  onMount(() => {
    onCleanup(onStorageChanged(syncBrowserTier))
  })

  // Standalone consumers have no identity trigger. The app waits for auth.
  if (auth === undefined) {
    onMount(() => {
      reload().catch((err: unknown) => log.debug('account settings load failed', err))
    })
  }

  return (
    <PreferencesContext.Provider value={{
      // The RESOLVED value of each dual preference, which is what the app
      // at large reads. Its tiers travel together under `dual` below, so a
      // new key adds one entry there rather than one line per tier here.
      theme: dualSettings.theme.resolved,
      terminalTheme: dualSettings.terminalTheme.resolved,
      syntaxTheme: dualSettings.syntaxTheme.resolved,
      uiFonts,
      monoFonts,
      diffView: dualSettings.diffView.resolved,
      compactIndentation: dualSettings.compactIndentation.resolved,
      turnEndSound: dualSettings.turnEndSound.resolved,
      turnEndSoundVolume: dualSettings.turnEndSoundVolume.resolved,
      quakeOrientation: dualSettings.quakeOrientation.resolved,
      quakeSizePercent: dualSettings.quakeSizePercent.resolved,
      quakeAnimationMs: dualSettings.quakeAnimationMs.resolved,
      terminalBackgroundOpacity: dualSettings.terminalBackgroundOpacity.resolved,
      terminalSeeThrough: dualSettings.terminalSeeThrough.resolved,
      debugLogging: dualSettings.debugLogging.resolved,
      trayEnabled: dualSettings.trayEnabled.resolved,
      trayOnClose: dualSettings.trayOnClose.resolved,
      trayOnMinimize: dualSettings.trayOnMinimize.resolved,
      startOnLogin: dualSettings.startOnLogin.resolved,
      startMinimized: dualSettings.startMinimized.resolved,

      // Derived from the same record the settings are built from, so a
      // tier this literal could forget to wire cannot exist.
      dual: dualSettings,

      customKeybindings: keybindings.account,
      setCustomKeybindings: keybindings.setAccount,

      monoFontFamily,
      uiFontFamily,

      expandAgentThoughts: dualSettings.expandAgentThoughts.resolved,
      setExpandAgentThoughts,
      showHiddenMessages: dualSettings.showHiddenMessages.resolved,
      setShowHiddenMessages,
      revealAfterDownload,
      setRevealAfterDownload,
      enterKeyMode,
      setEnterKeyMode,
      terminalFontSize: dualSettings.terminalFontSize.resolved,
      terminalRenderer,
      setTerminalRenderer,
      preferredExternalAppId,
      setPreferredExternalAppId,
      directoryPickerShowHidden: dualSettings.directoryPickerShowHidden.resolved,
      setDirectoryPickerShowHidden,
      confirmUntrustedLinks: dualSettings.confirmUntrustedLinks.resolved,
      setConfirmUntrustedLinks,
      trustedLinkDomains: dualSettings.trustedLinkDomains.resolved,
      setTrustedLinkDomains,
      addTrustedLinkDomains,
      desktopNotifications,
      setDesktopNotifications,
      doubleTapShiftCommandPalette,
      setDoubleTapShiftCommandPalette,
      autoReplaceShortcodes,
      setAutoReplaceShortcodes,
      showSidebarUsageStrip,
      setShowSidebarUsageStrip,
      usagePaceMode,
      setUsagePaceMode,
      usageRedactPii,
      setUsageRedactPii,
      dataAtLogOut,
      setDataAtLogOut,
      showComposerStatusBar: dualSettings.showComposerStatusBar.resolved,
      setShowComposerStatusBar,
      showDevtoolsReminders: () => dualSettings.showDevtoolsReminders.resolved() && !remindersPausedUntil(),
      snoozeDevtoolsReminders,
      steerOnSend: dualSettings.steerOnSend.resolved,
      setSteerOnSend,

      accountCustomized,
      accountDescriptors,
      accountLoadError,
      updateUserSetting,
      resetUserSetting,
      reload,
      resetForSignOut,
      resetAccountSettings,
      batchBrowserPrefWrites,
    }}
    >
      {props.children}
    </PreferencesContext.Provider>
  )
}

/**
 * The preferences state. Throws outside a `PreferencesProvider`.
 *
 * There is deliberately no optional variant. One existed for a control that
 * rendered on both sides of the provider boundary -- the desktop launcher's
 * theme picker -- and that control is gone: every stored preference is scoped
 * to an account, so a surface rendering before the identity resolves has no
 * preferences to show. Outside the provider is now a bug, and it fails loudly.
 */
export function usePreferences(): PreferencesState {
  const ctx = useContext(PreferencesContext)
  if (!ctx) {
    throw new Error('usePreferences must be used within PreferencesProvider')
  }
  return ctx
}
