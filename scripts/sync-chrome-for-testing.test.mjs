import { createHash } from 'node:crypto'
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { CHROME_PLATFORMS } from './chrome-for-testing.mjs'
import { downloadFile } from './download.mjs'
import {
  chromeDownloads,
  formatPins,
  KNOWN_GOOD_VERSIONS_URL,
  PIN_FILE,
  pinnedVersion,
  syncChromeForTesting,
} from './sync-chrome-for-testing.mjs'
import { scratchDirectories } from './test-support.mjs'

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

const VERSION = '158.0.8127.107'

function url(platform, version = VERSION) {
  return `https://storage.googleapis.com/chrome-for-testing-public/${version}/${platform}/chrome-${platform}.zip`
}

// A trimmed copy of known-good-versions-with-downloads.json: one older
// version, and the pinned version with every platform that Chrome for
// Testing publishes, win32 included, plus a chromedriver download that the
// pin ignores.
const knownGood = {
  timestamp: '2026-12-03T00:00:00.000Z',
  versions: [
    {
      version: '157.0.8000.1',
      revision: '1',
      downloads: {
        chrome: [
          { platform: 'linux64', url: 'https://example.invalid/old.zip' },
        ],
      },
    },
    {
      version: VERSION,
      revision: '2',
      downloads: {
        chrome: [
          'win64',
          'linux64',
          'mac-x64',
          'win32',
          'mac-arm64',
          'linux-arm64',
        ]
          .map(platform => ({
            platform,
            url: url(platform),
          })),
        chromedriver: [
          { platform: 'linux64', url: 'https://example.invalid/chromedriver.zip' },
        ],
      },
    },
  ],
}

function withChromeDownloads(changeDownloads) {
  const feed = structuredClone(knownGood)
  const entry = feed.versions.find(candidate => candidate.version === VERSION)
  entry.downloads.chrome = changeDownloads(entry.downloads.chrome)
  return feed
}

function sha256(text) {
  return createHash('sha256').update(text).digest('hex')
}

describe('pinnedVersion', () => {
  it('reads CHROME_FOR_TESTING_VERSION', () => {
    expect(pinnedVersion({ CHROME_FOR_TESTING_VERSION: VERSION })).toBe(VERSION)
  })

  it('refuses an absent version and one that is not four parts', () => {
    expect(() => pinnedVersion({})).toThrow('task sync-chrome-for-testing')
    expect(() => pinnedVersion({ CHROME_FOR_TESTING_VERSION: '' })).toThrow('CHROME_FOR_TESTING_VERSION is not set')
    expect(() => pinnedVersion({ CHROME_FOR_TESTING_VERSION: '158.0' })).toThrow('four-part')
  })

  it('refuses a version with more than four parts or anything around them', () => {
    for (const version of [
      `${VERSION}.1`,
      `v${VERSION}`,
      `${VERSION}\n`,
      `${VERSION}-beta`,
      '158.0.8127.x',
    ])
      expect(() => pinnedVersion({ CHROME_FOR_TESTING_VERSION: version }), version).toThrow('is not a four-part version')
  })
})

