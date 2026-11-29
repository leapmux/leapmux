import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import {
  formulaClassName,
  HOMEBREW_TAP,
  HOMEBREW_TAP_REPOSITORY,
  homebrewNames,
  parseCliArgs,
  renderCask,
  renderFormula,
  renderReadme,
  renderTapFiles,
  tapCommitMessage,
} from './homebrew-tap.mjs'
import { describeRelease } from './release-assets.mjs'
import { scratchDirectories } from './test-support.mjs'
import { fixtureDigest, githubRelease } from './test-support/release-fixture.mjs'

const SCRIPT = resolve(import.meta.dirname, 'homebrew-tap.mjs')
const PRERELEASE = githubRelease({ tag: 'prerelease-20261129-005600', version: '0.0.1-dev' })
const STABLE = githubRelease({ tag: 'v1.2.3', version: '1.2.3' })
const sha = name => fixtureDigest(name).slice('sha256:'.length)

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

describe('homebrewNames', () => {
  it('gives the stable channel the plain names and the pre-release channel a suffix', () => {
    expect(homebrewNames('stable')).toEqual({ tap: 'leapmux/tap', cask: 'leapmux-desktop', formula: 'leapmux' })
    expect(homebrewNames('prerelease')).toEqual({ tap: 'leapmux/tap', cask: 'leapmux-desktop-prerelease', formula: 'leapmux-prerelease' })
  })

  it('names a tap that Homebrew resolves to the repository', () => {
    // `brew tap <owner>/<name>` clones github.com/<owner>/homebrew-<name>.
    const [owner, name] = HOMEBREW_TAP.split('/')
    expect(HOMEBREW_TAP_REPOSITORY).toBe(`${owner}/homebrew-${name}`)
  })

  it('rejects an unknown channel', () => {
    for (const channel of ['', 'beta', 'Stable', undefined, null])
      expect(() => homebrewNames(channel), String(channel)).toThrow('Unknown channel')
  })
})

describe('formulaClassName', () => {
  it('builds the class that Homebrew derives from a formula name', () => {
    expect(formulaClassName('leapmux')).toBe('Leapmux')
    expect(formulaClassName('leapmux-prerelease')).toBe('LeapmuxPrerelease')
    expect(formulaClassName('a-b2-c')).toBe('AB2C')
  })

  it('rejects a name that gives no valid Ruby class', () => {
    // Homebrew maps `@` only before a digit, so `leapmux@prerelease` cannot be a formula.
    for (const name of [
      'leapmux@prerelease',
      'Leapmux',
      '1leapmux',
      'leapmux-',
      '-leapmux',
      'leap mux',
      '',
    ])
      expect(() => formulaClassName(name), name).toThrow('cannot become a Ruby class')
  })
})

describe('renderCask', () => {
  it('renders the pre-release cask with the build timestamp in the version', () => {
    const dmg = 'LeapMuxDesktop_0.0.1-dev_arm64.dmg'
    expect(renderCask(describeRelease(PRERELEASE))).toBe([
      '# The release workflow of leapmux/leapmux generates this file with',
      '# scripts/homebrew-tap.mjs. Do not edit it: the next release overwrites it.',
      'cask "leapmux-desktop-prerelease" do',
      '  version "0.0.1-dev,20261129-005600"',
      `  sha256 "${sha(dmg)}"`,
      '',
      `  url "https://github.com/leapmux/leapmux/releases/download/prerelease-20261129-005600/${dmg}",`,
      '      verified: "github.com/leapmux/leapmux/"',
      '  name "LeapMux Desktop"',
      '  desc "Run a fleet of coding agents on machines you own"',
      '  homepage "https://leapmux.dev/"',
      '',
      '  livecheck do',
      '    skip "The release workflow of leapmux/leapmux updates this cask."',
      '  end',
      '',
      '  conflicts_with cask: "leapmux-desktop"',
      '  depends_on arch: :arm64',
      '',
      '  app "LeapMux Desktop.app"',
      'end',
      '',
    ].join('\n'))
  })

  it('renders the stable cask with the plain version and the opposite conflict', () => {
    const cask = renderCask(describeRelease(STABLE))
    expect(cask).toContain('cask "leapmux-desktop" do\n  version "1.2.3"\n')
    expect(cask).toContain(`  sha256 "${sha('LeapMuxDesktop_1.2.3_arm64.dmg')}"`)
    expect(cask).toContain('url "https://github.com/leapmux/leapmux/releases/download/v1.2.3/LeapMuxDesktop_1.2.3_arm64.dmg",')
    expect(cask).toContain('  conflicts_with cask: "leapmux-desktop-prerelease"\n')
  })
})

