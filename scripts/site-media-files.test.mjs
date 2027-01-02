// Every screenshot of LeapMux, clip, and poster comes from the site media
// generator (frontend/scripts/generate-site-media.ts and its site*.ts modules),
// which `task generate-site-media` runs. A media file that somebody made by
// hand shows a user interface that no later run reproduces, so it goes stale
// with the next change of the app, and nobody notices.
//
// The test reads the names that the generator writes from its source: the
// generator starts a Hub, a Worker, and a browser, so the test cannot run it.

import { readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

const ROOT = resolve(import.meta.dirname, '..')
const SCRIPTS_DIR = resolve(ROOT, 'frontend/scripts')
const CAPTURE_DIR = join(SCRIPTS_DIR, 'site-media')
// The entry and every module that it splits its captures into. A test file holds no capture.
const GENERATOR_FILES = [
  ...readdirSync(SCRIPTS_DIR)
    .filter(name => name === 'generate-site-media.ts' || (/^site[A-Z]\w*\.ts$/.test(name) && !name.endsWith('.test.ts')))
    .map(name => join(SCRIPTS_DIR, name)),
  ...readdirSync(CAPTURE_DIR)
    .filter(name => name.endsWith('.ts') && !name.endsWith('.test.ts'))
    .map(name => join(CAPTURE_DIR, name)),
].toSorted()
const GENERATOR = GENERATOR_FILES.map(path => readFileSync(path, 'utf8')).join('\n')
const IMAGES_DIR = resolve(ROOT, 'site/static/images/docs')
const VIDEOS_DIR = resolve(ROOT, 'site/static/videos/docs')
const CONTENT_DIR = resolve(ROOT, 'site/content')
const HOME_DATA = resolve(ROOT, 'site/data/home.yaml')
const THEMES = ['light', 'dark']

/** The names that the pages and the landing page show through one shortcode or data key. */
function usedNames(pattern) {
  const pages = readdirSync(CONTENT_DIR, { recursive: true })
    .filter(name => name.endsWith('.md'))
    .map(name => join(CONTENT_DIR, name))
  return new Set([
    ...pages,
    HOME_DATA,
  ].flatMap(path => Array.from(readFileSync(path, 'utf8').matchAll(pattern), match => match[1])))
}

/** The first capture group of each match, without duplicates, in order. */
function captures(pattern) {
  return [
    ...new Set([
      ...GENERATOR.matchAll(pattern),
    ].map(match => match[1])),
  ].toSorted()
}

// `snap(page, '<name>', theme, ...)` writes one screenshot, and
// `clipOutputs('<name>', theme)` gives the three files of one clip.
const SCREENSHOT_NAMES = captures(/\bsnap\(\s*\w+,\s*'([^']+)'/g)
const CLIP_NAMES = captures(/\bclipOutputs\(\s*'([^']+)'/g)

// The browser cannot draw the macOS permission dialogs. Keep a specific
// list so that the test still rejects unrelated or incomplete manual captures.
const MAC_SETTINGS = ['fda-choice', 'fda-warnings', 'fda-granted', 'dialog', 'recent', 'choice'].map(step => `settings-${step}`)
const expectedImages = [
  ...MAC_SETTINGS.flatMap(name => THEMES.map(theme => `${name}-${theme}.png`)),
  ...SCREENSHOT_NAMES.flatMap(name => THEMES.map(theme => `${name}-${theme}.png`)),
  ...CLIP_NAMES.flatMap(name => THEMES.map(theme => `${name}-poster-${theme}.png`)),
].toSorted()
const expectedVideos = CLIP_NAMES.flatMap(name => THEMES.flatMap(theme => [
  `${name}-${theme}.mp4`,
  `${name}-${theme}-2x.mp4`,
])).toSorted()

describe('the media files of the site', () => {
  it('finds the names that the generator writes', () => {
    // A generator that changes how it states a name must change the patterns above also.
    // Otherwise both lists are empty, and the two comparisons below report every file.
    expect(SCREENSHOT_NAMES.length).toBeGreaterThan(30)
    expect(CLIP_NAMES.length).toBeGreaterThan(3)
    for (const name of [
      ...SCREENSHOT_NAMES,
      ...CLIP_NAMES,
    ])
      expect(name, name).toMatch(/^[a-z0-9]+(?:-[a-z0-9]+)*$/)
  })

  it('gives every screenshot call and every clip call a name that the test can read', () => {
    // A name in a variable escapes the patterns, and its files then look hand-made.
    expect(GENERATOR.match(/\bsnap\(/g).length - 1).toBe(GENERATOR.match(/\bsnap\(\s*\w+,\s*'[^']+'/g).length)
    expect(GENERATOR.match(/\bclipOutputs\(/g).length - 1).toBe(GENERATOR.match(/\bclipOutputs\(\s*'[^']+'/g).length)
  })

  it('keeps a screenshot name apart from a clip name', () => {
    // Both write into one directory, and `<clip>-poster` must not meet a screenshot of that name.
    expect(SCREENSHOT_NAMES.filter(name => CLIP_NAMES.includes(name))).toEqual([])
    expect(SCREENSHOT_NAMES.filter(name => CLIP_NAMES.some(clip => name === `${clip}-poster`))).toEqual([])
  })

  it('writes no screenshot and no clip that no page shows', () => {
    // An image that a page dropped still costs each capture run, and nobody sees that it is out of date.
    const screenshots = usedNames(/\{\{<\s*screenshot\s[^>]*?src="([^"]+)"/g)
    const clips = new Set([
      ...usedNames(/\{\{<\s*video-clip\s[^>]*?src="([^"]+)"/g),
      ...usedNames(/^[ \t]*clip: "([^"]+)"/gm),
    ])
    expect([...SCREENSHOT_NAMES, ...MAC_SETTINGS].filter(name => !screenshots.has(name))).toEqual([])
    expect(CLIP_NAMES.filter(name => !clips.has(name))).toEqual([])
  })

  it('holds the generated images and both appearances of each native dialog', () => {
    expect(readdirSync(IMAGES_DIR).toSorted()).toEqual(expectedImages)
  })

  it('holds exactly the clips that the generator writes, each at both sizes', () => {
    expect(readdirSync(VIDEOS_DIR).toSorted()).toEqual(expectedVideos)
  })
})
