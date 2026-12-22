// The release assets of LeapMux: which files one release holds, how a GitHub
// release maps to a channel, and the one read of the release list.
//
// Three consumers read this module, so that none of them spells an asset name
// or reads the releases by itself:
// - scripts/site-release-manifest.mjs writes the manifest that the site
//   renders its download links, its `brew` lines, and the index of the
//   installer (site/static/install.sh) from.
// - scripts/homebrew-tap.mjs renders the casks of the Homebrew tap.
// - scripts/release-assets.test.mjs checks the patterns below against the
//   names that the release workflows write.

import { readGithubJsonResponse } from './github-json.mjs'

export const RELEASE_REPOSITORY = 'leapmux/leapmux'

// The newest release of each channel is among the newest releases of the
// repository: every push to main adds a pre-release, and the workflow keeps
// three of them beside the stable releases.
const RELEASES_PATH = `/repos/${RELEASE_REPOSITORY}/releases?per_page=100`

/** A stable release has the tag `v<version>`. A pre-release has the tag `prerelease-<UTC timestamp>`. */
export const CHANNELS = ['stable', 'prerelease']

const STABLE_TAG = /^v(?<version>\d+\.\d+\.\d+)$/
const PRERELEASE_TAG = /^prerelease-(?<timestamp>\d{8}-\d{6})$/

/**
 * Every asset that a complete release holds, by role. `pattern` matches the
 * file name and captures the version that the build wrote into it.
 */
export const ASSET_ROLES = [
  { role: 'desktop-macos-arm64-dmg', pattern: /^LeapMuxDesktop_(?<version>.+)_arm64\.dmg$/ },
  { role: 'desktop-windows-x64-msi', pattern: /^LeapMuxDesktop_(?<version>.+)_x64\.msi$/ },
  { role: 'desktop-linux-amd64-deb', pattern: /^leapmux-desktop_(?<version>.+)_amd64\.deb$/ },
  { role: 'desktop-linux-arm64-deb', pattern: /^leapmux-desktop_(?<version>.+)_arm64\.deb$/ },
  { role: 'desktop-linux-amd64-appimage', pattern: /^leapmux-desktop_(?<version>.+)_x86_64\.AppImage$/ },
  { role: 'desktop-linux-arm64-appimage', pattern: /^leapmux-desktop_(?<version>.+)_aarch64\.AppImage$/ },
  { role: 'cli-macos-arm64-tar', pattern: /^leapmux_(?<version>.+)_darwin_arm64\.tar\.gz$/ },
  { role: 'cli-linux-amd64-tar', pattern: /^leapmux_(?<version>.+)_linux_amd64\.tar\.gz$/ },
  { role: 'cli-linux-arm64-tar', pattern: /^leapmux_(?<version>.+)_linux_arm64\.tar\.gz$/ },
  { role: 'cli-windows-amd64-zip', pattern: /^leapmux_(?<version>.+)_windows_amd64\.zip$/ },
]

const SHA256_DIGEST = /^sha256:(?<hex>[0-9a-f]{64})$/

/**
 * The channel of a GitHub release, or null for a release that belongs to
 * neither channel: a draft, or a tag that no release workflow writes.
 *
 * The tag and the pre-release flag must agree. A stable tag that GitHub marks
 * as a pre-release, or the reverse, is a release that somebody edited by hand,
 * and the site must not advertise it.
 */
export function releaseChannel(release) {
  if (release.draft)
    return null
  if (STABLE_TAG.test(release.tag_name) && !release.prerelease)
    return 'stable'
  if (PRERELEASE_TAG.test(release.tag_name) && release.prerelease)
    return 'prerelease'
  return null
}

/**
 * Describe one GitHub release of a channel: its tag, its version, and each
 * asset by role with its download URL, its size, and its SHA-256 digest.
 *
 * Fail when the release is incomplete, because a consumer that advertises a
 * release with a missing installer sends a visitor to a dead link:
 * - a role with no asset, or with more than one
 * - an asset that no role knows
 * - an asset without a SHA-256 digest
 * - asset names that disagree about the version
 * - a stable tag whose version differs from the version of the assets
 */
