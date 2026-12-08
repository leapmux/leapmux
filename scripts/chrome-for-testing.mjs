export const CHROME_STORAGE_ORIGIN = 'https://storage.googleapis.com'
export const CHROME_ARCHIVE_BUCKET = 'chrome-for-testing-public'
export const CHROME_VERSION_PATTERN = /^\d+\.\d+\.\d+\.\d+$/

// Chrome for Testing also publishes win32, which no LeapMux release targets.
export const CHROME_PLATFORMS = [
  'linux-arm64',
  'linux64',
  'mac-arm64',
  'mac-x64',
  'win64',
]

/** The canonical archive objects, in platform order, for a validated version. */
export function chromeArchives(version) {
  return CHROME_PLATFORMS.map((platform) => {
    const name = `${version}/${platform}/chrome-${platform}.zip`
    const url = `${CHROME_STORAGE_ORIGIN}/${CHROME_ARCHIVE_BUCKET}/${name}`
    return { platform, name, url }
  })
}
