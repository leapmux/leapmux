import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { buildManifest, MANIFEST_SCHEMA_VERSION, parseCliArgs, readManifest, unavailableManifest, writeManifest } from './site-release-manifest.mjs'
import { scratchDirectories } from './test-support.mjs'
import { githubRelease } from './test-support/release-fixture.mjs'

const PRERELEASE = githubRelease({ tag: 'prerelease-20261129-005600', version: '0.0.1-dev' })
const STABLE = githubRelease({ tag: 'v1.2.3', version: '1.2.3', publishedAt: '2026-12-01T00:00:00Z' })
const quiet = {
  warn() {},
}

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

describe('buildManifest', () => {
  it('offers the pre-release by default while no stable release exists', () => {
    const manifest = buildManifest([PRERELEASE])
    expect(manifest).toMatchObject({
      schema_version: MANIFEST_SCHEMA_VERSION,
      available: true,
      repository: 'leapmux/leapmux',
      default_channel: 'prerelease',
    })
    expect(Object.keys(manifest.channels)).toEqual(['prerelease'])
    expect(manifest.channels.prerelease.homebrew).toEqual({ tap: 'leapmux/tap', desktop_cask: 'leapmux-desktop@prerelease', cli_cask: 'leapmux@prerelease' })
    expect(manifest.channels.prerelease.assets['cli-linux-amd64-tar'].url)
      .toBe('https://github.com/leapmux/leapmux/releases/download/prerelease-20261129-005600/leapmux_0.0.1-dev_linux_amd64.tar.gz')
  })

  it('offers the stable release by default once one exists, and keeps both channels', () => {
    const manifest = buildManifest([PRERELEASE, STABLE])
    expect(manifest.default_channel).toBe('stable')
    expect(Object.keys(manifest.channels).toSorted()).toEqual(['prerelease', 'stable'])
    expect(manifest.channels.stable.homebrew).toEqual({ tap: 'leapmux/tap', desktop_cask: 'leapmux-desktop', cli_cask: 'leapmux' })
    expect(manifest.channels.stable.version).toBe('1.2.3')
  })

  it('fails without a release of any channel', () => {
    expect(() => buildManifest([])).toThrow('has no release in any channel')
    expect(() => buildManifest([
      githubRelease({ tag: 'v9.9.9', version: '9.9.9', draft: true }),
    ])).toThrow('has no release in any channel')
  })
})

describe('buildManifest determinism', () => {
  it('gives the same bytes for the same releases, so that the site task stays up to date', () => {
    expect(JSON.stringify(buildManifest([PRERELEASE, STABLE]))).toBe(JSON.stringify(buildManifest([STABLE, PRERELEASE])))
    expect(Object.keys(buildManifest([PRERELEASE]))).toEqual([
      'schema_version',
      'available',
      'repository',
      'default_channel',
      'channels',
      'releases',
    ])
  })

  it('lists every release of a channel, newest first, so that the installer can install an old one', () => {
    const older = githubRelease({ tag: 'prerelease-20261128-120000', version: '0.0.1-dev', publishedAt: '2026-11-28T12:00:00Z' })
    const draft = githubRelease({ tag: 'v9.9.9', version: '9.9.9', draft: true })
    const manifest = buildManifest([older, draft, STABLE, PRERELEASE])
    expect(manifest.releases.map(release => release.tag)).toEqual(['v1.2.3', 'prerelease-20261129-005600', 'prerelease-20261128-120000'])
    expect(manifest.releases[2].assets['cli-linux-amd64-tar'].url).toContain('/prerelease-20261128-120000/')
  })

  it('leaves out an old release that lacks a file, and still offers the others', () => {
    const broken = githubRelease({ tag: 'prerelease-20261128-120000', version: '0.0.1-dev', publishedAt: '2026-11-28T12:00:00Z' })
    broken.assets.pop()
    expect(buildManifest([broken, PRERELEASE]).releases.map(release => release.tag)).toEqual(['prerelease-20261129-005600'])
  })
})

describe('unavailableManifest', () => {
  it('states that no release is known', () => {
    expect(unavailableManifest()).toEqual({
      schema_version: MANIFEST_SCHEMA_VERSION,
      available: false,
      repository: 'leapmux/leapmux',
    })
  })
})

describe('readManifest', () => {
  it('reads the release list with the token when one is given', async () => {
    const manifest = await readManifest({
      token: 'fixture',
      request: async (url, options) => {
        expect(url).toBe('https://api.github.com/repos/leapmux/leapmux/releases?per_page=100')
        expect(options.headers.Authorization).toBe('Bearer fixture')
        return Response.json([PRERELEASE])
      },
    })
    expect(manifest.default_channel).toBe('prerelease')
  })

  it('reads anonymously without a token', async () => {
    for (const token of [undefined, '']) {
      await readManifest({
        token,
        request: async (url, options) => {
          expect(options.headers.Authorization).toBeUndefined()
          return Response.json([PRERELEASE])
        },
      })
    }
  })

  it('fails for an HTTP error and for a body that is no list', async () => {
    await expect(readManifest({
      request: async () => new Response('', { status: 403 }),
    })).rejects.toThrow('Release list read failed: 403')
    await expect(readManifest({
      request: async () => Response.json({ message: 'rate limited' }),
    })).rejects.toThrow('The release list is not an array.')
  })
})