describe('renderFormula', () => {
  it('renders the pre-release formula with one archive for each platform', () => {
    const formula = renderFormula(describeRelease(PRERELEASE))
    expect(formula).toContain('class LeapmuxPrerelease < Formula\n')
    // The timestamp makes each pre-release of one version newer than the last.
    expect(formula).toContain('  version "0.0.1-dev.20261129005600"\n')
    expect(formula).toContain('  license "FSL-1.1-ALv2"\n')
    const base = 'https://github.com/leapmux/leapmux/releases/download/prerelease-20261129-005600'
    for (const [block, name] of [
      ['  on_macos do\n    depends_on arch: :arm64\n\n    on_arm do', 'leapmux_0.0.1-dev_darwin_arm64.tar.gz'],
      ['  on_linux do\n    on_arm do', 'leapmux_0.0.1-dev_linux_arm64.tar.gz'],
      ['    on_intel do', 'leapmux_0.0.1-dev_linux_amd64.tar.gz'],
    ])
      expect(formula).toContain(`${block}\n      url "${base}/${name}"\n      sha256 "${sha(name)}"\n    end`)
    expect(formula).toContain('  conflicts_with "leapmux", because: "both install the `leapmux` binary"\n')
    expect(formula).toContain('    bin.install "leapmux"\n    bin.install_symlink "leapmux" => "lmx"\n')
    expect(formula).toContain('    assert_match "leapmux", shell_output("#{bin}/leapmux --help")\n')
    expect(formula).not.toContain('windows')
  })

  it('renders the stable formula with the plain version and the opposite conflict', () => {
    const formula = renderFormula(describeRelease(STABLE))
    expect(formula).toContain('class Leapmux < Formula\n')
    expect(formula).toContain('  version "1.2.3"\n')
    expect(formula).toContain('  conflicts_with "leapmux-prerelease", because:')
  })
})

describe('renderReadme', () => {
  it('states the install command of both channels', () => {
    const readme = renderReadme()
    for (const command of [
      'brew install --cask leapmux/tap/leapmux-desktop`',
      'brew install leapmux/tap/leapmux`',
      'brew install --cask leapmux/tap/leapmux-desktop-prerelease`',
      'brew install leapmux/tap/leapmux-prerelease`',
    ])
      expect(readme).toContain(command)
  })
})

