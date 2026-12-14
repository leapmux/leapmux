import { resolveBundledLang } from '~/lib/bundledLanguage'

const POWERSHELL_NAMES = new Set(['pwsh', 'powershell'])
const SINGLE_QUOTE_ESCAPE_SHELLS = new Set([
  'fish',
  'csh',
  'tcsh',
  'elvish',
  'xonsh',
])
const NO_BACKTICK_SHELLS = new Set([
  'fish',
  'nu',
  'nushell',
  'elvish',
  'xonsh',
  'cmd',
])

/** Extract the lowercase shell executable name without path segments or `.exe`. */
export function shellBaseName(shell: string): string {
  const trimmed = shell.trim()
  if (!trimmed)
    return ''
  const slash = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'))
  const base = (slash >= 0
    ? trimmed.slice(slash + 1)
    : trimmed).toLowerCase()
  return base.endsWith('.exe')
    ? base.slice(0, -4)
    : base
}

/** Whether `shell` uses PowerShell syntax (`pwsh` or Windows `powershell`). */
export function isPowerShellName(shell: string): boolean {
  return POWERSHELL_NAMES.has(shellBaseName(shell))
}

/** Prompt prefix matching the selected shell (`PS>` for PowerShell, `$` otherwise). */
export function shellPromptGlyph(shell: string): string {
  return isPowerShellName(shell)
    ? 'PS>'
    : '$'
}

/**
 * Resolve the `@pierre/highlights` bundled language ID for `shell`.
 * Falls back to `'bash'` for POSIX-family and unrecognized shells.
 */
export function shellHighlightLanguage(shell: string): string {
  const name = shellBaseName(shell)
  if (name === 'fish')
    return resolveBundledLang('fish') ?? 'bash'
  if (name === 'nu' || name === 'nushell')
    return resolveBundledLang('nushell') ?? 'bash'
  if (POWERSHELL_NAMES.has(name))
    return resolveBundledLang('powershell') ?? 'bash'
  if (name === 'cmd')
    return resolveBundledLang('bat') ?? 'bash'
  return 'bash'
}

function isCommentBoundary(prev: string): boolean {
  return prev === '' || prev === ' ' || prev === '\t' || prev === '\n' || prev === '\r'
    || prev === ';' || prev === '|' || prev === '&' || prev === '(' || prev === '{'
}

function isPowerShellCommandIncomplete(command: string): boolean {
  let state: 'normal' | 'single' | 'double' | 'block-comment' = 'normal'
  let i = 0
  while (i < command.length) {
    const ch = command[i]!
    const next = command[i + 1] ?? ''
    if (state === 'block-comment') {
      if (ch === '#' && next === '>') {
        state = 'normal'
        i += 2
        continue
      }
      i++
      continue
    }
    if (state === 'single') {
      if (ch === '\'') {
        if (next === '\'') {
          // PowerShell escapes a literal single quote inside '...' as ''.
          i += 2
          continue
        }
        state = 'normal'
      }
      i++
      continue
    }
    if (state === 'double') {
      if (ch === '`') {
        if (i + 1 >= command.length)
          return true
        i += 2
        continue
      }
      if (ch === '"') {
        if (next === '"') {
          i += 2
          continue
        }
        state = 'normal'
      }
      i++
      continue
    }
    // Normal state
    const prev = i > 0
      ? command[i - 1]!
      : ''
    if (ch === '<' && next === '#') {
      state = 'block-comment'
      i += 2
      continue
    }
    if (ch === '#' && isCommentBoundary(prev)) {
      const nl = command.indexOf('\n', i + 1)
      if (nl === -1)
        break
      i = nl + 1
      continue
    }
    if (ch === '`') {
      if (i + 1 >= command.length)
        return true
      i += 2
      continue
    }
    if (ch === '\'') {
      state = 'single'
      i++
      continue
    }
    if (ch === '"') {
      state = 'double'
      i++
      continue
    }
    i++
  }
  return state !== 'normal'
}

/**
 * Whether `command` ends with an unescaped line continuation (`\` in POSIX/fish/etc.,
 * `` ` `` in PowerShell) or leaves a quoted string / backtick substitution unclosed,
 * so pressing bare Enter should insert a newline instead of submitting.
 *
 * Empty or whitespace-only text returns `false` so bare Enter launches an empty shell.
 */
export function isShellCommandIncomplete(command: string, shell = ''): boolean {
  if (command.trim() === '')
    return false
  if (isPowerShellName(shell))
    return isPowerShellCommandIncomplete(command)

  const name = shellBaseName(shell)
  const singleAllowsEscape = SINGLE_QUOTE_ESCAPE_SHELLS.has(name)
  const allowBacktick = !NO_BACKTICK_SHELLS.has(name)

  let state: 'normal' | 'single' | 'double' | 'backtick' = 'normal'
  let i = 0
  while (i < command.length) {
    const ch = command[i]!
    if (state === 'single') {
      if (singleAllowsEscape && ch === '\\') {
        if (i + 1 >= command.length)
          return true
        i += 2
        continue
      }
      if (ch === '\'')
        state = 'normal'
      i++
      continue
    }
    if (state === 'double') {
      if (ch === '\\') {
        if (i + 1 >= command.length)
          return true
        i += 2
        continue
      }
      if (ch === '"')
        state = 'normal'
      i++
      continue
    }
    if (state === 'backtick') {
      if (ch === '\\') {
        if (i + 1 >= command.length)
          return true
        i += 2
        continue
      }
      if (ch === '`')
        state = 'normal'
      i++
      continue
    }
    // Normal state
    const prev = i > 0
      ? command[i - 1]!
      : ''
    if (ch === '#' && isCommentBoundary(prev)) {
      const nl = command.indexOf('\n', i + 1)
      if (nl === -1)
        break
      i = nl + 1
      continue
    }
    if (ch === '\\') {
      if (i + 1 >= command.length)
        return true
      i += 2
      continue
    }
    if (ch === '\'') {
      state = 'single'
      i++
      continue
    }
    if (ch === '"') {
      state = 'double'
      i++
      continue
    }
    if (allowBacktick && ch === '`') {
      state = 'backtick'
      i++
      continue
    }
    i++
  }
  return state !== 'normal'
}
