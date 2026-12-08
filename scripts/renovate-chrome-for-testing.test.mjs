import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import loadConfig from '../.github/renovate-config.cjs'
import { readChromeForTestingRelease, serveChromeForTestingRelease } from './renovate-chrome-for-testing.mjs'
import { renovateModule } from './renovate-engine.mjs'
import { scratchDirectories } from './test-support.mjs'

const policy = JSON.parse(readFileSync(new URL('../renovate.json', import.meta.url), 'utf8'))
const { init } = await renovateModule('logger/index.js')
await init()
const { CustomDatasource } = await renovateModule('modules/datasource/custom/index.js')
const { GlobalConfig } = await renovateModule('config/global.js')
const { add: addHostRule, clear: clearHostRules } = await renovateModule('util/host-rules.js')
const { get } = await renovateModule('modules/versioning/index.js')
const { filterInternalChecks } = await renovateModule('workers/repository/process/lookup/filter-checks.js')

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

const version = '158.0.8127.107'
const versionBefore = '158.0.8127.106'
const platforms = [
  'linux64',
  'linux-arm64',
  'mac-arm64',
  'mac-x64',
  'win64',
]

function archiveFixture(releaseTime, override = () => ({})) {
  const seen = new Set()
  const request = async (address, init) => {
    expect(init.credentials).toBe('omit')
    expect(init.redirect).toBe('error')
    expect(Object.keys(init.headers)).toEqual(['User-Agent'])
    if (address === 'https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json') {
      return Response.json({
        timestamp: '1999-01-01T00:00:00.000Z',
        channels: {
          Stable: { version },
          Beta: { version: '160.0.8195.7' },
        },
      })
    }
    const url = new URL(address)
    expect(url.origin).toBe('https://storage.googleapis.com')
    expect(url.username).toBe('')
    expect(url.password).toBe('')
    expect(url.searchParams.get('fields')).toBe('bucket,name,timeCreated')
    const name = decodeURIComponent(url.pathname.split('/').at(-1))
    const platform = name.split('/')[1]
    expect(platforms).toContain(platform)
    expect(name).toBe([version, platform, `chrome-${platform}.zip`].join('/'))
    expect(seen.has(platform)).toBe(false)
    seen.add(platform)
    const timeCreated = platform === 'mac-x64'
      ? releaseTime
      : new Date(Date.parse(releaseTime) - 86400000).toISOString()
    const object = { bucket: 'chrome-for-testing-public', name, timeCreated }
    const replacement = override(platform, object)
    if (replacement instanceof Response)
      return replacement
    return Response.json({
      ...object,
      ...replacement,
    })
  }
  return { request, seen }
}

async function configuredPolicy(release, port) {
  const root = scratch.create('renovate-chrome')
  mkdirSync(resolve(root, '.tmp'))
  writeFileSync(resolve(root, 'renovate.json'), JSON.stringify(policy))
  writeFileSync(resolve(root, '.tmp/renovate-prepared.json'), JSON.stringify({
    packageRules: [],
    importFiles: [],
    chromeForTesting: release,
  }))
  const previousRoot = process.env.RENOVATE_TRUSTED_ROOT
  const previousPort = process.env.LEAPMUX_RENOVATE_CHROME_PORT
  process.env.RENOVATE_TRUSTED_ROOT = root
  if (port)
    process.env.LEAPMUX_RENOVATE_CHROME_PORT = String(port)
  else
    delete process.env.LEAPMUX_RENOVATE_CHROME_PORT
  try {
    return await loadConfig()
  }
  finally {
    if (previousRoot === undefined)
      delete process.env.RENOVATE_TRUSTED_ROOT
    else
      process.env.RENOVATE_TRUSTED_ROOT = previousRoot
    if (previousPort === undefined)
      delete process.env.LEAPMUX_RENOVATE_CHROME_PORT
    else
      process.env.LEAPMUX_RENOVATE_CHROME_PORT = previousPort
  }
}

describe('reads the Chrome for Testing Renovate datasource', () => {
  it('uses the latest required archive timestamp in the seven-day policy', async () => {
    const oldEnough = new Date(Date.now() - 8 * 86400000).toISOString()
    const tooYoung = new Date(Date.now() - 6 * 86400000).toISOString()
    for (const [timestamp, pending] of [
      [oldEnough, false],
      [tooYoung, true],
    ]) {
      const { request, seen } = archiveFixture(timestamp)
      const release = await readChromeForTestingRelease({ request })
      expect(seen).toEqual(new Set(platforms))
      expect(release.version).toBe(version)
      expect(Date.parse(release.releaseTimestamp)).toBe(Date.parse(timestamp))
      const datasource = await serveChromeForTestingRelease(release)
      try {
        const config = await configuredPolicy(release, datasource.port)
        GlobalConfig.set({ ...config, internalHostAccess: 'block' })
        for (const rule of config.hostRules)
          addHostRule(rule, { trusted: true })
        const settings = {
          ...config,
          currentVersion: versionBefore,
          depName: 'chrome-for-testing',
          packageName: 'chrome-for-testing',
          datasource: 'custom.chrome-for-testing',
        }
        const releases = await new CustomDatasource().getReleases(settings)
        expect(releases?.releases[0]).toMatchObject({ version, releaseTimestamp: timestamp })
        const selected = await filterInternalChecks(settings, get('loose'), 'patch', releases.releases)
        expect(selected.pendingChecks).toBe(pending)
        expect(selected.release?.version).toBe(version)
        const missingTimestamp = await filterInternalChecks(settings, get('loose'), 'patch', [
          { version },
        ])
        expect(missingTimestamp.pendingChecks).toBe(true)
      }
      finally {
        clearHostRules()
        GlobalConfig.reset()
        datasource.server.close()
        datasource.server.closeAllConnections()
      }
    }
  })

  it.each([
    [
      'missing object',
      new Response('', { status: 404 }),
    ],
    [
      'wrong bucket',
      { bucket: 'other' },
    ],
    [
      'wrong object',
      { name: '159.0.8154.6/mac-x64/chrome-mac-x64.zip' },
    ],
    [
      'missing time',
      { timeCreated: undefined },
    ],
    [
      'invalid time',
      { timeCreated: '2026-02-30T10:00:00Z' },
    ],
  ])('refuses to publish the version with %s metadata', async (_case, replacement) => {
    const { request } = archiveFixture('2026-11-22T00:00:00.000Z', platform => platform === 'mac-x64'
      ? replacement
      : {})
    await expect(readChromeForTestingRelease({ request })).rejects.toThrow('chrome-mac-x64.zip')
  })

  it('refuses an invalid Stable version before requesting any archives', async () => {
    const request = async (address) => {
      expect(address).toBe('https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json')
      return Response.json({
        channels: {
          Stable: { version: '158.0.8127.107/other' },
          Beta: { version },
        },
      })
    }
    await expect(readChromeForTestingRelease({ request })).rejects.toThrow('no valid version')
  })

  it('leaves configuration and extraction without a live registry when preparation is offline', async () => {
    const prepared = await configuredPolicy(null)
    expect(prepared.customDatasources['chrome-for-testing'].defaultRegistryUrlTemplate).toBeUndefined()
    const releases = await new CustomDatasource().getReleases({
      ...prepared,
      packageName: 'chrome-for-testing',
      datasource: 'custom.chrome-for-testing',
    })
    expect(releases).toBeNull()
  })
})