describe('chromeDownloads', () => {
  it('keeps the chrome download of each supported platform, sorted by platform', () => {
    expect(chromeDownloads(knownGood, VERSION)).toEqual(
      [...CHROME_PLATFORMS].sort().map(platform => ({
        platform,
        url: url(platform),
      })),
    )
  })

  it('refuses a version that the list does not hold', () => {
    expect(() => chromeDownloads(knownGood, '1.2.3.4')).toThrow('lists no version 1.2.3.4')
  })

  it('refuses a version with no supported platform and a download that is not https', () => {
    const onlyWin32 = {
      versions: [
        {
          version: VERSION,
          downloads: {
            chrome: [
              {
                platform: 'win32',
                url: url('win32'),
              },
            ],
          },
        },
      ],
    }
    expect(() => chromeDownloads(onlyWin32, VERSION)).toThrow('has no chrome download')
    const plain = withChromeDownloads(downloads => downloads.map(download => download.platform === 'linux64'
      ? {
          ...download,
          url: url('linux64').replace('https://', 'http://'),
        }
      : download))
    expect(() => chromeDownloads(plain, VERSION)).toThrow('does not use the canonical archive URL')
  })

  it('refuses a list without the version, and a version without chrome downloads', () => {
    for (const list of [
      null,
      {},
      { versions: [] },
    ])
      expect(() => chromeDownloads(list, VERSION)).toThrow(`lists no version ${VERSION}`)
    for (const downloads of [
      undefined,
      {},
      { chrome: [] },
      {
        chromedriver: [
          {
            platform: 'linux64',
            url: url('linux64'),
          },
        ],
      },
    ]) {
      expect(() => chromeDownloads({
        versions: [
          { version: VERSION, downloads },
        ],
      }, VERSION)).toThrow('has no chrome download')
    }
  })

  it('refuses a download of a supported platform that has no URL', () => {
    const noURL = withChromeDownloads(downloads => downloads.map(download => download.platform === 'mac-arm64'
      ? { platform: 'mac-arm64' }
      : download))
    expect(() => chromeDownloads(noURL, VERSION)).toThrow('The mac-arm64 download of Chrome for Testing')
  })
})

describe('formatPins', () => {
  it('writes the header and one line per platform, sorted by platform', () => {
    const text = formatPins([
      {
        platform: 'win64',
        version: VERSION,
        url: url('win64'),
        size: 3,
        sha256: 'b'.repeat(64),
      },
      {
        platform: 'linux64',
        version: VERSION,
        url: url('linux64'),
        size: 12,
        sha256: 'a'.repeat(64),
      },
    ])
    // The header comes first, and the Worker skips each of its lines as a
    // comment.
    const header = formatPins([]).split('\n').slice(0, -1)
    expect(header.length).toBeGreaterThan(0)
    for (const line of header)
      expect(line).toStartWith('# ')
    expect(text.split('\n')).toEqual([
      ...header,
      `${'a'.repeat(64)}  12  linux64  ${VERSION}  ${url('linux64')}`,
      `${'b'.repeat(64)}  3  win64  ${VERSION}  ${url('win64')}`,
      '',
    ])
  })

  it('writes the header alone for no pin, and leaves its argument in its order', () => {
    expect(formatPins([])).toEndWith('in versions.env.\n')
    const pins = [
      {
        platform: 'win64',
        version: VERSION,
        url: url('win64'),
        size: 1,
        sha256: 'b'.repeat(64),
      },
      {
        platform: 'linux64',
        version: VERSION,
        url: url('linux64'),
        size: 2,
        sha256: 'a'.repeat(64),
      },
    ]
    formatPins(pins)
    expect(pins.map(pin => pin.platform)).toEqual(['win64', 'linux64'])
  })
})

