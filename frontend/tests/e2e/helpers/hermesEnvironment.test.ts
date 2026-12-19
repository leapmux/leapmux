import type { HermesEnvironmentOptions } from './hermesEnvironment'
import { lstatSync, mkdtempSync, readlinkSync, realpathSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createHermesEnvironment, createHermesHome, HERMES_PROFILE_EFFORT, HERMES_SHARED_HOME, hermesConfiguration, hermesModelID, readHermesConfiguration } from './hermesEnvironment'

let directory: string

beforeEach(() => {
  directory = mkdtempSync(join(tmpdir(), 'leapmux-hermes-environment-'))
})

afterEach(() => rmSync(directory, { recursive: true, force: true }))

function options(overrides: Partial<HermesEnvironmentOptions> = {}): HermesEnvironmentOptions {
  return {
    homeDir: join(directory, 'agent-home'),
    baseURL: 'http://127.0.0.1:4567/v1',
    modelKey: 'isolated-key',
    modelID: 'probe',
    plainModelID: 'probe-plain',
    sharedHome: join(directory, 'shared'),
    ...overrides,
  }
}

describe('hermesConfiguration', () => {
  it('reaches only the stated endpoint and uses no login of another agent', () => {
    expect(hermesConfiguration(options())).toMatchObject({
      model: {
        provider: 'custom',
        default: 'probe',
        base_url: 'http://127.0.0.1:4567/v1',
        api_key: 'isolated-key',
      },
      model_overrides: {
        custom: {
          'probe-plain': { supports_reasoning: false },
        },
      },
      auth: { adopt_external_logins: false },
      model_catalog: { enabled: false },
      security: { allow_lazy_installs: false },
      agent: { reasoning_effort: HERMES_PROFILE_EFFORT },
    })
    expect(hermesConfiguration(options())).not.toHaveProperty('mcp_servers')
  })

  it('lists the MCP servers under their names', () => {
    const { mcp_servers: servers } = hermesConfiguration(options({
      mcpServers: [
        {
          name: 'probe',
          command: '/usr/bin/node',
          args: ['/tmp/server.mjs'],
        },
      ],
    }))
    expect(servers).toEqual({
      probe: {
        command: '/usr/bin/node',
        args: ['/tmp/server.mjs'],
      },
    })
  })

  it.each([
    'https://api.example.com/v1',
    'http://192.0.2.1/v1',
    'not a URL',
  ])('refuses the endpoint %s', (baseURL) => {
    expect(() => hermesConfiguration(options({ baseURL }))).toThrow('The Hermes model endpoint')
  })

  it('requires a key', () => {
    expect(() => hermesConfiguration(options({ modelKey: '' }))).toThrow('model key must be present')
  })
})

describe('createHermesEnvironment', () => {
  it('creates a private home whose Python environments are the shared ones', () => {
    const environment = createHermesEnvironment(options())
    const home = join(directory, 'agent-home', '.hermes')
    expect(environment).toEqual({ HERMES_HOME: home })
    expect(readHermesConfiguration(home)).toEqual(hermesConfiguration(options()))
    expect(lstatSync(join(home, 'installs')).isSymbolicLink()).toBe(true)
    expect(realpathSync(join(home, 'installs'))).toBe(realpathSync(join(directory, 'shared', 'installs')))
    if (process.platform !== 'win32') {
      expect(statSync(home).mode & 0o777).toBe(0o700)
      expect(statSync(join(home, 'config.yaml')).mode & 0o777).toBe(0o600)
    }
  })

  it('writes the configuration again and keeps the link', () => {
    createHermesEnvironment(options())
    const { HERMES_HOME: home } = createHermesEnvironment(options({ modelID: 'later' }))
    expect(readHermesConfiguration(home!)).toMatchObject({
      model: { default: 'later' },
    })
    expect(readlinkSync(join(home!, 'installs'))).toContain(join('shared', 'installs'))
  })

  it('refuses a relative home', () => {
    expect(() => createHermesEnvironment(options({ homeDir: 'agent-home' }))).toThrow('must be absolute')
    expect(() => createHermesHome('home', {})).toThrow('must be absolute')
  })

  it('keeps the shared home out of the home of the user and inside the ignored cache', () => {
    expect(HERMES_SHARED_HOME).toContain(join('node_modules', '.cache', 'leapmux-e2e-hermes'))
  })
})

describe('readHermesConfiguration', () => {
  it('refuses a file that Hermes wrote as YAML or that holds no object', () => {
    const home = join(directory, 'home')
    createHermesHome(home, {}, join(directory, 'shared'))
    writeFileSync(join(home, 'config.yaml'), 'model:\n  provider: custom\n')
    expect(() => readHermesConfiguration(home)).toThrow(SyntaxError)
    writeFileSync(join(home, 'config.yaml'), '[]')
    expect(() => readHermesConfiguration(home)).toThrow('is not an object')
  })
})

describe('hermesModelID', () => {
  it('puts the provider of the endpoint before the model', () => {
    expect(hermesModelID('probe')).toBe('custom/probe')
  })
})
