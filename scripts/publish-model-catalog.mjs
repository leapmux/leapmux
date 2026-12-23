#!/usr/bin/env bun
// Write the model catalog that leapmux.dev publishes into the built site.
//
//   model-catalog.json.gz       the catalog that each Worker downloads
//   model-catalog-full.json.gz  the same catalog with the original records of the sources
//
// The published catalog is also the only record of earlier prices, so each run reads it first and continues it.
//
// A deployment replaces every file of the site. When a source does not answer, the script therefore writes the
// published files again, unchanged: without them, the deployment would delete the catalog of every Worker.
//
// Usage:
//   bun scripts/publish-model-catalog.mjs --out-dir DIR [--published-url URL]

import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { downloadBytes, fetchModelCatalog } from './fetch-model-catalog.mjs'
import { describeCatalog, generateModelCatalog, readCatalog } from './generate-model-catalog.mjs'

export const PUBLISHED_CATALOG_URL = 'https://leapmux.dev/models'
const CATALOG = 'model-catalog.json.gz'
const FULL_CATALOG = 'model-catalog-full.json.gz'
const RULES = fileURLToPath(new URL('model-catalog-rules.json', import.meta.url))

/** The published file, or undefined when the site does not have it yet. Another failure throws, to keep the history. */
async function published(url, file) {
  try {
    return await downloadBytes(`${url}/${file}`)
  }
  catch (error) {
    if (error.status === 404 || error.code === 'ENOENT')
      return undefined
    throw error
  }
}

export async function publishModelCatalog({ outDir, publishedUrl = PUBLISHED_CATALOG_URL, sourcesUrl = '', now, warn = () => {} }) {
  const last = await published(publishedUrl, CATALOG)
  if (last)
    readCatalog(last)
  else
    warn(`${publishedUrl} has no catalog yet, so the history of the prices starts now.`)
  mkdirSync(outDir, { recursive: true })
  const work = mkdtempSync(join(tmpdir(), 'model-catalog-'))
  try {
    const previous = join(work, CATALOG)
    if (last)
      writeFileSync(previous, last)
    await fetchModelCatalog({
      outDir: join(work, 'sources'),
      baseUrl: sourcesUrl,
      now,
    })
    return describeCatalog(generateModelCatalog({
      sources: join(work, 'sources'),
      rules: RULES,
      out: join(outDir, CATALOG),
      full: join(outDir, FULL_CATALOG),
      previous: last && previous,
    }))
  }
  catch (error) {
    const full = last && await published(publishedUrl, FULL_CATALOG)
    if (!full)
      throw error
    warn(`Published the last model catalog again. ${error.message}`)
    writeFileSync(join(outDir, CATALOG), last)
    writeFileSync(join(outDir, FULL_CATALOG), full)
    return `the last catalog again, version ${readCatalog(last).version}`
  }
  finally {
    rmSync(work, { recursive: true, force: true })
  }
}

if (import.meta.main) {
  const options = {}
  const argv = process.argv.slice(2)
  for (let i = 0; i < argv.length; i += 2)
    options[{ '--out-dir': 'outDir', '--published-url': 'publishedUrl' }[argv[i]] ?? 'unknown'] = argv[i + 1]
  if (!options.outDir || 'unknown' in options) {
    process.stderr.write('publish-model-catalog: usage: --out-dir DIR [--published-url URL]\n')
    process.exit(2)
  }
  try {
    // GitHub shows a line that starts with ::warning:: on the page of the run. It takes one line.
    const warn = message => process.stdout.write(`::warning title=Model catalog::${message.replaceAll('\n', ' ')}\n`)
    process.stdout.write(`publish-model-catalog: wrote ${await publishModelCatalog({ ...options, warn })}\n`)
  }
  catch (error) {
    process.stderr.write(`publish-model-catalog: ${error.message}\n`)
    process.exit(1)
  }
}
