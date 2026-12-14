import { describe, expect, it } from 'vitest'
import {
  isPowerShellName,
  isShellCommandIncomplete,
  shellBaseName,
  shellHighlightLanguage,
  shellPromptGlyph,
} from './shellCommand'

describe('shellCommand', () => {
  it('extracts lowercase shell base names across Unix and Windows paths', () => {
    expect(shellBaseName('/bin/zsh')).toBe('zsh')
    expect(shellBaseName('C:\\Program Files\\PowerShell\\7\\pwsh.exe')).toBe('pwsh')
    expect(shellBaseName('  /usr/local/bin/Fish  ')).toBe('fish')
    expect(shellBaseName('')).toBe('')
  })

  it('resolves syntax highlighting languages and prompt glyphs from the selected shell', () => {
    expect(shellHighlightLanguage('/bin/zsh')).toBe('bash')
    expect(shellHighlightLanguage('/usr/bin/fish')).toBe('fish')
    expect(shellHighlightLanguage('/opt/homebrew/bin/nu')).toBe('nushell')
    expect(shellHighlightLanguage('C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe')).toBe('powershell')
    expect(shellHighlightLanguage('pwsh')).toBe('powershell')
    expect(shellHighlightLanguage('C:\\Windows\\System32\\cmd.exe')).toBe('bat')
    expect(shellHighlightLanguage('')).toBe('bash')

    expect(isPowerShellName('pwsh.exe')).toBe(true)
    expect(isPowerShellName('/bin/bash')).toBe(false)
    expect(shellPromptGlyph('pwsh')).toBe('PS>')
    expect(shellPromptGlyph('/bin/zsh')).toBe('$')
  })

  it('treats empty, whitespace-only, and complete commands as ready to submit', () => {
    expect(isShellCommandIncomplete('', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('   \t  ', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('git status -sb', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('echo "hello world"', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('echo \'hello world\'', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('echo `date`', '/bin/zsh')).toBe(false)
    // Even number of trailing backslashes is an escaped literal backslash, not a continuation.
    expect(isShellCommandIncomplete('echo foo\\\\', '/bin/bash')).toBe(false)
    // Apostrophe inside a # comment does not open a single-quoted string.
    expect(isShellCommandIncomplete('echo ok # don\'t break', '/bin/bash')).toBe(false)
    // Hash inside a token is not a comment.
    expect(isShellCommandIncomplete('echo foo#bar', '/bin/bash')).toBe(false)
    expect(isShellCommandIncomplete('echo foo#don\'t', '/bin/bash')).toBe(true)
  })

  it('detects trailing unescaped backslash continuations in POSIX shells', () => {
    expect(isShellCommandIncomplete('echo foo \\', '/bin/zsh')).toBe(true)
    expect(isShellCommandIncomplete('echo foo \\\\\\', '/bin/bash')).toBe(true)
    expect(isShellCommandIncomplete('echo foo \\\n  bar', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('echo foo \\\n  bar \\', '/bin/zsh')).toBe(true)
  })

  it('detects unclosed single quotes, double quotes, and backticks', () => {
    expect(isShellCommandIncomplete('echo "hello', '/bin/zsh')).toBe(true)
    expect(isShellCommandIncomplete('echo "hello\\"', '/bin/zsh')).toBe(true)
    expect(isShellCommandIncomplete('echo "hello\\\\"', '/bin/zsh')).toBe(false)
    expect(isShellCommandIncomplete('echo \'hello', '/bin/zsh')).toBe(true)
    // In POSIX shells, backslash inside single quotes is literal, so \' closes the quote.
    expect(isShellCommandIncomplete('echo \'hello\\\'', '/bin/bash')).toBe(false)
    // In fish, backslash escapes single quotes inside single-quoted strings.
    expect(isShellCommandIncomplete('echo \'hello\\\'', '/usr/bin/fish')).toBe(true)
    expect(isShellCommandIncomplete('echo `date', '/bin/bash')).toBe(true)
    // Fish does not use backticks for command substitution.
    expect(isShellCommandIncomplete('echo `literal', '/usr/bin/fish')).toBe(false)
  })

  it('handles PowerShell backtick continuations, doubled quotes, and block comments', () => {
    expect(isShellCommandIncomplete('Get-ChildItem `', 'pwsh')).toBe(true)
    expect(isShellCommandIncomplete('Get-ChildItem ``', 'pwsh')).toBe(false)
    // Backslash is a path separator in PowerShell, not a line continuation.
    expect(isShellCommandIncomplete('cd C:\\Users\\', 'pwsh')).toBe(false)
    expect(isShellCommandIncomplete('Write-Output "hello', 'pwsh')).toBe(true)
    expect(isShellCommandIncomplete('Write-Output "hello`"', 'pwsh')).toBe(true)
    expect(isShellCommandIncomplete('Write-Output "say ""hi"""', 'pwsh')).toBe(false)
    expect(isShellCommandIncomplete('Write-Output "say ""hi', 'pwsh')).toBe(true)
    expect(isShellCommandIncomplete('Write-Output \'it\'\'s ok\'', 'pwsh')).toBe(false)
    expect(isShellCommandIncomplete('Write-Output \'it\'\'s', 'pwsh')).toBe(true)
    expect(isShellCommandIncomplete('Get-Date # don\'t break', 'pwsh')).toBe(false)
    expect(isShellCommandIncomplete('<# unclosed comment', 'pwsh')).toBe(true)
    expect(isShellCommandIncomplete('<# closed #> Get-Date', 'pwsh')).toBe(false)
    // Preview PowerShell binaries follow the PowerShell dialect too.
    expect(isPowerShellName('pwsh-preview')).toBe(true)
    expect(isPowerShellName('powershell-preview.exe')).toBe(true)
    expect(shellPromptGlyph('pwsh-preview')).toBe('PS>')
    expect(isShellCommandIncomplete('cd C:\\Users\\', 'pwsh-preview')).toBe(false)
    expect(isShellCommandIncomplete('Get-ChildItem `', 'pwsh-preview')).toBe(true)
  })

  it('handles cmd.exe caret continuations, literal backslashes, and apostrophes', () => {
    expect(shellPromptGlyph('cmd.exe')).toBe('>')
    expect(isShellCommandIncomplete('cd C:\\Users\\', 'cmd.exe')).toBe(false)
    expect(isShellCommandIncomplete('echo it\'s ok', 'cmd.exe')).toBe(false)
    expect(isShellCommandIncomplete('echo # not a comment', 'cmd.exe')).toBe(false)
    expect(isShellCommandIncomplete('echo foo ^', 'cmd.exe')).toBe(true)
    expect(isShellCommandIncomplete('echo foo ^^', 'cmd.exe')).toBe(false)
    expect(isShellCommandIncomplete('echo "unclosed', 'cmd.exe')).toBe(true)
    expect(isShellCommandIncomplete('echo "closed"', 'cmd.exe')).toBe(false)
  })
})
