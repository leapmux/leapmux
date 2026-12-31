/**
 * The consolidated browser-preference document: its shape, and the three
 * accessors that read and write it.
 *
 * A MODULE OF ITS OWN, beside `~/lib/browserStorage` rather than inside it. The
 * gateway answers "where is this key stored, and under whose account"; this
 * answers "what is in the browser-preference document". Keeping the interface
 * and its accessors adjacent is the point -- they were a thousand lines apart in
 * one file, so a field added to one half had no visible partner in the other.
 *
 * `updateBrowserPref` and the batch state the two rules that go with the
 * document. Stating them here rather than at each caller is what keeps a writer
 * from drifting from the reader beside it.
 *
 * The open batch itself lives in `~/lib/browserPrefBatch`, because the gateway reads it too:
 * `setStorageAccount` refuses an account move while a batch is open.
 */
import { collectBrowserPrefChanges, openBrowserPrefBatch } from './browserPrefBatch'
import {
  KEY_BROWSER_PREFS,
  localStorageGet,
  patchBrowserPreferences,
} from './browserStorage'

export type EnterKeyMode = 'enter-sends' | 'cmd-enter-sends'
export type TerminalRendererPreference = 'auto' | 'webgl' | 'canvas'
export type UsagePaceMode = 'workday' | 'continuous'
/** What Log Out does with the data of the account in this browser. */
export type DataAtLogOut = 'ask' | 'keep' | 'delete'

/**
 * Browser-level preferences stored as a single JSON object.
 * Fields that are undefined mean "use account default."
 * Dual-tier keys override the matching account setting from
 * UserService; browser-only keys have no account half.
 */
/**
 * The stored shape of one appearance preference, as it sits in localStorage.
 *
 * Every field is optional and every field is a bare `string`, because this is
 * UNTRUSTED: it is whatever a previous build, or a hand-edited storage entry,
 * left behind. `parseThemeValue` / `parseTerminalThemeValue` in `~/lib/themeStore`
 * validate it into the `ThemeValue` / `TerminalThemeValue` the app actually
 * uses, so this type deliberately is NOT those -- naming it separately is what
 * keeps a validated value and a stored one from being confused.
 *
 * Stated once because all three appearance surfaces store the same document; it
 * was written out inline three times, so a fourth field had three places to be
 * added and two of them could be forgotten.
 */
export interface StoredThemeDocument {
  name?: string
  mode?: string
  variant?: { light?: string, dark?: string }
}