describe('renderTapFiles', () => {
  it('writes the files of each channel that has a release, and no file of a channel without one', () => {
    expect(Object.keys(renderTapFiles([PRERELEASE])).toSorted()).toEqual([
      'Casks/leapmux-desktop-prerelease.rb',
      'Formula/leapmux-prerelease.rb',
      'README.md',
    ])
    expect(Object.keys(renderTapFiles([STABLE])).toSorted()).toEqual([
      'Casks/leapmux-desktop.rb',
      'Formula/leapmux.rb',
      'README.md',
    ])
    expect(Object.keys(renderTapFiles([PRERELEASE, STABLE])).toSorted()).toEqual([
      'Casks/leapmux-desktop-prerelease.rb',
      'Casks/leapmux-desktop.rb',
      'Formula/leapmux-prerelease.rb',
      'Formula/leapmux.rb',
      'README.md',
    ])
  })

  it('renders the newest release of a channel, whatever the order of the list', () => {
    // A workflow run that starts late must not move the tap back to an older pre-release.
    const older = githubRelease({ tag: 'prerelease-20261101-000000', version: '0.0.1-dev', publishedAt: '2026-11-01T00:00:10Z' })
    for (const releases of [
      [older, PRERELEASE],
      [PRERELEASE, older],
    ]) {
      const files = renderTapFiles(releases)
      expect(files['Casks/leapmux-desktop-prerelease.rb']).toBe(renderCask(describeRelease(PRERELEASE)))
      expect(files['Formula/leapmux-prerelease.rb']).toBe(renderFormula(describeRelease(PRERELEASE)))
    }
  })

  it('ignores a draft and a release with a foreign tag', () => {
    const draft = githubRelease({
      tag: 'v9.9.9',
      version: '9.9.9',
      draft: true,
      publishedAt: '2027-01-01T00:00:00Z',
    })
    const foreign = githubRelease({ tag: 'nightly', version: '0.0.1-dev', publishedAt: '2027-01-01T00:00:00Z' })
    expect(renderTapFiles([draft, foreign, STABLE])['Casks/leapmux-desktop.rb']).toBe(renderCask(describeRelease(STABLE)))
  })

  it('fails for a list without a release of any channel', () => {
    expect(() => renderTapFiles([])).toThrow('has no release in any channel')
    expect(() => renderTapFiles([
      githubRelease({ tag: 'v9.9.9', version: '9.9.9', draft: true }),
    ])).toThrow('has no release in any channel')
  })

  it('fails for an incomplete release, so that the tap never points at a missing file', () => {
    const broken = {
      ...PRERELEASE,
      assets: PRERELEASE.assets.filter(asset => !asset.name.endsWith('.dmg')),
    }
    expect(() => renderTapFiles([broken])).toThrow('lacks the assets: desktop-macos-arm64-dmg')
    // The complete release of the other channel does not hide the failure.
    expect(() => renderTapFiles([STABLE, broken])).toThrow('lacks the assets: desktop-macos-arm64-dmg')
  })

  it('renders Ruby that parses', () => {
    // `brew style` is no part of this test: its first run installs gems from
    // the network into the Homebrew of the machine. The ledger of the change
    // that added the tap records one manual `brew style` and `brew audit` run.
    if (spawnSync('ruby', ['--version']).status !== 0)
      return
    const directory = scratch.create('homebrew-tap')
    for (const [path, content] of Object.entries(renderTapFiles([PRERELEASE, STABLE]))) {
      if (!path.endsWith('.rb'))
        continue
      const file = join(directory, path.replaceAll('/', '-'))
      writeFileSync(file, content)
      expect(execFileSync('ruby', ['-c', file], { encoding: 'utf8' }), path).toContain('Syntax OK')
    }
  })
})

describe('tapCommitMessage', () => {
  it('states the tag of each release that the tap files state, the stable one first', () => {
    expect(tapCommitMessage([PRERELEASE])).toBe('Update to prerelease-20261129-005600')
    expect(tapCommitMessage([STABLE])).toBe('Update to v1.2.3')
    expect(tapCommitMessage([PRERELEASE, STABLE])).toBe('Update to v1.2.3 and prerelease-20261129-005600')
  })

  it('fails for a list without a release', () => {
    expect(() => tapCommitMessage([])).toThrow('has no release in any channel')
  })
})

