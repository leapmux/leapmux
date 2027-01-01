import type { FileAttachment } from '~/components/chat/attachments'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { createUnsavedComments, useUnsavedComment } from './unsavedComments'

describe('unsaved comments', () => {
  /** One mounted component that shows the comment of `key`. */
  const mount = (registry: ReturnType<typeof createUnsavedComments> | undefined, key: () => string | undefined) =>
    createRoot(dispose => ({ comment: useUnsavedComment<string>(registry, key), dispose }))

  it('keeps an open comment after its component goes away', () => {
    const registry = createUnsavedComments()
    const first = mount(registry, () => 'tab:1')
    first.comment().setTarget('line 4')
    first.comment().setBody('Name this limit.')
    first.dispose()
    const second = mount(registry, () => 'tab:1')
    expect([second.comment().target(), second.comment().body()]).toEqual(['line 4', 'Name this limit.'])
    expect(mount(registry, () => 'tab:2').comment().target()).toBeUndefined()
  })

  it('shares one comment between two components, also when the first one goes away with an empty one', () => {
    const registry = createUnsavedComments()
    const [first, second] = [mount(registry, () => 'edit:1'), mount(registry, () => 'edit:1')]
    first.dispose()
    second.comment().setTarget('open')
    second.dispose()
    expect(mount(registry, () => 'edit:1').comment().target()).toBe('open')
  })

  it('forgets a closed comment with its text, its files, and its error', () => {
    const registry = createUnsavedComments()
    const { comment, dispose } = mount(registry, () => 'tab:1')
    const unsaved = comment()
    unsaved.setTarget('line 4')
    unsaved.setBody('Text')
    unsaved.setAttachments([{ id: 'a' } as FileAttachment])
    unsaved.setKeptAttachmentIds(['b'])
    unsaved.setError('Failed')
    unsaved.close()
    expect([unsaved.target(), unsaved.body(), unsaved.attachments(), unsaved.keptAttachmentIds(), unsaved.error()]).toEqual([undefined, '', [], [], undefined])
    dispose()
    expect(mount(registry, () => 'tab:1').comment()).not.toBe(unsaved)
  })

  it('follows its key, and holds its own text without a key or a registry', () => {
    const registry = createUnsavedComments()
    const [key, setKey] = createSignal<string | undefined>('edit:1')
    const { comment } = mount(registry, key)
    comment().setTarget('first')
    setKey('edit:2')
    expect(comment().target()).toBeUndefined()
    setKey('edit:1')
    expect(comment().target()).toBe('first')
    setKey(undefined)
    comment().setTarget('alone')
    expect(mount(undefined, () => 'edit:1').comment().target()).toBeUndefined()
  })

  it('drops everything with the data of the account', () => {
    const registry = createUnsavedComments()
    mount(registry, () => 'tab:1').comment().setTarget('line 4')
    registry.clear()
    expect(mount(registry, () => 'tab:1').comment().target()).toBeUndefined()
  })
})
