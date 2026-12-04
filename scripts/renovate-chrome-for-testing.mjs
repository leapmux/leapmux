import { once } from 'node:events'
import { createServer } from 'node:http'
import { CHROME_ARCHIVE_BUCKET, CHROME_STORAGE_ORIGIN, CHROME_VERSION_PATTERN, chromeArchives } from './chrome-for-testing.mjs'
import { readRegistryJson, registryFetch } from './renovate-registry.mjs'

const STABLE_FEED = 'https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json'
const DATASOURCE_PATH = '/chrome-for-testing'
const STORAGE_METADATA = new URL(`/storage/v1/b/${CHROME_ARCHIVE_BUCKET}/o/`, CHROME_STORAGE_ORIGIN)
const UTC_TIMESTAMP = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?Z$/

// Cloud Storage writes timeCreated in UTC. Date's round trip rejects dates
// such as February 30 that Date.parse would silently normalize.
function archiveCreationTime(value) {
  const match = typeof value === 'string' && UTC_TIMESTAMP.exec(value)
  if (!match)
    return null
  const [, seconds, fraction = ''] = match
  const millis = Date.parse(value)
  if (!Number.isFinite(millis) || new Date(millis).toISOString().slice(0, 19) !== seconds)
    return null
  // Normalize fractional seconds so sorting retains their order.
  return `${seconds}.${fraction.padEnd(9, '0')}Z`
}

/** Return the current Stable release with the creation time of its newest required archive. */
export async function readChromeForTestingRelease({ request = registryFetch } = {}) {
  const read = url => readRegistryJson(url, {
    request: (address, init) => request(address, { ...init, credentials: 'omit', redirect: 'error' }),
    description: 'Chrome for Testing metadata read',
  })
  const feed = await read(STABLE_FEED)
  const version = feed?.channels?.Stable?.version
  if (typeof version !== 'string' || !CHROME_VERSION_PATTERN.test(version))
    throw new Error('The Chrome for Testing Stable channel has no valid version.')
  const dates = await Promise.all(chromeArchives(version).map(async ({ name }) => {
    const url = new URL(encodeURIComponent(name), STORAGE_METADATA)
    url.searchParams.set('fields', 'bucket,name,timeCreated')
    const object = await read(url.href)
    const timestamp = archiveCreationTime(object?.timeCreated)
    if (object?.bucket !== CHROME_ARCHIVE_BUCKET || object.name !== name || !timestamp)
      throw new Error(`Invalid Chrome for Testing archive metadata for ${name}.`)
    return timestamp
  }))
  return {
    version,
    releaseTimestamp: dates.sort().at(-1),
  }
}

/** Serve only the public release metadata over a port owned by this runner. */
export async function serveChromeForTestingRelease(release) {
  const body = JSON.stringify({
    releases: [release],
  })
  const server = createServer((request, response) => {
    if (request.method !== 'GET' || request.url !== DATASOURCE_PATH) {
      response.writeHead(404).end()
      return
    }
    response.writeHead(200, { 'Content-Type': 'application/json' }).end(body)
  })
  const listening = once(server, 'listening')
  server.listen(0, '127.0.0.1')
  await listening
  return { server, port: server.address().port }
}

/** Construct the datasource URL from a runner-owned port, with a fixed host and path. */
export function chromeForTestingRegistryUrl(port) {
  if (typeof port !== 'string' || !/^[1-9]\d{0,4}$/.test(port) || Number(port) > 65535)
    throw new Error('The Chrome for Testing datasource port is invalid.')
  return `http://127.0.0.1:${port}${DATASOURCE_PATH}`
}