describe('syncChromeForTesting', () => {
  it('hashes each archive and writes the pin file', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    const requested = []
    const pins = await syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      fetchImpl: async (address) => {
        expect(address).toBe(KNOWN_GOOD_VERSIONS_URL)
        return new Response(JSON.stringify(knownGood))
      },
      download: async (address, destination) => {
        requested.push(address)
        writeFileSync(destination, address)
      },
    })
    expect(requested).toEqual([...CHROME_PLATFORMS].sort().map(platform => url(platform)))
    expect(pins.map(pin => pin.sha256)).toEqual([...CHROME_PLATFORMS].sort().map(platform => sha256(url(platform))))
    // Each fake archive holds its own URL, so its size is the URL's length.
    expect(pins.map(pin => pin.size)).toEqual([...CHROME_PLATFORMS].sort().map(platform => url(platform).length))
    expect(pins.every(pin => pin.version === VERSION)).toBe(true)
    expect(readFileSync(file, 'utf8')).toBe(formatPins(pins))
    expect(readdirSync(dir), 'the scratch directory of the archives is gone').toEqual(['chrome-for-testing.sha256'])
  })

  it('creates the directory of the pin file and the scratch root', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'pins', 'chrome-for-testing.sha256')
    const logged = []
    await syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: join(dir, 'scratch'),
      log: line => logged.push(line),
      fetchImpl: async () => new Response(JSON.stringify(knownGood)),
      download: async (address, destination) => writeFileSync(destination, address),
    })
    expect(existsSync(file)).toBe(true)
    expect(readdirSync(join(dir, 'scratch'))).toEqual([])
    expect(logged).toEqual([...CHROME_PLATFORMS].sort().map(platform => `Hashing Chrome for Testing ${VERSION} ${platform}.`))
  })

  it('writes nothing when one download fails', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    await expect(syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      fetchImpl: async () => new Response(JSON.stringify(knownGood)),
      download: async (address, destination) => {
        if (address.includes('mac-x64'))
          throw new Error('Downloading failed with HTTP 503.')
        writeFileSync(destination, address)
      },
    })).rejects.toThrow('HTTP 503')
    expect(existsSync(file)).toBe(false)
    expect(readdirSync(dir), 'the scratch directory of the archives is gone').toEqual([])
  })

  it('keeps the old pin file when one download fails', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    writeFileSync(file, 'the old pins\n')
    await expect(syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      fetchImpl: async () => new Response(JSON.stringify(knownGood)),
      download: async (address, destination) => {
        if (address.includes('win64'))
          throw new Error('Downloading failed with HTTP 503.')
        writeFileSync(destination, address)
      },
    })).rejects.toThrow('HTTP 503')
    expect(readFileSync(file, 'utf8')).toBe('the old pins\n')
  })

  it.each([
    [
      'a missing platform',
      downloads => downloads.filter(download => download.platform !== 'win64'),
      /no chrome download for win64/,
    ],
    [
      'a duplicate platform',
      downloads => [
        ...downloads,
        {
          platform: 'linux64',
          url: url('linux64'),
        },
      ],
      /more than one chrome download for linux64/,
    ],
    [
      'a different archive URL',
      downloads => downloads.map(download => download.platform === 'linux64'
        ? { ...download, url: 'https://example.invalid/chrome-linux64.zip' }
        : download),
      /The linux64 download.*does not use the canonical archive URL/,
    ],
  ])('keeps the old pins and starts no download for %s', async (_case, changeDownloads, error) => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    writeFileSync(file, 'the old pins\n')
    const feed = withChromeDownloads(changeDownloads)
    const requested = []

    await expect(syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      fetchImpl: async () => new Response(JSON.stringify(feed)),
      download: async (address, destination) => {
        requested.push(address)
        writeFileSync(destination, 'archive bytes')
      },
    })).rejects.toThrow(error)

    expect(requested).toEqual([])
    expect(readFileSync(file, 'utf8')).toBe('the old pins\n')
    expect(readdirSync(dir)).toEqual(['chrome-for-testing.sha256'])
  })

  it('refuses a redirect before it can pin the replacement bytes', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    writeFileSync(file, 'the old pins\n')
    const replacement = 'https://example.invalid/replacement.zip'
    const requested = []

    await expect(syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      fetchImpl: async () => new Response(JSON.stringify(knownGood)),
      download: (address, destination, options) => downloadFile(address, destination, {
        ...options,
        log: () => {},
        retries: 0,
        fetchImpl: async (address, { redirect }) => {
          requested.push(address)
          if (redirect === 'follow') {
            requested.push(replacement)
            return new Response('replacement archive bytes')
          }
          return Response.redirect(replacement)
        },
      }),
    })).rejects.toThrow(/HTTP 302/)

    expect(requested).toEqual([
      url('linux-arm64'),
    ])
    expect(readFileSync(file, 'utf8')).toBe('the old pins\n')
    expect(readdirSync(dir)).toEqual(['chrome-for-testing.sha256'])
  })

  it('reads no list without a pinned version', async () => {
    let fetched = false
    await expect(syncChromeForTesting({
      env: {},
      file: join(scratch.create('chrome-pins'), 'pins'),
      log: () => {},
      fetchImpl: async () => {
        fetched = true
        return new Response(JSON.stringify(knownGood))
      },
      download: async () => {},
    })).rejects.toThrow('CHROME_FOR_TESTING_VERSION is not set')
    expect(fetched).toBe(false)
  })

  it('refuses a known-good list that does not load', async () => {
    const dir = scratch.create('chrome-pins')
    await expect(syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file: join(dir, 'pins'),
      scratchRoot: dir,
      log: () => {},
      sleep: async () => {},
      fetchImpl: async () => new Response('', { status: 500 }),
      download: async () => {
        throw new Error('no archive downloads after the list fails')
      },
    })).rejects.toThrow('HTTP 500')
    expect(existsSync(join(dir, 'pins'))).toBe(false)
  })

  it('forwards fetchImpl and log to the downloader', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    const logged = []
    const log = line => logged.push(line)
    const seenOptions = []
    const fetchImpl = async (address) => {
      if (address === KNOWN_GOOD_VERSIONS_URL)
        return new Response(JSON.stringify(knownGood))
      return new Response(`archive:${address}`)
    }
    const pins = await syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log,
      sleep: async () => {},
      fetchImpl,
      download: async (address, destination, options) => {
        seenOptions.push(options)
        expect(options?.fetchImpl).toBe(fetchImpl)
        expect(options?.log).toBe(log)
        expect(options?.followRedirects).toBe(false)
        await downloadFile(address, destination, { ...options, retries: 0 })
      },
    })
    expect(seenOptions).toHaveLength(CHROME_PLATFORMS.length)
    expect(pins.map(pin => pin.sha256)).toEqual(
      [...CHROME_PLATFORMS].sort().map(platform => sha256(`archive:${url(platform)}`)),
    )
    expect(logged).toEqual([...CHROME_PLATFORMS].sort().map(platform => `Hashing Chrome for Testing ${VERSION} ${platform}.`))
  })

  it('loads the known-good list with redirect error, omit credentials, timeout signal, and retries on transient failures', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    const seenInits = []
    const cancelled = []
    const delays = []
    let attempts = 0
    await syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      sleep: async ms => delays.push(ms),
      fetchImpl: async (_address, init) => {
        seenInits.push(init)
        attempts++
        if (attempts === 1) {
          return new Response(new ReadableStream({
            start(controller) {
              controller.enqueue(new TextEncoder().encode('transient'))
            },
            cancel() {
              cancelled.push('attempt-1')
            },
          }), { status: 503 })
        }
        if (attempts === 2)
          throw new TypeError('fetch failed')
        return new Response(JSON.stringify(knownGood))
      },
      download: async (address, destination) => writeFileSync(destination, address),
    })
    expect(attempts).toBe(3)
    expect(cancelled).toEqual(['attempt-1'])
    expect(delays).toHaveLength(2)
    for (const init of seenInits) {
      expect(init?.redirect).toBe('error')
      expect(init?.credentials).toBe('omit')
      expect(init?.signal).toBeInstanceOf(AbortSignal)
    }

    // Non-transient HTTP 404 fails immediately without retrying.
    let notFoundAttempts = 0
    await expect(syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file: join(dir, 'pins-404'),
      scratchRoot: dir,
      log: () => {},
      sleep: async () => {},
      fetchImpl: async () => {
        notFoundAttempts++
        return new Response('missing', { status: 404 })
      },
      download: async () => {},
    })).rejects.toThrow('HTTP 404')
    expect(notFoundAttempts).toBe(1)
  })

  it('streams and hashes multi-chunk archives larger than 128 KiB', async () => {
    const dir = scratch.create('chrome-pins')
    const file = join(dir, 'chrome-for-testing.sha256')
    const payloadSize = 192 * 1024 + 37
    const chunkSize = 16 * 1024
    const sortedPlatforms = [...CHROME_PLATFORMS].sort()
    const payloads = new Map(sortedPlatforms.map((platform, platformIndex) => {
      const bytes = new Uint8Array(payloadSize)
      for (let i = 0; i < payloadSize; i++)
        bytes[i] = (i * 31 + platformIndex * 17) & 0xFF
      return [
        url(platform),
        bytes,
      ]
    }))

    const pins = await syncChromeForTesting({
      env: { CHROME_FOR_TESTING_VERSION: VERSION },
      file,
      scratchRoot: dir,
      log: () => {},
      sleep: async () => {},
      download: (address, destination, options) => downloadFile(address, destination, {
        ...options,
        retries: 0,
      }),
      fetchImpl: async (address) => {
        if (address === KNOWN_GOOD_VERSIONS_URL)
          return new Response(JSON.stringify(knownGood))
        const payload = payloads.get(address)
        expect(payload).toBeDefined()
        let offset = 0
        const response = new Response(new ReadableStream({
          pull(controller) {
            if (offset >= payload.byteLength) {
              controller.close()
              return
            }
            const end = Math.min(offset + chunkSize, payload.byteLength)
            controller.enqueue(payload.subarray(offset, end))
            offset = end
          },
        }))
        response.arrayBuffer = () => {
          throw new Error('must stream')
        }
        return response
      },
    })

    expect(pins.map(pin => pin.platform)).toEqual(sortedPlatforms)
    expect(pins.map(pin => pin.size)).toEqual(sortedPlatforms.map(() => payloadSize))
    expect(pins.map(pin => pin.sha256)).toEqual(
      sortedPlatforms.map(platform => sha256(payloads.get(url(platform)))),
    )
    expect(readFileSync(file, 'utf8')).toBe(formatPins(pins))
    expect(readdirSync(dir)).toEqual(['chrome-for-testing.sha256'])
  })
})

