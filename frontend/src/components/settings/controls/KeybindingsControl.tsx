import type { Component, JSX } from 'solid-js'
import type { ContextValue, Keybinding, Platform, UserKeybindingOverride } from '~/lib/shortcuts/types'
import Plus from 'lucide-solid/icons/plus'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, Index, onCleanup, onMount, Show } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { holdsAlt, holdsCtrl, isAltGrPress } from '~/lib/shortcuts/altGraph'
import { getAllCommands } from '~/lib/shortcuts/commands'
import { canSatisfyWhen, sameWhen } from '~/lib/shortcuts/context'
import { COMMAND_DEFAULT_WHEN, CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { formatShortcut } from '~/lib/shortcuts/display'
import { getStaticShortcutContext, keyPressMatches, mergeKeybindings, physicalKeyAliasFor, suspendBindings, withCommandKeys } from '~/lib/shortcuts/keybindings'
import { getPlatform, isFirefox } from '~/lib/shortcuts/platform'
import { errorText } from '~/styles/shared.css'
import * as styles from './KeybindingsControl.css'
import { removeButton } from './StringListControl.css'

/** Backend cap on stored overrides (usersettings.MaxKeybindings). */
export const MAX_KEYBINDING_OVERRIDES = 200

interface CommandRow {
  command: string
  title: string
  category: string
  /**
   * The effective bindings after merging the defaults with the user's
   * overrides. A binding that cannot run on this platform is in the list, so an
   * edit on this platform keeps it.
   */
  bindings: readonly Keybinding[]
  /** The keys that can run on this platform, each with its index in `bindings`. */
  keys: readonly { key: string, index: number }[]
  customized: boolean
  /** The when-clause of the command's default binding, which a new key takes. */
  when?: string
}

function groupByCommand(bindings: readonly Keybinding[]): Map<string, Keybinding[]> {
  const groups = new Map<string, Keybinding[]>()
  for (const b of bindings) {
    const group = groups.get(b.command)
    if (group)
      group.push(b)
    else
      groups.set(b.command, [b])
  }
  return groups
}

export interface CommandRowEnv {
  isDesktop?: boolean
  isFirefoxWeb?: boolean
}

function fixedContextFor(platform: Platform, env?: CommandRowEnv): Record<string, ContextValue> {
  if (!env)
    return { platform }
  return getStaticShortcutContext({
    platform,
    ...(env.isDesktop !== undefined ? { isDesktop: env.isDesktop } : {}),
    ...(env.isFirefoxWeb !== undefined ? { isFirefoxWeb: env.isFirefoxWeb } : {}),
  })
}

/**
 * Build the merged command table: every registered command plus any default
 * binding whose command is not (yet) registered, each with its effective keys
 * and whether an override customizes it. Pure, for testing.
 *
 * A command whose keys all belong to another platform or environment has no
 * row, such as the line navigation of a terminal, which exists on macOS only.
 */
export function buildCommandRows(
  defaults: readonly Keybinding[],
  overrides: readonly UserKeybindingOverride[],
  registered: { id: string, title: string, category?: string }[],
  platform: Platform = getPlatform(),
  env?: CommandRowEnv,
  defaultWhen: Readonly<Record<string, string>> = {},
): CommandRow[] {
  const fixedContext = fixedContextFor(platform, env)
  const runsHere = (b: Keybinding) => canSatisfyWhen(b.when, fixedContext)
  const commands = new Map<string, { title: string, category: string }>()
  for (const d of defaults)
    commands.set(d.command, { title: d.command, category: 'Other' })
  for (const command of Object.keys(defaultWhen)) {
    if (!commands.has(command))
      commands.set(command, { title: command, category: 'Other' })
  }
  for (const c of registered)
    commands.set(c.id, { title: c.title, category: c.category ?? 'Other' })
  const overridden = new Set(overrides.map(o => o.command))
  // Group once, then look up per command. Scanning the lists inside the
  // command loop would make the build quadratic in the command count, and both
  // lists hold every registered command.
  const defaultsByCommand = groupByCommand(defaults)
  const mergedByCommand = groupByCommand(mergeKeybindings(defaults, overrides, defaultWhen))
  const rows: CommandRow[] = []
  for (const [command, meta] of commands) {
    const own = defaultsByCommand.get(command) ?? []
    const bindings = mergedByCommand.get(command) ?? []
    const keys = bindings.flatMap((b, index) => (runsHere(b)
      ? [
          { key: b.key, index },
        ]
      : []))
    if (keys.length === 0 && own.length > 0 && !own.some(runsHere))
      continue
    // An absent when-clause is an absent key, never an explicit undefined.
    const when = defaultWhen[command] ?? (own.find(runsHere) ?? own[0])?.when
    rows.push({
      command,
      title: meta.title,
      category: meta.category,
      bindings,
      keys,
      customized: overridden.has(command),
      ...(when === undefined
        ? {}
        : { when }),
    })
  }
  rows.sort((a, b) => a.category.localeCompare(b.category) || a.title.localeCompare(b.title))
  return rows
}

const MODIFIER_KEYS: ReadonlySet<string> = new Set([
  'Meta',
  'Control',
  'Alt',
  'Shift',
  'AltGraph',
])
const LETTER_OR_DIGIT_CODE_RE = /^(?:Key|Digit)([A-Z0-9])$/

/** Whether `e` is the press of a modifier key: the person still composes the combination. */
function isModifierPress(e: KeyboardEvent): boolean {
  return MODIFIER_KEYS.has(e.key)
}

/** The name of the pressed key in the form that the defaults use, or null for a key without one. */
function keyNameOf(e: KeyboardEvent): string | null {
  // Letters and digits by position, as `toTinykeysKey` matches them. The
  // character differs from the position on many layouts: the key that types `a`
  // on a French keyboard is `KeyQ`, and Option changes the character on macOS.
  const [, character] = LETTER_OR_DIGIT_CODE_RE.exec(e.code) ?? []
  if (character !== undefined)
    return character.toLowerCase()
  // The INTENT where one physical key has several codes -- `grave` rather
  // than whichever of `Backquote` / `IntlBackslash` this engine and layout
  // reported. A chord captured in the browser must fire in the desktop app
  // on the same machine, and those two disagree on a macOS ISO keyboard.
  if (e.code !== '')
    return physicalKeyAliasFor(e.code) ?? e.code
  if (/^[a-z0-9]$/i.test(e.key))
    return e.key.toLowerCase()
  return e.key.length > 1
    ? e.key
    : null
}

/**
 * Render a captured keyboard event as the tinykeys-style key string the
 * defaults use ('$mod+Shift+n'). Null for a press that is only modifiers (the
 * user is still composing), for a press with AltGr (it types a character), or
 * for a key we do not bind.
 */
export function chordFromEvent(e: KeyboardEvent): string | null {
  if (isModifierPress(e) || isAltGrPress(e))
    return null
  const key = keyNameOf(e)
  if (key === null)
    return null
  const mac = getPlatform() === 'mac'
  const ctrl = holdsCtrl(e)
  const parts: string[] = []
  if (mac
    ? e.metaKey
    : ctrl) {
    parts.push('$mod')
  }
  if (mac && ctrl)
    parts.push('Control')
  if (holdsAlt(e))
    parts.push('Alt')
  if (e.shiftKey)
    parts.push('Shift')
  return [...parts, key].join('+')
}

/** All default bindings, core slot first like the runtime activation order. */
const ALL_DEFAULTS: readonly Keybinding[] = [
  ...CORE_KEYBINDINGS,
  ...WORKSPACE_KEYBINDINGS,
]

/** The key that the recorder replaces. An index past the last binding adds a key. */
interface Capture {
  command: string
  index: number
}

/**
 * The keyboard-shortcuts editor: one row per command with its effective keys, a
 * Default/Custom source badge, and a Reset button on customized rows.
 *
 * Each key of a command is an item of its own. A click on it captures the next
 * chord in its place, and its Remove button takes it away. The "+" button after
 * the last key captures one more key. A chord that is already bound in the same when-context is refused, and the refusal identifies
 * the command that holds it.
 */
export const KeybindingsControl: Component = () => {
  const prefs = usePreferences()
  const [capturing, setCapturing] = createSignal<Capture | null>(null)
  const [error, setError] = createSignal<{ command: string, message: string } | null>(null)
  let tableBody: HTMLTableSectionElement | undefined

  const env = (): CommandRowEnv => {
    const ctx = getStaticShortcutContext()
    const desktop = typeof ctx.isDesktop === 'boolean' ? ctx.isDesktop : isTauriApp()
    const firefoxWeb = typeof ctx.isFirefoxWeb === 'boolean' ? ctx.isFirefoxWeb : (!desktop && isFirefox())
    return {
      isDesktop: desktop,
      isFirefoxWeb: firefoxWeb,
    }
  }
  const rows = createMemo(() => buildCommandRows(ALL_DEFAULTS, prefs.customKeybindings(), getAllCommands(), getPlatform(), env(), COMMAND_DEFAULT_WHEN))

  let writeSequence = 0
  const write = (command: string, next: UserKeybindingOverride[]) => {
    if (next.length > MAX_KEYBINDING_OVERRIDES) {
      setError({ command, message: `Too many keybinding overrides (max ${MAX_KEYBINDING_OVERRIDES})` })
      return
    }
    const sequence = ++writeSequence
    setError(null)
    void prefs.setCustomKeybindings(next).catch((err: unknown) => {
      if (sequence === writeSequence) {
        setError({
          command,
          message: err instanceof Error
            ? err.message
            : String(err),
        })
      }
    })
  }

  const isCapturing = (command: string, index: number) => {
    const capture = capturing()
    return capture?.command === command && capture.index === index
  }

  const startCapture = (command: string, index: number, button: HTMLButtonElement) => {
    setError(null)
    setCapturing({ command, index })
    // WebKit does not focus a clicked button, and the blur ends the capture.
    button.focus()
  }

  const stopCapture = () => {
    setError(null)
    setCapturing(null)
  }

  /**
   * Keep every shortcut off until the person releases the recorded key. A held
   * key repeats its `keydown`, and that would run the command of the new key.
   */
  const suspendUntilKeyUp = () => {
    const resume = suspendBindings()
    window.addEventListener('keyup', resume, { capture: true, once: true })
    window.addEventListener('blur', resume, { once: true })
  }

  /** Record `e` for the capture, or say why the key is refused. */
  const record = ({ command, index }: Capture, e: KeyboardEvent) => {
    if (isModifierPress(e))
      return
    if (isAltGrPress(e)) {
      setError({ command, message: 'AltGr types a character, so a shortcut cannot use it. Press another combination.' })
      return
    }
    const chord = chordFromEvent(e)
    if (chord === null)
      return
    const row = rows().find(r => r.command === command)
    const replaced = row?.bindings[index]
    if (row === undefined || replaced?.key === chord) {
      suspendUntilKeyUp()
      stopCapture()
      return
    }
    // A key that replaces another one keeps its condition.
    const when = replaced === undefined
      ? row.when
      : replaced.when
    // Refuse a chord already bound in the same when-context (or already bound
    // on the same command, including bindings hidden on the current host such
    // as Control+Tab on Web or BrowserBack on Firefox Web). The message
    // identifies the command that holds the chord, so the user knows which
    // binding the new one would replace. The event decides beside the chord,
    // because one key can have two names, such as `-` and `Minus`.
    const holder = rows().find((r) => {
      if (r.command === command) {
        return r.bindings.some(held =>
          held !== replaced
          && (held.key === chord || keyPressMatches(e, held.key)),
        )
      }
      return r.keys.some((k) => {
        const held = r.bindings[k.index]
        return held !== replaced
          && (k.key === chord || keyPressMatches(e, k.key))
          && sameWhen(held?.when, when, fixedContextFor(getPlatform(), env()))
      })
    })
    if (holder) {
      setError({ command, message: `“${formatShortcut(chord)}” is already bound to ${holder.title}` })
      return
    }
    const next: Pick<Keybinding, 'key' | 'when'> = when === undefined
      ? { key: chord }
      : { key: chord, when }
    suspendUntilKeyUp()
    stopCapture()
    write(command, withCommandKeys(prefs.customKeybindings(), command, replaced === undefined
      ? [...row.bindings, next]
      : row.bindings.map(b => (b === replaced
          ? next
          : b))))
  }

  const captureKeydown = (e: KeyboardEvent) => {
    const capture = capturing()
    if (capture === null)
      return
    e.preventDefault()
    e.stopPropagation()
    if (e.key === 'Escape') {
      stopCapture()
      return
    }
    record(capture, e)
  }

  onMount(() => {
    window.addEventListener('keydown', captureKeydown, true)
    onCleanup(() => window.removeEventListener('keydown', captureKeydown, true))
  })

  createEffect(() => {
    if (capturing() !== null)
      onCleanup(suspendBindings())
  })

  /** Focus the first key of a row, because the button that was pressed goes away. */
  const focusRow = (command: string) => {
    tableBody?.querySelector<HTMLButtonElement>(`tr[data-command="${CSS.escape(command)}"] button`)?.focus()
  }

  const removeKey = (row: CommandRow, index: number) => {
    write(row.command, withCommandKeys(prefs.customKeybindings(), row.command, row.bindings.filter((_, i) => i !== index)))
    focusRow(row.command)
  }

  const resetCommand = (command: string) => {
    write(command, prefs.customKeybindings().filter(o => o.command !== command))
    focusRow(command)
  }

  const KeyButton: Component<{ command: string, index: number, testId: string, children: JSX.Element }> = props => (
    <button
      type="button"
      class="small outline"
      data-testid={isCapturing(props.command, props.index)
        ? `keybinding-capture-${props.command}`
        : props.testId}
      onClick={e => startCapture(props.command, props.index, e.currentTarget)}
      onBlur={() => {
        if (isCapturing(props.command, props.index))
          stopCapture()
      }}
    >
      {isCapturing(props.command, props.index)
        ? 'Press Keys…'
        : props.children}
    </button>
  )

  return (
    <div class="table">
      <table>
        <thead>
          <tr>
            <th>Command</th>
            <th>Binding</th>
            <th>Source</th>
            <th />
          </tr>
        </thead>
        <tbody ref={tableBody}>
          <Index each={rows()}>
            {row => (
              <tr data-command={row().command}>
                <td>{row().title}</td>
                <td>
                  <div class={styles.keys}>
                    <Index
                      each={row().keys}
                      fallback={(
                        <KeyButton command={row().command} index={row().bindings.length} testId={`keybinding-${row().command}`}>
                          Unbound
                        </KeyButton>
                      )}
                    >
                      {item => (
                        <span class={styles.keyItem}>
                          <KeyButton command={row().command} index={item().index} testId={`keybinding-${row().command}`}>
                            {formatShortcut(item().key)}
                          </KeyButton>
                          <IconButton
                            icon={X}
                            class={removeButton}
                            title={`Remove ${formatShortcut(item().key)}`}
                            data-testid={`keybinding-remove-${row().command}`}
                            onClick={() => removeKey(row(), item().index)}
                          />
                        </span>
                      )}
                    </Index>
                    <Show when={row().keys.length > 0}>
                      <Tooltip
                        ariaLabel
                        text={isCapturing(row().command, row().bindings.length)
                          ? ''
                          : 'Add Key'}
                      >
                        <KeyButton command={row().command} index={row().bindings.length} testId={`keybinding-add-${row().command}`}>
                          <span class={styles.addIcon}>
                            <Icon icon={Plus} size="sm" />
                          </span>
                        </KeyButton>
                      </Tooltip>
                    </Show>
                  </div>
                  <Show when={error()?.command === row().command && error()}>
                    {current => <div class={errorText} role="alert" data-testid="keybinding-error">{current().message}</div>}
                  </Show>
                </td>
                <td>
                  <span class="badge" data-variant="secondary">
                    {row().customized
                      ? 'Custom'
                      : 'Default'}
                  </span>
                </td>
                <td>
                  <Show when={row().customized}>
                    <button
                      type="button"
                      class="small outline"
                      data-testid={`keybinding-reset-${row().command}`}
                      onClick={() => resetCommand(row().command)}
                    >
                      Reset
                    </button>
                  </Show>
                </td>
              </tr>
            )}
          </Index>
        </tbody>
      </table>
    </div>
  )
}
