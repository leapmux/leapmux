// Renders the Homebrew tap of LeapMux (https://github.com/leapmux/homebrew-tap)
// from the releases of the repository.
//
// The tap holds one cask and one formula for each channel:
//
//   channel      cask (LeapMux Desktop)         formula (the leapmux binary)
//   stable       leapmux-desktop                leapmux
//   prerelease   leapmux-desktop-prerelease     leapmux-prerelease
//
// .github/workflows/update-homebrew-tap.yaml runs this script after each
// successful release and each successful pre-release, and pushes the result.
// A pre-release leaves GitHub after three newer ones (see the prune step of
// .github/workflows/ci.yaml), so a file of the tap that nobody updated would
// point at a deleted download.
//
// The channel suffix is `-prerelease` for the cask and for the formula.
// `@prerelease` is no alternative for the formula: Homebrew derives the Ruby
// class of a formula from its name, and it maps `@` only before a digit
// (`leapmux@1` gives `LeapmuxAT1`, `leapmux@prerelease` gives the invalid
// constant `Leapmux@prerelease`). One suffix for both keeps the names
// predictable.
//
// Usage:
//   node scripts/homebrew-tap.mjs render --releases <releases.json> --out <tap directory> [--message <file>]
//
// `releases.json` is the release list of the GitHub REST API, as
// `gh api 'repos/leapmux/leapmux/releases?per_page=100'` prints it. The script
// renders the newest release of each channel, and not one given release. A
// workflow run that starts late, or that somebody runs again, therefore writes
// the same files as the newest run, and it cannot move the tap back to an
// older release. `--message` gives a file that receives the commit message.

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { CHANNELS, newestReleases, RELEASE_REPOSITORY } from './release-assets.mjs'

/** The tap as `brew` spells it, and the repository that holds it. */
export const HOMEBREW_TAP = 'leapmux/tap'
export const HOMEBREW_TAP_REPOSITORY = 'leapmux/homebrew-tap'

const HOMEPAGE = 'https://leapmux.dev/'
const DESCRIPTION = 'Run a fleet of coding agents on machines you own'
const CHANNEL_SUFFIX = { stable: '', prerelease: '-prerelease' }
const GENERATED_NOTICE = [
  `# The release workflow of ${RELEASE_REPOSITORY} generates this file with`,
  '# scripts/homebrew-tap.mjs. Do not edit it: the next release overwrites it.',
]

/** The cask and the formula of a channel, by name. */
export function homebrewNames(channel) {
  if (!CHANNELS.includes(channel))
    throw new Error(`Unknown channel ${JSON.stringify(channel)}.`)
  const suffix = CHANNEL_SUFFIX[channel]
  return { tap: HOMEBREW_TAP, cask: `leapmux-desktop${suffix}`, formula: `leapmux${suffix}` }
}

