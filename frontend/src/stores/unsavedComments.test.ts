import type { UnsavedCommentKey } from './unsavedComments'
import type { FileAttachment } from '~/components/chat/attachments'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { createUnsavedComment, createUnsavedComments, useUnsavedComment } from './unsavedComments'

const inTab = (tabId: string, subject?: string): UnsavedCommentKey => ({ kind: 'new', tabId, subject })
const editOf = (commentId: string, workerId = 'w-1'): UnsavedCommentKey => ({ kind: 'edit', workerId, commentId })

describe('the registry of unsaved comments', () => {
  /** One mounted component that shows the comment of `key`. */
  const mount = (registry: ReturnType<typeof createUnsavedComments> | undefined, key: () => UnsavedCommentKey | undefined) =>
    createRoot(dispose => ({ comment: useUnsavedComment<string>(registry, key), dispose }))
  const targetOf = (registry: ReturnType<typeof createUnsavedComments>, key: UnsavedCommentKey) => mount(registry, () => key).comment().target()

  it('keeps an open comment after its component goes away', () => {
    const registry = createUnsavedComments()
    const first = mount(registry, () => inTab('1'))
    first.comment().open('line 4')
    first.comment().setBody('Name this limit.')
    first.dispose()
    const second = mount(registry, () => inTab('1'))
    expect([second.comment().target(), second.comment().body()]).toEqual(['line 4', 'Name this limit.'])
    expect(targetOf(registry, inTab('2'))).toBeUndefined()
  })

  it('holds one comment for each subject of a tab, and none for an edit with the same ID', () => {
    const registry = createUnsavedComments()
    mount(registry, () => inTab('1', 'a')).comment().open('in a')
    mount(registry, () => inTab('1', 'b')).comment().open('in b')
    expect(targetOf(registry, inTab('1', 'a'))).toBe('in a')
    expect(targetOf(registry, inTab('1', 'b'))).toBe('in b')
    expect(targetOf(registry, inTab('1'))).toBeUndefined()
    expect(targetOf(registry, editOf('1'))).toBeUndefined()
  })

  it('shares one comment between two components, also when the first one goes away with an empty one', () => {
    const registry = createUnsavedComments()
    const [first, second] = [mount(registry, () => editOf('1')), mount(registry, () => editOf('1'))]
    first.dispose()
    second.comment().open('open')
    second.dispose()
    expect(targetOf(registry, editOf('1'))).toBe('open')
  })

  it('forgets a closed comment with its component', () => {
    const registry = createUnsavedComments()
    const { comment, dispose } = mount(registry, () => inTab('1'))
    const unsaved = comment()
    unsaved.open('line 4')
    unsaved.close()
    dispose()
    expect(mount(registry, () => inTab('1')).comment()).not.toBe(unsaved)
  })

  it('keeps a running request after its component goes away', async () => {
    const registry = createUnsavedComments()
    const { comment, dispose } = mount(registry, () => editOf('1'))
    const removal = deferred<void>()
    const done = comment().run(() => removal.promise, 'Failed to delete comment.')
    dispose()
    const second = mount(registry, () => editOf('1'))
    expect(second.comment().submitting()).toBe(true)
    removal.reject(new Error('The Worker is offline.'))
    expect(await done).toBe(false)
    expect([second.comment().submitting(), second.comment().error()]).toEqual([false, 'The Worker is offline.'])
  })

  it('follows its key, and holds its own text without a key or a registry', () => {
    const registry = createUnsavedComments()
    const [key, setKey] = createSignal<UnsavedCommentKey | undefined>(editOf('1'))
    const { comment } = mount(registry, key)
    const first = comment()
    first.open('first')
    setKey(editOf('1'))
    expect(comment()).toBe(first)
    setKey(editOf('2'))
    expect(comment().target()).toBeUndefined()
    setKey(editOf('1'))
    expect(comment().target()).toBe('first')
    setKey(undefined)
    comment().open('alone')
    expect(mount(undefined, () => editOf('1')).comment().target()).toBeUndefined()
  })

  it('ends the new comments of closed tabs, also in a component that is still there', () => {
    const registry = createUnsavedComments()
    const closed = mount(registry, () => inTab('closed', 'a'))
    closed.comment().open('gone')
    for (const key of [inTab('open'), editOf('closed')])
      mount(registry, () => key).comment().open('kept')
    registry.dropTabs(new Set(['closed', 'unknown']))
    expect(closed.comment().target()).toBeUndefined()
    expect(targetOf(registry, inTab('closed', 'a'))).toBeUndefined()
    expect(targetOf(registry, inTab('open'))).toBe('kept')
    expect(targetOf(registry, editOf('closed'))).toBe('kept')
  })

  it('leaves the comment of a new component alone when one from before the end goes away', () => {
    const registry = createUnsavedComments()
    const before = mount(registry, () => inTab('1'))
    registry.dropTabs(new Set(['1']))
    const after = mount(registry, () => inTab('1'))
    before.dispose()
    after.comment().open('kept')
    expect(targetOf(registry, inTab('1'))).toBe('kept')
  })

  it('ends the edits of deleted comments, and leaves the same IDs of another Worker alone', () => {
    const registry = createUnsavedComments()
    for (const key of [editOf('1'), editOf('2'), editOf('3'), editOf('1', 'w-2'), inTab('1')])
      mount(registry, () => key).comment().open('kept')
    registry.dropEdits('w-1', ['1', '2'])
    expect([editOf('1'), editOf('2'), editOf('3'), editOf('1', 'w-2'), inTab('1')].map(key => targetOf(registry, key)))
      .toEqual([undefined, undefined, 'kept', 'kept', 'kept'])
  })

  it('drops everything with the data of the account', () => {
    const registry = createUnsavedComments()
    mount(registry, () => inTab('1')).comment().open('line 4')
    mount(registry, () => editOf('1')).comment().open('true')
    registry.clear()
    expect([targetOf(registry, inTab('1')), targetOf(registry, editOf('1'))]).toEqual([undefined, undefined])
  })
})

