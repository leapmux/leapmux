import type { ContextValue, Keybinding, Platform, UserKeybindingOverride } from './types'
import { createSignal } from 'solid-js'
import { matchKeybindingPress, parseKeybinding, tinykeys } from 'tinykeys'
import { createLogger } from '~/lib/logger'
import { isAltGrPress } from './altGraph'
import { executeCommand, getCommand } from './commands'
import { canSatisfyWhen, evaluateWhen, getContext, whenReferencesKey } from './context'
import { COMMAND_DEFAULT_WHEN, CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS } from './defaults'
import { getPlatform } from './platform'

const log = createLogger('shortcuts')

/**
 * Keys that no binding may claim, whatever a user writes by hand in
 * `custom_keybindings_json`.
 *
 * `activateBindings` dispatches from a capture-phase listener on `window`,
 * which is the first handler on the whole propagation path. A binding for
 * Escape therefore preempts every layer that dismisses itself on Escape -- an
 * open `DropdownMenu`, the Preferences search box, an inline rename -- so one
 * press dismisses two layers at once. The browser already aims a close request
 * at the innermost open layer, and `Dialog` acts on the request it receives.
 *
 * A chord that merely CONTAINS Escape (`Shift+Escape`) is not reserved: the
 * browser makes no close request for it, so it displaces no layer.
 *
 * The settings editor cannot produce one of these either -- `captureKeydown`
 * in `KeybindingsControl` reads Escape as "stop capturing". This guard covers
 * the hand-edited JSON, which reaches the merge without passing that editor.
 */
const RESERVED_KEYS: ReadonlySet<string> = new Set(['Escape'])

/**
 * Merge default keybindings with user overrides.
 *
 * Multiple overrides for the same command are supported — each non-empty-key
 * override becomes a separate binding (e.g. to bind the same command to
 * different keys with different when-clauses).
 *
 * For each command with overrides:
 * - The default entry is replaced by all non-empty-key overrides
 * - Each override inherits the default's when-clause if it doesn't specify one
 * - If all overrides have empty keys, the command is fully unbound
 *
 * Overrides for commands not in defaults are appended as new bindings.
 *
 * An override for a reserved key is dropped, and the command keeps whatever
 * the defaults give it. Dropping the one entry beats unbinding the command:
 * a single bad line in the JSON costs the user that line, not the shortcut.
 */
export function mergeKeybindings(
  defaults: readonly Keybinding[],
  overrides: readonly UserKeybindingOverride[],
  defaultWhen?: Readonly<Record<string, string>>,
): Keybinding[] {
  const overrideMap = new Map<string, UserKeybindingOverride[]>()
  for (const o of overrides) {
    if (RESERVED_KEYS.has(o.key)) {
      log.warn('Ignoring an override that binds a reserved key', { key: o.key, command: o.command })
      continue
    }
    let list = overrideMap.get(o.command)
    if (!list) {
      list = []
      overrideMap.set(o.command, list)
    }
    list.push(o)
  }

  const result: Keybinding[] = []
  const processedCommands = new Set<string>()

  for (const def of defaults) {
    const commandOverrides = overrideMap.get(def.command)
    if (commandOverrides) {
      if (processedCommands.has(def.command))
        continue
      processedCommands.add(def.command)
      for (const o of commandOverrides) {
        if (o.key === '')
          continue
        const when = o.when ?? defaultWhen?.[def.command] ?? def.when
        result.push({
          key: o.key,
          command: def.command,
          ...(when !== undefined
            ? { when }
            : {}),
          args: def.args,
        })
      }
    }
    else {
      result.push({ ...def })
    }
  }

  for (const [command, commandOverrides] of overrideMap) {
    if (processedCommands.has(command))
      continue
    for (const o of commandOverrides) {
      if (o.key === '')
        continue
      const when = o.when ?? defaultWhen?.[command]
      result.push({
        key: o.key,
        command: o.command,
        ...(when !== undefined
          ? { when }
          : {}),
      })
    }
  }

  return result
}

