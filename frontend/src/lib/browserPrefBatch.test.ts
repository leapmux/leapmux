import { describe, expect, it } from 'vitest'
import { browserPrefBatchOpen, collectBrowserPrefChanges, openBrowserPrefBatch } from './browserPrefBatch'

describe('collectBrowserPrefChanges', () => {
  it('opens a batch for the body alone, and commits what the body collected', () => {
    const committed: unknown[] = []
    expect(browserPrefBatchOpen()).toBe(false)
    collectBrowserPrefChanges(() => {
      expect(browserPrefBatchOpen()).toBe(true)
      openBrowserPrefBatch()!.enterKeyMode = 'enter-sends'
    }, (changes) => {
      // The commit writes through the storage gateway, which refuses to work for an open batch.
      expect(browserPrefBatchOpen()).toBe(false)
      committed.push(changes)
    })
    expect(committed).toEqual([{ enterKeyMode: 'enter-sends' }])
  })

  it('commits the changes before a throw, and closes the batch', () => {
    const committed: unknown[] = []
    expect(() => collectBrowserPrefChanges(() => {
      openBrowserPrefBatch()!.enterKeyMode = 'cmd-enter-sends'
      throw new Error('the body failed')
    }, changes => committed.push(changes))).toThrow('the body failed')
    expect(committed).toEqual([{ enterKeyMode: 'cmd-enter-sends' }])
    expect(openBrowserPrefBatch()).toBeNull()
  })
})