describe('parseCliArgs', () => {
  it('defaults to the site data file and to a build that tolerates a failed read', () => {
    const options = parseCliArgs([])
    expect(options.require).toBe(false)
    expect(options.outputPath.endsWith(join('site', 'data', 'release.json'))).toBe(true)
  })

  it('reads --require and --output, and rejects an unknown or incomplete argument', () => {
    expect(parseCliArgs(['--require', '--output', '/tmp/x.json'])).toEqual({ require: true, outputPath: '/tmp/x.json' })
    expect(parseCliArgs(['--output=/tmp/x.json'])).toEqual({ require: false, outputPath: '/tmp/x.json' })
    expect(() => parseCliArgs(['--verbose'])).toThrow('Unknown option \'--verbose\'')
    expect(() => parseCliArgs(['--output'])).toThrow('Option \'--output <value>\' argument missing')
    expect(() => parseCliArgs(['--output='])).toThrow('--output needs a path')
    expect(() => parseCliArgs(['extra'])).toThrow('Unexpected argument \'extra\'')
  })

  it('refuses a flag in the place of the path of --output, and does not drop that flag', () => {
    expect(() => parseCliArgs(['--output', '--require'])).toThrow(/Option '--output(?: <value>)?' argument is ambiguous/)
  })
})

describe('writeManifest', () => {
  it('writes the manifest as JSON with a final newline, and creates the directory', async () => {
    const outputPath = join(scratch.create('release-manifest'), 'nested', 'release.json')
    const manifest = await writeManifest({
      require: true,
      outputPath,
      request: async () => Response.json([PRERELEASE]),
    })
    const text = readFileSync(outputPath, 'utf8')
    expect(text.endsWith('}\n')).toBe(true)
    expect(JSON.parse(text)).toEqual(manifest)
    expect(manifest.available).toBe(true)
  })

  it('writes the manifest of a build without release data when the read fails and nothing requires it', async () => {
    const outputPath = join(scratch.create('release-manifest'), 'release.json')
    const warnings = []
    const manifest = await writeManifest({
      require: false,
      outputPath,
      log: {
        warn: message => warnings.push(message),
      },
      request: async () => {
        throw new Error('getaddrinfo ENOTFOUND api.github.com')
      },
    })
    expect(manifest).toEqual(unavailableManifest())
    expect(JSON.parse(readFileSync(outputPath, 'utf8'))).toEqual(manifest)
    expect(warnings).toHaveLength(1)
    expect(warnings[0]).toContain('No release data: getaddrinfo ENOTFOUND api.github.com')
  })

  it('writes the same bytes for every failed read, so a build without release data changes no source of the site', async () => {
    const directory = scratch.create('release-manifest')
    const texts = []
    for (const failure of ['getaddrinfo ENOTFOUND api.github.com', 'Release list read failed: 403 rate limit exceeded']) {
      const outputPath = join(directory, `${texts.length}.json`)
      await writeManifest({
        require: false,
        outputPath,
        log: {
          warn: () => {},
        },
        request: async () => {
          throw new Error(failure)
        },
      })
      texts.push(readFileSync(outputPath, 'utf8'))
    }
    expect(texts[1]).toBe(texts[0])
  })

  it('fails and writes no file when the read fails and the build requires release data', async () => {
    const outputPath = join(scratch.create('release-manifest'), 'release.json')
    await expect(writeManifest({
      require: true,
      outputPath,
      log: quiet,
      request: async () => new Response('', { status: 500 }),
    }))
      .rejects
      .toThrow('Release list read failed: 500')
    expect(existsSync(outputPath)).toBe(false)
    // An incomplete newest release is the same kind of failure.
    const broken = {
      ...PRERELEASE,
      assets: PRERELEASE.assets.slice(1),
    }
    await expect(writeManifest({
      require: true,
      outputPath,
      log: quiet,
      request: async () => Response.json([broken]),
    })).rejects.toThrow('lacks the assets')
    expect(existsSync(outputPath)).toBe(false)
  })
})

