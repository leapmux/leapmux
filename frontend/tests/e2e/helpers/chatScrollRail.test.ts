import type { Page } from '@playwright/test'
import type { ModelScript } from './modelScriptFixture'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { recordingLocator } from '~/test-support/fakeLocator'
import {
  RAIL,
  RAIL_FILLER_MESSAGE,
  RAIL_FILLER_PREVIEW,
  RAIL_MARK,
  scrollToMiddleAwayFromMarks,
  seedOverflowingConversation,
  THUMB,
} from './chatScrollRail'
import { settleFrames } from './frames'
import { sendScriptedTurn } from './scriptedTurn'
import { chatScrollContainer, visibleOnly, waitForAgentStarted } from './ui'

vi.mock('./frames', () => ({
  settleFrames: vi.fn(),
}))
vi.mock('./scriptedTurn', () => ({
  sendScriptedTurn: vi.fn(async () => 0),
}))
vi.mock('./ui', () => ({
  chatScrollContainer: vi.fn(),
  visibleOnly: vi.fn((locator: unknown) => locator),
  waitForAgentStarted: vi.fn(async () => {}),
}))

const script = {} as ModelScript

function seedingPage(log: string[], railShows = true): Page {
  vi.mocked(waitForAgentStarted).mockImplementation(async () => {
    log.push('started')
  })
  vi.mocked(sendScriptedTurn).mockImplementation(async (_page, _script, turn) => {
    log.push(`turn ${turn?.answer}`)
    return 0
  })
  return {
    locator: (selector: string) => {
      if (selector === RAIL)
        return recordingLocator('rail', log, () => railShows)
      if (selector === `${RAIL_MARK}[data-lane="reader"]`)
        return recordingLocator('readerMarks', log)
      throw new Error(`Unexpected selector: ${selector}`)
    },
  } as unknown as Page
}

beforeEach(() => {
  vi.mocked(sendScriptedTurn).mockReset()
  vi.mocked(waitForAgentStarted).mockReset()
  vi.mocked(chatScrollContainer).mockReset()
  vi.mocked(visibleOnly).mockImplementation(locator => locator)
})

describe('seedOverflowingConversation', () => {
  it('waits for startup, sends one filler turn per message, and requires the rail and reader marks', async () => {
    const log: string[] = []
    await seedOverflowingConversation(seedingPage(log), script, 2)
    expect(log).toEqual([
      'started',
      'turn ok',
      'turn ok',
      'rail:to.be.visible',
      'readerMarks:to.have.count=2',
    ])
    expect(vi.mocked(sendScriptedTurn).mock.calls.map(call => call[2])).toEqual([
      { prompt: RAIL_FILLER_MESSAGE, answer: 'ok' },
      { prompt: RAIL_FILLER_MESSAGE, answer: 'ok' },
    ])
  })

  it('prefixes each turn with its custom prompt when prompts are provided', async () => {
    const log: string[] = []
    await seedOverflowingConversation(seedingPage(log), script, 2, ['Alpha', 'Bravo'])
    expect(vi.mocked(sendScriptedTurn).mock.calls.map(call => call[2])).toEqual([
      { prompt: `Alpha. ${RAIL_FILLER_MESSAGE}`, answer: 'ok' },
      { prompt: `Bravo. ${RAIL_FILLER_MESSAGE}`, answer: 'ok' },
    ])
  })

  it('sends one message by default', async () => {
    const log: string[] = []
    await seedOverflowingConversation(seedingPage(log), script)
    expect(log).toEqual([
      'started',
      'turn ok',
      'rail:to.be.visible',
      'readerMarks:to.have.count=1',
    ])
  })

  it('fails with the overflow reason when the rail does not show', async () => {
    await expect(seedOverflowingConversation(seedingPage([], false), script)).rejects.toThrow('the conversation overflows, so the rail shows')
  })

  it.each([0, -1, 1.5])('refuses %s messages before it sends anything', async (messages) => {
    const log: string[] = []
    await expect(seedOverflowingConversation(seedingPage(log), script, messages)).rejects.toThrow(RangeError)
    expect(log).toEqual([])
  })
})

describe('scrollToMiddleAwayFromMarks', () => {
  it('wheels toward the middle and fails with distances when thumb centre is within 2 px of a mark', async () => {
    const wheel = vi.fn(async () => {})
    const move = vi.fn(async () => {})
    vi.mocked(chatScrollContainer).mockReturnValue({
      boundingBox: async () => ({ x: 0, y: 0, width: 400, height: 300 }),
      evaluate: async () => ({ maxScroll: 400, current: 400 }),
    } as never)

    const makePage = (markY: number) => ({
      mouse: { move, wheel },
      locator: (selector: string) => {
        if (selector === THUMB) {
          return {
            ...recordingLocator('thumb', []),
            boundingBox: async () => ({
              x: 380,
              y: 140,
              width: 16,
              height: 24,
            }),
          }
        }
        if (selector === RAIL_MARK) {
          return {
            count: async () => 1,
            nth: () => ({
              boundingBox: async () => ({
                x: 382,
                y: markY,
                width: 4,
                height: 3,
              }),
            }),
          }
        }
        throw new Error(`Unexpected selector: ${selector}`)
      },
    } as unknown as Page)

    // Thumb centre is 152. Mark centre at 151.5 -> dist 0.5 <= 2 -> throws with distance.
    await expect(scrollToMiddleAwayFromMarks(makePage(150))).rejects.toThrow(/0\.5px/)
    expect(wheel).toHaveBeenCalled()
    expect(vi.mocked(settleFrames).mock.invocationCallOrder.at(-1)).toBeGreaterThan(wheel.mock.invocationCallOrder.at(-1)!)

    // Mark centre at 81.5 -> dist 70.5 > 2 -> succeeds.
    await expect(scrollToMiddleAwayFromMarks(makePage(80))).resolves.toBeUndefined()
  })
})

describe('RAIL_FILLER_MESSAGE', () => {
  it('starts with the text that its lens row shows', () => {
    expect(RAIL_FILLER_MESSAGE.startsWith(RAIL_FILLER_PREVIEW)).toBe(true)
  })
})
