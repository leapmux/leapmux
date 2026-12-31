import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  loadEmojiDataset,
  loadEntityDataset,
  loadUnicodeNamesDataset,
  peekEmojiDataset,
  peekEntityDataset,
  peekUnicodeNamesDataset,
  setUnicodeChunkLoadersForTests,
} from './unicodeLoader'

describe('unicodeLoader', () => {
  afterEach(() => {
    setUnicodeChunkLoadersForTests()
  })

  it('caches dynamic chunk loads and clears rejected promises so retries recover', async () => {
    let attempts = 0
    const emojiLoader = vi.fn(async () => {
      attempts++
      if (attempts === 1)
        throw new Error('transient network error')
      return {
        records: [{ e: '😆', s: ['laugh'], l: 'grinning squinting face', g: 0 }],
        byShortcode: { laugh: 0 },
      }
    })
    setUnicodeChunkLoadersForTests({ emoji: emojiLoader })

    expect(peekEmojiDataset()).toBeUndefined()
    await expect(loadEmojiDataset()).rejects.toThrow('transient network error')
    expect(peekEmojiDataset()).toBeUndefined()

    const first = await loadEmojiDataset()
    const second = await loadEmojiDataset()
    expect(first).toBe(second)
    expect(peekEmojiDataset()).toBe(first)
    expect(emojiLoader).toHaveBeenCalledTimes(2)
  })

  it('loads real generated emoji, entity, and Unicode name chunks', async () => {
    const [emoji, entity, names] = await Promise.all([
      loadEmojiDataset(),
      loadEntityDataset(),
      loadUnicodeNamesDataset(),
    ])
    expect(peekEmojiDataset()).toBe(emoji)
    expect(peekEntityDataset()).toBe(entity)
    expect(peekUnicodeNamesDataset()).toBe(names)
    expect(emoji.records[emoji.byShortcode.laugh!]?.e).toBe('😆')
    expect(emoji.records[emoji.byShortcode.joy!]?.e).toBe('😂')
    expect(entity.records[entity.byName.middot!]?.c).toBe('·')
    expect(entity.records[entity.byName.nbsp!]?.inv).toBe(true)
    expect(names.entries.length).toBeGreaterThan(45000)
  })
})
