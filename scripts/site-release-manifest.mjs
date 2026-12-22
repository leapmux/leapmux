// Writes the release manifest of the site: site/data/release.json.
//
// The site renders three things from this file, so that none of them can
// point at a download that the others do not know:
// - the download buttons and the download page (direct links, sizes, dates)
// - the `brew` commands
// - /releases/<channel>.txt and /releases/<tag>.txt, the indexes that
//   site/static/install.sh reads
//
// The manifest lists the newest release of each channel, and every release
// that is still on GitHub. A pre-release leaves
// GitHub after three newer ones (see the job prune-prereleases of
// .github/workflows/ci.yaml), so a manifest ages. The release workflows
// therefore publish the site again after each release and each pre-release.
//
// The manifest holds no timestamp: the same releases give the same bytes. The
// `site` task of Taskfile.yaml counts this file among its sources, so a
// timestamp would make every build of the site look out of date.
//
// Usage:
//   node scripts/site-release-manifest.mjs [--require] [--output <file>]
//
// The script reads GITHUB_TOKEN or GH_TOKEN, and makes an anonymous read
// without one. With --require, a read that fails ends the script with an
// error: the workflow that publishes the site passes it, because a published
// site with no manifest falls back to links to the release list. Without it,
// the script writes a manifest that states that no release is known, so that a
// developer without a network connection still builds the site.

import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import process from 'node:process'
import { parseArgs } from 'node:util'
import { ANONYMOUS } from './github-json.mjs'
import { homebrewNames } from './homebrew-tap.mjs'
import { defaultChannel, installableReleases, newestReleases, readReleases, RELEASE_REPOSITORY } from './release-assets.mjs'

const ROOT = resolve(import.meta.dirname, '..')
const DEFAULT_OUTPUT_PATH = resolve(ROOT, 'site/data/release.json')

export const MANIFEST_SCHEMA_VERSION = 1

/**
 * Build the manifest from the releases of the GitHub REST API.
 *
 * `available` states whether the site may render release data. Every release
 * entry holds the names of its two Homebrew casks, so that a template
 * never spells one.
 */
export function buildManifest(githubReleases) {
  const channels = Object.fromEntries(Object.entries(newestReleases(githubReleases)).map(([channel, release]) => [
    channel,
    {
      ...release,
      homebrew: homebrewNames(channel),
    },
  ]))
  return {
    schema_version: MANIFEST_SCHEMA_VERSION,
    available: true,
    repository: RELEASE_REPOSITORY,
    default_channel: defaultChannel(channels),
    channels,
    releases: installableReleases(githubReleases).releases,
  }
}

/**
 * The manifest of a build that could not read the releases. It holds no cause:
 * the warning of the build states that, and every failed read then writes the
 * same file, so a build without release data changes no source of the site.
 */
export function unavailableManifest() {
  return {
    schema_version: MANIFEST_SCHEMA_VERSION,
    available: false,
    repository: RELEASE_REPOSITORY,
  }
}

/** Read the releases and build the manifest. */
export async function readManifest({ token, request = fetch } = {}) {
  // `||` also reads an empty token as no token.
  return buildManifest(await readReleases({ token: token || ANONYMOUS, request }))
}

/**
 * Parse the command line. A strict parse refuses an unknown flag, and a flag in the place of a
 * value, such as `--output --require`.
 */
export function parseCliArgs(args) {
  const { values } = parseArgs({
    args,
    options: {
      require: { type: 'boolean', default: false },
      output: { type: 'string' },
    },
    strict: true,
  })
  if (values.output === '')
    throw new Error('--output needs a path.')
  return {
    require: values.require,
    outputPath: values.output === undefined
      ? DEFAULT_OUTPUT_PATH
      : resolve(values.output),
  }
}

/**
 * Write the manifest, and return it. A failed read throws when `require` is
 * set, and otherwise writes the manifest of a build without release data.
 */
export async function writeManifest({ require, outputPath, token, request, log = console }) {
  let manifest
  try {
    manifest = await readManifest({ token, request })
  }
  catch (error) {
    if (require)
      throw error
    log.warn(`No release data: ${error.message}. The site links to the release list of GitHub.`)
    manifest = unavailableManifest()
  }
  mkdirSync(dirname(outputPath), { recursive: true })
  writeFileSync(outputPath, `${JSON.stringify(manifest, null, 2)}\n`)
  return manifest
}

if (import.meta.main) {
  const options = parseCliArgs(process.argv.slice(2))
  const token = process.env.GITHUB_TOKEN || process.env.GH_TOKEN || undefined
  const manifest = await writeManifest({ ...options, token })
  if (manifest.available) {
    const summary = Object.values(manifest.channels).map(release => `${release.channel} ${release.tag}`).join(', ')
    console.log(`Wrote ${options.outputPath} (${summary}).`)
  }
}