// Each slot has its own tinykeys instance so independent activation sites
// (App root vs AppShell) don't stomp on each other. The merged
// `activeBindings` signal feeds menu hint lookups across both.
type BindingSlot = 'core' | 'workspace'

const DEFAULT_KEYBINDINGS: Record<BindingSlot, readonly Keybinding[]> = {
  core: CORE_KEYBINDINGS,
  workspace: WORKSPACE_KEYBINDINGS,
}

const CORE_COMMANDS: ReadonlySet<string> = new Set(CORE_KEYBINDINGS.map(b => b.command))

function slotOf(command: string): BindingSlot {
  return CORE_COMMANDS.has(command)
    ? 'core'
    : 'workspace'
}

/**
 * The bindings of one slot: its defaults with the user's overrides applied.
 *
 * Each override goes to exactly one slot. An override of a core command in the
 * workspace slot would bind a second key and leave the default key active.
 */
export function slotKeybindings(slot: BindingSlot, overrides: readonly UserKeybindingOverride[]): Keybinding[] {
  return mergeKeybindings(
    DEFAULT_KEYBINDINGS[slot],
    overrides.filter(o => slotOf(o.command) === slot),
    slot === 'workspace'
      ? COMMAND_DEFAULT_WHEN
      : undefined,
  )
}

function sameKeys(a: readonly Keybinding[], b: readonly Keybinding[]): boolean {
  return a.length === b.length
    && a.every((binding, i) => binding.key === b[i]?.key && binding.when === b[i]?.when)
}

/**
 * Return `overrides` with `bindings` as the complete list of keys of `command`.
 *
 * The overrides of a command replace its defaults as a whole, so the list that
 * stays states also which default key is off: the key that is not in it. A
 * command without any key gets one override with an empty key. A command whose
 * keys equal its defaults gets no override.
 */
export function withCommandKeys(
  overrides: readonly UserKeybindingOverride[],
  command: string,
  bindings: readonly Pick<Keybinding, 'key' | 'when'>[],
): UserKeybindingOverride[] {
  const others = overrides.filter(o => o.command !== command)
  const next = bindings.map(({ key, when }): UserKeybindingOverride => ({
    key,
    command,
    ...(when === undefined
      ? {}
      : { when }),
  }))
  const defaults = slotKeybindings(slotOf(command), []).filter(b => b.command === command)
  if (sameKeys(next, defaults))
    return others
  return next.length === 0
    ? [
        ...others,
        { key: '', command },
      ]
    : [
        ...others,
        ...next,
      ]
}

interface BindingGroup {
  key: string
  bindings: Keybinding[]
}

/** Group keybindings by their key string. */
export function groupBindings(bindings: readonly Keybinding[]): BindingGroup[] {
  const map = new Map<string, Keybinding[]>()
  for (const b of bindings) {
    let group = map.get(b.key)
    if (!group) {
      group = []
      map.set(b.key, group)
    }
    group.push(b)
  }
  return Array.from(map.entries(), ([key, bindings]) => ({ key, bindings }))
}

const MODIFIER_RE = /\$mod|Control|Alt|Meta|Shift/
export const FUNCTION_KEY_RE = /^F(?:[1-9]|1[0-2])$/
const SINGLE_LETTER_RE = /^[a-z]$/i
const SINGLE_DIGIT_RE = /^\d$/

/** Check if a key string contains modifier keys. */
function hasModifier(key: string): boolean {
  const first = key.split(' ')[0] ?? ''
  return MODIFIER_RE.test(first)
}

