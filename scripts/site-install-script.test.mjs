// Runs the installer of the site (site/static/install.sh) against a local
// server that plays the release index and the download host.
//
// These tests run on macOS and Linux only: the installer supports no other
// system, and it needs a POSIX shell. The tests of the command that the site
// shows run on every system.

import { execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { chmodSync, existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, symlinkSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { ASSET_ROLES } from './release-assets.mjs'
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

/**
 * Build an archive in the shape of a release: one directory with `leapmux` and the `lmx` link. With `companion`, the
 * content of `leapmux-computer-use`, the directory also holds that program, as the archives for Linux do.
 */
function buildArchive(directory, content = '#!/bin/sh\necho "leapmux fixture"\n', companion = '') {
  const top = 'leapmux_0.0.1-dev_fixture'
  mkdirSync(join(directory, 'dist', top), { recursive: true })
  const binary = join(directory, 'dist', top, 'leapmux')
  if (existsSync(join(directory, 'dist', top, 'LeapMux Service.app'))) {
    if (!existsSync(binary))
      symlinkSync('LeapMux Service.app/Contents/MacOS/leapmux', binary)
  }
  else {
    writeFileSync(binary, content)
    chmodSync(binary, 0o755)
  }
  if (companion)
    writeFileSync(join(directory, 'dist', top, 'leapmux-computer-use'), companion)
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
 * Serve release indexes and one archive. `indexes` maps a channel or a tag to the roles
 * that it lists, and an empty list stands for a channel with no release. The
 * server derives default.txt as the site does: the stable index while a stable
 * release exists, else the pre-release index, and `# channel: none` while
 * neither exists. With no index at all, default.txt answers 404 too.
 * `sha256` overrides the checksum of the index, and
 * `missingArchive` makes the download answer 404, and `downloadQuery` follows the path of the download in the index.
 */
function serve({ archive, indexes, sha256, missingArchive = false, downloadQuery = '' }) {
  const checksum = sha256 ?? createHash('sha256').update(archive).digest('hex')
  const requests = []
  const server = Bun.serve({
    port: 0,
    hostname: '127.0.0.1',
    fetch(request) {
      const url = new URL(request.url)
      requests.push(url.pathname)
      const requested = /^\/releases\/([\w.-]+)\.txt$/.exec(url.pathname)?.[1]
      const channel = requested === 'default'
        ? ['stable', 'prerelease'].find(candidate => indexes[candidate]?.length > 0)
        : requested
      if (requested === 'default' && !channel && Object.keys(indexes).length > 0)
        return new Response('# channel: none\n# status: none\n')
      if (channel && indexes[channel]) {
        const lines = [
          `# channel: ${channel}`,
          ...indexes[channel].map(role => `${role} ${checksum} ${archive.length} http://127.0.0.1:${server.port}/download/leapmux.tar.gz${downloadQuery}`),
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

/**
 * Put a `uname` on the PATH that reports the given system and processor, and a `sysctl` that states whether the
 * processor is Apple Silicon, as `sysctl -n hw.optional.arm64` does on macOS. An Intel Mac knows no such name, so
 * its `sysctl` fails. A shell that Rosetta translates reports `x86_64` on Apple Silicon.
 */
function fakeUname(directory, system, machine, { appleSilicon = machine === 'arm64' } = {}) {
  const bin = join(directory, 'bin')
  mkdirSync(bin, { recursive: true })
  writeFileSync(join(bin, 'codesign'), '#!/bin/sh\n[ "$1" = --verify ] || exit 1\nfor target do :; done\n[ "$(basename "$target")" != "$BAD_SIGNATURE" ]\n', { mode: 0o755 })
  writeFileSync(join(bin, 'uname'), `#!/bin/sh\ncase "$1" in\n  -s) echo "${system}" ;;\n  -m) echo "${machine}" ;;\n  *) echo "${system}" ;;\nesac\n`)
  chmodSync(join(bin, 'uname'), 0o755)
  writeFileSync(join(bin, 'sysctl'), appleSilicon
    ? '#!/bin/sh\n[ "$1 $2" = "-n hw.optional.arm64" ] || exit 1\necho 1\n'
    : '#!/bin/sh\nexit 1\n')
  chmodSync(join(bin, 'sysctl'), 0o755)
  return bin
}

/** Run the installer, and resolve with its exit status and its output. */
function runInstaller({ releasesUrl, installDir, pathPrefix, env = {}, cwd }) {
  return new Promise((resolveRun, reject) => {
    const child = spawn('sh', [INSTALLER], {
      cwd,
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

/**
 * Each role of a release that the installer can install: the archive of the binary for macOS and Linux. The index
 * that the installer reads spells the roles of release-assets.mjs, so a renamed role fails the first test below.
 */
const ALL_ROLES = ASSET_ROLES.map(({ role }) => role).filter(role => /^cli-(?:macos|linux)-.+-tar$/.test(role))

describe('the install command of the site', () => {
  const site = resolve(import.meta.dirname, '../site')
  const config = Bun.YAML.parse(readFileSync(join(site, 'hugo.yaml'), 'utf8'))

  it('takes its address from the published site', () => {
    // `hugo server` replaces baseURL with the address of the local server, and absURL follows it. The
    // preview would then show a command that differs from the published one.
    expect(config.params.publicURL).toBe(config.baseURL)
    const partial = readFileSync(join(site, 'layouts/_partials/install-command.html'), 'utf8')
    expect(partial).toContain('"curl -fsSL %sinstall.sh | sh" site.Params.publicURL')
  })

  it('has the same address wherever a text spells it out', () => {
    const texts = [
      resolve(site, '../README.md'),
      ...['content', 'static'].flatMap(directory => readdirSync(join(site, directory), { recursive: true })
        .filter(name => name.endsWith('.md'))
        .map(name => join(site, directory, name))),
    ]
    const addresses = texts.flatMap(path =>
      Array.from(readFileSync(path, 'utf8').matchAll(/https?:[^\s"'`)]+\/install\.sh\b/g), match => match[0]))
    expect(addresses.length).toBeGreaterThan(3)
    expect(new Set(addresses)).toEqual(new Set([`${config.params.publicURL}install.sh`]))
  })
})

describe.skipIf(!posix)('install.sh', () => {
  it('installs leapmux and the lmx link for each supported machine, from the default index of the site', async () => {
    const machines = [
      ['Darwin', 'arm64', 'cli-macos-arm64-tar'],
      ['Linux', 'x86_64', 'cli-linux-amd64-tar'],
      ['Linux', 'amd64', 'cli-linux-amd64-tar'],
      ['Linux', 'aarch64', 'cli-linux-arm64-tar'],
      ['Linux', 'arm64', 'cli-linux-arm64-tar'],
    ]
    // The installer must reach every archive of a release, and only those.
    expect(new Set(machines.map(([, , role]) => role))).toEqual(new Set(ALL_ROLES))
    for (const [system, machine, role] of machines) {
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
      expect(requests).toEqual(['/releases/default.txt', '/download/leapmux.tar.gz'])
      expect(result.stdout).toContain('Downloading LeapMux (stable)')
      expect(result.stdout).toContain(`Installed ${installDir}/leapmux and ${installDir}/lmx`)
      expect(result.stdout).toContain('leapmux up')
      expect(result.stdout).not.toContain('leapmux-computer-use')
    }
  })

  it('installs the pre-release that the default index states while no stable release exists', async () => {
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
    expect(requests).toEqual(['/releases/default.txt', '/download/leapmux.tar.gz'])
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

  it.each([
    ['1.2.3', 'v1.2.3'],
    ['v1.2.3', 'v1.2.3'],
    ['prerelease-20261222-083440', 'prerelease-20261222-083440'],
  ])('installs the release that LEAPMUX_VERSION=%s selects', async (version, tag) => {
    const directory = scratch.create('install-script')
    const { url, requests } = serve({
      archive: buildArchive(directory),
      indexes: { stable: ALL_ROLES, prerelease: ALL_ROLES, [tag]: ALL_ROLES },
    })
    const installDir = join(directory, 'bin-out')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
      env: { LEAPMUX_VERSION: version },
    })
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    expect(requests).toEqual([`/releases/${tag}.txt`, '/download/leapmux.tar.gz'])
    expect(result.stdout).toContain(`Downloading LeapMux (${tag})`)
    expect(existsSync(join(installDir, 'leapmux'))).toBe(true)
  })

  it('refuses a version that no release can have, before any request', async () => {
    const directory = scratch.create('install-script')
    const { url, requests } = serve({
      archive: buildArchive(directory),
      indexes: { stable: ALL_ROLES },
    })
    const pathPrefix = fakeUname(directory, 'Linux', 'x86_64')
    const installDir = join(directory, 'bin-out')
    for (const version of [
      'latest',
      '1.2',
      '1.2.3-beta',
      '../stable',
      'prerelease-1',
      '1.2.3\nv9.9.9 x',
    ]) {
      const result = await runInstaller({
        releasesUrl: url,
        installDir,
        pathPrefix,
        env: { LEAPMUX_VERSION: version },
      })
      expect(result.status, version).toBe(1)
      expect(result.stderr, version).toContain('LEAPMUX_VERSION must be a version')
    }
    const both = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix,
      env: { LEAPMUX_VERSION: '1.2.3', LEAPMUX_CHANNEL: 'stable' },
    })
    expect(both.status).toBe(1)
    expect(both.stderr).toContain('Set LEAPMUX_VERSION or LEAPMUX_CHANNEL, not both.')
    expect(requests).toEqual([])
    expect(existsSync(installDir)).toBe(false)
  })

  it('says where the releases are when the version does not exist or has no build for this machine', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory),
      indexes: {
        'stable': ALL_ROLES,
        'v1.0.0': ['cli-macos-arm64-tar'],
      },
    })
    const pathPrefix = fakeUname(directory, 'Linux', 'x86_64')
    const installDir = join(directory, 'bin-out')
    const absent = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix,
      env: { LEAPMUX_VERSION: '9.9.9' },
    })
    expect(absent.status).toBe(1)
    expect(absent.stderr).toContain('Cannot read the index of the release "v9.9.9"')
    expect(absent.stderr).toContain('https://github.com/leapmux/leapmux/releases')
    const other = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix,
      env: { LEAPMUX_VERSION: '1.0.0' },
    })
    expect(other.status).toBe(1)
    expect(other.stderr).toContain('The release "v1.0.0" holds no LeapMux build for this machine')
    expect(existsSync(installDir)).toBe(false)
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

  it('installs the companion of the archive beside leapmux, in place of an old one', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory, '#!/bin/sh\necho "leapmux new"\n', '#!/bin/sh\necho "companion new"\n'),
      indexes: { stable: ALL_ROLES },
    })
    const installDir = join(directory, 'bin-out')
    mkdirSync(installDir, { recursive: true })
    writeFileSync(join(installDir, 'leapmux-computer-use'), '#!/bin/sh\necho "companion old"\n')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
    })
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    expect(readdirSync(installDir).toSorted()).toEqual(['leapmux', 'leapmux-computer-use', 'lmx'])
    expect(execFileSync(join(installDir, 'leapmux'), { encoding: 'utf8' })).toBe('leapmux new\n')
    // The archive holds it without the executable bit here, so the installer itself must set the bit.
    expect(execFileSync(join(installDir, 'leapmux-computer-use'), { encoding: 'utf8' })).toBe('companion new\n')
    expect(result.stdout).toContain(`Installed ${installDir}/leapmux-computer-use for Computer tabs\n`)
  })

  function macInstallFixture() {
    const directory = scratch.create('install-script')
    const app = 'LeapMux Service.app'
    const service = join(directory, 'dist', 'leapmux_0.0.1-dev_fixture', app, 'Contents')
    mkdirSync(join(service, 'MacOS'), { recursive: true })
    writeFileSync(join(service, 'Info.plist'), 'service')
    writeFileSync(join(service, 'MacOS', 'leapmux'), 'cli', { mode: 0o755 })
    const contents = join(service, 'Helpers', 'LeapMux Computer Use.app', 'Contents')
    mkdirSync(join(contents, 'MacOS'), { recursive: true })
    mkdirSync(join(contents, '_CodeSignature'))
    const program = join(contents, 'MacOS', 'leapmux-computer-use')
    writeFileSync(program, 'helper', { mode: 0o755 })
    const installDir = join(directory, 'with spaces')
    mkdirSync(installDir)
    writeFileSync(join(installDir, 'leapmux'), 'plain')
    const pathPrefix = fakeUname(directory, 'Darwin', 'arm64')
    const install = async (env = {}) => {
      const { url } = serve({ archive: buildArchive(directory), indexes: { stable: ALL_ROLES } })
      return runInstaller({ releasesUrl: url, installDir, pathPrefix, env })
    }
    return { app, contents, installDir, install, pathPrefix, service }
  }

  it.each(['interrupt', 'missing plist', 'bad helper', 'bad service', 'failed copy'])('keeps the old Mac app after %s', async (failure) => {
    const { contents, installDir, install, pathPrefix, service } = macInstallFixture()
    writeFileSync(join(contents, 'Info.plist'), 'complete')
    const exe = join(service, 'MacOS', 'leapmux')
    writeFileSync(exe, '#!/bin/sh\necho old\n')
    expect((await install()).status).toBe(0)
    writeFileSync(exe, '#!/bin/sh\necho new\n')
    const env = {}
    if (failure === 'interrupt') {
      writeFileSync(join(pathPrefix, 'mv'), '#!/bin/sh\n/bin/mv "$@" || exit 1\ncase "$2" in */old) kill -TERM "$PPID";; esac\n', { mode: 0o755 })
    }
    else if (failure === 'missing plist') {
      execFileSync('mv', [join(contents, 'Info.plist'), join(contents, 'absent')])
    }
    else if (failure === 'failed copy') {
      writeFileSync(join(pathPrefix, 'cp'), '#!/bin/sh\nexit 1\n', { mode: 0o755 })
    }
    else {
      env.BAD_SIGNATURE = failure === 'bad helper' ? 'LeapMux Computer Use.app' : 'LeapMux Service.app'
    }
    const result = await install(env)
    expect(result.status).not.toBe(0)
    if (failure === 'bad helper')
      expect(result.stderr).toContain('Cannot verify LeapMux Computer Use.')
    if (failure === 'bad service')
      expect(result.stderr).toContain('Cannot verify LeapMux Service.')
    for (const name of ['leapmux', 'lmx'])
      expect(execFileSync(join(installDir, name), { encoding: 'utf8' })).toBe('old\n')
    expect(readdirSync(installDir).toSorted()).toEqual(['LeapMux Service.app', 'leapmux', 'lmx'])
  })

  it('keeps the signed Mac app intact on install and replacement', async () => {
    const { app, contents, installDir, install } = macInstallFixture()
    for (const version of ['first', 'second']) {
      writeFileSync(join(contents, 'Info.plist'), version)
      writeFileSync(join(contents, '_CodeSignature', 'CodeResources'), version)
      const result = await install()
      expect(result.stderr).toBe('')
      expect(result.status).toBe(0)
      expect(readdirSync(installDir).toSorted()).toEqual([app, 'leapmux', 'lmx'])
      expect(readlinkSync(join(installDir, 'leapmux'))).toBe('LeapMux Service.app/Contents/MacOS/leapmux')
      expect(readFileSync(join(installDir, 'lmx'), 'utf8')).toBe('cli')
      const installed = join(installDir, app, 'Contents', 'Helpers', 'LeapMux Computer Use.app', 'Contents')
      expect(readFileSync(join(installed, '_CodeSignature', 'CodeResources'), 'utf8')).toBe(version)
      expect(readFileSync(join(installed, 'Info.plist'), 'utf8')).toBe(version)
      expect(lstatSync(join(installed, 'MacOS', 'leapmux-computer-use')).mode & 0o111).toBe(0o111)
    }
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

  it('installs the Apple Silicon build from a shell that Rosetta translates', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory),
      indexes: {
        stable: ['cli-macos-arm64-tar'],
      },
    })
    const installDir = join(directory, 'home', 'bin')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Darwin', 'x86_64', { appleSilicon: true }),
    })
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    expect(readFileSync(join(installDir, 'leapmux'), 'utf8')).toContain('leapmux fixture')
  })

  it('keeps a glob character of an index line as it is, whatever the files of the working directory', async () => {
    const directory = scratch.create('install-script')
    const { url } = serve({
      archive: buildArchive(directory),
      indexes: {
        stable: ['cli-linux-amd64-tar'],
      },
      downloadQuery: '?x=1',
    })
    // A path that the URL of the index matches as a shell pattern: `?` matches the `Z`.
    const port = new URL(url).port
    const workingDir = join(directory, 'cwd')
    mkdirSync(join(workingDir, 'http:', `127.0.0.1:${port}`, 'download'), { recursive: true })
    writeFileSync(join(workingDir, 'http:', `127.0.0.1:${port}`, 'download', 'leapmux.tar.gzZx=1'), '')
    const installDir = join(directory, 'home', 'bin')
    const result = await runInstaller({
      releasesUrl: url,
      installDir,
      pathPrefix: fakeUname(directory, 'Linux', 'x86_64'),
      cwd: workingDir,
    })
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    expect(result.stdout).toContain(`/download/leapmux.tar.gz?x=1`)
  })

  it('keeps an HTTPS download on HTTPS through every redirect of curl', async () => {
    const directory = scratch.create('install-script')
    const bin = fakeUname(directory, 'Linux', 'x86_64')
    // A curl that records its arguments and then fails, as an unreachable host does.
    const argsFile = join(directory, 'curl-args')
    writeFileSync(join(bin, 'curl'), `#!/bin/sh\nprintf '%s\\n' "$@" > '${argsFile}'\nexit 7\n`)
    chmodSync(join(bin, 'curl'), 0o755)
    const result = await runInstaller({
      releasesUrl: 'https://releases.invalid/releases',
      installDir: join(directory, 'bin-out'),
      pathPrefix: bin,
    })
    expect(result.status).toBe(1)
    expect(result.stderr).toContain('Cannot read the release index at https://releases.invalid/releases/default.txt')
    const args = readFileSync(argsFile, 'utf8').split('\n')
    expect(args.slice(args.indexOf('--proto'), args.indexOf('--proto') + 4)).toEqual([
      '--proto',
      '=https',
      '--proto-redir',
      '=https',
    ])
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
    expect(first.stderr).toContain(`Cannot read the release index at ${noIndex.url}/default.txt`)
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
    // The shell that ran the installer cannot find `leapmux` yet, so the start command states its path.
    expect(off.stdout).toContain(`Start LeapMux with:  ${installDir}/leapmux up`)
    const on = await runInstaller({ releasesUrl: url, installDir, pathPrefix: `${uname}:${installDir}` })
    expect(on.status).toBe(0)
    expect(on.stdout).not.toContain('is not on your PATH')
    expect(on.stdout).toContain('Start LeapMux with:  leapmux up')
  })

  it('ends with the call of main, so that a download that stops early runs nothing', () => {
    const source = readFileSync(INSTALLER, 'utf8')
    expect(source.trimEnd().endsWith('\nmain "$@"')).toBe(true)
    // Every command above the last line is inside a function or is a setting.
    const top = source.split('\n').filter(line => /^\S/.test(line) && !line.startsWith('#'))
    expect(top.filter(line => !/^(?:set -eu|[a-z_][a-z0-9_]*\(\) \{|\}|main "\$@")$/.test(line))).toEqual([])
  })
})
