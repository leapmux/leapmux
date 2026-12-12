// @vitest-environment jsdom
import type { Locator, Page } from '@playwright/test'
import type { MockModelRequestRecord } from './mockModelScript'
import { Buffer } from 'node:buffer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { expectNoPDFSourceData, expectNoPDFSubmission, pdfApprovalButton, withPDFChildApprovals } from './pdfPathScenario'

function approvalPage() {
  function locator(read: (root: ParentNode) => Element[]): Locator {
    return {
      read,
      locator: (selector: string) => locator(root => read(root).flatMap(element => Array.from(element.querySelectorAll(selector)))),
      getByTestId: (id: string) => locator(root => read(root).flatMap(element => Array.from(element.querySelectorAll(`[data-testid="${id}"]`)))),
      filter: (options: { hasText?: string, has?: { read: typeof read } }) => locator(root => read(root).filter(element =>
        (options.hasText === undefined || element.textContent?.includes(options.hasText))
        && (options.has === undefined || options.has.read(element).length > 0),
      )),
      evaluateAll: async (evaluate: (elements: Element[], allowed: boolean) => boolean, allowed: boolean) => evaluate(read(document), allowed),
    } as unknown as Locator
  }
  return {
    locator: (selector: string) => locator(root => Array.from(root.querySelectorAll(selector))),
    getByTestId: (id: string) => locator(root => Array.from(root.querySelectorAll(`[data-testid="${id}"]`))),
  } as unknown as Page
}

function addApproval(owner: string, command: string, approved: () => void, selected = true) {
  const tile = document.createElement('div')
  tile.dataset.testid = 'tile'
  const tab = document.createElement('div')
  tab.dataset.testid = 'tab'
  tab.dataset.tabType = 'agent'
  tab.dataset.tabId = owner
  tab.setAttribute('aria-selected', String(selected))
  const panel = document.createElement('div')
  panel.dataset.testid = 'agent-editor-panel'
  panel.dataset.agentId = owner
  const banner = document.createElement('div')
  banner.dataset.testid = 'control-banner'
  banner.textContent = command
  const button = document.createElement('button')
  button.dataset.testid = 'control-allow-btn'
  vi.spyOn(button, 'getClientRects').mockImplementation(() => [
    { width: 10, height: 10 },
  ] as unknown as DOMRectList)
  button.addEventListener('click', () => {
    panel.remove()
    tile.remove()
    approved()
  })
  panel.append(banner, button)
  tile.append(tab)
  document.body.append(tile, panel)
}

afterEach(() => document.body.replaceChildren())

describe('withPDFChildApprovals', () => {
  it('allows only the expected operation in the owning editor', async () => {
    const page = approvalPage()
    const selected: string[] = []
    const { promise: work, resolve: finish } = deferred<void>()
    const record = (value: string) => () => {
      selected.push(value)
      finish()
    }
    addApproval('parent', 'read the PDF', record('parent'))
    addApproval('inactive', 'read the PDF', record('deselected'), false)
    addApproval('child', 'run an unrelated command', record('unrelated'))
    addApproval('child', 'read the PDF', record('PDF'))
    const allow = pdfApprovalButton(page, 'child', 'read the PDF')
    expect(await allow.evaluateAll(buttons => buttons.length)).toBe(1)
    expect(await pdfApprovalButton(page, 'inactive', 'read the PDF').evaluateAll(buttons => buttons.length)).toBe(0)
    await withPDFChildApprovals({ page }, () => work, allow, async () => finish())
    expect(selected).toEqual(['PDF'])
  })

  it('leaves the button alone when the operation settles while resolving its owner', async () => {
    const page = approvalPage()
    const approved = vi.fn()
    const { promise: work, resolve: finish } = deferred<void>()
    addApproval('child', 'read the PDF', approved)
    await withPDFChildApprovals({ page }, () => work, async () => {
      finish()
      await work
      return pdfApprovalButton(page, 'child', 'read the PDF')
    }, async () => finish())
    expect(approved).not.toHaveBeenCalled()
  })

  it('releases the operation when resolving the approval fails', async () => {
    const page = approvalPage()
    const { promise: work, resolve: finish } = deferred<void>()
    const failure = new Error('The child owner could not be read.')
    const release = vi.fn(async () => finish())
    await expect(withPDFChildApprovals({ page }, () => work, async () => {
      throw failure
    }, release)).rejects.toBe(failure)
    expect(release).toHaveBeenCalledOnce()
  })
})

function modelRequest(text: string): MockModelRequestRecord {
  return {
    protocol: 'openai-chat-completions',
    path: '/v1/chat/completions',
    body: {
      messages: [
        { role: 'user', content: text },
      ],
    },
  }
}

describe('expectNoPDFSubmission', () => {
  const marker = 'PDFINPUT-known'
  const root = String.raw`C:\work & study\.leapmux\uploads\pdfs`
  const read = { marker, root }
  const path = String.raw`${root}\abcd1234efgh5\001.pdf`
  const mapping = JSON.stringify({ name: 'copy.pdf', path })

  it.each([
    path,
    mapping,
    mapping.replaceAll('&', String.raw`\u0026`),
  ])('rejects a path without its prompt marker in a held or other owner request: %s', (text) => {
    expect(() => expectNoPDFSubmission([
      modelRequest('An earlier prompt.'),
      modelRequest(text),
    ], read))
      .toThrow('the request contains an unexpected PDF upload path')
  })

  it('rejects a prompt marker without a mapped path', () => {
    expect(() => expectNoPDFSubmission([
      modelRequest(marker),
    ], read)).toThrow()
  })

  it('accepts unrelated requests without a marker or mapped path', () => {
    expect(() => expectNoPDFSubmission([
      modelRequest('An earlier prompt.'),
    ], read)).not.toThrow()
  })
})

describe('expectNoPDFSourceData', () => {
  const files = [
    {
      source: '/fixtures/a/same.pdf',
      bytes: Buffer.from('first file'),
    },
    {
      source: '/fixtures/b/same.pdf',
      bytes: Buffer.from('second file'),
    },
  ]

  it.each(files)('rejects either source path and either inline payload: $source', (file) => {
    for (const text of [
      file.source,
      file.bytes.toString('base64'),
    ]) {
      expect(() => expectNoPDFSourceData(modelRequest(text), files))
        .toThrow('The PDF input leaked source data or the fixture path.')
    }
  })

  it('accepts two labels and mapped paths without either fixture path or payload', () => {
    const text = '/uploads/batch/001.pdf for same.pdf and /uploads/batch/002.pdf for same.pdf'
    expect(() => expectNoPDFSourceData(modelRequest(text), files)).not.toThrow()
  })
})
