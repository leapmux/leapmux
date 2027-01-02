/** Helpers that read the artifacts of the active workspace through `leapmux artifact`. */

import type { Buffer } from 'node:buffer'
import type { CLIConfigDir } from './cli'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { runCLI, runCLIText } from './cli'
import { createTestDirectory } from './runDirectory'

/**
 * List all artifact IDs in the active workspace via `leapmux artifact list`. The specs of one run share the server, so
 * the library can hold more than one page.
 */
export async function listArtifactIds(cli: CLIConfigDir): Promise<string[]> {
  const ids: string[] = []
  let cursor: string | undefined
  do {
    const page = await runCLI(cli, [
      'artifact',
      'list',
      '--limit',
      '100',
      ...(cursor ? ['--cursor', cursor] : []),
    ]) as { artifacts?: Array<{ artifact_id?: string, artifactId?: string, id?: string }>, nextCursor?: string }
    for (const item of page.artifacts ?? []) {
      const id = item.artifact_id ?? item.artifactId ?? item.id
      if (id)
        ids.push(id)
    }
    cursor = page.nextCursor
  } while (cursor)
  return ids
}

/** Wait for a new artifact ID beyond `before` and download its raw bytes via `leapmux artifact get`. */
export async function waitForNewArtifactBytes(
  cli: CLIConfigDir,
  before: ReadonlySet<string>,
  label: string,
): Promise<{ artifactId: string, bytes: Buffer }> {
  let added = ''
  await expect.poll(async () => {
    const ids = await listArtifactIds(cli)
    added = ids.find(id => !before.has(id)) ?? ''
    return added
  }, { message: `new ${label} artifact is published` }).not.toBe('')
  const outDir = createTestDirectory('artifact-')
  const outPath = join(outDir, `${label}.bin`)
  await runCLIText(cli, ['artifact', 'get', added, '--output', outPath])
  return { artifactId: added, bytes: readFileSync(outPath) }
}
