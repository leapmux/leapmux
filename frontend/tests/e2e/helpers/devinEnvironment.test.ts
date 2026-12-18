import { mkdirSync, mkdtempSync, readFileSync, rmSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createDevinEnvironment } from './devinEnvironment'
import { privateFileMode } from './privateConfigFile'

let directory: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  directory = mkdtempSync(join(scratch, 'devin-environment-test-'))
})

afterEach(() => rmSync(directory, { recursive: true, force: true }))

describe('createDevinEnvironment', () => {
  function create() {
    const configHome = join(directory, 'config')
    const dataHome = join(directory, 'data')
    createDevinEnvironment({
      configHome,
      dataHome,
      origin: 'http://127.0.0.1:4567',
      modelKey: 'unit-key',
      mcpEchoServer: {
        name: 'echo_probe',
        command: '/bin/node',
        args: ['echo.mjs'],
      } as never,
    })
    const read = (name: string) => JSON.parse(readFileSync(join(configHome, 'devin', name), 'utf8')) as Record<string, unknown>
    return {
      credentials: join(dataHome, 'devin', 'credentials.toml'),
      read,
    }
  }

  it('points the account at the mock with a private credential', () => {
    const { credentials } = create()
    expect(readFileSync(credentials, 'utf8').split('\n')).toEqual([
      'windsurf_api_key = "unit-key"',
      'api_server_url = "http://127.0.0.1:4567"',
      'devin_webapp_host = "127.0.0.1:4567"',
      'devin_api_url = "http://127.0.0.1:4567"',
      '',
    ])
    expect(statSync(credentials).mode & 0o777).toBe(privateFileMode)
  })

  it('reads the configuration of no other agent', () => {
    const { read } = create()
    const sources = read('config.json').read_config_from as Record<string, boolean>
    expect(Object.keys(sources)).toEqual(expect.arrayContaining(['agents_standard', 'claude', 'codex']))
    expect(Object.values(sources).every(enabled => !enabled)).toBe(true)
  })

  it('registers the echo server under the name that the server states', () => {
    expect(create().read('mcp_config.json')).toEqual({
      mcpServers: {
        echo_probe: {
          command: '/bin/node',
          args: ['echo.mjs'],
        },
      },
    })
  })
})
