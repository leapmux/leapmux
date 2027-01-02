import { execFileSync } from 'node:child_process'
import { mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { ANONYMOUS } from './github-json.mjs'
import { ASSET_ROLES, defaultChannel, describeRelease, newestReleases, readReleases, releaseChannel } from './release-assets.mjs'
import { scratchDirectories } from './test-support.mjs'
import { fixtureDigest, githubRelease, releaseAssetNames } from './test-support/release-fixture.mjs'

const ROOT = resolve(import.meta.dirname, '..')
const PRERELEASE = { tag: 'prerelease-20261129-005600', version: '0.0.1-dev' }
const STABLE = { tag: 'v1.2.3', version: '1.2.3' }

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

/** A GitHub Actions expression, as a workflow spells it. */
const expression = body => `\${{ ${body} }}`

describe('ASSET_ROLES', () => {
  it('gives every asset name of a release exactly one role', () => {
    for (const version of ['0.0.1-dev', '1.2.3', '10.20.30']) {
      const roles = releaseAssetNames(version).map((name) => {
        const matches = ASSET_ROLES.filter(candidate => candidate.pattern.test(name))
        expect(matches, name).toHaveLength(1)
        expect(matches[0].pattern.exec(name).groups.version, name).toBe(version)
        return matches[0].role
      })
      expect(new Set(roles).size).toBe(ASSET_ROLES.length)
    }
  })

  it('rejects a name of another product, architecture, or format', () => {
    for (const name of [
      'leapmux_0.0.1-dev_darwin_amd64.tar.gz',
      'leapmux_0.0.1-dev_linux_amd64.tar.gz.sig',
      'LeapMuxDesktop_0.0.1-dev_x64.dmg',
      'leapmux-desktop_0.0.1-dev_amd64.rpm',
      'prefix-leapmux_0.0.1-dev_linux_arm64.tar.gz',
      '',
    ])
      expect(ASSET_ROLES.filter(candidate => candidate.pattern.test(name)), name).toHaveLength(0)
  })

  it('matches the names that the release notes of the pre-release workflow link', () => {
    // The pre-release job of ci.yaml lists every asset in its release notes as
    // `<name with ${VERSION}>`. A renamed asset must change this module too.
    const workflow = readFileSync(resolve(ROOT, '.github/workflows/ci.yaml'), 'utf8')
    const names = [
      ...workflow.matchAll(/\[\\`([\w.${}-]+)\\`\]\(\$\{RELEASE_URL\}\//g),
    ].map(match => match[1].replace(/\$\{VERSION\}/g, '0.0.1-dev'))
    expect(names.toSorted()).toEqual(releaseAssetNames('0.0.1-dev').toSorted())
  })
})

describe('the archives of the leapmux command', () => {
  const packageStep = (job, name) => {
    const workflow = Bun.YAML.parse(readFileSync(resolve(ROOT, '.github/workflows/desktop-artifacts.yaml'), 'utf8'))
    return workflow.jobs[job].steps.find(step => step.name === name).run
  }

  it.skipIf(process.platform === 'win32')('hold the companion beside leapmux on Linux, and both can run', () => {
    const directory = scratch.create('release-archive')
    for (const name of ['leapmux', 'leapmux-computer-use'])
      writeFileSync(join(directory, name), name, { mode: 0o755 })
    for (const name of ['LICENSE.md', 'NOTICE.md'])
      writeFileSync(join(directory, name), name)
    const script = packageStep('linux', 'Package CLI server tarball').replaceAll(expression('matrix.arch'), 'amd64')
    expect(script).not.toContain('{{')
    execFileSync('bash', ['-euo', 'pipefail', '-c', script], { cwd: directory, env: { ...process.env, VERSION: '1.2.3' } })

    const extracted = join(directory, 'extracted')
    mkdirSync(extracted)
    execFileSync('tar', ['-xzf', join(directory, 'leapmux_1.2.3_linux_amd64.tar.gz'), '-C', extracted])
    const top = join(extracted, 'leapmux_1.2.3_linux_amd64')
    expect(readdirSync(top).toSorted()).toEqual(['LICENSE.md', 'NOTICE.md', 'leapmux', 'leapmux-computer-use', 'lmx'])
    for (const name of ['leapmux', 'leapmux-computer-use'])
      expect(statSync(join(top, name)).mode & 0o777, name).toBe(0o755)
  })

  it('hold the companion beside leapmux on Windows', () => {
    expect(packageStep('windows', 'Package CLI server zip'))
      .toContain('Copy-Item leapmux.exe,leapmux-computer-use.exe,LICENSE.md,NOTICE.md "dist/$dir"\n')
  })
})

describe('releaseChannel', () => {
  it('maps a tag and its pre-release flag to a channel', () => {
    expect(releaseChannel(githubRelease(STABLE))).toBe('stable')
    expect(releaseChannel(githubRelease(PRERELEASE))).toBe('prerelease')
  })

  it('returns null for a draft, a foreign tag, and a flag that contradicts the tag', () => {
    expect(releaseChannel(githubRelease({ ...STABLE, draft: true }))).toBeNull()
    expect(releaseChannel(githubRelease({ ...STABLE, prerelease: true }))).toBeNull()
    expect(releaseChannel(githubRelease({ ...PRERELEASE, prerelease: false }))).toBeNull()
    for (const tag of [
      '1.2.3',
      'v1.2',
      'v1.2.3-rc1',
      'prerelease-2026',
      'prerelease-20261129-005600-extra',
      'nightly',
    ])
      expect(releaseChannel(githubRelease({ tag, version: '1.2.3' })), tag).toBeNull()
  })
})

describe('describeRelease', () => {
  it('describes a pre-release with its build timestamp and every asset by role', () => {
    const release = describeRelease(githubRelease(PRERELEASE))
    expect(release).toMatchObject({
      channel: 'prerelease',
      tag: 'prerelease-20261129-005600',
      version: '0.0.1-dev',
      build: '20261129-005600',
      published_at: '2026-11-29T00:56:18Z',
      page_url: 'https://github.com/leapmux/leapmux/releases/tag/prerelease-20261129-005600',
    })
    expect(Object.keys(release.assets)).toEqual(ASSET_ROLES.map(candidate => candidate.role))
    const name = 'LeapMuxDesktop_0.0.1-dev_arm64.dmg'
    expect(release.assets['desktop-macos-arm64-dmg']).toEqual({
      name,
      url: `https://github.com/leapmux/leapmux/releases/download/prerelease-20261129-005600/${name}`,
      size: 1004,
      sha256: fixtureDigest(name).slice('sha256:'.length),
    })
  })

  it('describes a stable release without a build timestamp', () => {
    const release = describeRelease(githubRelease(STABLE))
    expect(release.channel).toBe('stable')
    expect(release.version).toBe('1.2.3')
    expect(release.build).toBeNull()
  })

  it('fails for a release of no channel', () => {
    expect(() => describeRelease(githubRelease({ ...STABLE, draft: true }))).toThrow('belongs to no channel')
  })

  it('fails for a missing, a repeated, and an unknown asset', () => {
    const complete = githubRelease(PRERELEASE)
    const without = {
      ...complete,
      assets: complete.assets.filter(asset => !asset.name.endsWith('.dmg')),
    }
    expect(() => describeRelease(without)).toThrow('lacks the assets: desktop-macos-arm64-dmg')
    expect(() => describeRelease({ ...complete, assets: [] })).toThrow('lacks the assets')
    expect(() => describeRelease({ ...complete, assets: undefined })).toThrow('lacks the assets')
    const unknown = {
      ...complete,
      assets: [
        ...complete.assets,
        { ...complete.assets[0], name: 'checksums.txt' },
      ],
    }
    expect(() => describeRelease(unknown)).toThrow('"checksums.txt", which matches 0 roles')
    // Two versions of one installer give the role two assets.
    const other = githubRelease({ ...PRERELEASE, version: '0.0.2-dev' }).assets.find(asset => asset.name.endsWith('.dmg'))
    expect(() => describeRelease({
      ...complete,
      assets: [...complete.assets, other],
    })).toThrow('two assets for the role desktop-macos-arm64-dmg')
  })

  it('fails for an asset without a SHA-256 digest or without a valid size', () => {
    const complete = githubRelease(PRERELEASE)
    const replaceFirst = fields => ({
      ...complete,
      assets: [
        {
          ...complete.assets[0],
          ...fields,
        },
        ...complete.assets.slice(1),
      ],
    })
    for (const digest of [
      undefined,
      null,
      '',
      'sha1:abc',
      'sha256:ABC',
      `sha256:${'a'.repeat(63)}`,
      `sha256:${'A'.repeat(64)}`,
    ])
      expect(() => describeRelease(replaceFirst({ digest })), String(digest)).toThrow('has no SHA-256 digest')
    for (const size of [
      0,
      -1,
      1.5,
      Number.MAX_SAFE_INTEGER + 1,
      '1000',
      undefined,
    ])
      expect(() => describeRelease(replaceFirst({ size })), String(size)).toThrow('has no valid size')
  })

  it('fails when the assets disagree about the version, or a stable tag disagrees with them', () => {
    const mixed = githubRelease(PRERELEASE)
    const next = githubRelease({ ...PRERELEASE, version: '0.0.2-dev' })
    mixed.assets[0] = next.assets[0]
    expect(() => describeRelease(mixed)).toThrow('state 2 versions')
    expect(() => describeRelease(githubRelease({ tag: 'v1.2.3', version: '1.2.4' }))).toThrow('Release v1.2.3 holds assets of version 1.2.4')
  })

  it('fails for a download URL outside the release, and for a missing publication time', () => {
    const complete = githubRelease(PRERELEASE)
    const moved = {
      ...complete,
      assets: [
        { ...complete.assets[0], browser_download_url: 'https://example.invalid/file' },
        ...complete.assets.slice(1),
      ],
    }
    expect(() => describeRelease(moved)).toThrow('has the URL "https://example.invalid/file"')
    expect(() => describeRelease(githubRelease({ ...PRERELEASE, publishedAt: null }))).toThrow('has no publication time')
  })
})

describe('newestReleases', () => {
  it('takes the newest release of each channel and ignores every other release', () => {
    const releases = newestReleases([
      githubRelease({ tag: 'prerelease-20261125-053952', version: '0.0.1-dev', publishedAt: '2026-11-25T05:40:12Z' }),
      githubRelease({ ...PRERELEASE, publishedAt: '2026-11-29T00:56:18Z' }),
      githubRelease({ tag: 'prerelease-20261126-173403', version: '0.0.1-dev', publishedAt: '2026-11-26T17:34:20Z' }),
      githubRelease({ tag: 'v1.0.0', version: '1.0.0', publishedAt: '2026-10-01T00:00:00Z' }),
      githubRelease({ tag: 'v1.1.0', version: '1.1.0', publishedAt: '2026-11-01T00:00:00Z' }),
      githubRelease({
        tag: 'v2.0.0',
        version: '2.0.0',
        publishedAt: '2026-12-01T00:00:00Z',
        draft: true,
      }),
      githubRelease({ tag: 'nightly', version: '9.9.9', publishedAt: '2026-12-02T00:00:00Z' }),
    ])
    // The list states the pre-releases first, and the result still starts with the stable channel.
    expect(Object.keys(releases)).toEqual(['stable', 'prerelease'])
    expect(releases.prerelease.tag).toBe('prerelease-20261129-005600')
    expect(releases.stable.tag).toBe('v1.1.0')
  })

  it('gives the channels in one order, whatever the order of the list', () => {
    const stable = githubRelease(STABLE)
    const prerelease = githubRelease(PRERELEASE)
    expect(JSON.stringify(newestReleases([prerelease, stable]))).toBe(JSON.stringify(newestReleases([stable, prerelease])))
    expect(Object.keys(newestReleases([prerelease]))).toEqual(['prerelease'])
  })

  it('fails for a list with no release of any channel, and when the newest release is incomplete', () => {
    expect(() => newestReleases([])).toThrow('The repository leapmux/leapmux has no release in any channel.')
    expect(() => newestReleases([
      {
        ...githubRelease(PRERELEASE),
        draft: true,
      },
    ])).toThrow('has no release in any channel')
    const broken = githubRelease(PRERELEASE)
    broken.assets.pop()
    const older = githubRelease({ tag: 'prerelease-20261125-053952', version: '0.0.1-dev', publishedAt: '2026-11-25T05:40:12Z' })
    // The older release is complete, but a visitor must never get an older
    // build without a notice, so the incomplete newest one is an error.
    expect(() => newestReleases([broken, older])).toThrow('lacks the assets')
  })
})

describe('readReleases', () => {
  /** A GitHub API that answers with `body` and records each request. */
  function githubApi(body, status = 200) {
    const requests = []
    const request = async (url, init) => {
      requests.push({ url, authorization: init.headers.Authorization })
      return new Response(JSON.stringify(body), { status })
    }
    return { request, requests }
  }

  it('reads the newest page of the release list, with the token when it has one', async () => {
    const releases = [
      githubRelease({ tag: 'v1.2.3' }),
    ]
    const api = githubApi(releases)
    expect(await readReleases({ token: 'gh-token', request: api.request })).toEqual(releases)
    const anonymous = githubApi(releases)
    await readReleases({ token: ANONYMOUS, request: anonymous.request })
    expect([
      ...api.requests,
      ...anonymous.requests,
    ]).toEqual([
      { url: 'https://api.github.com/repos/leapmux/leapmux/releases?per_page=100', authorization: 'Bearer gh-token' },
      { url: 'https://api.github.com/repos/leapmux/leapmux/releases?per_page=100', authorization: undefined },
    ])
  })

  it('fails for a response that holds no list, a failed read, and no token', async () => {
    await expect(readReleases({ token: 'gh-token', request: githubApi({ message: 'Not Found' }).request })).rejects.toThrow('The release list is not an array.')
    await expect(readReleases({ token: 'gh-token', request: githubApi([], 503).request })).rejects.toThrow('Release list read failed: 503')
    const api = githubApi([])
    await expect(readReleases({ token: undefined, request: api.request })).rejects.toThrow('A GitHub token is required.')
    expect(api.requests).toEqual([])
  })
})

describe('defaultChannel', () => {
  it('prefers the stable channel, then the pre-release channel, then none', () => {
    expect(defaultChannel({ stable: {}, prerelease: {} })).toBe('stable')
    expect(defaultChannel({ prerelease: {} })).toBe('prerelease')
    expect(defaultChannel({})).toBeNull()
  })
})
