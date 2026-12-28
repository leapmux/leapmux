import type { Editor } from '@milkdown/core'
import type { Ctx } from '@milkdown/ctx'
import type { Draft } from '~/lib/editor/draftPersistence'
import { editorViewCtx, serializerCtx } from '@milkdown/core'
import { Schema } from '@milkdown/prose/model'
import { batch, createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import {
  accountStorageKey,
  flushStorageWrites,
  onAsyncKeyInvalidated,
  PREFIX_EDITOR_DRAFT,
  setStorageAccountForTests,
  storageAccountId,
} from '~/lib/browserStorage'
import { clearDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { useTestStorage } from '~/test-support/persistentStorage'
import { createDraftSession, createDraftSwapper, readDraftFromEditor } from './draftManagement'

// Drafts are on the ASYNCHRONOUS storage tier -- arbitrary user prose, so the
// family is unbounded and deliberately unmirrored. These swaps therefore reach
// a real database.
useTestStorage()

describe('createDraftSwapper', () => {
  it('applies the draft saved under the key it was given', async () => {
    saveDraft('agent-a', 'the first document', 4)
    await flushStorageWrites()

    const applied: Draft[] = []
    await createDraftSwapper()('agent-a', draft => applied.push(draft))

    expect(applied).toEqual([
      { content: 'the first document', cursor: 4 },
    ])
  })

  it('applies an empty document for a key that has no saved draft', async () => {
    const applied: Draft[] = []
    await createDraftSwapper()('agent-never-typed-in', draft => applied.push(draft))

    expect(applied).toEqual([
      { content: '', cursor: -1 },
    ])
  })

  // A null key is "no draft to restore" -- a control request with no draft
  // scope. It must still clear the outgoing document rather than leave the
  // previous key's prose on screen.
  it('applies an empty document for a null key, without a read', async () => {
    const applied: Draft[] = []
    await createDraftSwapper()(null, draft => applied.push(draft))

    expect(applied).toEqual([
      { content: '', cursor: -1 },
    ])
  })

  // THE GUARD. Two swaps in flight at once is the ordinary case for a user who
  // clicks through tabs faster than a read completes. Without the token the
  // reads land in whatever order the database answers, and the LOSER can be the
  // one that runs last -- installing the outgoing key's prose over the document
  // the user is now looking at, under a key that no longer matches it.
  it('ignores a read that a newer swap superseded', async () => {
    saveDraft('agent-a', 'the older document', 1)
    saveDraft('agent-b', 'the newer document', 2)
    await flushStorageWrites()

    const swap = createDraftSwapper()
    const applied: string[] = []
    // Started together, so both reads are in flight before either resolves.
    await Promise.all([
      swap('agent-a', draft => applied.push(draft.content)),
      swap('agent-b', draft => applied.push(draft.content)),
    ])

    expect(applied).toEqual(['the newer document'])
  })

  // The null arm takes no `await`, so it applies inside the caller's own turn
  // -- ahead of any read still in flight. It must still claim the token: a
  // control request with no draft scope arriving during a swap is exactly how
  // the outgoing key's prose would land in an editor that should be empty.
  it('lets a null key supersede a read that is still in flight', async () => {
    saveDraft('agent-a', 'the outgoing document', 1)
    await flushStorageWrites()

    const swap = createDraftSwapper()
    const applied: string[] = []
    await Promise.all([
      swap('agent-a', draft => applied.push(draft.content)),
      swap(null, draft => applied.push(draft.content)),
    ])

    expect(applied).toEqual([''])
  })

  // Each editor owns its own swapper, so one editor's swap must not cancel
  // another's. A token shared at module scope would make two open composers
  // silently blank each other.
  it('keeps two editors\' swaps independent', async () => {
    saveDraft('agent-a', 'left composer', 1)
    saveDraft('agent-b', 'right composer', 2)
    await flushStorageWrites()

    const left = createDraftSwapper()
    const right = createDraftSwapper()
    const applied: string[] = []
    await Promise.all([
      left('agent-a', draft => applied.push(draft.content)),
      right('agent-b', draft => applied.push(draft.content)),
    ])

    expect(applied.sort()).toEqual(['left composer', 'right composer'])
  })
})

describe('readDraftFromEditor', () => {
  it('treats multiple empty paragraphs as empty instead of a serialized HTML break', () => {
    const schema = new Schema({
      nodes: {
        doc: { content: 'block*' },
        paragraph: { content: 'inline*', group: 'block' },
        text: { group: 'inline' },
      },
    })
    const doc = schema.node('doc', null, [
      schema.node('paragraph'),
      schema.node('paragraph'),
    ])
    const ctx = {
      get: (key: unknown) => {
        if (key === editorViewCtx) {
          return {
            state: {
              doc,
              selection: { from: 1 },
            },
          }
        }
        if (key === serializerCtx)
          return () => '<br />'
        throw new Error('The draft regression requested an unexpected editor value.')
      },
    } as unknown as Ctx
    const editor = {
      action: (run: (ctx: Ctx) => unknown) => run(ctx),
    } as unknown as Editor
    expect(readDraftFromEditor(editor)).toEqual({ content: '', cursor: 1 })
  })
})

describe('createDraftSession', () => {
  const fakeEditor = {} as Editor

  it('persists dirty outgoing drafts on key swap and notifies ready callbacks', async () => {
    saveDraft('agent-a', 'draft a', 2)
    saveDraft('agent-b', 'draft b', 5)
    await flushStorageWrites()

    const applied: Array<{ key: string | null, draft: Draft }> = []
    const saved: Array<{ key: string, dirty: boolean | undefined }> = []
    const readyKeys: Array<string | null> = []
    const changedKeys: Array<string | null> = []
    let beforeSwapCount = 0

    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const [draftKey, setDraftKey] = createSignal<string | undefined>('agent-a')
        const [active] = createSignal(true)
        let editor: Editor | undefined = fakeEditor

        const session = createDraftSession({
          getEditor: () => editor,
          getDraftKey: draftKey,
          isActive: active,
          getOnDraftKeyChanged: () => key => changedKeys.push(key),
          getOnDocumentDraftReady: () => key => readyKeys.push(key),
          onBeforeSwap: () => { beforeSwapCount++ },
          applyDraftToEditor: (_ed, draft) => {
            applied.push({ key: draftKey() ?? null, draft })
          },
          saveEditorDraft: (_ed, key, _meta, options) => {
            saved.push({ key, dirty: options?.dirty })
          },
        })

        void (async () => {
          try {
            const initial = await session.loadInitial('agent-a')
            await session.bindInitialMount(fakeEditor, 'agent-a', initial)
            session.finishInitialMount(false)
            session.markUserEdit()
            expect(session.getDocumentDraftKey()).toBe('agent-a')

            setDraftKey('agent-b')
            await Promise.resolve()

            expect(beforeSwapCount).toBe(1)
            expect(saved).toEqual([{ key: 'agent-a', dirty: true }])
            expect(applied).toEqual([{ key: 'agent-b', draft: { content: 'draft b', cursor: 5 } }])
            expect(session.currentKey()).toBe('agent-b')
            expect(changedKeys).toEqual(['agent-b'])
            expect(readyKeys).toEqual(['agent-b'])

            editor = undefined
            dispose()
            resolve()
          }
          catch (error) {
            dispose()
            reject(error)
          }
        })()
      })
    })
  })

  it('reloads a hidden peer-invalidated key on reactivation without writing stale prose back', async () => {
    saveDraft('agent-a', 'original', 1)
    await flushStorageWrites()

    const applied: Draft[] = []
    const saveSpy = vi.fn()
    const hideSpy = vi.fn()

    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const [draftKey] = createSignal<string | undefined>('agent-a')
        const [active, setActive] = createSignal(true)
        const session = createDraftSession({
          getEditor: () => fakeEditor,
          getDraftKey: draftKey,
          isActive: active,
          onHide: hideSpy,
          applyDraftToEditor: (_ed, draft) => applied.push(draft),
          saveEditorDraft: saveSpy,
        })

        void (async () => {
          try {
            const initial = await session.loadInitial('agent-a')
            await session.bindInitialMount(fakeEditor, 'agent-a', initial)
            session.finishInitialMount(false)

            setActive(false)
            expect(hideSpy).toHaveBeenCalledTimes(1)

            // Peer updates and invalidates agent-a while this editor stays hidden.
            saveDraft('agent-a', 'updated by peer', 6)
            await flushStorageWrites()
            const sender = new BroadcastChannel('leapmux:browser-storage')
            let delivered = false
            const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
              if (k === `${PREFIX_EDITOR_DRAFT}agent-a`)
                delivered = true
            })
            try {
              sender.postMessage({
                from: 'peer-tab-draft-session',
                changes: [{ k: accountStorageKey(storageAccountId()!, `${PREFIX_EDITOR_DRAFT}agent-a`), invalidate: true }],
              })
              await vi.waitFor(() => expect(delivered).toBe(true))
            }
            finally {
              stopProbe()
              sender.close()
            }

            expect(session.getDocumentDraftKey()).toBeUndefined()
            expect(session.persistForKey('agent-a')).toBe(false)

            setActive(true)
            await vi.waitFor(() => expect(applied).toEqual([{ content: 'updated by peer', cursor: 6 }]))

            expect(saveSpy).not.toHaveBeenCalled()
            expect(session.getDocumentDraftKey()).toBe('agent-a')
            dispose()
            resolve()
          }
          catch (error) {
            dispose()
            reject(error)
          }
        })()
      })
    })
  })

  it('skips saving stale key A and loads key B when reactivating and switching keys in one batch', async () => {
    saveDraft('agent-a', 'draft a', 1)
    saveDraft('agent-b', 'draft b', 2)
    await flushStorageWrites()

    const applied: string[] = []
    const saveSpy = vi.fn()

    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const [draftKey, setDraftKey] = createSignal<string | undefined>('agent-a')
        const [active, setActive] = createSignal(true)
        const session = createDraftSession({
          getEditor: () => fakeEditor,
          getDraftKey: draftKey,
          isActive: active,
          applyDraftToEditor: (_ed, draft) => applied.push(draft.content),
          saveEditorDraft: saveSpy,
        })

        void (async () => {
          try {
            const initial = await session.loadInitial('agent-a')
            await session.bindInitialMount(fakeEditor, 'agent-a', initial)
            session.finishInitialMount(false)

            setActive(false)
            clearDraft('agent-a')

            batch(() => {
              setActive(true)
              setDraftKey('agent-b')
            })
            await Promise.resolve()

            expect(saveSpy).not.toHaveBeenCalled()
            expect(applied).toEqual(['draft b'])
            expect(session.currentKey()).toBe('agent-b')
            dispose()
            resolve()
          }
          catch (error) {
            dispose()
            reject(error)
          }
        })()
      })
    })
  })

  it('blocks persistence after account change and flushes unscoped markdown on hide and dispose', async () => {
    const flushed: string[] = []
    const persistSpy = vi.fn()
    const saveSpy = vi.fn()

    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const [draftKey] = createSignal<string | undefined>('agent-a')
        const [active] = createSignal(true)
        const session = createDraftSession({
          getEditor: () => fakeEditor,
          getDraftKey: draftKey,
          isActive: active,
          readEditorDraft: () => ({ content: 'local text', cursor: 10 }),
          persistDraft: persistSpy,
          saveEditorDraft: saveSpy,
        })

        void (async () => {
          try {
            await session.bindInitialMount(fakeEditor, 'agent-a', { content: '', cursor: -1 })
            session.finishInitialMount(false)
            session.markUserEdit()

            expect(session.persistForKey('agent-other')).toBe(false)
            expect(session.persistForKey('agent-a')).toBe(true)
            expect(persistSpy).toHaveBeenCalledTimes(1)

            // Switch storage account — subsequent persistence must be refused.
            session.markUserEdit()
            setStorageAccountForTests('other-account')
            expect(session.getDocumentDraftKey()).toBeUndefined()
            expect(session.persistForKey('agent-a')).toBe(false)

            dispose()
            expect(saveSpy).not.toHaveBeenCalled()
            resolve()
          }
          catch (error) {
            dispose()
            reject(error)
          }
        })()
      })
    })

    // Unscoped editor (no draftKey) flushes via flushMarkdownFallback on hide.
    await new Promise<void>((resolve, reject) => {
      createRoot((dispose) => {
        const [draftKey] = createSignal<string | undefined>(undefined)
        const [active, setActive] = createSignal(true)
        const session = createDraftSession({
          getEditor: () => fakeEditor,
          getDraftKey: draftKey,
          isActive: active,
          flushMarkdownFallback: () => flushed.push('flushed'),
        })

        void (async () => {
          try {
            await session.bindInitialMount(fakeEditor, undefined, { content: '', cursor: -1 })
            session.finishInitialMount(false)
            session.markUserEdit()

            setActive(false)
            expect(flushed).toEqual(['flushed'])

            session.markUserEdit()
            session.dispose()
            expect(flushed).toEqual(['flushed', 'flushed'])
            // Second dispose is a no-op.
            session.dispose()
            expect(flushed).toEqual(['flushed', 'flushed'])
            dispose()
            resolve()
          }
          catch (error) {
            dispose()
            reject(error)
          }
        })()
      })
    })
  })
})