export function describeRelease(release) {
  const channel = releaseChannel(release)
  if (!channel)
    throw new Error(`Release ${JSON.stringify(release.tag_name)} belongs to no channel.`)
  const assets = {}
  const versions = new Set()
  for (const asset of release.assets ?? []) {
    const known = ASSET_ROLES.filter(candidate => candidate.pattern.test(asset.name))
    if (known.length !== 1)
      throw new Error(`Release ${release.tag_name} holds the asset ${JSON.stringify(asset.name)}, which matches ${known.length} roles.`)
    const { role, pattern } = known[0]
    if (assets[role])
      throw new Error(`Release ${release.tag_name} holds two assets for the role ${role}.`)
    const digest = SHA256_DIGEST.exec(asset.digest ?? '')
    if (!digest)
      throw new Error(`Asset ${asset.name} of release ${release.tag_name} has no SHA-256 digest.`)
    if (!Number.isSafeInteger(asset.size) || asset.size <= 0)
      throw new Error(`Asset ${asset.name} of release ${release.tag_name} has no valid size.`)
    versions.add(pattern.exec(asset.name).groups.version)
    assets[role] = {
      name: asset.name,
      url: asset.browser_download_url,
      size: asset.size,
      sha256: digest.groups.hex,
    }
  }
  const missing = ASSET_ROLES.map(candidate => candidate.role).filter(role => !assets[role])
  if (missing.length > 0)
    throw new Error(`Release ${release.tag_name} lacks the assets: ${missing.join(', ')}.`)
  if (versions.size !== 1)
    throw new Error(`The assets of release ${release.tag_name} state ${versions.size} versions: ${[...versions].join(', ')}.`)
  const [version] = versions
  const stable = STABLE_TAG.exec(release.tag_name)
  if (stable && stable.groups.version !== version)
    throw new Error(`Release ${release.tag_name} holds assets of version ${version}.`)
  for (const asset of Object.values(assets)) {
    const expected = `https://github.com/${RELEASE_REPOSITORY}/releases/download/${release.tag_name}/${asset.name}`
    if (asset.url !== expected)
      throw new Error(`Asset ${asset.name} of release ${release.tag_name} has the URL ${JSON.stringify(asset.url)}, expected ${expected}.`)
  }
  if (Number.isNaN(Date.parse(release.published_at)))
    throw new TypeError(`Release ${release.tag_name} has no publication time.`)
  return {
    channel,
    tag: release.tag_name,
    version,
    // The timestamp of a pre-release tag orders the builds of one version.
    build: PRERELEASE_TAG.exec(release.tag_name)?.groups.timestamp ?? null,
    published_at: release.published_at,
    commit: release.target_commitish,
    page_url: release.html_url,
    // In the order of ASSET_ROLES, whatever order GitHub lists the assets in.
    assets: Object.fromEntries(ASSET_ROLES.map(({ role }) => [role, assets[role]])),
  }
}

/**
 * The newest release of each channel among `releases`, as described releases.
 * A channel without a release is absent from the result, and a list with no
 * release of any channel throws: neither the site nor the tap has anything to
 * offer then. The channels come in the order of CHANNELS, whatever the order
 * of `releases`, so that the same releases always give the same result.
 */
export function newestReleases(releases) {
  const newest = {}
  for (const release of releases) {
    const channel = releaseChannel(release)
    if (!channel)
      continue
    const current = newest[channel]
    if (!current || Date.parse(release.published_at) > Date.parse(current.published_at))
      newest[channel] = release
  }
  if (Object.keys(newest).length === 0)
    throw new Error(`The repository ${RELEASE_REPOSITORY} has no release in any channel.`)
  return Object.fromEntries(CHANNELS.filter(channel => newest[channel]).map(channel => [
    channel,
    describeRelease(newest[channel]),
  ]))
}

/**
 * Every release of a channel that is still on GitHub, newest first, as described releases. The installer can install
 * each of them by its tag. An incomplete release is left out, with its reason in `skipped`: the newest release of a
 * channel must be complete (see newestReleases), but an old one that somebody edited must not stop the site.
 */
export function installableReleases(releases) {
  const described = []
  const skipped = []
  for (const release of releases.filter(releaseChannel)) {
    try {
      described.push(describeRelease(release))
    }
    catch (error) {
      skipped.push(error.message)
    }
  }
  return {
    releases: described.toSorted((a, b) => Date.parse(b.published_at) - Date.parse(a.published_at) || (a.tag < b.tag
      ? 1
      : -1)),
    skipped,
  }
}

/**
 * Read the release list of the repository through the GitHub REST API. `token`
 * is a GitHub token, or ANONYMOUS of github-json.mjs for a read that may run
 * without a credential.
 */
export async function readReleases({ token, request = fetch }) {
  const { data } = await readGithubJsonResponse(RELEASES_PATH, { token, request, description: 'Release list read' })
  if (!Array.isArray(data))
    throw new TypeError('The release list is not an array.')
  return data
}

/** The channel that a visitor gets by default: stable when a stable release exists. */
export function defaultChannel(channels) {
  for (const channel of CHANNELS) {
    if (channels[channel])
      return channel
  }
  return null
}
