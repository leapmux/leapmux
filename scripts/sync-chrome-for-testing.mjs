// Pin the Chrome for Testing build that the Worker runs in its browser tabs.
//
// versions.env holds CHROME_FOR_TESTING_VERSION (Task loads it into the
// environment). This script checks that Chrome for Testing's known-good
// list gives the canonical archive URL of each platform, downloads each archive,
// and writes its SHA-256, its size, its platform, the version, and its URL to
// backend/internal/worker/browser/chrome-for-testing.sha256, one line per
// platform. The Worker embeds that file and installs only an archive that
// matches it, so the trust moves from each download to the reviewed pin
// change. `task sync-chrome-for-testing` runs this script, and the Renovate
// post-upgrade step runs that task on the branch that bumps the version.
//
// The script writes the file only after every platform's download succeeded,
// so a failed download never leaves a partial pin file.
import { createHash } from 'node:crypto'
import { createReadStream, mkdirSync, mkdtempSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { setTimeout as wait } from 'node:timers/promises'
import { CHROME_VERSION_PATTERN, chromeArchives } from './chrome-for-testing.mjs'
import { downloadFile } from './download.mjs'
import { parseRetryAfter, TRANSIENT_STATUSES } from './http-retry.mjs'

const KNOWN_GOOD_TIMEOUT_MS = 30 * 1000
const KNOWN_GOOD_RETRIES = 3
const KNOWN_GOOD_MAX_RETRY_DELAY_MS = 10 * 1000

/** The pin file that the Worker embeds. */
export const PIN_FILE = join(import.meta.dirname, '..', 'backend', 'internal', 'worker', 'browser', 'chrome-for-testing.sha256')

/** The list of every Chrome for Testing version with its downloads. */
export const KNOWN_GOOD_VERSIONS_URL = 'https://googlechromelabs.github.io/chrome-for-testing/known-good-versions-with-downloads.json'

/** The pinned version from the environment, or an error that says where it comes from. */
export function pinnedVersion(env = process.env) {
  const version = env.CHROME_FOR_TESTING_VERSION
  if (!version)
    throw new Error('CHROME_FOR_TESTING_VERSION is not set. Run this script through `task sync-chrome-for-testing`, which loads versions.env.')
  if (!CHROME_VERSION_PATTERN.test(version))
    throw new Error(`CHROME_FOR_TESTING_VERSION ${version} is not a four-part version.`)
  return version
}

/**
 * Verify that the known-good list gives exactly one canonical archive for
 * each required platform, and return the verified URLs in platform order.
 */
export function chromeDownloads(knownGood, version) {
  const entry = knownGood?.versions?.find(candidate => candidate.version === version)
  if (!entry)
    throw new Error(`Chrome for Testing lists no version ${version}.`)
  const downloads = entry.downloads?.chrome ?? []
  return chromeArchives(version).map(({ platform, url }) => {
    const matches = downloads.filter(download => download?.platform === platform)
    if (matches.length === 0)
      throw new Error(`Chrome for Testing ${version} has no chrome download for ${platform}.`)
    if (matches.length > 1)
      throw new Error(`Chrome for Testing ${version} has more than one chrome download for ${platform}.`)
    if (matches[0].url !== url)
      throw new Error(`The ${platform} download of Chrome for Testing ${version} does not use the canonical archive URL ${url}.`)
    return { platform, url }
  })
}

/** The pin file text: a header, then one `<sha256>  <size>  <platform>  <version>  <url>` line per pin. */
export function formatPins(pins) {
  const lines = [...pins]
    .sort((left, right) => left.platform.localeCompare(right.platform))
    .map(pin => `${pin.sha256}  ${pin.size}  ${pin.platform}  ${pin.version}  ${pin.url}`)
  return [
    '# The Chrome for Testing archive of each platform that the Worker installs:',
    '# <sha256>  <size>  <platform>  <version>  <url>. The Worker embeds this file',
    '# and refuses an archive that differs. `task sync-chrome-for-testing` rewrites',
    '# it for CHROME_FOR_TESTING_VERSION in versions.env.',
    ...lines,
    '',
  ].join('\n')
}

async function sha256OfFile(path) {
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(path))
    hash.update(chunk)
  return hash.digest('hex')
}

async function fetchKnownGood(fetchImpl, {
  retries = KNOWN_GOOD_RETRIES,
  sleep = wait,
  now = Date.now,
} = {}) {
  for (let attempt = 0; ; attempt++) {
    let response
    try {
      response = await fetchImpl(KNOWN_GOOD_VERSIONS_URL, {
        redirect: 'error',
        credentials: 'omit',
        signal: AbortSignal.timeout(KNOWN_GOOD_TIMEOUT_MS),
      })
    }
    catch (error) {
      if (attempt >= retries)
        throw error
      await sleep(Math.min(1000 * 2 ** attempt, KNOWN_GOOD_MAX_RETRY_DELAY_MS))
      continue
    }
    if (response.ok)
      return response.json()
    await response.body?.cancel?.().catch(() => {})
    if (!TRANSIENT_STATUSES.has(response.status) || attempt >= retries)
      throw new Error(`Reading ${KNOWN_GOOD_VERSIONS_URL} failed with HTTP ${response.status}.`)
    const requested = parseRetryAfter(response.headers.get('retry-after'), now())
    const delayMs = requested === null
      ? Math.min(1000 * 2 ** attempt, KNOWN_GOOD_MAX_RETRY_DELAY_MS)
      : Math.min(requested, KNOWN_GOOD_MAX_RETRY_DELAY_MS)
    await sleep(delayMs)
  }
}

/**
 * Rewrite the pin file for the pinned version. Each archive is downloaded
 * through the retrying downloader, hashed, and removed. Nothing is written
 * unless every download succeeded.
 */
export async function syncChromeForTesting({
  env = process.env,
  file = PIN_FILE,
  download = downloadFile,
  fetchImpl = fetch,
  scratchRoot = join(import.meta.dirname, '..', '.tmp'),
  log = console.log,
  sleep = wait,
  now = Date.now,
} = {}) {
  const version = pinnedVersion(env)
  const rows = chromeDownloads(await fetchKnownGood(fetchImpl, { sleep, now }), version)
  mkdirSync(scratchRoot, { recursive: true })
  const scratch = mkdtempSync(join(scratchRoot, 'chrome-for-testing-'))
  const pins = []
  try {
    for (const row of rows) {
      log(`Hashing Chrome for Testing ${version} ${row.platform}.`)
      const path = join(scratch, `${row.platform}.zip`)
      await download(row.url, path, { followRedirects: false, fetchImpl, log })
      pins.push({
        ...row,
        version,
        size: statSync(path).size,
        sha256: await sha256OfFile(path),
      })
      rmSync(path, { force: true })
    }
  }
  finally {
    rmSync(scratch, { recursive: true, force: true })
  }
  mkdirSync(dirname(file), { recursive: true })
  writeFileSync(file, formatPins(pins))
  return pins
}

if (import.meta.main) {
  try {
    await syncChromeForTesting()
  }
  catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
