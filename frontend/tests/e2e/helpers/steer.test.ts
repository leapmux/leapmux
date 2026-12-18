// @vitest-environment jsdom
import type { Locator, Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentInputState } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { expectSteerAccepted, QUEUED_INPUT_ROW_TESTID, queuedInputRow, STEER_BUTTON_NAME, steerQueuedInput } from './steer'

class TestLocator {
  constructor(readonly elements: () => Element[]) {}

  filter(options: { hasText: string }) {
    return new TestLocator(() => this.elements().filter(element => element.textContent?.includes(options.hasText)))
  }

  getByRole(_role: string, options: { name: string }) {
    return new TestLocator(() => {
      const buttons = this.elements().flatMap(element => [
        ...element.querySelectorAll('button'),
      ])
      return buttons.filter(element => element.textContent === options.name)
    })
  }

  and(other: TestLocator) {
    return new TestLocator(() => {
      const matching = new Set(other.elements())
      return this.elements().filter(element => matching.has(element))
    })
  }

  async click() {
    const element = this.elements()[0]
    if (!(element instanceof HTMLElement))
      throw new TypeError('The test locator has no clickable element.')
    element.click()
  }
}

vi.mock('./ui', () => ({
  sendMessage: vi.fn(),
  assistantBubbles: vi.fn(),
}))
vi.mock('@playwright/test', () => ({
  expect: (locator: TestLocator) => ({
    toBeVisible: async () => expect(locator.elements().length).toBeGreaterThan(0),
    toHaveCount: async (count: number) => expect(locator.elements()).toHaveLength(count),
  }),
}))

afterEach(() => document.body.replaceChildren())

function createTestPage(): Page {
  return {
    getByTestId: (id: RegExp) => new TestLocator(() => [
      ...document.querySelectorAll('[data-testid]'),
    ]
      .filter(element => id.test(element.getAttribute('data-testid') ?? ''))),
    locator: (selector: string) => new TestLocator(() => [
      ...document.querySelectorAll(selector),
    ]),
  } as unknown as Page
}

describe('expectSteerAccepted', () => {
  it.each(['awaiting echo', 'removed', 'queued'] as const)('evaluates a row left %s', async (outcome) => {
    document.body.innerHTML = '<div data-testid="queued-input-test" data-input-state="1">Queued message</div>'
    const rowEl = document.querySelector('[data-testid="queued-input-test"]')!
    if (outcome === 'removed')
      rowEl.remove()
    else if (outcome === 'awaiting echo')
      rowEl.setAttribute('data-input-state', String(AgentInputState.AWAITING_ECHO))
    const page = createTestPage()
    const row: Locator = queuedInputRow(page, 'Queued message')
    const result = expectSteerAccepted(page, row)
    if (outcome === 'queued')
      await expect(result).rejects.toThrow('to have a length of +0')
    else
      await expect(result).resolves.toBeUndefined()
  })
})

describe('steerQueuedInput', () => {
  it.each(['awaiting echo', 'removed', 'queued'] as const)('checks the row after the click leaves it %s', async (outcome) => {
    document.body.innerHTML = '<div data-testid="queued-input-test" data-input-state="1">Queued message<button>Steer</button></div>'
    const row = document.querySelector('[data-testid="queued-input-test"]')!
    row.querySelector('button')!.addEventListener('click', () => {
      if (outcome === 'removed')
        row.remove()
      else if (outcome === 'awaiting echo')
        row.setAttribute('data-input-state', String(AgentInputState.AWAITING_ECHO))
    })
    const page = createTestPage()
    const result = steerQueuedInput(page, { message: 'Queued message', match: 'Queued message' })
    if (outcome === 'queued')
      await expect(result).rejects.toThrow('to have a length of +0')
    else
      await expect(result).resolves.toBeUndefined()
  })
})

describe('QUEUED_INPUT_ROW_TESTID', () => {
  it('matches only the row and excludes its sender and preview', () => {
    document.body.innerHTML = `
      <div data-testid="queued-input-abc123" data-input-state="1">
        <span data-testid="queue-sender-abc123">Alice</span>
        <span data-testid="queue-preview-abc123">Queued message</span>
      </div>`
    const matches = Array.from(document.querySelectorAll('[data-testid]'))
      .filter(element => QUEUED_INPUT_ROW_TESTID.test(element.getAttribute('data-testid')!))
    expect(matches).toEqual([document.body.firstElementChild])
  })

  it('matches a queued-input row test id', () => {
    expect(QUEUED_INPUT_ROW_TESTID.test('queued-input-abc123')).toBe(true)
  })

  // The row pattern drifted twice onto an unanchored form that matched more
  // than the row. The anchor is the fix, so it is pinned here.
  it('is anchored at the start of the test id', () => {
    expect(QUEUED_INPUT_ROW_TESTID.test('pre-queued-input-abc123')).toBe(false)
  })

  it('requires the dash that ends the row prefix', () => {
    expect(QUEUED_INPUT_ROW_TESTID.test('queued-input')).toBe(false)
    expect(QUEUED_INPUT_ROW_TESTID.test('queued-input-')).toBe(false)
    expect(QUEUED_INPUT_ROW_TESTID.test('queued-inputs-abc123')).toBe(false)
  })
})

describe('STEER_BUTTON_NAME', () => {
  // The helper finds the button by its role name. If the queue rewords the
  // action and this constant does not follow, the click finds nothing.
  it('is the name the input queue renders on its steer action', () => {
    const source = readFileSync(
      resolve(import.meta.dirname, '../../../src/components/chat/AgentInputQueue.tsx'),
      'utf8',
    )
    expect(source, `the input queue renders no "${STEER_BUTTON_NAME}" action`).toContain(`label="${STEER_BUTTON_NAME}"`)
  })
})
