// Put the models of the text recognition into computer/rust/models, where the
// build of the companion includes them (computer/rust/src/recognition).
//
// Command line:
// - no option: download each absent file.
// - `--check`: exit with 1 when a file is absent or differs. It downloads
//   nothing.
//
// computer/rust/models.sha256 pins each file. computer/rust/build.rs checks the
// files against the same pins, so a build never contains another model.
//
// The user cache keeps each download under the name of its digest. So each
// worktree of this machine, and each CI job that restores the
// recognition-models snapshot (scripts/cache-policy.mjs), downloads nothing.
import { createHash } from 'node:crypto'
import { constants, copyFileSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync } from 'node:fs'
import { homedir } from 'node:os'
import { basename, join, resolve } from 'node:path'
import process from 'node:process'
import { parseArgs } from 'node:util'
import { downloadFile } from './download.mjs'

const CRATE = resolve(import.meta.dirname, '..', 'computer', 'rust')

/** The pins of the models. */
export const PINS_FILE = join(CRATE, 'models.sha256')
/** The directory that the build of the companion reads. */
export const MODELS_DIR = join(CRATE, 'models')

// Each host gets this number of retries. The default of downloadFile is for a
// download with one host, and it waits for minutes.
const RETRIES_PER_HOST = 3

/** The user cache. The recognition-models snapshot has the same directory. */
export function defaultCacheDir(home = homedir()) {
  return join(home, '.cache', 'leapmux-recognition-models')
}

/** The pins of a pin file: one line for each model, with two or more spaces between its fields. */
export function parsePins(text) {
  const pins = text.split('\n')
    .map(line => line.trim())
    .filter(line => line !== '' && !line.startsWith('#'))
    .map((line) => {
      const [sha256, size, file, ...urls] = line.split(/ {2,}/)
      const isValid = /^[0-9a-f]{64}$/.test(sha256)
        && /^[1-9]\d*$/.test(size ?? '')
        && /^[\w.-]+$/.test(file ?? '')
        && urls.length > 0
        && urls.every(url => url.startsWith('https://') && URL.canParse(url))
      if (!isValid)
        throw new Error(`${basename(PINS_FILE)} has an invalid line: ${line}`)
      return { sha256, size: Number(size), file, urls }
    })
  if (pins.length === 0)
    throw new Error(`${basename(PINS_FILE)} pins no model.`)
  return pins
}

/** Reports whether the file at `path` is the pinned one. */
function isPinned(path, { sha256, size }) {
  let content
  try {
    content = readFileSync(path)
  }
  catch (error) {
    if (error.code === 'ENOENT')
      return false
    throw error
  }
  return content.length === size && createHash('sha256').update(content).digest('hex') === sha256
}

/** The pins whose file is absent in `directory`, or differs. */
export function missingModels(pins, directory) {
  return pins.filter(pin => !isPinned(join(directory, pin.file), pin))
}

/**
 * Download one model into the cache, from the first host that gives the pinned
 * file. A host that is offline, that lost the file, or that changed it counts
 * alike, and the error lists the reason of each one.
 */
async function downloadModel(pin, cacheDir, download) {
  const staging = mkdtempSync(join(cacheDir, 'download-'))
  const problems = []
  try {
    for (const url of pin.urls) {
      const file = join(staging, pin.file)
      try {
        await download(url, file, { retries: RETRIES_PER_HOST })
      }
      catch (error) {
        problems.push(error.message)
        continue
      }
      if (isPinned(file, pin)) {
        renameSync(file, join(cacheDir, pin.sha256))
        return
      }
      problems.push(`${url} gave another file than the pinned one.`)
    }
  }
  finally {
    rmSync(staging, { recursive: true, force: true })
  }
  throw new Error(`No host gave ${pin.file} of the text recognition:\n${problems.map(problem => `- ${problem}`).join('\n')}`)
}

/** Put each model that `directory` does not have into it. Returns the names of these files. */
export async function fetchModels({
  pins = parsePins(readFileSync(PINS_FILE, 'utf8')),
  directory = MODELS_DIR,
  cacheDir = defaultCacheDir(),
  download = downloadFile,
} = {}) {
  const missing = missingModels(pins, directory)
  mkdirSync(directory, { recursive: true })
  mkdirSync(cacheDir, { recursive: true })
  for (const pin of missing) {
    const cached = join(cacheDir, pin.sha256)
    if (!isPinned(cached, pin))
      await downloadModel(pin, cacheDir, download)
    // The rename shows a build that runs now either the old file or the complete
    // new one.
    const partial = join(directory, `${pin.file}.partial`)
    copyFileSync(cached, partial, constants.COPYFILE_FICLONE)
    renameSync(partial, join(directory, pin.file))
  }
  return missing.map(pin => pin.file)
}

if (import.meta.main) {
  const { values } = parseArgs({ options: { check: { type: 'boolean', default: false } } })
  if (values.check) {
    const missing = missingModels(parsePins(readFileSync(PINS_FILE, 'utf8')), MODELS_DIR)
    process.exitCode = missing.length === 0 ? 0 : 1
  }
  else {
    const files = await fetchModels()
    console.log(files.length === 0 ? 'The models of the text recognition are complete.' : `Added ${files.join(', ')}.`)
  }
}