describe('PIN_FILE', () => {
  it('identifies the file that the Worker embeds', () => {
    expect(PIN_FILE.endsWith(join('backend', 'internal', 'worker', 'browser', 'chrome-for-testing.sha256'))).toBe(true)
  })

  it('pins every platform of the version in versions.env, as formatPins writes it', () => {
    // A version bump that skips `task sync-chrome-for-testing` fails here,
    // not in a Worker that refuses every archive of the new version.
    const versions = Object.fromEntries(readFileSync(join(import.meta.dirname, '..', 'versions.env'), 'utf8')
      .split('\n')
      .filter(line => /^[A-Z_][A-Z0-9_]*=/.test(line))
      .map(line => line.split(/=(.*)/s, 2)))
    const version = pinnedVersion(versions)
    const text = readFileSync(PIN_FILE, 'utf8')
    const pins = text.split('\n')
      .filter(line => line !== '' && !line.startsWith('#'))
      .map((line) => {
        const fields = line.split('  ')
        expect(fields, line).toHaveLength(5)
        const [sha256, size, platform, pinVersion, address] = fields
        return {
          sha256,
          size: Number(size),
          platform,
          version: pinVersion,
          url: address,
        }
      })
    expect(pins.map(pin => pin.platform).sort()).toEqual([...CHROME_PLATFORMS].sort())
    for (const pin of pins) {
      expect(pin.version, pin.platform).toBe(version)
      expect(pin.sha256, pin.platform).toMatch(/^[0-9a-f]{64}$/)
      expect(Number.isSafeInteger(pin.size) && pin.size > 0, pin.platform).toBe(true)
      expect(pin.url, pin.platform).toBe(url(pin.platform, version))
    }
    expect(text, 'the file is exactly what formatPins writes').toBe(formatPins(pins))
  })
})