/**
 * The physical key positions one AUTHOR-FACING key name can arrive on.
 *
 * A binding names a key the user presses, and for punctuation that name is not
 * the character on the keycap: the character moves between physical positions
 * from one layout to the next, and the browsers disagree about which position
 * reports which `event.code`. So the author writes the intent (`grave` = "the
 * key under Esc") and this table expands it to every code that intent can
 * produce, as a tinykeys `(<regex>)` matcher -- which tinykeys tests against
 * BOTH `event.key` and `event.code`.
 *
 * `grave` accepts two codes, and both are needed:
 *
 *   - `Backquote` is the W3C name for the key left of `1`, "``~` on a US
 *     keyboard" (https://www.w3.org/TR/uievents-code/). It is what Chrome and
 *     Firefox report there on every layout, including the German `^`, the
 *     French `²` and the Spanish `º` -- none of which produce a backquote
 *     CHARACTER, and the first of which is a dead key whose `event.key` is
 *     `Dead`. Matching the code rather than the character is the same reason
 *     single letters become `KeyX` below.
 *   - `IntlBackslash` is what WebKit reports for that same physical key on a
 *     macOS ISO keyboard. macOS swaps the scan codes of `kVK_ANSI_Grave` and
 *     `kVK_ISO_Section` on an ISO keyboard; Chrome and Firefox unswap them to
 *     follow the spec, and WebKit does not
 *     (https://bugs.webkit.org/show_bug.cgi?id=244202, open since 2022). The
 *     desktop app is WKWebView on macOS, so without this the shortcut is dead
 *     there for every European Mac.
 *
 * The cost is that on an ISO keyboard the extra key beside the left Shift also
 * fires the binding. That is one spare key, behind a modifier, and it buys a
 * shortcut that works in every engine -- the alternative needs the host's
 * keyboard layout, which `navigator.keyboard` supplies on Chromium alone.
 *
 * A JIS keyboard is the one layout this cannot serve: there `Backquote` is the
 * 半角/全角 key, which the IME consumes. The command stays rebindable.
 */
const PHYSICAL_KEY_ALIASES: Record<string, string> = {
  grave: '(Backquote|IntlBackslash)',
}

/**
 * The canonical author-facing name for an `event.code`, when one physical key
 * has several codes. Used by the capture path in Preferences, so a rebinding
 * records the INTENT rather than whichever code the current engine and layout
 * happened to report -- otherwise a chord captured in Chrome would not fire in
 * the desktop app on the same machine.
 */
export function physicalKeyAliasFor(code: string): string | undefined {
  for (const [name, pattern] of Object.entries(PHYSICAL_KEY_ALIASES)) {
    if (pattern.slice(1, -1).split('|').includes(code))
      return name
  }
  return undefined
}

/**
 * Convert a key part to the form tinykeys matches on.
 *
 * Single letters become their `KeyX` event.code form so tinykeys matches by
 * physical key position. tinykeys compares against `event.key` for literal
 * letters, which fails on macOS WebKit when Option transforms the character
 * (e.g. Cmd+Alt+N produces `event.key = '\u02dc'`). `event.code` stays `KeyN`
 * regardless of the Option transformation or keyboard layout.
 *
 * Single digits become their `DigitN` form for the same reason: a French
 * keyboard types a digit only with Shift, so its Ctrl+1 reports
 * `event.key = '&'`. A digit is therefore the key of the digit row. The numpad
 * keys have names of their own, such as `Numpad0`.
 *
 * A name in `PHYSICAL_KEY_ALIASES` becomes the set of codes that key can
 * report -- the same problem one level further out, for punctuation whose
 * position moves between layouts and engines.
 */
function toTinykeysKey(key: string): string {
  return key
    .split(' ')
    .map(chord =>
      chord
        .split('+')
        .map((part) => {
          const alias = PHYSICAL_KEY_ALIASES[part.toLowerCase()]
          if (alias !== undefined)
            return alias
          if (SINGLE_LETTER_RE.test(part))
            return `Key${part.toUpperCase()}`
          return SINGLE_DIGIT_RE.test(part)
            ? `Digit${part}`
            : part
        })
        .join('+'),
    )
    .join(' ')
}