describe('the build steps that write the manifest', () => {
  const ROOT = resolve(import.meta.dirname, '..')
  const readYaml = path => Bun.YAML.parse(readFileSync(join(ROOT, path), 'utf8'))

  it('writes the manifest before each build of the site task, and counts it among the sources', () => {
    const tasks = readYaml('Taskfile.yaml').tasks
    expect(tasks['generate-site-release-manifest'].cmds).toEqual([
      'bun scripts/site-release-manifest.mjs{{if eq .SITE_REQUIRE_RELEASE_MANIFEST "true"}} --require{{end}}',
    ])
    // The task has no sources, so it runs each time: the releases are no file.
    expect(tasks['generate-site-release-manifest'].sources).toBeUndefined()
    expect(tasks.site.deps).toContain('generate-site-release-manifest')
    expect(tasks.site.sources).toContain('site/data/**/*')
    expect(parseCliArgs([]).outputPath).toBe(join(ROOT, 'site/data/release.json'))
  })

  it('passes --require at runtime only when SITE_REQUIRE_RELEASE_MANIFEST is true', () => {
    const dir = scratch.create('site-release-manifest-task')
    const tasks = readYaml('Taskfile.yaml').tasks
    writeFileSync(join(dir, 'Taskfile.yaml'), Bun.YAML.stringify({
      version: '3',
      tasks: { 'generate-site-release-manifest': tasks['generate-site-release-manifest'] },
    }))
    mkdirSync(join(dir, 'scripts'), { recursive: true })
    writeFileSync(
      join(dir, 'scripts/site-release-manifest.mjs'),
      `import { writeFileSync } from 'node:fs'; writeFileSync('argv.json', JSON.stringify(process.argv.slice(2)))`,
    )
    const baseEnv = { ...process.env }
    delete baseEnv.SITE_REQUIRE_RELEASE_MANIFEST

    const optionalRun = spawnSync('task', ['generate-site-release-manifest'], { cwd: dir, env: baseEnv, encoding: 'utf8' })
    expect(optionalRun.status, optionalRun.stdout + optionalRun.stderr).toBe(0)
    expect(JSON.parse(readFileSync(join(dir, 'argv.json'), 'utf8'))).toEqual([])

    const requiredRun = spawnSync('task', ['generate-site-release-manifest'], {
      cwd: dir,
      env: { ...baseEnv, SITE_REQUIRE_RELEASE_MANIFEST: 'true' },
      encoding: 'utf8',
    })
    expect(requiredRun.status, requiredRun.stdout + requiredRun.stderr).toBe(0)
    expect(JSON.parse(readFileSync(join(dir, 'argv.json'), 'utf8'))).toEqual(['--require'])
  })

  it('requires the manifest in the workflow that publishes the site, before Hugo runs', () => {
    const workflow = readYaml('.github/workflows/publish-site.yaml')
    const steps = workflow.jobs.publish.steps
    const build = steps.find(step => step.name === 'Build and validate the documentation site')
    expect(build).toBeDefined()
    expect(build.run).toBe('task site')
    expect(build.env).toMatchObject({
      GITHUB_TOKEN: `\${{ github.token }}`,
      SITE_REQUIRE_RELEASE_MANIFEST: 'true',
    })
  })

  it('publishes the site when a script that the manifest depends on changes', () => {
    const { paths } = readYaml('.github/workflows/publish-site.yaml').on.push
    for (const script of [
      'site-release-manifest',
      'release-assets',
      'homebrew-tap',
      'github-json',
    ])
      expect(paths, script).toContain(`scripts/${script}.mjs`)
  })

  it('keeps the deploy group on the job, so that a caller is not held by it', () => {
    const workflow = readYaml('.github/workflows/publish-site.yaml')
    expect(workflow.on.workflow_call.inputs).toEqual({
      timeout_minutes: expect.objectContaining({ type: 'number', required: false }),
    })
    expect(workflow.concurrency).toBeUndefined()
    // `queue: max` keeps every waiting run: without it, a third run cancels the one that waits.
    expect(workflow.jobs.publish.concurrency).toEqual({ 'group': 'publish-site', 'cancel-in-progress': false, 'queue': 'max' })
  })

  it('builds the newest main branch, whichever run calls it', () => {
    // A caller that started before other merges would otherwise deploy its own older commit.
    const checkout = readYaml('.github/workflows/publish-site.yaml').jobs.publish.steps.find(step => String(step.uses).startsWith('actions/checkout@'))
    expect(checkout.with.ref).toBe('refs/heads/main')
  })

  it.each([
    ['ci.yaml', 'prerelease', 'github.event_name == \'push\' && github.ref == \'refs/heads/main\''],
    ['release.yaml', 'publish-release', 'github.ref == \'refs/heads/main\''],
  ])('publishes the site from %s after %s and the Homebrew tap update succeed', (file, publisher, condition) => {
    const jobs = readYaml(`.github/workflows/${file}`).jobs
    expect(jobs['publish-site']).toEqual({
      needs: [publisher, 'homebrew-tap'],
      if: condition,
      uses: './.github/workflows/publish-site.yaml',
      ...(file === 'ci.yaml' ? { with: { timeout_minutes: 30 } } : {}),
      permissions: { contents: 'read' },
      // A secret of an environment does not reach a called workflow without this.
      secrets: 'inherit',
    })
  })
})
