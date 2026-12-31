import type { ContextValue, Keybinding } from './types'
import { isTauriApp, setMenuItemAccelerator } from '~/api/platformBridge'
import { canSatisfyWhen, getContext } from './context'
import { FUNCTION_KEY_RE } from './keybindings'
import { getPlatform } from './platform'

const MODIFIER_MAP: Record<string, string> = {
  $mod: 'CmdOrCtrl',
  Meta: 'Super',
  Control: 'Ctrl',
  Ctrl: 'Ctrl',
  Shift: 'Shift',
  Alt: 'Alt',
  Option: 'Alt',
}

const SPECIAL_KEY_MAP: Record<string, string> = {
  'Escape': 'Escape',
  'Enter': 'Enter',
  'Backspace': 'Backspace',
  'Delete': 'Delete',
  'ArrowUp': 'ArrowUp',
  'ArrowDown': 'ArrowDown',
  'ArrowLeft': 'ArrowLeft',
  'ArrowRight': 'ArrowRight',
  'Tab': 'Tab',
  'PageUp': 'PageUp',
  'PageDown': 'PageDown',
  ' ': 'Space',
  'Space': 'Space',
  'Comma': 'Comma',
  'Period': 'Period',
  'Slash': 'Slash',
  'Backslash': 'Backslash',
  'BracketLeft': 'BracketLeft',
  'BracketRight': 'BracketRight',
  'Minus': 'Minus',
  'Equal': 'Equal',
  'Semicolon': 'Semicolon',
  'Quote': 'Quote',
  'Home': 'Home',
  'End': 'End',
  'Insert': 'Insert',
  'grave': 'Backquote',
}

const LETTER_KEY_RE = /^[a-z]$/i
const DIGIT_KEY_RE = /^\d$/
/** The `event.code` names that Tauri takes as they are. */
const LETTER_OR_DIGIT_CODE_RE = /^(?:Key[A-Z]|Digit\d|Numpad\d)$/
const MODIFIER_ORDER = [
  'CmdOrCtrl',
  'Super',
  'Ctrl',
  'Alt',
  'Shift',
]

function keyCodeForTauri(key: string): string | undefined {
  if (FUNCTION_KEY_RE.test(key) || LETTER_OR_DIGIT_CODE_RE.test(key))
    return key
  if (LETTER_KEY_RE.test(key))
    return `Key${key.toUpperCase()}`
  if (DIGIT_KEY_RE.test(key))
    return `Digit${key}`
  return SPECIAL_KEY_MAP[key]
}

export function tinykeysToTauriAccelerator(key: string): string | undefined {
  if (key.includes(' '))
    return undefined

  const parts = key.split('+')
  const modifiers: string[] = []
  let mainKey: string | undefined

  for (const part of parts) {
    const mappedModifier = MODIFIER_MAP[part]
    if (mappedModifier) {
      if (!modifiers.includes(mappedModifier))
        modifiers.push(mappedModifier)
      continue
    }

    if (mainKey)
      return undefined

    mainKey = keyCodeForTauri(part)
    if (!mainKey)
      return undefined
  }

  if (!mainKey)
    return undefined

  const orderedModifiers = MODIFIER_ORDER.filter(modifier => modifiers.includes(modifier))

  return [...orderedModifiers, mainKey].join('+')
}

export function getPrimaryBindingForCommand(
  bindings: readonly Keybinding[],
  commandId: string,
  fixedContext: Readonly<Record<string, ContextValue>> = {
    platform: getContext('platform') ?? getPlatform(),
    isDesktop: Boolean(getContext('isDesktop')),
  },
): string | undefined {
  return bindings.find(binding =>
    binding.command === commandId
    && binding.key !== ''
    && canSatisfyWhen(binding.when, fixedContext),
  )?.key
}

// macOS is the only platform whose Tauri menu owns visible accelerators;
// Linux/Windows render their own controls via CustomTitlebar instead.
export function syncMacMenuAccelerator(menuItemId: string, commandId: string, bindings: readonly Keybinding[]): void {
  if (!isTauriApp() || getPlatform() !== 'mac')
    return
  const binding = getPrimaryBindingForCommand(bindings, commandId, { platform: 'mac', isDesktop: true })
  setMenuItemAccelerator(menuItemId, binding
    ? tinykeysToTauriAccelerator(binding)
    : undefined)
}
