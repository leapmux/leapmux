import type { CompletionSourceResult } from './types'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { deferred } from '~/test-support/async'
import { createCompletionController } from './controller'

describe('createCompletionController', () => {
  it('preserves active selection by stable item ID across late async updates and drops stale requestSeq responses', async () => {
    const req1 = deferred<CompletionSourceResult>()
    const req2 = deferred<CompletionSourceResult>()
    let call = 0

    await new Promise<void>((resolveTest, rejectTest) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const ctrl = createCompletionController({
              getTarget: () => ({}),
              resolve: ({ match }) => {
                call++
                if (call === 1) {
                  return {
                    items: [
                      { id: 'tab:1', trigger: 'mention', label: 'Agent 1', insertText: '[Agent 1](leapmux:agent/1) ' },
                      { id: 'tab:2', trigger: 'mention', label: 'Agent 2', insertText: '[Agent 2](leapmux:agent/2) ' },
                    ],
                  }
                }
                if (match.query === 'a')
                  return req1.promise
                return req2.promise
              },
            })

            ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: '', from: 0, to: 1 })
            ctrl.moveSelection(1) // highlights tab:2
            expect(ctrl.activeItem()?.id).toBe('tab:2')

            // Fire two async queries; resolve the second BEFORE the first.
            ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: 'a', from: 0, to: 2 })
            ctrl.updateMatch({ trigger: 'mention', prefix: '@', query: 'ag', from: 0, to: 3 })

            req2.resolve({
              items: [
                { id: 'file:new', trigger: 'mention', label: 'agent.ts', insertText: '[agent.ts](leapmux:file/agent.ts) ' },
                { id: 'tab:2', trigger: 'mention', label: 'Agent 2', insertText: '[Agent 2](leapmux:agent/2) ' },
              ],
            })
            await Promise.resolve()
            // Selection stayed pinned on tab:2 even though file:new prepended at index 0!
            expect(ctrl.activeItem()?.id).toBe('tab:2')
            expect(ctrl.activeIndex()).toBe(1)

            // Late resolution of stale req1 must be dropped.
            req1.resolve({
              items: [
                { id: 'stale', trigger: 'mention', label: 'Stale', insertText: 'stale' },
              ],
            })
            await Promise.resolve()
            expect(ctrl.items().map(i => i.id)).toEqual(['file:new', 'tab:2'])

            dispose()
            resolveTest()
          }
          catch (err) {
            dispose()
            rejectTest(err)
          }
        })()
      })
    })
  })

  it('keeps Enter passive on emoji/character triggers until arrowed and stays silently closed on zero matches', () => {
    createRoot((dispose) => {
      const ctrl = createCompletionController({
        getTarget: () => ({}),
        resolve: ({ match }) => {
          if (match.query === 'zzzz')
            return { items: [] }
          return {
            items: [{ id: 'emoji:laugh', trigger: 'emoji', label: ':laugh:', glyph: '😆', insertText: '😆' }],
          }
        },
      })

      ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'zzzz', from: 0, to: 5 })
      expect(ctrl.open()).toBe(false)

      ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'la', from: 0, to: 3 })
      expect(ctrl.open()).toBe(true)
      expect(ctrl.shouldEnterAccept()).toBe(false)

      ctrl.moveSelection(0)
      expect(ctrl.shouldEnterAccept()).toBe(true)

      ctrl.dismiss()
      expect(ctrl.open()).toBe(false)
      // Same token stays dismissed until edited/moved.
      ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'la', from: 0, to: 3 })
      expect(ctrl.open()).toBe(false)

      dispose()
    })
  })

  it('keeps emoji and character popovers closed while async resolution is pending with zero matches', async () => {
    const emojiPending = deferred<CompletionSourceResult>()
    const charPending = deferred<CompletionSourceResult>()
    const emojiFound = deferred<CompletionSourceResult>()

    await new Promise<void>((resolveTest, rejectTest) => {
      createRoot((dispose) => {
        void (async () => {
          try {
            const ctrl = createCompletionController({
              getTarget: () => ({}),
              resolve: ({ match }) => {
                if (match.trigger === 'emoji' && match.query === 'zzzz')
                  return emojiPending.promise
                if (match.trigger === 'character' && match.query === 'zzzz')
                  return charPending.promise
                return emojiFound.promise
              },
            })

            ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'zzzz', from: 0, to: 5 })
            expect(ctrl.loading()).toBe(true)
            expect(ctrl.open()).toBe(false)
            emojiPending.resolve({ items: [] })
            await Promise.resolve()
            expect(ctrl.open()).toBe(false)

            ctrl.updateMatch({ trigger: 'character', prefix: '&', query: 'zzzz', from: 0, to: 5 })
            expect(ctrl.loading()).toBe(true)
            expect(ctrl.open()).toBe(false)
            charPending.resolve({ items: [] })
            await Promise.resolve()
            expect(ctrl.open()).toBe(false)

            ctrl.updateMatch({ trigger: 'emoji', prefix: ':', query: 'la', from: 0, to: 3 })
            expect(ctrl.loading()).toBe(true)
            expect(ctrl.open()).toBe(false)
            emojiFound.resolve({
              items: [{ id: 'emoji:laugh', trigger: 'emoji', label: ':laugh:', glyph: '😆', insertText: '😆' }],
            })
            await Promise.resolve()
            expect(ctrl.open()).toBe(true)

            dispose()
            resolveTest()
          }
          catch (err) {
            dispose()
            rejectTest(err)
          }
        })()
      })
    })
  })
})
