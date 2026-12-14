import { resolveBundledLang } from '~/lib/bundledLanguage'

export type ShellDialect = 'posix' | 'powershell' | 'cmd'

const POWERSHELL_NAMES = new Set([
  'pwsh',
  'pwsh-preview',
  'powershell',
  'powershell-preview',
])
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

/** Resolve the syntax dialect for `shell` (`powershell`, `cmd`, or `posix`). */
export function shellDialect(shell: string): ShellDialect {
  const name = shellBaseName(shell)
  if (POWERSHELL_NAMES.has(name))
    return 'powershell'
  if (name === 'cmd')
    return 'cmd'
  return 'posix'
}

/** Whether `shell` uses PowerShell syntax (`pwsh`, `pwsh-preview`, `powershell`, `powershell-preview`). */
export function isPowerShellName(shell: string): boolean {
  return shellDialect(shell) === 'powershell'
}

/** Prompt prefix matching the selected shell (`PS>` for PowerShell, `>` for cmd, `$` otherwise). */
export function shellPromptGlyph(shell: string): string {
  const dialect = shellDialect(shell)
  if (dialect === 'powershell')
    return 'PS>'
  if (dialect === 'cmd')
    return '>'
  return '$'
}

/**
 * Resolve the `@pierre/highlights` bundled language ID for `shell`.
 * Falls back to `'bash'` for POSIX-family and unrecognized shells.
 */
export function shellHighlightLanguage(shell: string): string {
  const name = shellBaseName(shell)
  const dialect = shellDialect(shell)
  if (dialect === 'powershell')
    return resolveBundledLang('powershell') ?? 'bash'
  if (dialect === 'cmd')
    return resolveBundledLang('bat') ?? 'bash'
  if (name === 'fish')
    return resolveBundledLang('fish') ?? 'bash'
  if (name === 'nu' || name === 'nushell')
    return resolveBundledLang('nushell') ?? 'bash'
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

function isCmdCommandIncomplete(command: string): boolean {
  let inDouble = false
  let i = 0
  while (i < command.length) {
    const ch = command[i]!
    if (inDouble) {
      if (ch === '"')
        inDouble = false
      i++
      continue
    }
    // cmd.exe uses `^` as its escape and line-continuation character outside double quotes;
    // backslashes and single quotes are literal path/text characters, not escapes or quotes.
    if (ch === '^') {
      if (i + 1 >= command.length)
        return true
      i += 2
      continue
    }
    if (ch === '"') {
      inDouble = true
      i++
      continue
    }
    i++
  }
  return inDouble
}

/**
 * Whether `command` ends with an unescaped line continuation (`\` in POSIX/fish/etc.,
 * `` ` `` in PowerShell, `^` in `cmd.exe`) or leaves a quoted string / backtick
 * substitution unclosed, so pressing bare Enter inserts a newline instead of submitting.
 *
 * Empty or whitespace-only text returns `false` so bare Enter launches an empty shell.
 */
export function isShellCommandIncomplete(command: string, shell = ''): boolean {
  if (command.trim() === '')
    return false
  const dialect = shellDialect(shell)
  if (dialect === 'powershell')
    return isPowerShellCommandIncomplete(command)
  if (dialect === 'cmd')
    return isCmdCommandIncomplete(command)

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
