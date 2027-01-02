// Renders the Homebrew tap of LeapMux (https://github.com/leapmux/homebrew-tap)
// from the releases of the repository.
//
// The tap holds two casks for each channel:
//
//   channel      LeapMux Desktop                the leapmux binary
//   stable       leapmux-desktop                leapmux
//   prerelease   leapmux-desktop@prerelease     leapmux@prerelease
//
// .github/workflows/update-homebrew-tap.yaml runs this script after each
// successful release and each successful pre-release, and pushes the result.
// A pre-release leaves GitHub after three newer ones (see the job
// prune-prereleases of .github/workflows/ci.yaml), so a file of the tap that
// nobody updated would point at a deleted download.
//
// The `leapmux` binary is a cask and not a formula, for two reasons.
// - Each release publishes the built binary, and a cask is the Homebrew
//   package for a file that the project built. A cask runs on macOS and on
//   Linux.
// - `<token>@<channel>` is the Homebrew name for a channel, and only a cask
//   can carry it. Homebrew derives the Ruby class of a formula from its name,
//   and it maps `@` only before a digit: `leapmux@1` gives `LeapmuxAT1`, and
//   `leapmux@prerelease` gives the invalid constant `Leapmux@prerelease`.
//
// Usage:
//   GH_TOKEN=<token> node scripts/homebrew-tap.mjs render --out <tap directory> [--message <file>]
//
// The script reads the release list through readReleases of
// scripts/release-assets.mjs, the reader of the site manifest also. It reads
// GH_TOKEN or GITHUB_TOKEN, and fails without one. It renders the newest
// release of each channel, and not one given release. A workflow run that
// starts late, or that somebody runs again, therefore writes the same files as
// the newest run, and it cannot move the tap back to an older release.
// `--message` gives a file that receives the commit message.

import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { parseArgs } from 'node:util'
import { CHANNELS, newestReleases, readReleases, RELEASE_REPOSITORY } from './release-assets.mjs'

/** The tap as `brew` spells it, and the repository that holds it. */
export const HOMEBREW_TAP = 'leapmux/tap'
export const HOMEBREW_TAP_REPOSITORY = 'leapmux/homebrew-tap'

const HOMEPAGE = 'https://leapmux.dev/'
const DESCRIPTION = 'Run a fleet of coding agents on machines you own'
const CHANNEL_SUFFIX = { stable: '', prerelease: '@prerelease' }
const GENERATED_NOTICE = [
  `# The release workflow of ${RELEASE_REPOSITORY} generates this file with`,
  '# scripts/homebrew-tap.mjs. Do not edit it: the next release overwrites it.',
]

/**
 * The casks of a channel, by name. The keys have the form of the release
 * manifest of the site (scripts/site-release-manifest.mjs), which holds this
 * object as it is.
 */
export function homebrewNames(channel) {
  if (!CHANNELS.includes(channel))
    throw new Error(`Unknown channel ${JSON.stringify(channel)}.`)
  const suffix = CHANNEL_SUFFIX[channel]
  return { tap: HOMEBREW_TAP, desktop_cask: `leapmux-desktop${suffix}`, cli_cask: `leapmux${suffix}` }
}

