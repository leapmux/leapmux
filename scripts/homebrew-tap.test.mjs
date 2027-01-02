import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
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
  renderTap,
  renderTapFiles,
  tapCommitMessage,
} from './homebrew-tap.mjs'
import { describeRelease } from './release-assets.mjs'
import { scratchDirectories } from './test-support.mjs'
import { fixtureDigest, githubRelease } from './test-support/release-fixture.mjs'

const SCRIPT = resolve(import.meta.dirname, 'homebrew-tap.mjs')
const HAS_RUBY = spawnSync('ruby', ['--version']).status === 0
const PRERELEASE = githubRelease({ tag: 'prerelease-20261129-005600', version: '0.0.1-dev' })
const STABLE = githubRelease({ tag: 'v1.2.3', version: '1.2.3' })
const sha = name => fixtureDigest(name).slice('sha256:'.length)
const GENERATED_NOTICE = [
  '# The release workflow of leapmux/leapmux generates this file with',
  '# scripts/homebrew-tap.mjs. Do not edit it: the next release overwrites it.',
]

const scratch = scratchDirectories()

/** A GitHub Actions expression, as a workflow spells it. */
function expression(body) {
  return `\${{ ${body} }}`
}
afterEach(scratch.cleanup)

describe('homebrewNames', () => {
  it('gives the stable channel the plain names and the pre-release channel the Homebrew channel suffix', () => {
    expect(homebrewNames('stable')).toEqual({ tap: 'leapmux/tap', desktop_cask: 'leapmux-desktop', cli_cask: 'leapmux' })
    expect(homebrewNames('prerelease')).toEqual({ tap: 'leapmux/tap', desktop_cask: 'leapmux-desktop@prerelease', cli_cask: 'leapmux@prerelease' })
  })

  it('gives the tap a name that Homebrew resolves to the repository', () => {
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
  const platform = (indent, name, { requirement = [], companion = false } = {}) => {
    const directory = name.replace('.tar.gz', '').replace('0.0.1-dev', '#{version.csv.first}')
    const cli = name.includes('darwin') ? 'LeapMux Service.app/Contents/MacOS/leapmux' : 'leapmux'
    return [
      `${indent}sha256 "${sha(name)}"`,
      '',
      `${indent}url "${base}/${directory}.tar.gz"`,
      '',
      ...requirement,
      `${indent}binary "${directory}/${cli}"`,
      `${indent}binary "${directory}/${cli}", target: "lmx"`,
      ...(companion ? [`${indent}binary "${directory}/leapmux-computer-use"`] : []),
    ]
  }

  it('renders the pre-release cask with one archive for each platform, in the stanza order of brew style', () => {
    expect(renderCliCask(describeRelease(PRERELEASE))).toBe([
      ...GENERATED_NOTICE,
      'cask "leapmux@prerelease" do',
      '  version "0.0.1-dev,20261129-005600"',
      '',
      '  on_macos do',
      ...platform('    ', 'leapmux_0.0.1-dev_darwin_arm64.tar.gz', { requirement: ['    depends_on arch: :arm64', ''] }),
      '  end',
      '  on_linux do',
      '    on_arm do',
      ...platform('      ', 'leapmux_0.0.1-dev_linux_arm64.tar.gz', { companion: true }),
      '    end',
      '    on_intel do',
      ...platform('      ', 'leapmux_0.0.1-dev_linux_amd64.tar.gz', { companion: true }),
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
      '    On macOS, LeapMux Service.app includes LeapMux Computer Use and stays in the Caskroom.',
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
    expect(cask).toContain('binary "leapmux_#{version}_darwin_arm64/LeapMux Service.app/Contents/MacOS/leapmux"')
    expect(cask).not.toContain('zap ')
    for (const platformName of ['linux_arm64', 'linux_amd64']) {
      expect(cask).toContain(`binary "leapmux_#{version}_${platformName}/leapmux"\n`)
      expect(cask).toContain(`binary "leapmux_#{version}_${platformName}/leapmux", target: "lmx"\n`)
    }
  })

  // `brew install` fails for a `binary` stanza whose file the archive does not hold.
  it('links the Linux executable and keeps the Mac helper inside its package', () => {
    const cask = renderCliCask(describeRelease(STABLE))
    expect(cask).not.toContain('app "LeapMux Computer Use.app"')
    expect(cask.match(/binary "[^"]+\/leapmux-computer-use"/g)).toEqual([
      'binary "leapmux_#{version}_linux_arm64/leapmux-computer-use"',
      'binary "leapmux_#{version}_linux_amd64/leapmux-computer-use"',
    ])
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
        const binary = role === 'cli-macos-arm64-tar' ? 'LeapMux Service.app/Contents/MacOS/leapmux' : 'leapmux'
        expect(cli).toContain(`binary "${asset.name.replace('.tar.gz', '')}/${binary}"\n`)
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

  // A machine without Ruby reports this test as skipped, not as passed. CI runs it on Linux, whose
  // image has Ruby, and the workflow that publishes the tap runs `ruby -c` again. `brew style` is no
  // part of this test: its first run installs gems from the network into the Homebrew of the machine.
  it.skipIf(!HAS_RUBY)('renders Ruby that parses', () => {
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
  it('reads the output directory and the optional file for the commit message', () => {
    expect(parseCliArgs(['render', '--out', '/tmp/tap'])).toEqual({ out: '/tmp/tap' })
    expect(parseCliArgs([
      'render',
      '--message',
      '/tmp/message.txt',
      '--out',
      '/tmp/tap',
    ])).toEqual({ out: '/tmp/tap', message: '/tmp/message.txt' })
  })

  it('rejects a missing command, an unknown flag, a missing value, and a missing flag', () => {
    expect(() => parseCliArgs([])).toThrow('usage:')
    expect(() => parseCliArgs(['publish'])).toThrow('usage:')
    expect(() => parseCliArgs(['render', 'extra', '--out', 'tap'])).toThrow('usage:')
    expect(() => parseCliArgs(['render', '--tag', 'v1'])).toThrow('Unknown option \'--tag\'')
    // The script reads the release list itself, so it refuses the flag of the file that the workflow once wrote.
    expect(() => parseCliArgs([
      'render',
      '--releases',
      'r.json',
      '--out',
      'tap',
    ])).toThrow('Unknown option \'--releases\'')
    expect(() => parseCliArgs(['render', '--out'])).toThrow('Option \'--out <value>\' argument missing')
    expect(() => parseCliArgs(['render', '--message', 'm.txt'])).toThrow('--out is required')
  })

  it('refuses a flag in the place of a value, so the next flag is not taken as a path', () => {
    expect(() => parseCliArgs([
      'render',
      '--out',
      '--message',
      'm.txt',
    ])).toThrow(/Option '--out(?: <value>)?' argument is ambiguous/)
  })
})

describe('renderTap', () => {
  /** A GitHub API that answers the release list read with `releases`, and records each request. */
  function githubApi(releases) {
    const requests = []
    const request = async (url, init) => {
      requests.push({ url, authorization: init.headers.Authorization })
      return new Response(JSON.stringify(releases), { status: 200 })
    }
    return { request, requests }
  }
  const quiet = {
    log: () => {},
  }

  /** Render `releases` into a new directory, with the commit message in the same directory. */
  function render(releases, options = {}) {
    const directory = scratch.create('homebrew-tap-render')
    const out = join(directory, 'tap')
    const api = githubApi(releases)
    const rendering = renderTap({
      out,
      message: join(directory, 'message.txt'),
      token: 'gh-token',
      request: api.request,
      log: quiet,
      ...options,
    })
    return { directory, out, api, rendering }
  }

  it('reads the release list with the token, writes the tap files, and writes the commit message into its file', async () => {
    const directory = scratch.create('homebrew-tap-render')
    const out = join(directory, 'tap')
    const api = githubApi([PRERELEASE])
    await renderTap({
      out,
      message: join(directory, 'message.txt'),
      token: 'gh-token',
      request: api.request,
      log: quiet,
    })
    expect(api.requests).toEqual([
      { url: 'https://api.github.com/repos/leapmux/leapmux/releases?per_page=100', authorization: 'Bearer gh-token' },
    ])
    expect(readFileSync(join(out, 'Casks/leapmux-desktop@prerelease.rb'), 'utf8')).toBe(renderDesktopCask(describeRelease(PRERELEASE)))
    expect(readFileSync(join(out, 'Casks/leapmux@prerelease.rb'), 'utf8')).toBe(renderCliCask(describeRelease(PRERELEASE)))
    expect(readFileSync(join(out, 'README.md'), 'utf8')).toBe(renderReadme())
    expect(readFileSync(join(directory, 'message.txt'), 'utf8')).toBe('Update to prerelease-20261129-005600\n')
    expect(existsSync(join(out, 'Casks/leapmux-desktop.rb'))).toBe(false)
  })

  it('keeps a file of the tap that the release list does not render', async () => {
    const { out, rendering } = render([STABLE])
    await rendering
    await renderTap({
      out,
      token: 'gh-token',
      request: githubApi([PRERELEASE]).request,
      log: quiet,
    })
    expect(readFileSync(join(out, 'Casks/leapmux-desktop.rb'), 'utf8')).toBe(renderDesktopCask(describeRelease(STABLE)))
    expect(readFileSync(join(out, 'Casks/leapmux-desktop@prerelease.rb'), 'utf8')).toBe(renderDesktopCask(describeRelease(PRERELEASE)))
  })

  it('fails and writes nothing for an incomplete release, an empty list, a response that holds no list, and no token', async () => {
    for (const [releases, options, message] of [
      [
        [
          { ...PRERELEASE, assets: [] },
        ],
        {},
        'lacks the assets',
      ],
      [
        [
          STABLE,
          { ...PRERELEASE, assets: [] },
        ],
        {},
        'lacks the assets',
      ],
      [[], {}, 'has no release in any channel'],
      [PRERELEASE, {}, 'The release list is not an array.'],
      [
        [PRERELEASE],
        { token: undefined },
        'A GitHub token is required.',
      ],
    ]) {
      const { directory, out, api, rendering } = render(releases, options)
      await expect(rendering, message).rejects.toThrow(message)
      expect(existsSync(out), message).toBe(false)
      expect(existsSync(join(directory, 'message.txt')), message).toBe(false)
      if (options.token === undefined && 'token' in options)
        expect(api.requests, 'a read without a token never reaches GitHub').toEqual([])
    }
  })
})

describe('the render command', () => {
  it('fails before any read when the environment holds no token', () => {
    const directory = scratch.create('homebrew-tap-cli')
    const { GH_TOKEN: _gh, GITHUB_TOKEN: _github, ...environment } = process.env
    const result = spawnSync('bun', [
      SCRIPT,
      'render',
      '--out',
      join(directory, 'tap'),
    ], { encoding: 'utf8', env: environment })
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('A GitHub token is required.')
    expect(existsSync(join(directory, 'tap'))).toBe(false)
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
    // The script reads the releases itself, with the token of the job, through the reader of the site manifest.
    expect(step('Read the releases')).toBeUndefined()
    const render = step('Render the tap')
    expect(render.env).toEqual({
      GH_TOKEN: expression('github.token'),
    })
    expect(render.run).toContain('scripts/homebrew-tap.mjs render --out tap ')
    // The job never passes one tag, so a run that starts late cannot move the tap back.
    expect(JSON.stringify(workflow)).not.toContain('releases/tags/')
    expect(workflow.on.workflow_call.inputs).toEqual({
      timeout_minutes: expect.objectContaining({ type: 'number', required: false }),
    })
  })

  it('gives the deploy key to the tap checkout only, and keeps no credential of this repository', () => {
    expect(job.environment).toBe('homebrew-tap')
    expect(workflow.permissions).toEqual({ contents: 'read' })
    const checkouts = job.steps.filter(candidate => candidate.uses?.startsWith('actions/checkout@'))
    expect(checkouts).toHaveLength(2)
    // The newest main branch, whichever run calls the workflow, so that a late caller renders with the newest script.
    expect(checkouts[0].with).toEqual({ 'ref': 'refs/heads/main', 'persist-credentials': false })
    expect(checkouts[1]).toBe(step('Check out the tap'))
    const uses = JSON.stringify(workflow).match(/secrets\.[A-Z_]+/g)
    expect(uses).toEqual(['secrets.HOMEBREW_TAP_DEPLOY_KEY'])
  })

  it('checks every rendered file before the push, and pushes one update at a time', () => {
    const names = job.steps.map(candidate => candidate.name ?? candidate.uses)
    expect(names.indexOf('Check the Ruby syntax')).toBeGreaterThan(names.indexOf('Render the tap'))
    expect(names.indexOf('Commit and push')).toBeGreaterThan(names.indexOf('Check the Ruby syntax'))
    expect(step('Check the Ruby syntax').run).toContain('for file in tap/Casks/*.rb; do')
    expect(job.concurrency).toEqual({ 'group': 'update-homebrew-tap', 'cancel-in-progress': false, 'queue': 'max' })
    const push = step('Commit and push')
    expect(push['working-directory']).toBe('tap')
    // An update that changes nothing must not fail the release that called it.
    expect(push.run).toContain('git diff --cached --quiet')
  })

  // A cancelled run cancels its tap and its site too. A prune before them could delete the
  // pre-release that the published tap and site still offer.
  it('prunes the old pre-releases only after the tap and the site moved to the new one', () => {
    const jobs = readYaml('.github/workflows/ci.yaml').jobs
    const prune = jobs['prune-prereleases']
    expect(prune.needs).toEqual(['homebrew-tap', 'publish-site'])
    expect(prune.if).toBe(jobs.prerelease.if)
    expect(prune.permissions).toEqual({ contents: 'write' })
    const [step] = prune.steps
    expect(prune.steps).toHaveLength(1)
    expect(step.run).toContain('gh release delete')
    // The job checks out nothing, so `gh` reads the repository from GH_REPO.
    expect(step.env).toEqual({
      GH_TOKEN: expression('secrets.GITHUB_TOKEN'),
      GH_REPO: expression('github.repository'),
    })
    expect(JSON.stringify(jobs.prerelease)).not.toContain('gh release delete')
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
      ...(file === 'ci.yaml' ? { with: { timeout_minutes: 30 } } : {}),
      permissions: { contents: 'read' },
      // A secret of an environment does not reach a called workflow without this.
      secrets: 'inherit',
    })
    // The update runs only where the job that publishes the release runs.
    expect(jobs[publisher].if).toBe(condition)
  })
})