describe('parseCliArgs', () => {
  it('reads the release list and the output directory in either order', () => {
    expect(parseCliArgs([
      'render',
      '--releases',
      '/tmp/r.json',
      '--out',
      '/tmp/tap',
    ])).toEqual({ releases: '/tmp/r.json', out: '/tmp/tap' })
    expect(parseCliArgs([
      'render',
      '--out',
      '/tmp/tap',
      '--releases',
      '/tmp/r.json',
    ])).toEqual({ releases: '/tmp/r.json', out: '/tmp/tap' })
  })

  it('reads the optional file for the commit message', () => {
    expect(parseCliArgs([
      'render',
      '--releases',
      '/tmp/r.json',
      '--out',
      '/tmp/tap',
      '--message',
      '/tmp/message.txt',
    ])).toEqual({ releases: '/tmp/r.json', out: '/tmp/tap', message: '/tmp/message.txt' })
  })

  it('rejects a missing command, an unknown flag, a missing value, and a missing flag', () => {
    expect(() => parseCliArgs([])).toThrow('usage:')
    expect(() => parseCliArgs(['publish'])).toThrow('usage:')
    expect(() => parseCliArgs(['render', '--tag', 'v1'])).toThrow('unknown or incomplete argument: --tag')
    expect(() => parseCliArgs(['render', '--release', 'r.json'])).toThrow('unknown or incomplete argument: --release')
    expect(() => parseCliArgs(['render', '--releases'])).toThrow('unknown or incomplete argument: --releases')
    expect(() => parseCliArgs(['render', '--releases', 'r.json'])).toThrow('both --releases and --out are required')
    expect(() => parseCliArgs(['render', '--out', 'tap'])).toThrow('both --releases and --out are required')
  })
})

describe('the render command', () => {
  function render(releases, extraArgs = []) {
    const directory = scratch.create('homebrew-tap-cli')
    const releasesFile = join(directory, 'releases.json')
    writeFileSync(releasesFile, JSON.stringify(releases))
    const out = join(directory, 'tap')
    const result = spawnSync('bun', [
      SCRIPT,
      'render',
      '--releases',
      releasesFile,
      '--out',
      out,
      ...extraArgs.map(arg => arg.replace('{dir}', directory)),
    ], { encoding: 'utf8' })
    return { directory, out, result }
  }

  it('writes the tap files of a release list into the output directory, and the commit message into its file', () => {
    const { directory, out, result } = render([PRERELEASE], ['--message', '{dir}/message.txt'])
    expect(result.status).toBe(0)
    expect(readFileSync(join(out, 'Casks/leapmux-desktop-prerelease.rb'), 'utf8')).toBe(renderCask(describeRelease(PRERELEASE)))
    expect(readFileSync(join(out, 'Formula/leapmux-prerelease.rb'), 'utf8')).toBe(renderFormula(describeRelease(PRERELEASE)))
    expect(readFileSync(join(out, 'README.md'), 'utf8')).toBe(renderReadme())
    expect(readFileSync(join(directory, 'message.txt'), 'utf8')).toBe('Update to prerelease-20261129-005600\n')
    expect(existsSync(join(out, 'Casks/leapmux-desktop.rb'))).toBe(false)
  })

  it('keeps a file of the tap that the release list does not render', () => {
    const { directory, out } = render([STABLE])
    const releasesFile = join(directory, 'releases.json')
    writeFileSync(releasesFile, JSON.stringify([PRERELEASE]))
    execFileSync('bun', [
      SCRIPT,
      'render',
      '--releases',
      releasesFile,
      '--out',
      out,
    ], { encoding: 'utf8' })
    expect(readFileSync(join(out, 'Casks/leapmux-desktop.rb'), 'utf8')).toBe(renderCask(describeRelease(STABLE)))
    expect(readFileSync(join(out, 'Casks/leapmux-desktop-prerelease.rb'), 'utf8')).toBe(renderCask(describeRelease(PRERELEASE)))
  })

  it('fails and writes nothing for an incomplete release, for an empty list, and for a file that holds no list', () => {
    for (const [releases, message] of [
      [
        [
          { ...PRERELEASE, assets: [] },
        ],
        'lacks the assets',
      ],
      [
        [
          STABLE,
          { ...PRERELEASE, assets: [] },
        ],
        'lacks the assets',
      ],
      [[], 'has no release in any channel'],
      [PRERELEASE, 'does not hold a release list'],
    ]) {
      const { directory, out, result } = render(releases, ['--message', '{dir}/message.txt'])
      expect(result.status, message).not.toBe(0)
      expect(result.stderr, message).toContain(message)
      expect(existsSync(out), message).toBe(false)
      expect(existsSync(join(directory, 'message.txt')), message).toBe(false)
    }
  })
})

