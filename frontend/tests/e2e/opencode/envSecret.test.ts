import { execFileSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { OPENCODE_SECRET_NAME, openCodeSecretProbeCommand, openCodeSecretProbeLines, openCodeSecretSetResult } from './envSecret'

describe('openCodeSecretSetResult', () => {
  it('states the variable and the scope as OpenCode does', () => {
    expect(openCodeSecretSetResult(OPENCODE_SECRET_NAME, 'project')).toBe('LEAPMUX_E2E_PROBE_KEY is now set (project scope) and available in shell commands.')
    expect(openCodeSecretSetResult('API_KEY', 'global')).toBe('API_KEY is now set (global scope) and available in shell commands.')
  })
})

// The command runs in the POSIX shell of an OpenCode shell tool, which has `shasum`.
const probeShell = existsSync('/bin/sh') && existsSync('/usr/bin/shasum')

describe('openCodeSecretProbeCommand', () => {
  it.runIf(probeShell)('prints the value and its SHA-256 digest from the environment', () => {
    const secret = 'sk-e2e-unit value with $HOME and \'quotes\''
    const output = execFileSync('/bin/sh', [
      '-c',
      openCodeSecretProbeCommand('PROBE_KEY'),
    ], {
      env: { PATH: '/usr/bin:/bin', PROBE_KEY: secret },
      encoding: 'utf8',
    })
    const [, digest] = openCodeSecretProbeLines('PROBE_KEY', secret)
    expect(output).toBe(`value=${secret}\n${digest}\n`)
  })

  it.runIf(probeShell)('prints an empty value for a variable that the environment lacks', () => {
    const output = execFileSync('/bin/sh', [
      '-c',
      openCodeSecretProbeCommand('PROBE_KEY'),
    ], {
      env: { PATH: '/usr/bin:/bin' },
      encoding: 'utf8',
    })
    expect(output).toBe(`value=\n${openCodeSecretProbeLines('PROBE_KEY', '')[1]}\n`)
  })
})

describe('openCodeSecretProbeLines', () => {
  it('states the scrubbed value and the digest of the secret', () => {
    expect(openCodeSecretProbeLines('PROBE_KEY', 'abcdef')).toEqual([
      'value=[REDACTED:PROBE_KEY]',
      'bef57ec7f53a6d40beb640a780a639c83bc29ac8a9816f1fc6c5c6dcd93c4721  -',
    ])
  })

  it('states a value shorter than six characters as it is, as OpenCode passes it on', () => {
    expect(openCodeSecretProbeLines('PROBE_KEY', 'abc')).toEqual([
      'value=abc',
      'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  -',
    ])
  })

  it('states an empty value and its digest for a variable that the environment lacks', () => {
    expect(openCodeSecretProbeLines('PROBE_KEY', '')).toEqual([
      'value=',
      'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  -',
    ])
  })
})

describe('the name of a secret', () => {
  it.each([
    'lower_case',
    '1LEADING_DIGIT',
    'WITH-DASH',
    '',
    'A B',
    '$(ID)',
  ])('refuses %j', (name) => {
    expect(() => openCodeSecretProbeCommand(name)).toThrow('uppercase POSIX name')
    expect(() => openCodeSecretSetResult(name, 'project')).toThrow('uppercase POSIX name')
    expect(() => openCodeSecretProbeLines(name, 'x')).toThrow('uppercase POSIX name')
  })
})
