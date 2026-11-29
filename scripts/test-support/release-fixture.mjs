// A GitHub release in the shape of the REST API, for the tests of the scripts
// that read releases: release-assets, homebrew-tap, and site-release-manifest.

import { createHash } from 'node:crypto'

/** The file names that the release workflows write for one version. */
export function releaseAssetNames(version) {
  return [
    `leapmux-desktop_${version}_aarch64.AppImage`,
    `leapmux-desktop_${version}_amd64.deb`,
    `leapmux-desktop_${version}_arm64.deb`,
    `leapmux-desktop_${version}_x86_64.AppImage`,
    `LeapMuxDesktop_${version}_arm64.dmg`,
    `LeapMuxDesktop_${version}_x64.msi`,
    `leapmux_${version}_darwin_arm64.tar.gz`,
    `leapmux_${version}_linux_amd64.tar.gz`,
    `leapmux_${version}_linux_arm64.tar.gz`,
    `leapmux_${version}_windows_amd64.zip`,
  ]
}

/** A SHA-256 digest that differs for each name, in the form of the API. */
export function fixtureDigest(name) {
  return `sha256:${createHash('sha256').update(name).digest('hex')}`
}

/**
 * Build a release. `tag` selects the channel, as the release workflows do:
 * `v1.2.3` is a stable release, and `prerelease-20261129-005600` is a
 * pre-release. `overrides` replaces fields of the release, and `assets`
 * replaces the asset list.
 */
export function githubRelease({ tag, version, publishedAt = '2026-11-29T00:56:18Z', assets, ...overrides }) {
  const names = releaseAssetNames(version)
  return {
    tag_name: tag,
    name: tag,
    draft: false,
    prerelease: tag.startsWith('prerelease-'),
    published_at: publishedAt,
    target_commitish: 'd36246b432164f2eedfebcc282cb59c66eb6752c',
    html_url: `https://github.com/leapmux/leapmux/releases/tag/${tag}`,
    assets: assets ?? names.map((name, index) => ({
      name,
      size: 1000 + index,
      digest: fixtureDigest(name),
      browser_download_url: `https://github.com/leapmux/leapmux/releases/download/${tag}/${name}`,
    })),
    ...overrides,
  }
}