export interface BrowserPreferences {
  /**
   * Whole-object browser override of the account `theme` tier
   * ({name, mode}). Absent means "use the account value". The palette name and
   * its light/dark mode override together because they are one appearance
   * choice, presented by one control under one scope chip. `variant` pins which
   * look of that palette each polarity wears; see ~/styles/themes/types.ts.
   */
  theme?: StoredThemeDocument
  /**
   * Whole-object browser override of the account `terminal_theme` tier
   * ({name, mode}). The `match-ui` sentinel fills both halves or neither; see
   * ~/styles/themes/types.ts.
   */
  terminalTheme?: StoredThemeDocument
  /**
   * Whole-object browser override of the account `syntax_theme` tier
   * ({name, mode}). Same shape and same `match-ui` sentinel as
   * {@link terminalTheme}.
   */
  syntaxTheme?: StoredThemeDocument
  diffView?: string
  /** Device override of the account's compact indentation. */
  compactIndentation?: boolean
  turnEndSound?: string
  turnEndSoundVolume?: number
  /**
   * Quake-terminal panel geometry and motion, per device.
   *
   * `quakeOrientation` is a bare `string` for the same reason {@link diffView}
   * is: this is untrusted storage, and the parse in PreferencesContext is what
   * narrows it. That matters more here than elsewhere -- all three values reach
   * a CSS custom property, so a hand-edited entry must never survive to the
   * style attribute.
   */
  quakeOrientation?: string
  quakeSizePercent?: number
  quakeAnimationMs?: number
  debugLogging?: boolean
  expandAgentThoughts?: boolean
  showHiddenMessages?: boolean
  enterKeyMode?: EnterKeyMode
  /** Device override of the account's terminal font size in CSS pixels. */
  terminalFontSize?: number
  /** Device override of the account's terminal background opacity (0.05-1). */
  terminalBackgroundOpacity?: number
  /** Device override of the account's see-through terminals setting. */
  terminalSeeThrough?: boolean
  terminalRenderer?: TerminalRendererPreference
  /**
   * Whole-object browser override of the account `ui_fonts` tier
   * ({enabled, fonts}). Absent means "use the account value"; the whole
   * object is the override unit because overriding the toggle and the list
   * independently gives incoherent states.
   */
  uiFontOverride?: { enabled: boolean, fonts: string[] }
  /**
   * Whole-object browser override of the account `mono_fonts` tier. Same
   * contract as {@link uiFontOverride}.
   */
  monoFontOverride?: { enabled: boolean, fonts: string[] }
  /**
   * Whether closing-delimiter auto-replace is enabled for emoji shortcodes
   * (`:laugh:` -> `😆`) and visible HTML5 named entities (`&middot;` -> `·`).
   * Default on (true).
   */
  autoReplaceShortcodes?: boolean
  /**
   * Whether to reveal the saved file in the OS file manager (Finder /
   * Explorer / Files) after a successful download. Only applies in
   * desktop mode; ignored in the browser. Defaults to true — set to
   * `false` explicitly to opt out.
   */
  revealAfterDownload?: boolean
  /**
   * Desktop/browser notifications for terminal OSC alerts (OSC 9 / 777 / 99)
   * and for `leapmux control notify` while the page is hidden. Default off.
   */
  desktopNotifications?: boolean
  /**
   * Device overrides of the five Desktop account keys. Absent means "use the
   * account value", like every other dual tier, and they ride inside this same
   * consolidated document so `LOCAL_KEY_SPECS` needs no entry of its own.
   *
   * FIVE SCALARS, not one object: the user makes five choices under five scope
   * chips, so an object would make an override of any one of them drag the
   * other four onto the device tier. The enums are typed as bare `string` for
   * the reason {@link diffView} is -- this is untrusted storage, and the parse
   * in PreferencesContext is what narrows it.
   */
  trayEnabled?: boolean
  trayOnClose?: string
  trayOnMinimize?: string
  startOnLogin?: boolean
  startMinimized?: string
  /**
   * Whether the composer status bar (branch/model/effort/mode +
   * rate-limit/context chips) is shown beneath the input box. Default on;
   * toggled from the composer's `[+]` menu.
   */
  showComposerStatusBar?: boolean
  showDevtoolsReminders?: boolean
  /** Unix time in milliseconds when this device may show a setup reminder again. */
  devtoolsRemindersPausedUntil?: number
  /**
   * Optional device override of the account `steer_on_send` tier.
   * Whether the composer's primary send chord also steers the message into a
   * running turn ("Send and Steer"), with Alt (Option) added for a plain send.
   * Off swaps the two chords. Default on; toggled from the composer's `[+]`
   * menu.
   */
  steerOnSend?: boolean
  /**
   * Optional device override of the account `directory_picker_show_hidden` tier.
   * Whether the working-directory picker lists hidden dotfiles. Default on.
   */
  directoryPickerShowHidden?: boolean
  /**
   * Optional device override of the account `confirm_untrusted_links` tier.
   * Whether clicking an untrusted external link prompts for confirmation. Default on.
   */
  confirmUntrustedLinks?: boolean
  /**
   * Optional device override of the account `trusted_link_domains` tier.
   * Canonical exact hosts and strict `*.domain` patterns trusted for `https:` links.
   * An explicit empty array overrides the account list to empty.
   */
  trustedLinkDomains?: string[]
  /**
   * Whether two quick taps of Shift open the command palette. Default on.
   */
  doubleTapShiftCommandPalette?: boolean
  /**
   * Whether the ambient Usage quota strip is shown in the left sidebar footer.
   * Default on.
   */
  showSidebarUsageStrip?: boolean
  /**
   * Quota pace-tick calculation mode: workday-aware (Mon–Fri) or continuous (24/7).
   * Default `'workday'`.
   */
  usagePaceMode?: UsagePaceMode
  /**
   * Whether account emails and org identifiers are redacted across Usage views.
   * Default off.
   */
  usageRedactPii?: boolean
  /**
   * What Log Out does with the data of the account in this browser. Absent
   * means that Log Out asks. The deletion keeps this document, so the choice
   * outlives what it deletes.
   */
  dataAtLogOut?: Exclude<DataAtLogOut, 'ask'>
}

/** Load the consolidated browser preferences. */
export function loadBrowserPrefs(): BrowserPreferences {
  return localStorageGet<BrowserPreferences>(KEY_BROWSER_PREFS) ?? {}
}

/** Any value a browser preference field can hold. */
export type BrowserPrefValue = NonNullable<BrowserPreferences[keyof BrowserPreferences]>

/** Update one device preference. Undefined removes the override. */
export function updateBrowserPref<K extends keyof BrowserPreferences>(key: K, value: BrowserPreferences[K]): void {
  const batch = openBrowserPrefBatch()
  if (batch === null)
    patchBrowserPreferences({ [key]: value })
  else
    batch[key] = value
}

/** Apply the collected changes together, including any made before a throw. */
export function batchBrowserPrefWrites(body: () => void): void {
  if (openBrowserPrefBatch() !== null) {
    body()
    return
  }
  collectBrowserPrefChanges(body, (changes) => {
    if (Object.keys(changes).length > 0)
      patchBrowserPreferences(changes)
  })
}