/** The Ruby class that Homebrew expects for a formula name. */
export function formulaClassName(name) {
  if (!/^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$/.test(name))
    throw new Error(`Formula name ${JSON.stringify(name)} cannot become a Ruby class.`)
  return name.split('-').map(part => part[0].toUpperCase() + part.slice(1)).join('')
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

function formulaVersion(release) {
  return release.build
    ? `${release.version}.${release.build.replace('-', '')}`
    : release.version
}

/** The other channel's name: both install the same files, so they conflict. */
function otherChannel(channel) {
  return CHANNELS.find(candidate => candidate !== channel)
}

/** Render the cask that installs LeapMux Desktop on macOS. */
export function renderCask(release) {
  const names = homebrewNames(release.channel)
  const dmg = release.assets['desktop-macos-arm64-dmg']
  return `${[
    ...GENERATED_NOTICE,
    `cask ${rubyString(names.cask)} do`,
    `  version ${rubyString(caskVersion(release))}`,
    `  sha256 ${rubyString(dmg.sha256)}`,
    '',
    `  url ${rubyString(dmg.url)},`,
    `      verified: ${rubyString(`github.com/${RELEASE_REPOSITORY}/`)}`,
    '  name "LeapMux Desktop"',
    `  desc ${rubyString(DESCRIPTION)}`,
    `  homepage ${rubyString(HOMEPAGE)}`,
    '',
    '  livecheck do',
    `    skip ${rubyString(`The release workflow of ${RELEASE_REPOSITORY} updates this cask.`)}`,
    '  end',
    '',
    `  conflicts_with cask: ${rubyString(homebrewNames(otherChannel(release.channel)).cask)}`,
    '  depends_on arch: :arm64',
    '',
    '  app "LeapMux Desktop.app"',
    'end',
  ].join('\n')}\n`
}

/** Render the formula that installs the `leapmux` binary on macOS and Linux. */
export function renderFormula(release) {
  const names = homebrewNames(release.channel)
  const source = role => [
    `      url ${rubyString(release.assets[role].url)}`,
    `      sha256 ${rubyString(release.assets[role].sha256)}`,
  ]
  return `${[
    ...GENERATED_NOTICE,
    `class ${formulaClassName(names.formula)} < Formula`,
    `  desc ${rubyString(DESCRIPTION)}`,
    `  homepage ${rubyString(HOMEPAGE)}`,
    `  version ${rubyString(formulaVersion(release))}`,
    '  license "FSL-1.1-ALv2"',
    '',
    '  on_macos do',
    '    depends_on arch: :arm64',
    '',
    '    on_arm do',
    ...source('cli-macos-arm64-tar'),
    '    end',
    '  end',
    '',
    '  on_linux do',
    '    on_arm do',
    ...source('cli-linux-arm64-tar'),
    '    end',
    '    on_intel do',
    ...source('cli-linux-amd64-tar'),
    '    end',
    '  end',
    '',
    `  conflicts_with ${rubyString(homebrewNames(otherChannel(release.channel)).formula)}, because: "both install the \`leapmux\` binary"`,
    '',
    '  def install',
    '    bin.install "leapmux"',
    '    bin.install_symlink "leapmux" => "lmx"',
    '  end',
    '',
    '  def caveats',
    '    <<~EOS',
    '      A LeapMux service that already runs keeps the version that started it.',
    '      After an upgrade, restart it:',
    '        leapmux down',
    '        leapmux up',
    '    EOS',
    '  end',
    '',
    '  test do',
    '    assert_match "leapmux", shell_output("#{bin}/leapmux --help")',
    '  end',
    'end',
  ].join('\n')}\n`
}

/** Render the README of the tap, with the install command of every channel. */
export function renderReadme() {
  const rows = CHANNELS.map((channel) => {
    const names = homebrewNames(channel)
    return `| ${channel} | \`brew install --cask ${names.tap}/${names.cask}\` | \`brew install ${names.tap}/${names.formula}\` |`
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

/** The newest release of each channel, in the order of CHANNELS. A list without a release is an error. */
function channelReleases(githubReleases) {
  const releases = Object.values(newestReleases(githubReleases))
  if (releases.length === 0)
    throw new Error(`The repository ${RELEASE_REPOSITORY} has no release in any channel.`)
  return releases
}

/**
 * The files of the tap, as `{ path: content }`: the README, and the cask and
 * the formula of each channel that has a release. A channel without a release
 * contributes no file, so its files in the tap stay as they are.
 */
export function renderTapFiles(githubReleases) {
  const files = {
    'README.md': renderReadme(),
  }
  for (const release of channelReleases(githubReleases)) {
    const names = homebrewNames(release.channel)
    files[`Casks/${names.cask}.rb`] = renderCask(release)
    files[`Formula/${names.formula}.rb`] = renderFormula(release)
  }
  return files
}

/** The commit message of a tap update: the tag of each release that the files state. */
export function tapCommitMessage(githubReleases) {
  return `Update to ${channelReleases(githubReleases).map(release => release.tag).join(' and ')}`
}

const USAGE = 'usage: homebrew-tap.mjs render --releases <releases.json> --out <tap directory> [--message <file>]'
const CLI_FLAGS = ['--releases', '--out', '--message']

/** Parse the arguments of the `render` command. */
export function parseCliArgs(args) {
  const [command, ...rest] = args
  if (command !== 'render')
    throw new Error(USAGE)
  const options = {}
  for (let index = 0; index < rest.length; index += 2) {
    const flag = rest[index]
    const value = rest[index + 1]
    if (!CLI_FLAGS.includes(flag) || value === undefined)
      throw new Error(`unknown or incomplete argument: ${flag}`)
    options[flag.slice(2)] = resolve(value)
  }
  if (!options.releases || !options.out)
    throw new Error('both --releases and --out are required')
  return options
}

if (import.meta.main) {
  const options = parseCliArgs(process.argv.slice(2))
  const githubReleases = JSON.parse(readFileSync(options.releases, 'utf8'))
  if (!Array.isArray(githubReleases))
    throw new TypeError(`${options.releases} does not hold a release list.`)
  // Render everything before the first write, so that a failure leaves the tap as it was.
  const files = renderTapFiles(githubReleases)
  const message = tapCommitMessage(githubReleases)
  for (const [path, content] of Object.entries(files)) {
    const target = join(options.out, path)
    mkdirSync(dirname(target), { recursive: true })
    writeFileSync(target, content)
    console.log(`Wrote ${target}`)
  }
  if (options.message)
    writeFileSync(options.message, `${message}\n`)
  console.log(message)
}
