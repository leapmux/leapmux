import type { Page } from '@playwright/test'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { recordingLocator } from '~/test-support/fakeLocator'
import {
  EPISODE_HEADER_TOGGLE,
  jumpToOutlineEntry,
  jumpToOutlineEpisode,
  openOutline,
  OUTLINE,
  OUTLINE_ENTRY,
  OUTLINE_EPISODE,
  OUTLINE_EPISODE_TOGGLE,
} from './chatOutline'
import { visibleOnly } from './ui'

vi.mock('./ui', () => ({
  visibleOnly: vi.fn((locator: unknown) => locator),
}))

beforeEach(() => {
  vi.mocked(visibleOnly).mockImplementation(locator => locator)
})

describe('chatOutline helpers', () => {
  it('clicks the header toggle in openOutline when closed and skips it when already open', async () => {
    const log: string[] = []
    let open = false
    const page = {
      locator: (selector: string) => {
        if (selector === OUTLINE) {
          return {
            ...recordingLocator('outline', log, () => open),
            count: async () => (open ? 1 : 0),
          }
        }
        if (selector === EPISODE_HEADER_TOGGLE) {
          return {
            click: async () => {
              log.push('toggle:click')
              open = true
            },
          }
        }
        throw new Error(`Unexpected selector: ${selector}`)
      },
    } as unknown as Page

    await openOutline(page)
    expect(log).toEqual(['toggle:click', 'outline:to.be.visible'])

    log.length = 0
    await openOutline(page)
    expect(log).toEqual(['outline:to.be.visible'])
  })

  it('opens the outline and clicks the matching episode row in jumpToOutlineEpisode', async () => {
    const log: string[] = []
    let open = false
    const page = {
      locator: (selector: string) => {
        if (selector === OUTLINE) {
          return {
            ...recordingLocator('outline', log, () => open),
            count: async () => (open ? 1 : 0),
          }
        }
        if (selector === EPISODE_HEADER_TOGGLE) {
          return {
            click: async () => {
              log.push('toggle:click')
              open = true
            },
          }
        }
        if (selector === OUTLINE_EPISODE) {
          return {
            filter: ({ hasText }: { hasText: string }) => ({
              first: () => ({
                ...recordingLocator(`episode(${hasText})`, log, () => true),
                click: async () => { log.push(`episode(${hasText}):click`) },
              }),
            }),
          }
        }
        throw new Error(`Unexpected selector: ${selector}`)
      },
    } as unknown as Page

    await jumpToOutlineEpisode(page, 'Alpha')
    expect(log).toEqual([
      'toggle:click',
      'outline:to.be.visible',
      'episode(Alpha):to.be.visible',
      'episode(Alpha):click',
    ])
  })

  it('expands the current episode and clicks the matching role entry in jumpToOutlineEntry', async () => {
    const log: string[] = []
    let expanded = false
    const entryLocator = {
      ...recordingLocator('entry', log, () => true),
      click: async () => { log.push('entry:click') },
    }
    const outlineLocator = {
      ...recordingLocator('outline', log, () => true),
      count: async () => 1,
      locator: (selector: string) => {
        if (selector === `${OUTLINE_EPISODE}[data-current="true"]`) {
          return {
            first: () => ({
              count: async () => 1,
              locator: (parentSel: string) => {
                expect(parentSel).toBe('xpath=..')
                return {
                  locator: (toggleSel: string) => {
                    expect(toggleSel).toBe(OUTLINE_EPISODE_TOGGLE)
                    return {
                      count: async () => 1,
                      getAttribute: async () => (expanded ? 'true' : 'false'),
                      click: async () => {
                        log.push('chevron:click')
                        expanded = true
                      },
                    }
                  },
                }
              },
            }),
          }
        }
        if (selector === `${OUTLINE_ENTRY}[data-role="answer"]`) {
          return {
            nth: (n: number) => {
              log.push(`nth:${n}`)
              return entryLocator
            },
          }
        }
        throw new Error(`Unexpected selector: ${selector}`)
      },
    }
    const page = {
      locator: (selector: string) => {
        expect(selector).toBe(OUTLINE)
        return outlineLocator
      },
    } as unknown as Page

    await jumpToOutlineEntry(page, { role: 'answer' })
    expect(log).toEqual([
      'outline:to.be.visible',
      'chevron:click',
      'nth:0',
      'entry:to.be.visible',
      'entry:click',
    ])
  })
})