/** Whether this key press alone completes `key`. A sequence of two steps never matches. */
export function keyPressMatches(e: KeyboardEvent, key: string): boolean {
  const [press, ...rest] = parseKeybinding(toTinykeysKey(key))
  return press !== undefined && rest.length === 0 && matchKeybindingPress(e, press)
}

const DEDICATED_HARDWARE_KEYS: ReadonlySet<string> = new Set([
  'BrowserBack',
  'BrowserForward',
])

/** Check if a key string is a single-chord function key (F1–F12) or dedicated hardware navigation key. */
function isDedicatedShortcutKey(key: string): boolean {
  const firstChord = key.split(' ')[0] ?? ''
  const parts = firstChord.split('+')
  const single = parts[0] ?? ''
  return parts.length === 1 && (FUNCTION_KEY_RE.test(single) || DEDICATED_HARDWARE_KEYS.has(single))
}

/**
 * Resolve which binding to execute for a given key event.
 * Returns the command ID to execute, or null if no match.
 */
export function resolve(bindings: readonly Keybinding[], key: string): string | null {
  const inputFocused = !!getContext('inputFocused')
  const modifier = hasModifier(key)
  const dedicated = isDedicatedShortcutKey(key)

  for (const binding of bindings) {
    // Non-modifier shortcuts are suppressed when input is focused,
    // unless the when-clause explicitly references inputFocused.
    if (!modifier && !dedicated && inputFocused && !whenReferencesKey(binding.when, 'inputFocused'))
      continue

    if (evaluateWhen(binding.when))
      return binding.command
  }

  return null
}

interface SlotState {
  unsubscribe: () => void
  bindings: readonly Keybinding[]
}
const slotState = new Map<BindingSlot, SlotState>()
// Reactive so JSX expressions that read bindings (menu shortcut hints,
// tooltips) update once `activateBindings` runs.
const [activeBindings, setActiveBindings] = createSignal<readonly Keybinding[]>([])

function recomputeActiveBindings(): void {
  const all: Keybinding[] = []
  for (const state of slotState.values())
    all.push(...state.bindings)
  setActiveBindings(all)
}

/** Each suspension that did not end, with the condition under which it applies. */
const suspensions = new Set<{ isActive: () => boolean }>()

/**
 * Stop every shortcut while `isActive` holds, until the returned function runs.
 *
 * The recorder of the shortcut editor needs this: a person records a key that a
 * command already has, and the key must not also run the command. A pane that
 * sends each key to a remote desktop needs it also, while it does so.
 */
export function suspendBindings(isActive: () => boolean = () => true): () => void {
  const suspension = { isActive }
  suspensions.add(suspension)
  return () => {
    suspensions.delete(suspension)
  }
}

/** Whether no shortcut may run now. Each dispatcher of a shortcut must test this first. */
export function bindingsSuspended(): boolean {
  for (const suspension of suspensions) {
    if (suspension.isActive())
      return true
  }
  return false
}