describe('the workflow that updates the tap', () => {
  const ROOT = resolve(import.meta.dirname, '..')
  const readYaml = path => Bun.YAML.parse(readFileSync(join(ROOT, path), 'utf8'))
  const workflow = readYaml('.github/workflows/update-homebrew-tap.yaml')
  const job = workflow.jobs.update
  const step = name => job.steps.find(candidate => candidate.name === name)

  it('renders the newest releases into a checkout of the tap repository', () => {
    const tap = step('Check out the tap')
    expect(tap.with.repository).toBe(HOMEBREW_TAP_REPOSITORY)
    expect(tap.with.path).toBe('tap')
    expect(step('Read the releases').run).toContain('releases?per_page=100')
    const render = step('Render the tap').run
    expect(render).toContain('scripts/homebrew-tap.mjs render --releases ')
    expect(render).toContain(' --out tap ')
    // The job never passes one tag, so a run that starts late cannot move the tap back.
    expect(JSON.stringify(workflow)).not.toContain('releases/tags/')
    expect(workflow.on.workflow_call?.inputs).toBeUndefined()
  })

  it('gives the deploy key to the tap checkout only, and keeps no credential of this repository', () => {
    expect(job.environment).toBe('homebrew-tap')
    expect(workflow.permissions).toEqual({ contents: 'read' })
    const checkouts = job.steps.filter(candidate => candidate.uses?.startsWith('actions/checkout@'))
    expect(checkouts).toHaveLength(2)
    expect(checkouts[0].with).toEqual({ 'persist-credentials': false })
    expect(checkouts[1]).toBe(step('Check out the tap'))
    const uses = JSON.stringify(workflow).match(/secrets\.[A-Z_]+/g)
    expect(uses).toEqual(['secrets.HOMEBREW_TAP_DEPLOY_KEY'])
  })

  it('checks every rendered file before the push, and pushes one update at a time', () => {
    const names = job.steps.map(candidate => candidate.name ?? candidate.uses)
    expect(names.indexOf('Check the Ruby syntax')).toBeGreaterThan(names.indexOf('Render the tap'))
    expect(names.indexOf('Commit and push')).toBeGreaterThan(names.indexOf('Check the Ruby syntax'))
    expect(step('Check the Ruby syntax').run).toContain('tap/Casks/*.rb tap/Formula/*.rb')
    expect(job.concurrency).toEqual({ 'group': 'update-homebrew-tap', 'cancel-in-progress': false })
    const push = step('Commit and push')
    expect(push['working-directory']).toBe('tap')
    // An update that changes nothing must not fail the release that called it.
    expect(push.run).toContain('git diff --cached --quiet')
  })

  it.each([
    ['ci.yaml', 'prerelease', 'github.event_name == \'push\' && github.ref == \'refs/heads/main\''],
    ['release.yaml', 'publish-release', 'github.ref == \'refs/heads/main\''],
  ])('runs from %s after the job %s published a release', (file, publisher, condition) => {
    const jobs = readYaml(`.github/workflows/${file}`).jobs
    expect(jobs[publisher]).toBeDefined()
    expect(jobs['homebrew-tap']).toEqual({
      needs: publisher,
      if: condition,
      uses: './.github/workflows/update-homebrew-tap.yaml',
      permissions: { contents: 'read' },
      // A secret of an environment does not reach a called workflow without this.
      secrets: 'inherit',
    })
    // The update runs only where the job that publishes the release runs.
    expect(jobs[publisher].if).toBe(condition)
  })
})
