import { readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { buildManifest, unavailableManifest } from './site-release-manifest.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { githubRelease } from './test-support/release-fixture.mjs'
import { downloadExportErrors, verifyReleaseLinks } from './verify-site-releases.mjs'

describe('verifyReleaseLinks', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)
  const PRERELEASE = githubRelease({ tag: 'prerelease-20261129-005600', version: '0.0.1-dev' })
  const STABLE = githubRelease({ tag: 'v1.2.3', version: '1.2.3' })
  const prereleaseOnly = buildManifest([PRERELEASE])
  const noRelease = '# LeapMux release index.\n# channel: stable\n# status: none\n'

  /** The release index of one channel, as layouts/_partials/release-index.txt renders it. */
  function releaseIndex(release) {
    return [
      '# LeapMux release index.',
      `# channel: ${release.channel}`,
      '# status: released',
      ...Object.entries(release.assets).map(([role, asset]) => `${role} ${asset.sha256} ${asset.size} ${asset.url}`),
      '',
    ].join('\n')
  }

  /** The pages that offer a download, for the default channel of a manifest. */
  function builtSite(manifest) {
    const publicDir = scratch.create('release-links')
    const release = manifest.channels[manifest.default_channel]
    const installer = release.assets['desktop-macos-arm64-dmg']
    const { tap, desktop_cask: desktopCask, cli_cask: cliCask } = release.homebrew
    writeFiles(publicDir, {
      'index.html': `<a class="lm-download-option" data-platform="default" href="/download/">Download LeapMux</a><a class="lm-download-option" data-platform="macos" href="${installer.url}" data-lm-download-file="${installer.name}">Download for Mac</a>`,
      'download/index.html': [
        ...Object.entries(release.assets).map(([role, asset]) => `<a class="lm-file-link" href="${asset.url}" data-asset-role="${role}">${asset.name}</a>`),
        `<pre><code>brew install --cask ${tap}/${desktopCask}</code></pre>`,
        `<pre><code>brew install ${tap}/${cliCask}</code></pre>`,
      ].join('\n'),
      'docs/index.html': '<p>No download here.</p>',
      'releases/stable.txt': manifest.channels.stable
        ? releaseIndex(manifest.channels.stable)
        : noRelease,
      'releases/prerelease.txt': manifest.channels.prerelease
        ? releaseIndex(manifest.channels.prerelease)
        : noRelease.replace('stable', 'prerelease'),
      'releases/default.txt': releaseIndex(release),
      ...Object.fromEntries(manifest.releases.map(listed => [
        `releases/${listed.tag}.txt`,
        releaseIndex(listed),
      ])),
    })
    return publicDir
  }

  it('accepts the links, the commands, and the indexes of a build with one pre-release', () => {
    expect(verifyReleaseLinks(builtSite(prereleaseOnly), prereleaseOnly)).toEqual([])
  })

  it('accepts a build with both channels, where the pages offer the stable release', () => {
    const both = buildManifest([PRERELEASE, STABLE])
    expect(both.default_channel).toBe('stable')
    expect(verifyReleaseLinks(builtSite(both), both)).toEqual([])
  })

  it('rejects a page that still offers the files of an older release', () => {
    // CI keeps only the newest three pre-releases, so a link to an older one stops working.
    const older = buildManifest([
      githubRelease({ tag: 'prerelease-20261101-000000', version: '0.0.1-dev' }),
    ])
    const errors = verifyReleaseLinks(builtSite(older), prereleaseOnly)
    expect(errors).toContain('index.html: the link of LeapMuxDesktop_0.0.1-dev_arm64.dmg differs from the release manifest')
    expect(errors).toContain('download/index.html: the link of cli-linux-amd64-tar differs from the release manifest')
    expect(errors).toContain('releases/prerelease.txt: differs from the release manifest')
  })

  it('rejects a link to a file that the manifest does not hold', () => {
    const publicDir = builtSite(prereleaseOnly)
    writeFileSync(join(publicDir, 'index.html'), '<a href="https://example.com/x.dmg" data-lm-download-file="LeapMuxDesktop_9.9.9_arm64.dmg">Download</a><a href="https://example.com/y" data-asset-role="desktop-macos-x64-dmg">Intel</a>')
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'index.html: offers LeapMuxDesktop_9.9.9_arm64.dmg, which the release manifest does not hold',
      'index.html: offers desktop-macos-x64-dmg, which the release manifest does not hold',
    ])
  })

  it('rejects a download page that lacks a file or a Homebrew command', () => {
    const publicDir = builtSite(prereleaseOnly)
    const page = readFileSync(join(publicDir, 'download/index.html'), 'utf8')
    writeFileSync(join(publicDir, 'download/index.html'), page
      .split('\n')
      .filter(line => !line.includes('data-asset-role="cli-windows-amd64-zip"') && !line.includes('--cask'))
      .join('\n'))
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'download/index.html: offers no link for cli-windows-amd64-zip',
      'download/index.html: lacks the command "brew install --cask leapmux/tap/leapmux-desktop@prerelease"',
    ])
    rmSync(join(publicDir, 'download/index.html'))
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual(['download/index.html: missing built HTML page'])
  })

  it('rejects a release index that is absent, incomplete, or filled for a channel without a release', () => {
    const publicDir = builtSite(prereleaseOnly)
    const index = readFileSync(join(publicDir, 'releases/prerelease.txt'), 'utf8')
    writeFileSync(join(publicDir, 'releases/prerelease.txt'), index.split('\n').filter(line => !line.startsWith('cli-macos-arm64-tar ')).join('\n'))
    writeFileSync(join(publicDir, 'releases/stable.txt'), index)
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'releases/stable.txt: must state "channel: stable"',
      'releases/stable.txt: must state "status: none" and hold no file, because the manifest has no stable release',
      'releases/prerelease.txt: differs from the release manifest',
    ])
    rmSync(join(publicDir, 'releases/prerelease.txt'))
    writeFileSync(join(publicDir, 'releases/stable.txt'), '# channel: stable\n')
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([
      'releases/stable.txt: must state "status: none" and hold no file, because the manifest has no stable release',
      'releases/prerelease.txt: missing release index',
    ])
  })

  // The installer reads default.txt when no channel is chosen, so it must hold the default release.
  it('requires the index of each release that the installer can install by its tag', () => {
    const both = buildManifest([PRERELEASE, STABLE])
    const publicDir = builtSite(both)
    rmSync(join(publicDir, 'releases/prerelease-20261129-005600.txt'))
    writeFileSync(join(publicDir, 'releases/v1.2.3.txt'), releaseIndex(both.channels.prerelease))
    expect(verifyReleaseLinks(publicDir, both).toSorted()).toEqual([
      'releases/prerelease-20261129-005600.txt: missing release index',
      'releases/v1.2.3.txt: differs from the release manifest',
      'releases/v1.2.3.txt: must state "channel: stable"',
    ])
  })

  it('rejects a default index that states another channel or another release, and requires one', () => {
    const both = buildManifest([PRERELEASE, STABLE])
    const publicDir = builtSite(both)
    writeFileSync(join(publicDir, 'releases/default.txt'), releaseIndex(both.channels.prerelease))
    expect(verifyReleaseLinks(publicDir, both)).toEqual([
      'releases/default.txt: must state "channel: stable"',
      'releases/default.txt: differs from the release manifest',
    ])
    rmSync(join(publicDir, 'releases/default.txt'))
    expect(verifyReleaseLinks(publicDir, both)).toEqual(['releases/default.txt: missing release index'])
  })

  it('requires a default index that states no channel and no file for a build without release data', () => {
    const publicDir = scratch.create('release-links')
    writeFiles(publicDir, {
      'releases/stable.txt': noRelease,
      'releases/prerelease.txt': noRelease.replace('stable', 'prerelease'),
      'releases/default.txt': noRelease.replace('stable', 'none'),
    })
    expect(verifyReleaseLinks(publicDir, unavailableManifest())).toEqual([])
    writeFileSync(join(publicDir, 'releases/default.txt'), noRelease)
    expect(verifyReleaseLinks(publicDir, unavailableManifest())).toEqual(['releases/default.txt: must state "channel: none"'])
  })

  it('accepts the lines of an index in any order', () => {
    const publicDir = builtSite(prereleaseOnly)
    const lines = readFileSync(join(publicDir, 'releases/prerelease.txt'), 'utf8').split('\n')
    writeFileSync(join(publicDir, 'releases/prerelease.txt'), lines.toReversed().join('\n'))
    expect(verifyReleaseLinks(publicDir, prereleaseOnly)).toEqual([])
  })

  it.each([
    ['no manifest', null],
    [
      'a manifest that states no release',
      unavailableManifest(),
    ],
  ])('requires a build with %s to offer no direct link and no file in an index', (_name, manifest) => {
    const publicDir = scratch.create('release-links')
    writeFiles(publicDir, {
      'index.html': '<a class="lm-download-option" data-platform="default" href="/download/">Download LeapMux</a>',
      'download/index.html': '<a class="lm-file-link" href="https://github.com/leapmux/leapmux/releases">Apple Silicon (.dmg)</a>',
      'releases/stable.txt': noRelease,
      'releases/prerelease.txt': noRelease.replace('stable', 'prerelease'),
      'releases/default.txt': noRelease.replace('stable', 'none'),
    })
    expect(verifyReleaseLinks(publicDir, manifest)).toEqual([])
    // The pages of a build that had release data must not survive into a build that has none.
    const stale = builtSite(prereleaseOnly)
    const errors = verifyReleaseLinks(stale, manifest)
    expect(errors).toContain('index.html: offers LeapMuxDesktop_0.0.1-dev_arm64.dmg, which the release manifest does not hold')
    expect(errors).toContain('download/index.html: offers cli-linux-amd64-tar, which the release manifest does not hold')
    expect(errors).toContain('releases/prerelease.txt: must state "status: none" and hold no file, because the manifest has no prerelease release')
  })
})

describe('downloadExportErrors', () => {
  const html = [
    '<div class="copy-prompt"><pre class="copy-prompt-body"><code>brew install leapmux/tap/leapmux</code></pre></div>',
    '<a class="lm-file-link" href="https://example.test/LeapMux.dmg" data-asset-role="desktop-macos-arm64-dmg">.dmg</a>',
  ].join('')

  it('reports each command and each file of the download page that its Markdown export does not state', () => {
    expect(downloadExportErrors(html, '# Download LeapMux\n')).toEqual([
      'download/index.md: states no command "brew install leapmux/tap/leapmux" of the download page',
      'download/index.md: states no link to "https://example.test/LeapMux.dmg" of the download page',
    ])
  })

  it('accepts an export that states every command and every file', () => {
    const markdown = '```bash\nbrew install leapmux/tap/leapmux\n```\n\n- [.dmg](https://example.test/LeapMux.dmg)\n'
    expect(downloadExportErrors(html, markdown)).toEqual([])
  })
})
