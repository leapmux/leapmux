import type { Page } from '@playwright/test'
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { expectAttachmentStripBetweenBannerAndEditor, expectStagedUpload, findStagedUploadPath } from './controlAttachments'

/** A page whose visible composer shows these parts, in this order. */
function pageWithParts(testIds: string[]): Page {
  const elements = testIds.map(testId => ({ getAttribute: () => testId }))
  const locator = {
    filter: () => locator,
    locator: () => locator,
    evaluateAll: async (read: (elements: unknown[]) => unknown) => read(elements),
  }
  return { getByTestId: () => locator } as unknown as Page
}

describe('expectAttachmentStripBetweenBannerAndEditor', () => {
  it('accepts the banner, the strip, and the editor in this order', async () => {
    await expect(expectAttachmentStripBetweenBannerAndEditor(pageWithParts(['control-banner', 'attachment-strip', 'composer-editor']))).resolves.toBeUndefined()
  })

  it.each([
    ['the strip above the banner', ['attachment-strip', 'control-banner', 'composer-editor']],
    ['no strip', ['control-banner', 'composer-editor']],
  ])('refuses %s', async (_label, parts) => {
    await expect(expectAttachmentStripBetweenBannerAndEditor(pageWithParts(parts))).rejects.toThrow('control-banner')
  })
})

describe('expectStagedUpload', () => {
  let directory: string

  beforeEach(() => {
    const scratch = resolve(import.meta.dirname, '../../../../.tmp')
    mkdirSync(scratch, { recursive: true })
    directory = mkdtempSync(join(scratch, 'staged-upload-test-'))
  })

  afterEach(() => rmSync(directory, { recursive: true, force: true }))

  /** Writes one source file, and its copy where the Worker stages an upload. */
  function stagedFile() {
    const source = join(directory, 'notes.txt')
    writeFileSync(source, 'the notes')
    const batch = join(directory, '.leapmux', 'uploads', 'abc123def4567')
    mkdirSync(batch, { recursive: true })
    const staged = join(batch, 'notes.txt')
    copyFileSync(source, staged)
    return { source, staged, text: `See this.\n\nAttached file (read with your tools):\n- ${staged}` }
  }

  it('finds the path in a plain text, in JSON, and in JSON inside JSON', () => {
    const { source, text } = stagedFile()
    const json = JSON.stringify({ content: text })
    for (const body of [text, json, JSON.stringify({ body: json })])
      expect(() => expectStagedUpload(body, source)).not.toThrow()
  })

  it('extracts a Windows staged upload path from plain text, JSON, and nested JSON', () => {
    const staged = 'D:\\a\\leapmux\\leapmux\\.tmp\\staged-upload-test-W2o8WR\\.leapmux\\uploads\\abc123def4567\\notes.txt'
    const text = `See this.\n\nAttached file (read with your tools):\n- ${staged}`
    const json = JSON.stringify({ content: text })
    for (const body of [text, json, JSON.stringify({ body: json })])
      expect(findStagedUploadPath(body, 'notes.txt')).toBe(staged)
  })

  it('refuses a copy with other bytes', () => {
    const { source, staged, text } = stagedFile()
    writeFileSync(staged, 'other bytes')
    expect(() => expectStagedUpload(text, source)).toThrow('holds the bytes of')
  })

  it.each([
    ['another file name', (text: string) => text.replace('notes.txt', 'other.txt'), 'lists no staged upload of notes.txt'],
    ['no path', () => 'Attached file (read with your tools):', 'lists no staged upload of notes.txt'],
    ['the heading of two files', (text: string) => text.replace('Attached file', 'Attached files'), 'Attached file (read'],
  ])('refuses a text with %s', (_label, change, message) => {
    const { source, text } = stagedFile()
    expect(() => expectStagedUpload(change(text), source)).toThrow(message)
  })
})