export function activateBindings(bindings: readonly Keybinding[], slot: BindingSlot): void {
  slotState.get(slot)?.unsubscribe()

  // Two spellings of one key, such as `$mod+1` and `$mod+Digit1`, become one
  // group. As two groups, the second would replace the first in `keyMap`.
  const groups = groupBindings(bindings.map(b => ({
    ...b,
    key: toTinykeysKey(b.key),
  })))
  const keyMap: Record<string, (e: KeyboardEvent) => void> = {}

  for (const group of groups) {
    keyMap[group.key] = (e: KeyboardEvent) => {
      // Skip dispatch while an IME composition is active so CJK input is not
      // hijacked by modifier shortcuts that share keys with composition commits.
      if (e.isComposing)
        return
      // One key press runs one command. The listener of the other slot is on
      // `window` also, where `stopPropagation` does not stop it.
      if (e.defaultPrevented || bindingsSuspended())
        return
      const commandId = resolve(group.bindings, group.key)
      if (commandId) {
        if (executeCommand(commandId, { source: 'keyboard', event: e })) {
          e.preventDefault()
          e.stopPropagation()
        }
      }
    }
  }

  // tinykeys 4 added a default `ignore` filter (defaultKeybindingsHandlerIgnore)
  // that drops keydown events whose target is an input/select/textarea/
  // contenteditable element. Because we bind at `window` and the user is almost
  // always focused inside the chat input (ProseMirror contenteditable), a
  // terminal (xterm textarea), or a form field, that filter would swallow nearly
  // every shortcut before it reaches us. We already do focus-aware filtering in
  // resolve() (and skip IME composition in the handler above), so replace the
  // built-in ignore. The one press that no shortcut may take is AltGr, which
  // types a character: tinykeys reads it as Ctrl+Alt on Windows, and as Alt on
  // every other platform.
  const unsubscribe = tinykeys(window, keyMap, {
    capture: true,
    ignore: isAltGrPress,
  })
  slotState.set(slot, { unsubscribe, bindings })
  recomputeActiveBindings()
  log.debug(`Bound ${groups.length} key groups (${bindings.length} bindings) for slot=${slot}`)
}

export function unbindAll(slot?: BindingSlot): void {
  if (slot) {
    slotState.get(slot)?.unsubscribe()
    slotState.delete(slot)
  }
  else {
    for (const state of slotState.values())
      state.unsubscribe()
    slotState.clear()
  }
  recomputeActiveBindings()
}

/**
 * Whether a key of the command would run it now. A command without a key has no condition, so it is
 * always available.
 */
export function isCommandAvailable(commandId: string): boolean {
  const cmd = getCommand(commandId)
  if (cmd?.paletteAvailable)
    return cmd.paletteAvailable()
  const own = activeBindings().filter(binding => binding.command === commandId)
  return own.length === 0 || own.some(binding => evaluateWhen(binding.when))
}

export interface StaticShortcutContextOverrides {
  platform?: Platform | undefined
  isDesktop?: boolean | undefined
  isFirefoxWeb?: boolean | undefined
}

/**
 * Resolve the static environment context shared across keybinding hint lookup,
 * Tauri menu accelerator sync, Keybindings Settings filtering, and the escape guard.
 */
export function getStaticShortcutContext(
  overrides?: StaticShortcutContextOverrides,
): Record<string, ContextValue> {
  const ctx: Record<string, ContextValue> = {
    platform: overrides?.platform ?? getContext('platform') ?? getPlatform(),
  }
  const isDesktop = overrides?.isDesktop !== undefined
    ? overrides.isDesktop
    : getContext('isDesktop')
  if (isDesktop !== undefined)
    ctx.isDesktop = isDesktop
  const isFirefoxWeb = overrides?.isFirefoxWeb !== undefined
    ? overrides.isFirefoxWeb
    : getContext('isFirefoxWeb')
  if (isFirefoxWeb !== undefined)
    ctx.isFirefoxWeb = isFirefoxWeb
  return ctx
}

/**
 * Get all active key strings for a command ID, preferring currently-enabled
 * bindings. Bindings whose `when` clause cannot hold under the static
 * environment values of `fixedContext` are excluded. By default that is the
 * current platform (plus `isDesktop` and `isFirefoxWeb` when set), so keys
 * from another environment never become hints.
 */
export function getBindingsForCommand(
  commandId: string,
  fixedContext: Readonly<Record<string, ContextValue>> = getStaticShortcutContext(),
): string[] {
  const active: string[] = []
  const fallback: string[] = []

  const addUnique = (keys: string[], key: string) => {
    if (!keys.includes(key))
      keys.push(key)
  }

  for (const b of activeBindings()) {
    if (b.command !== commandId)
      continue
    if (!canSatisfyWhen(b.when, fixedContext))
      continue
    if (evaluateWhen(b.when))
      addUnique(active, b.key)
    else
      addUnique(fallback, b.key)
  }
  return active.length > 0
    ? active
    : fallback
}
