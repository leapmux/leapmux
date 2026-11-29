import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import {
  HOMEBREW_TAP,
  HOMEBREW_TAP_REPOSITORY,
  homebrewNames,
  parseCliArgs,
  renderCliCask,
  renderDesktopCask,
  renderIssueConfig,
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
const GENERATED_NOTICE = [
  '# The release workflow of leapmux/leapmux generates this file with',
  '# scripts/homebrew-tap.mjs. Do not edit it: the next release overwrites it.',
]

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

describe('homebrewNames', () => {
  it('gives the stable channel the plain names and the pre-release channel the Homebrew channel suffix', () => {
    expect(homebrewNames('stable')).toEqual({ tap: 'leapmux/tap', desktop_cask: 'leapmux-desktop', cli_cask: 'leapmux' })
    expect(homebrewNames('prerelease')).toEqual({ tap: 'leapmux/tap', desktop_cask: 'leapmux-desktop@prerelease', cli_cask: 'leapmux@prerelease' })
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

describe('renderDesktopCask', () => {
  it('renders the pre-release cask with the build timestamp in the version', () => {
    const dmg = 'LeapMuxDesktop_0.0.1-dev_arm64.dmg'
    expect(renderDesktopCask(describeRelease(PRERELEASE))).toBe([
      ...GENERATED_NOTICE,
      'cask "leapmux-desktop@prerelease" do',
      '  version "0.0.1-dev,20261129-005600"',
      `  sha256 "${sha(dmg)}"`,
      '',
      '  url "https://github.com/leapmux/leapmux/releases/download/prerelease-#{version.csv.second}/LeapMuxDesktop_#{version.csv.first}_arm64.dmg"',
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
      '  depends_on :macos',
      '',
      '  app "LeapMux Desktop.app"',
      'end',
      '',
    ].join('\n'))
  })

  it('renders the stable cask with the plain version and the opposite conflict', () => {
    const cask = renderDesktopCask(describeRelease(STABLE))
    expect(cask).toContain('cask "leapmux-desktop" do\n  version "1.2.3"\n')
    expect(cask).toContain(`  sha256 "${sha('LeapMuxDesktop_1.2.3_arm64.dmg')}"`)
    expect(cask).toContain('url "https://github.com/leapmux/leapmux/releases/download/v#{version}/LeapMuxDesktop_#{version}_arm64.dmg"\n')
    expect(cask).toContain('  conflicts_with cask: "leapmux-desktop@prerelease"\n')
  })
})

describe('renderCliCask', () => {
  const base = 'https://github.com/leapmux/leapmux/releases/download/prerelease-#{version.csv.second}'
  /** The stanzas of one platform, as the cask states them at an indentation. */
  const platform = (indent, name, requirement = []) => {
    const directory = name.replace('.tar.gz', '').replace('0.0.1-dev', '#{version.csv.first}')
    return [
      `${indent}sha256 "${sha(name)}"`,
      '',
      `${indent}url "${base}/${directory}.tar.gz"`,
      '',
      ...requirement,
      `${indent}binary "${directory}/leapmux"`,
      `${indent}binary "${directory}/leapmux", target: "lmx"`,
    ]
  }

  it('renders the pre-release cask with one archive for each platform, in the stanza order of brew style', () => {
    expect(renderCliCask(describeRelease(PRERELEASE))).toBe([
      ...GENERATED_NOTICE,
      'cask "leapmux@prerelease" do',
      '  version "0.0.1-dev,20261129-005600"',
      '',
      '  on_macos do',
      ...platform('    ', 'leapmux_0.0.1-dev_darwin_arm64.tar.gz', ['    depends_on arch: :arm64', '']),
      '  end',
      '  on_linux do',
      '    on_arm do',
      ...platform('      ', 'leapmux_0.0.1-dev_linux_arm64.tar.gz'),
      '    end',
      '    on_intel do',
      ...platform('      ', 'leapmux_0.0.1-dev_linux_amd64.tar.gz'),
      '    end',
      '  end',
      '',
      '  name "LeapMux"',
      '  desc "Run a fleet of coding agents on machines you own"',
      '  homepage "https://leapmux.dev/"',
      '',
      '  livecheck do',
      '    skip "The release workflow of leapmux/leapmux updates this cask."',
      '  end',
      '',
      '  conflicts_with cask: "leapmux"',
      '',
      '  caveats <<~EOS',
      '    A LeapMux service that already runs keeps the version that started it.',
      '    After an upgrade, restart it:',
      '      leapmux down',
      '      leapmux up',
      '  EOS',
      'end',
      '',
    ].join('\n'))
  })

  it('states the directory of each archive in its binary stanzas, because a cask keeps that directory', () => {
    const cask = renderCliCask(describeRelease(STABLE))
    for (const platformName of ['darwin_arm64', 'linux_arm64', 'linux_amd64']) {
      expect(cask).toContain(`binary "leapmux_#{version}_${platformName}/leapmux"\n`)
      expect(cask).toContain(`binary "leapmux_#{version}_${platformName}/leapmux", target: "lmx"\n`)
    }
  })

  it('renders the stable cask with the plain version and the opposite conflict, and no Windows archive', () => {
    const cask = renderCliCask(describeRelease(STABLE))
    expect(cask).toContain('cask "leapmux" do\n  version "1.2.3"\n')
    expect(cask).toContain('  conflicts_with cask: "leapmux@prerelease"\n')
    expect(cask).toContain('url "https://github.com/leapmux/leapmux/releases/download/v#{version}/leapmux_#{version}_linux_amd64.tar.gz"\n')
    expect(cask).not.toContain('windows')
  })
})

describe('the version interpolations of a cask', () => {
  /** Resolve the interpolations of a rendered cask as Homebrew does, from its `version` stanza. */
  const resolve = (cask) => {
    const version = /^ {2}version "([^"]+)"$/m.exec(cask)[1]
    const [first, second] = version.split(',')
    return cask
      .replaceAll('#{version.csv.first}', first)
      .replaceAll('#{version.csv.second}', second)
      .replaceAll('#{version}', version)
  }

  it('resolves each URL and each binary path to the value of the release', () => {
    for (const release of [
      describeRelease(PRERELEASE),
      describeRelease(STABLE),
    ]) {
      const desktop = resolve(renderDesktopCask(release))
      expect(desktop).toContain(`url "${release.assets['desktop-macos-arm64-dmg'].url}"\n`)
      expect(desktop).not.toContain('#{')

      const cli = resolve(renderCliCask(release))
      for (const role of ['cli-macos-arm64-tar', 'cli-linux-arm64-tar', 'cli-linux-amd64-tar']) {
        const asset = release.assets[role]
        expect(cli).toContain(`url "${asset.url}"\n`)
        expect(cli).toContain(`binary "${asset.name.replace('.tar.gz', '')}/leapmux"\n`)
      }
      expect(cli).not.toContain('#{')
    }
  })

  it('interpolates every URL, because brew audit reports a URL without an interpolation as unversioned', () => {
    for (const release of [
      describeRelease(PRERELEASE),
      describeRelease(STABLE),
    ]) {
      for (const cask of [
        renderDesktopCask(release),
        renderCliCask(release),
      ]) {
        const urls = cask.split('\n').filter(line => line.trimStart().startsWith('url '))
        expect(urls.length).toBeGreaterThan(0)
        for (const url of urls)
          expect(url).toContain('#{version')
      }
    }
  })

  it('states the whole version of a pre-release, which holds the build timestamp of the tag', () => {
    // The version of the assets is equal for every pre-release of one cycle, so only the timestamp
    // tells Homebrew that a newer build exists.
    expect(renderCliCask(describeRelease(PRERELEASE))).toContain('  version "0.0.1-dev,20261129-005600"\n')
    expect(renderDesktopCask(describeRelease(PRERELEASE))).toContain('/prerelease-#{version.csv.second}/')
  })

  it('keeps the two parts apart when the version of the assets is the start of the timestamp', () => {
    // An artificial release: one replacement after another would rewrite the first interpolation.
    const release = describeRelease(githubRelease({ tag: 'prerelease-20261129-005600', version: '2026' }))
    const cask = renderDesktopCask(release)
    expect(cask).toContain('url "https://github.com/leapmux/leapmux/releases/download/prerelease-#{version.csv.second}/LeapMuxDesktop_#{version.csv.first}_arm64.dmg"\n')
    expect(resolve(cask)).toContain(`url "${release.assets['desktop-macos-arm64-dmg'].url}"\n`)
  })
})

describe('renderReadme', () => {
  it('states the install command of both channels', () => {
    const readme = renderReadme()
    for (const command of [
      'brew install --cask leapmux/tap/leapmux-desktop`',
      'brew install leapmux/tap/leapmux`',
      'brew install --cask leapmux/tap/leapmux-desktop@prerelease`',
      'brew install leapmux/tap/leapmux@prerelease`',
    ])
      expect(readme).toContain(command)
  })
})

describe('renderIssueConfig', () => {
  it('offers only the link to the issues of the repository that generates the tap', () => {
    expect(renderIssueConfig()).toBe([
      ...GENERATED_NOTICE,
      'blank_issues_enabled: false',
      'contact_links:',
      '  - name: Report a problem',
      '    url: https://github.com/leapmux/leapmux/issues',
      '    about: The release workflow of leapmux/leapmux generates this tap. Report a problem there.',
      '',
    ].join('\n'))
  })
})

describe('renderTapFiles', () => {
  it('writes the two casks of each channel that has a release, and no file of a channel without one', () => {
    expect(Object.keys(renderTapFiles([PRERELEASE])).toSorted()).toEqual([
      '.github/ISSUE_TEMPLATE/config.yml',
      'Casks/leapmux-desktop@prerelease.rb',
      'Casks/leapmux@prerelease.rb',
      'README.md',
    ])
    expect(Object.keys(renderTapFiles([STABLE])).toSorted()).toEqual([
      '.github/ISSUE_TEMPLATE/config.yml',
      'Casks/leapmux-desktop.rb',
      'Casks/leapmux.rb',
      'README.md',
    ])
    expect(Object.keys(renderTapFiles([PRERELEASE, STABLE])).toSorted()).toEqual([
      '.github/ISSUE_TEMPLATE/config.yml',
      'Casks/leapmux-desktop.rb',
      'Casks/leapmux-desktop@prerelease.rb',
      'Casks/leapmux.rb',
      'Casks/leapmux@prerelease.rb',
      'README.md',
    ])
  })

  it('writes the README and the issue form configuration as their renderers give them', () => {
    const files = renderTapFiles([PRERELEASE])
    expect(files['README.md']).toBe(renderReadme())
    expect(files['.github/ISSUE_TEMPLATE/config.yml']).toBe(renderIssueConfig())
  })

  it('writes no formula, because a formula cannot have the name of a channel', () => {
    // Homebrew derives the Ruby class `Leapmux@prerelease` from that name, which is no constant.
    expect(Object.keys(renderTapFiles([PRERELEASE, STABLE])).filter(path => path.startsWith('Formula/'))).toEqual([])
  })

  it('renders the newest release of a channel, whatever the order of the list', () => {
    // A workflow run that starts late must not move the tap back to an older pre-release.
    const older = githubRelease({ tag: 'prerelease-20261101-000000', version: '0.0.1-dev', publishedAt: '2026-11-01T00:00:10Z' })
    for (const releases of [
      [older, PRERELEASE],
      [PRERELEASE, older],
    ]) {
      const files = renderTapFiles(releases)
      expect(files['Casks/leapmux-desktop@prerelease.rb']).toBe(renderDesktopCask(describeRelease(PRERELEASE)))
      expect(files['Casks/leapmux@prerelease.rb']).toBe(renderCliCask(describeRelease(PRERELEASE)))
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
    expect(renderTapFiles([draft, foreign, STABLE])['Casks/leapmux-desktop.rb']).toBe(renderDesktopCask(describeRelease(STABLE)))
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
    // that added the tap records a `brew style` and a `brew audit` run.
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
    expect(readFileSync(join(out, 'Casks/leapmux-desktop@prerelease.rb'), 'utf8')).toBe(renderDesktopCask(describeRelease(PRERELEASE)))
    expect(readFileSync(join(out, 'Casks/leapmux@prerelease.rb'), 'utf8')).toBe(renderCliCask(describeRelease(PRERELEASE)))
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
    expect(readFileSync(join(out, 'Casks/leapmux-desktop.rb'), 'utf8')).toBe(renderDesktopCask(describeRelease(STABLE)))
    expect(readFileSync(join(out, 'Casks/leapmux-desktop@prerelease.rb'), 'utf8')).toBe(renderDesktopCask(describeRelease(PRERELEASE)))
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
    expect(step('Check the Ruby syntax').run).toContain('for file in tap/Casks/*.rb; do')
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
