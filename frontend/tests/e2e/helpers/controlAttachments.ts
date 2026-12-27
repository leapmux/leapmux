import type { Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { basename } from 'node:path'
import { expect } from '@playwright/test'
import { CONTROL_ANSWER_ATTACHMENT_HEADING } from '../../../src/generated/contracts/control-answer'
import { escapeRegExp } from '../../../src/lib/regexp'
import { visibleOnly } from './ui'

/** Checks of the files that the user attaches to the answer of a control request. */

/** The parts of the composer around such a file, in their order on the page. */
const ANSWER_COMPOSER_PARTS = ['control-banner', 'attachment-strip', 'composer-editor']

/**
 * Require the visible composer to show the control banner, then the attachment strip, then the editor.
 * The read is not retried: call it after a pill shows, because the strip mounts with its first pill.
 */
export async function expectAttachmentStripBetweenBannerAndEditor(page: Page): Promise<void> {
  const parts = visibleOnly(page.getByTestId('composer-box'))
    .locator(ANSWER_COMPOSER_PARTS.map(testId => `[data-testid="${testId}"]`).join(', '))
  // A locator returns its elements in document order.
  expect(await parts.evaluateAll(elements => elements.map(element => element.getAttribute('data-testid'))))
    .toEqual(ANSWER_COMPOSER_PARTS)
}

/**
 * Extract the staged upload path for `filename` from plain text, JSON, or nested JSON.
 * Handles both POSIX paths (`/dir/.leapmux/uploads/<batch>/<name>`) and Windows paths
 * (`C:\dir\.leapmux\uploads\<batch>\<name>`, including JSON-escaped backslashes).
 */
export function findStagedUploadPath(text: string, filename: string): string | undefined {
  const escapedName = escapeRegExp(filename)
  const posixChar = '[^\\s"\'`<>\\\\]'
  const posixMatch = new RegExp(`/${posixChar}+/\\.leapmux/uploads/[a-z0-9]+/${escapedName}`).exec(text)?.[0]
  if (posixMatch !== undefined)
    return posixMatch

  const sep = '(?:\\\\+|/)'
  const winChar = '[^\\s"\'`<>]'
  const winMatch = new RegExp(`[A-Za-z]:${sep}${winChar}+?${sep}\\.leapmux${sep}uploads${sep}[a-z0-9]+${sep}${escapedName}`).exec(text)?.[0]
  return winMatch?.replaceAll(/\\+/gu, '\\')
}

/**
 * Require `text`, which an agent sent to the model, to list exactly one staged upload: a copy of the file at
 * `sourcePath`. The Worker saves each attachment of a control answer under `.leapmux/uploads/<batch>/` and puts the
 * path in the answer. `text` can also be JSON that holds the answer, so a quotation mark or escaped separator ends the path.
 */
export function expectStagedUpload(text: string, sourcePath: string): void {
  // The Worker writes "Attached files" for two or more files.
  expect(text).toContain(CONTROL_ANSWER_ATTACHMENT_HEADING.One)
  const name = basename(sourcePath)
  const stagedPath = findStagedUploadPath(text, name)
  if (stagedPath === undefined)
    throw new Error(`The text lists no staged upload of ${name}: ${text}`)
  expect(readFileSync(stagedPath).equals(readFileSync(sourcePath)), `${stagedPath} holds the bytes of ${sourcePath}`).toBe(true)
}

/**
 * Require the transcript row that shows an answer to state the attached file by its name. `words` identifies the row.
 * The answer that the agent received holds an instruction and the path instead, which no row may show, the row of a
 * refused tool call included.
 */
export async function expectAnswerRowNamesFile(page: Page, words: string, filename: string): Promise<void> {
  const rows = visibleOnly(page.getByTestId('message-content'))
  await expect(rows.filter({ hasText: words }).filter({ hasText: filename }).last()).toBeVisible()
  await expect(rows.filter({ hasText: CONTROL_ANSWER_ATTACHMENT_HEADING.One })).toHaveCount(0)
  await expect(rows.filter({ hasText: '.leapmux/uploads/' })).toHaveCount(0)
}