describe('an unsaved comment', () => {
  const file = { id: 'a' } as FileAttachment

  it('keeps its text for a new selection, and takes the text of a saved comment', async () => {
    const unsaved = createUnsavedComment<string>()
    unsaved.open('line 4')
    unsaved.setBody('Text')
    unsaved.setAttachments([file])
    await unsaved.run(() => Promise.reject(new Error('Offline.')), 'Failed.')
    expect(unsaved.error()).toBe('Offline.')
    unsaved.open('line 9')
    expect([unsaved.target(), unsaved.body(), unsaved.attachments(), unsaved.error()]).toEqual(['line 9', 'Text', [file], undefined])
    unsaved.open('saved', { body: 'Saved text', keptAttachmentIds: ['b'] })
    expect([unsaved.body(), unsaved.attachments(), unsaved.keptAttachmentIds()]).toEqual(['Saved text', [], ['b']])
  })

  it('drops its text, its files, and its error when it closes', async () => {
    const unsaved = createUnsavedComment<string>()
    unsaved.open('line 4', { body: 'Text', keptAttachmentIds: ['b'] })
    unsaved.setAttachments([file])
    await unsaved.run(() => Promise.reject(new Error('Offline.')), 'Failed.')
    unsaved.close()
    expect([unsaved.target(), unsaved.body(), unsaved.attachments(), unsaved.keptAttachmentIds(), unsaved.error()]).toEqual([undefined, '', [], [], undefined])
  })

  it('closes after a request that worked, and refuses a second one meanwhile', async () => {
    const unsaved = createUnsavedComment<string>()
    unsaved.open('line 4')
    const save = deferred<void>()
    const done = unsaved.run(() => save.promise, 'Failed.')
    expect(unsaved.submitting()).toBe(true)
    const second = vi.fn(async () => {})
    expect(await unsaved.run(second, 'Failed.')).toBe(false)
    expect(second).not.toHaveBeenCalled()
    expect(unsaved.submitting()).toBe(true)
    save.resolve()
    expect(await done).toBe(true)
    expect([unsaved.target(), unsaved.submitting()]).toEqual([undefined, false])
  })

  it.each(['worked', 'failed'])('leaves an edit that the user closed and opened again alone after its earlier request %s', async (outcome) => {
    const comment = createUnsavedComment<true>()
    const save = deferred<void>()
    comment.open(true, { body: 'first' })
    const done = comment.run(() => save.promise, 'Failed to save comment.')
    comment.close()
    comment.open(true, { body: 'second' })
    if (outcome === 'worked')
      save.resolve()
    else
      save.reject(new Error('The Worker is offline.'))
    await done
    expect([comment.target(), comment.body(), comment.error()]).toEqual([true, 'second', undefined])
  })

  it('stays open after a request that failed or did nothing', async () => {
    const unsaved = createUnsavedComment<string>()
    unsaved.open('line 4', { body: 'Text' })
    expect(await unsaved.run(async () => false, 'Failed.')).toBe(false)
    expect([unsaved.target(), unsaved.error()]).toEqual(['line 4', undefined])
    // oxlint-disable-next-line prefer-promise-reject-errors -- a rejection without an Error has no message
    expect(await unsaved.run(() => Promise.reject(undefined), 'Failed to save comment.')).toBe(false)
    expect([unsaved.target(), unsaved.body(), unsaved.error(), unsaved.submitting()]).toEqual(['line 4', 'Text', 'Failed to save comment.', false])
  })

  it.each([
    ['works', (save: ReturnType<typeof deferred<void>>) => save.resolve()],
    ['fails', (save: ReturnType<typeof deferred<void>>) => save.reject(new Error('Offline.'))],
  ])('leaves a comment alone that opens during a request that %s', async (_name, finish) => {
    const unsaved = createUnsavedComment<string>()
    unsaved.open('line 4', { body: 'First' })
    const save = deferred<void>()
    const done = unsaved.run(() => save.promise, 'Failed.')
    unsaved.close()
    unsaved.open('line 9', { body: 'Second' })
    finish(save)
    await done
    expect([unsaved.target(), unsaved.body(), unsaved.error(), unsaved.submitting()]).toEqual(['line 9', 'Second', undefined, false])
  })
})