/** A Ruby double-quoted string. A release value never needs an interpolation. */
function rubyString(value) {
  if (typeof value !== 'string' || /[\n\r#]/.test(value))
    throw new Error(`Cannot write ${JSON.stringify(value)} as a Ruby string.`)
  return `"${value.replaceAll('\\', '\\\\').replaceAll('"', '\\"')}"`
}

/**
 * The version that Homebrew compares. A stable release has its own version.
 * Every pre-release of one development cycle shares a version, so the build
 * timestamp of the tag orders them.
 */
function caskVersion(release) {
  return release.build
    ? `${release.version},${release.build}`
    : release.version
}

/**
 * The interpolation that gives each part of the cask version, by the release
 * value that the part holds. A stable version has one part. A pre-release
 * version has two: the version of the assets, and the build timestamp.
 */
function versionInterpolations(release) {
  return release.build
    ? new Map([
        [release.version, '#{version.csv.first}'],
        [release.build, '#{version.csv.second}'],
      ])
    : new Map([
        [release.version, '#{version}'],
      ])
}

/**
 * A Ruby string that interpolates the cask version wherever `value` states a
 * part of it, so that the cask states each version once. `brew audit` also
 * requires it: the audit reads the source of a `url` stanza, and it reports a
 * URL without an interpolation as unversioned.
 *
 * One pass replaces every part, so the text of one interpolation never takes
 * part in a later replacement. A value that states no part is an error.
 */
function versionedRubyString(value, release) {
  const interpolations = versionInterpolations(release)
  for (const part of interpolations.keys()) {
    if (!/^[\w.-]+$/.test(part))
      throw new Error(`Cannot interpolate the version part ${JSON.stringify(part)}.`)
  }
  // The longest part first: the alternation then never takes a part that is the start of another.
  const parts = [
    ...interpolations.keys(),
  ].toSorted((a, b) => b.length - a.length)
  const pattern = new RegExp(parts.map(part => part.replace(/[\\.-]/g, '\\$&')).join('|'), 'g')
  const literal = rubyString(value)
  const versioned = literal.replace(pattern, part => interpolations.get(part))
  if (versioned === literal)
    throw new Error(`${JSON.stringify(value)} states no part of the version ${JSON.stringify(caskVersion(release))}.`)
  return versioned
}

/** The other channel's name: both install the same files, so they conflict. */
function otherChannel(channel) {
  return CHANNELS.find(candidate => candidate !== channel)
}

/** The stanzas that state what a cask is, and that the workflow updates it. */
function descriptionStanzas(name) {
  return [
    `  name ${rubyString(name)}`,
    `  desc ${rubyString(DESCRIPTION)}`,
    `  homepage ${rubyString(HOMEPAGE)}`,
    '',
    '  livecheck do',
    `    skip ${rubyString(`The release workflow of ${RELEASE_REPOSITORY} updates this cask.`)}`,
    '  end',
  ]
}

/**
 * The download of one asset: its checksum and its URL, at an indentation. The
 * URL has no `verified:` parameter, because Homebrew 7 deprecates it and warns
 * each user of a cask that states one.
 */
function downloadStanzas(release, role, indent) {
  const asset = release.assets[role]
  return [
    `${indent}sha256 ${rubyString(asset.sha256)}`,
    '',
    `${indent}url ${versionedRubyString(asset.url, release)}`,
  ]
}

/** Render the cask that installs LeapMux Desktop on macOS. */
export function renderDesktopCask(release) {
  const names = homebrewNames(release.channel)
  return `${[
    ...GENERATED_NOTICE,
    `cask ${rubyString(names.desktop_cask)} do`,
    `  version ${rubyString(caskVersion(release))}`,
    ...downloadStanzas(release, 'desktop-macos-arm64-dmg', '  '),
    ...descriptionStanzas('LeapMux Desktop'),
    '',
    `  conflicts_with cask: ${rubyString(homebrewNames(otherChannel(release.channel)).desktop_cask)}`,
    '  depends_on arch: :arm64',
    '  depends_on :macos',
    '',
    '  app "LeapMux Desktop.app"',
    'end',
  ].join('\n')}\n`
}

/**
 * The directory that the archive of the `leapmux` binary extracts to: the name
 * of the archive without its extension. Homebrew keeps that directory for a
 * cask, so each `binary` stanza states it.
 */
function archiveDirectory(asset) {
  const directory = asset.name.replace(/\.tar\.gz$/, '')
  if (directory === asset.name)
    throw new Error(`The asset ${JSON.stringify(asset.name)} is no .tar.gz archive.`)
  return directory
}

/** Render the cask that installs the `leapmux` binary on macOS and Linux. */
export function renderCliCask(release) {
  const names = homebrewNames(release.channel)
  // The download and the commands of one platform: `leapmux`, its short name `lmx`, and, with
  // `companion`, the program `leapmux-computer-use` that a Worker needs for Computer tabs.
  // `requirement` is a stanza between them, in the order that `brew style` accepts.
  const platform = (role, indent, { requirement = [], companion = false } = {}) => {
    const program = name => versionedRubyString(`${archiveDirectory(release.assets[role])}/${name}`, release)
    // The archive link alone can outlive its target when Homebrew stages
    // the selected artifacts. Point both commands at the real executable.
    const cli = program(role === 'cli-macos-arm64-tar' ? 'LeapMux Service.app/Contents/MacOS/leapmux' : 'leapmux')
    return [
      ...downloadStanzas(release, role, indent),
      '',
      ...requirement.flatMap(stanza => [`${indent}${stanza}`, '']),
      `${indent}binary ${cli}`,
      `${indent}binary ${cli}, target: "lmx"`,
      ...(companion ? [`${indent}binary ${program('leapmux-computer-use')}`] : []),
    ]
  }
  return `${[
    ...GENERATED_NOTICE,
    `cask ${rubyString(names.cli_cask)} do`,
    `  version ${rubyString(caskVersion(release))}`,
    '',
    // Keep the complete service app and its helper in the versioned Caskroom directory.
    // Removing this cask must leave the desktop package and shared data intact.
    '  on_macos do',
    ...platform('cli-macos-arm64-tar', '    ', { requirement: ['depends_on arch: :arm64'] }),
    '  end',
    '  on_linux do',
    '    on_arm do',
    ...platform('cli-linux-arm64-tar', '      ', { companion: true }),
    '    end',
    '    on_intel do',
    ...platform('cli-linux-amd64-tar', '      ', { companion: true }),
    '    end',
    '  end',
    '',
    ...descriptionStanzas('LeapMux'),
    '',
    `  conflicts_with cask: ${rubyString(homebrewNames(otherChannel(release.channel)).cli_cask)}`,
    '',
    '  caveats <<~EOS',
    '    On macOS, LeapMux Service.app includes LeapMux Computer Use and stays in the Caskroom.',
    '    A LeapMux service that already runs keeps the version that started it.',
    '    After an upgrade, restart it:',
    '      leapmux down',
    '      leapmux up',
    '  EOS',
    'end',
  ].join('\n')}\n`
}

/** Render the README of the tap, with the install command of every channel. */
export function renderReadme() {
  const rows = CHANNELS.map((channel) => {
    const names = homebrewNames(channel)
    return `| ${channel} | \`brew install --cask ${names.tap}/${names.desktop_cask}\` | \`brew install ${names.tap}/${names.cli_cask}\` |`
  })
  return `${[
    '# LeapMux Homebrew tap',
    '',
    `The [Homebrew](https://brew.sh/) tap of [LeapMux](${HOMEPAGE}): a workspace`,
    'for a fleet of coding agents on machines you own.',
    '',
    '| Channel | LeapMux Desktop (macOS, Apple Silicon) | The `leapmux` binary (macOS and Linux) |',
    '|---|---|---|',
    ...rows,
    '',
    'A channel has files here from its first release on. LeapMux is pre-release',
    'software, so the stable channel can be empty.',
    '',
    `The release workflow of [${RELEASE_REPOSITORY}](https://github.com/${RELEASE_REPOSITORY})`,
    'generates every file of this repository after each release and each',
    'pre-release. Do not edit a file here, and do not open a pull request here.',
    `Report a problem in the [issues of ${RELEASE_REPOSITORY}](https://github.com/${RELEASE_REPOSITORY}/issues).`,
  ].join('\n')}\n`
}

/**
 * The issue form configuration of the tap. `brew` prints the issue list of a
 * tap beside each warning and each error of one of its casks, so the tap keeps
 * its issues on. The casks are generated, so a new issue belongs to the
 * repository that generates them: the form offers only that link.
 */
export function renderIssueConfig() {
  return `${[
    ...GENERATED_NOTICE,
    'blank_issues_enabled: false',
    'contact_links:',
    '  - name: Report a problem',
    `    url: https://github.com/${RELEASE_REPOSITORY}/issues`,
    `    about: The release workflow of ${RELEASE_REPOSITORY} generates this tap. Report a problem there.`,
  ].join('\n')}\n`
}

/** The newest release of each channel, in the order of CHANNELS. A list without a release is an error. */
function channelReleases(githubReleases) {
  return Object.values(newestReleases(githubReleases))
}

/**
 * The files of the tap, as `{ path: content }`: the README, the issue form
 * configuration, and the two casks of each channel that has a release. A
 * channel without a release contributes no file, so its files in the tap stay
 * as they are.
 */
export function renderTapFiles(githubReleases) {
  const files = {
    'README.md': renderReadme(),
    '.github/ISSUE_TEMPLATE/config.yml': renderIssueConfig(),
  }
  for (const release of channelReleases(githubReleases)) {
    const names = homebrewNames(release.channel)
    files[`Casks/${names.desktop_cask}.rb`] = renderDesktopCask(release)
    files[`Casks/${names.cli_cask}.rb`] = renderCliCask(release)
  }
  return files
}

/** The commit message of a tap update: the tag of each release that the files state. */
export function tapCommitMessage(githubReleases) {
  return `Update to ${channelReleases(githubReleases).map(release => release.tag).join(' and ')}`
}

const USAGE = 'usage: homebrew-tap.mjs render --out <tap directory> [--message <file>]'

/**
 * Parse the arguments of the `render` command. A strict parse refuses an unknown flag, and a flag
 * in the place of a value, such as `--out --message`.
 */
export function parseCliArgs(args) {
  const { values, positionals } = parseArgs({
    args,
    options: {
      out: { type: 'string' },
      message: { type: 'string' },
    },
    allowPositionals: true,
    strict: true,
  })
  if (positionals.length !== 1 || positionals[0] !== 'render')
    throw new Error(USAGE)
  if (!values.out)
    throw new Error('--out is required')
  return Object.fromEntries(Object.entries(values).map(([name, value]) => [
    name,
    resolve(value),
  ]))
}

/**
 * Read the releases, write the tap files into `out`, and write the commit message into the file
 * `message` when it is set. The function renders every file before the first write, so a failure
 * leaves the tap as it was.
 *
 * `token` must be a GitHub token: the tap is a published artifact, and an anonymous read can hit
 * the rate limit of a shared runner address.
 */
export async function renderTap({ out, message, token, request = fetch, log = console }) {
  const githubReleases = await readReleases({ token, request })
  const files = renderTapFiles(githubReleases)
  const commitMessage = tapCommitMessage(githubReleases)
  for (const [path, content] of Object.entries(files)) {
    const target = join(out, path)
    mkdirSync(dirname(target), { recursive: true })
    writeFileSync(target, content)
    log.log(`Wrote ${target}`)
  }
  if (message)
    writeFileSync(message, `${commitMessage}\n`)
  log.log(commitMessage)
}

if (import.meta.main) {
  const options = parseCliArgs(process.argv.slice(2))
  await renderTap({ ...options, token: process.env.GH_TOKEN || process.env.GITHUB_TOKEN || undefined })
}
