// Runs the installer of the site (site/static/install.sh) against a local
// server that plays the release index and the download host.
//
// The tests run on macOS and Linux only: the installer supports no other
// system, and it needs a POSIX shell.

import { execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { chmodSync, existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { scratchDirectories } from './test-support.mjs'

const INSTALLER = resolve(import.meta.dirname, '../site/static/install.sh')
const posix = process.platform === 'darwin' || process.platform === 'linux'

const scratch = scratchDirectories()
const servers = []
afterEach(() => {
  for (const server of servers.splice(0))
    server.stop(true)
  scratch.cleanup()
})

/** Build an archive in the shape of a release: one directory with `leapmux` and the `lmx` link. */
function buildArchive(directory, content = '#!/bin/sh\necho "leapmux fixture"\n') {
  const top = 'leapmux_0.0.1-dev_fixture'
  mkdirSync(join(directory, 'dist', top), { recursive: true })
  writeFileSync(join(directory, 'dist', top, 'leapmux'), content)
  chmodSync(join(directory, 'dist', top, 'leapmux'), 0o755)
  writeFileSync(join(directory, 'dist', top, 'LICENSE.md'), 'license\n')
  execFileSync('ln', [
    '-sf',
    'leapmux',
    join(directory, 'dist', top, 'lmx'),
  ])
  const archive = join(directory, 'leapmux.tar.gz')
  execFileSync('tar', [
    '-czf',
    archive,
    '-C',
    join(directory, 'dist'),
    top,
  ])
  return readFileSync(archive)
}

/**
 * Serve release indexes and one archive. `indexes` maps a channel to the roles
 * that it lists. `sha256` overrides the checksum of the index, and
 * `missingArchive` makes the download answer 404.
 */
function serve({ archive, indexes, sha256, missingArchive = false }) {
  const checksum = sha256 ?? createHash('sha256').update(archive).digest('hex')
  const requests = []
  const server = Bun.serve({
    port: 0,
    hostname: '127.0.0.1',
    fetch(request) {
      const url = new URL(request.url)
      requests.push(url.pathname)
      const channel = /^\/releases\/(\w+)\.txt$/.exec(url.pathname)?.[1]
      if (channel && indexes[channel]) {
        const lines = [
          `# channel: ${channel}`,
          ...indexes[channel].map(role => `${role} ${checksum} ${archive.length} http://127.0.0.1:${server.port}/download/leapmux.tar.gz`),
        ]
        return new Response(`${lines.join('\n')}\n`)
      }
      if (url.pathname === '/download/leapmux.tar.gz' && !missingArchive)
        return new Response(archive)
      return new Response('not found', { status: 404 })
    },
  })
  servers.push(server)
  return { url: `http://127.0.0.1:${server.port}/releases`, requests }
}

/** Put a `uname` on the PATH that reports the given system and processor. */
function fakeUname(directory, system, machine) {
  const bin = join(directory, 'bin')
  mkdirSync(bin, { recursive: true })
  writeFileSync(join(bin, 'uname'), `#!/bin/sh\ncase "$1" in\n  -s) echo "${system}" ;;\n  -m) echo "${machine}" ;;\n  *) echo "${system}" ;;\nesac\n`)
  chmodSync(join(bin, 'uname'), 0o755)
  return bin
}

/** Run the installer, and resolve with its exit status and its output. */
function runInstaller({ releasesUrl, installDir, pathPrefix, env = {} }) {
  return new Promise((resolveRun, reject) => {
    const child = spawn('sh', [INSTALLER], {
      env: {
        PATH: `${pathPrefix}:${process.env.PATH}`,
        HOME: process.env.HOME ?? '',
        TMPDIR: process.env.TMPDIR ?? '/tmp',
        LEAPMUX_RELEASES_URL: releasesUrl,
        LEAPMUX_INSTALL_DIR: installDir,
        ...env,
      },
    })
    let stdout = ''
    let stderr = ''
    child.stdout.on('data', chunk => stdout += chunk)
    child.stderr.on('data', chunk => stderr += chunk)
    child.on('error', reject)
    child.on('close', status => resolveRun({ status, stdout, stderr }))
  })
}

const ALL_ROLES = ['cli-macos-arm64-tar', 'cli-linux-amd64-tar', 'cli-linux-arm64-tar']

describe.skipIf(!posix)('install.sh', () => {
  it('installs leapmux and the lmx link for each supported machine, from the stable channel first', async () => {
    for (const [system, machine, role] of [
      ['Darwin', 'arm64', 'cli-macos-arm64-tar'],
      ['Linux', 'x86_64', 'cli-linux-amd64-tar'],
      ['Linux', 'amd64', 'cli-linux-amd64-tar'],
      ['Linux', 'aarch64', 'cli-linux-arm64-tar'],
      ['Linux', 'arm64', 'cli-linux-arm64-tar'],
    ]) {
      const directory = scratch.create('install-script')
      // Only the role of this machine is listed, so a wrong role installs nothing.
      const { url, requests } = serve({
        archive: buildArchive(directory),
        indexes: {
          stable: [role],
          prerelease: ALL_ROLES,
        },
      })
      const installDir = join(directory, 'home', 'bin')
      const result = await runInstaller({
        releasesUrl: url,
        installDir,
        pathPrefix: fakeUname(directory, system, machine),
      })
      expect(result.stderr, `${system} ${machine}`).toBe('')
      expect(result.status, `${system} ${machine}`).toBe(0)
      expect(readFileSync(join(installDir, 'leapmux'), 'utf8')).toContain('leapmux fixture')
      expect(lstatSync(join(installDir, 'leapmux')).mode & 0o777).toBe(0o755)
      expect(readlinkSync(join(installDir, 'lmx'))).toBe('leapmux')
      expect(execFileSync(join(installDir, 'lmx'), { encoding: 'utf8' })).toBe('leapmux fixture\n')
      expect(readdirSync(installDir).toSorted()).toEqual(['leapmux', 'lmx'])
      expect(requests).toEqual(['/releases/stable.txt', '/download/leapmux.tar.gz'])
      expect(result.stdout).toContain('Downloading LeapMux (stable)')
      expect(result.stdout).toContain(`Installed ${installDir}/leapmux and ${installDir}/lmx`)
      expect(result.stdout).toContain('leapmux up')
    }
  })

  it('falls back to the pre-release channel while the stable channel has no release', async () => {
    const directory = scratch.create('install-script')
    const { url, requests } = serve({
      archive: buildArchive(directory),
      indexes: { stable: [], prerelease: ALL_ROLES },
    })
    const installDir = join(directory, 'bin-out')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
    })
    expect(result.status).toBe(0)
    expect(requests).toEqual(['/releases/stable.txt', '/releases/prerelease.txt', '/download/leapmux.tar.gz'])
    expect(result.stdout).toContain('Downloading LeapMux (prerelease)')
  })

  it('reads only the channel that LEAPMUX_CHANNEL selects', async () => {
    const directory = scratch.create('install-script')
    const { url, requests } = serve({
      archive: buildArchive(directory),
      indexes: { stable: ALL_ROLES, prerelease: ALL_ROLES },
    })
    const installDir = join(directory, 'bin-out')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
      env: { LEAPMUX_CHANNEL: 'prerelease' },
    })
    expect(result.status).toBe(0)
    expect(requests).toEqual(['/releases/prerelease.txt', '/download/leapmux.tar.gz'])
  })

  it('replaces an installed binary', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory, '#!/bin/sh\necho "leapmux new"\n'),
      indexes: { stable: ALL_ROLES },
    })
    const installDir = join(directory, 'bin-out')
    mkdirSync(installDir, { recursive: true })
    writeFileSync(join(installDir, 'leapmux'), '#!/bin/sh\necho "leapmux old"\n')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
    })
    expect(result.status).toBe(0)
    expect(readFileSync(join(installDir, 'leapmux'), 'utf8')).toContain('leapmux new')
    expect(readdirSync(installDir).toSorted()).toEqual(['leapmux', 'lmx'])
  })

  it('installs nothing when the checksum of the download is wrong', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory),
      indexes: { stable: ALL_ROLES },
      sha256: 'a'.repeat(64),
    })
    const installDir = join(directory, 'bin-out')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
    })
    expect(result.status).toBe(1)
    expect(result.stderr).toContain('The checksum of the download is wrong.')
    expect(result.stderr).toContain('Nothing was installed.')
    expect(existsSync(installDir)).toBe(false)
  })

  it('fails with a clear message for a machine without a build', async () => {
    for (const [system, machine, message] of [
      ['Darwin', 'x86_64', 'needs a Mac with Apple Silicon'],
      ['Linux', 'riscv64', 'has no build for the processor type "riscv64"'],
      ['FreeBSD', 'amd64', 'installs LeapMux on macOS and Linux only'],
      ['MINGW64_NT-10.0', 'x86_64', 'installs LeapMux on macOS and Linux only'],
    ]) {
      const directory = scratch.create('install-script')
      const { url, requests } = serve({
        archive: buildArchive(directory),
        indexes: { stable: ALL_ROLES },
      })
      const installDir = join(directory, 'bin-out')
      const result = await runInstaller({
        releasesUrl: url,
        installDir,
        pathPrefix: fakeUname(directory, system, machine),
      })
      expect(result.status, `${system} ${machine}`).toBe(1)
      expect(result.stderr, `${system} ${machine}`).toContain(message)
      expect(requests).toEqual([])
      expect(existsSync(installDir)).toBe(false)
    }
  })

  it('fails when no channel holds a build, when the chosen channel is empty, and for an unknown channel', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory),
      indexes: { stable: [], prerelease: [] },
    })
    const installDir = join(directory, 'bin-out')
    const pathPrefix = fakeUname(directory, 'Linux', 'x86_64')
    const none = await runInstaller({ releasesUrl: url, installDir, pathPrefix })
    expect(none.status).toBe(1)
    expect(none.stderr).toContain('The release index holds no LeapMux build for this machine (cli-linux-amd64-tar)')
    const empty = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix,
      env: { LEAPMUX_CHANNEL: 'stable' },
    })
    expect(empty.status).toBe(1)
    expect(empty.stderr).toContain('The channel "stable" holds no LeapMux build for this machine')
    const unknown = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix,
      env: { LEAPMUX_CHANNEL: 'nightly' },
    })
    expect(unknown.status).toBe(1)
    expect(unknown.stderr).toContain('LEAPMUX_CHANNEL must be "stable" or "prerelease", not "nightly".')
    expect(existsSync(installDir)).toBe(false)
  })

  it('fails when the index or the download is unreachable', async () => {
    const directory = scratch.create('install-script')
    const installDir = join(directory, 'bin-out')
    const pathPrefix = fakeUname(directory, 'Linux', 'x86_64')
    const noIndex = serve({
      archive: buildArchive(directory),
      indexes: {},
    })
    const first = await runInstaller({ releasesUrl: noIndex.url, installDir, pathPrefix })
    expect(first.status).toBe(1)
    expect(first.stderr).toContain(`Cannot read the release index at ${noIndex.url}/stable.txt`)
    const noArchive = serve({
      archive: buildArchive(directory),
      indexes: { stable: ALL_ROLES },
      missingArchive: true,
    })
    const second = await runInstaller({ releasesUrl: noArchive.url, installDir, pathPrefix })
    expect(second.status).toBe(1)
    expect(second.stderr).toContain('Cannot download http://127.0.0.1:')
    expect(existsSync(installDir)).toBe(false)
  })

  it('refuses a plain HTTP download from an index that came over HTTPS', () => {
    // No HTTPS server runs in this test, so the rule is checked in the source:
    // the installer compares the scheme of the index with the scheme of the download.
    const source = readFileSync(INSTALLER, 'utf8')
    expect(source).toContain('The release index points at a download that does not use HTTPS')
    expect(source).toMatch(/case "\$releases_url" in\s+https:\/\/\*\)\s+case "\$url" in\s+https:\/\/\*\) ;;/)
  })

  it('tells the user to extend the PATH only when the install directory is not on it', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory),
      indexes: { stable: ALL_ROLES },
    })
    const installDir = join(directory, 'bin-out')
    const uname = fakeUname(directory, 'Linux', 'x86_64')
    const off = await runInstaller({ releasesUrl: url, installDir, pathPrefix: uname })
    expect(off.stdout).toContain(`${installDir} is not on your PATH.`)
    const on = await runInstaller({ releasesUrl: url, installDir, pathPrefix: `${uname}:${installDir}` })
    expect(on.status).toBe(0)
    expect(on.stdout).not.toContain('is not on your PATH')
  })

  it('ends with the call of main, so that a download that stops early runs nothing', () => {
    const source = readFileSync(INSTALLER, 'utf8')
    expect(source.trimEnd().endsWith('\nmain "$@"')).toBe(true)
    // Every command above the last line is inside a function or is a setting.
    const top = source.split('\n').filter(line => /^\S/.test(line) && !line.startsWith('#'))
    expect(top.filter(line => !/^(?:set -eu|[a-z_][a-z0-9_]*\(\) \{|\}|main "\$@")$/.test(line))).toEqual([])
  })
})
