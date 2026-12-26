import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ImportableMemorySchema, MemoryImportState } from '~/generated/proto/leapmux/v1/memory_pb'
import { levels } from '~/test-support/fakeMemoryWorker'
import { addedEntries, groupsOf, importLevelOf, longestParagraph, selectionOf } from './importRows'

const { NEW, SAVED, CHANGED, BOTH_CHANGED, DELETED, TOO_LONG, INCOMPLETE } = MemoryImportState
const item = (init: MessageInitShape<typeof ImportableMemorySchema>) => create(ImportableMemorySchema, init)
const choice = { selected: true, level: undefined, text: undefined, compared: false }

describe('addedEntries', () => {
  it.each([
    [NEW, 5, 0, 5],
    [NEW, 0, 0, 1],
    [DELETED, 5, 0, 5],
    [TOO_LONG, 1, 0, 1],
    [INCOMPLETE, 5, 3, 2],
    [SAVED, 5, 5, 0],
    [CHANGED, 5, 5, 0],
    [BOTH_CHANGED, 5, 5, 0],
  ])('counts what state %i adds, with %i parts and %i entries', (state, parts, entries, added) => {
    expect(addedEntries(item({ state, parts, entryIds: Array.from({ length: entries }, (_, i) => `e${i}`) }))).toBe(added)
  })

  it('counts no instructions and no role', () => {
    expect(addedEntries(item({ state: NEW, parts: 1, other: { case: 'role', value: {} } }))).toBe(0)
  })
})

describe('longestParagraph', () => {
  it.each([['', 0], ['one\ntwo', 7], ['one\n\n  three  \n \nfour', 5], ['한글', 6]])('measures %j', (text, bytes) => {
    expect(longestParagraph(text)).toBe(bytes)
  })
})

describe('selectionOf', () => {
  it('sends a text only after a change, and the folder of a repository without an ID', () => {
    const note = item({ itemId: 'a', text: 'x', suggestedLevel: { level: { case: 'repositoryPath', value: '/src/app' } } })
    const level = importLevelOf(note.suggestedLevel)
    expect(level).toBe('path:/src/app')
    expect(selectionOf(note, { ...choice, level, text: 'x' })).toMatchObject({ itemId: 'a', level: { level: { case: 'repositoryPath', value: '/src/app' } } })
    expect(selectionOf(note, { ...choice, level, text: 'x' })).not.toHaveProperty('text')
    expect(selectionOf(note, { ...choice, text: 'y' })).toMatchObject({ text: 'y' })
    expect(selectionOf(note, choice)).not.toHaveProperty('level')
  })
})

describe('groupsOf', () => {
  it('puts the repository of the user first, and gives a repository without an ID the name of its folder', () => {
    const items = [
      item({ itemId: '1', folder: '/src/notes', suggestedLevel: { level: { case: 'repositoryPath', value: '/src/notes' } } }),
      item({ itemId: '2', repositoryKey: 'a/b/c', suggestedLevel: levels.user() }),
      item({ itemId: '3', repositoryKey: 'a/b/d' }),
      item({ itemId: '4', repositoryKey: 'a/b/c' }),
    ]
    const groups = (first?: string) => groupsOf(items, { fromFile: false, names: { nameOf: key => key }, folderName: folder => folder, first }).map(({ name, items }) => [name, items.map(({ itemId }) => itemId)])
    expect(groups()).toEqual([['notes', ['1']], ['repository:a/b/c', ['2', '4']], ['repository:a/b/d', ['3']]])
    expect(groups('a/b/d')[0]).toEqual(['repository:a/b/d', ['3']])
  })
})
