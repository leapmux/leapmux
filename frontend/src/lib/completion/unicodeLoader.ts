import type { EmojiRecord } from '~/generated/unicode/emojiData'
import type { EntityRecord } from '~/generated/unicode/entityData'
import type { UnicodeNameRecord } from '~/generated/unicode/unicodeNamesData'

export interface EmojiDataset {
  readonly records: readonly EmojiRecord[]
  readonly byShortcode: Readonly<Record<string, number>>
}

export interface EntityDataset {
  readonly records: readonly EntityRecord[]
  readonly byName: Readonly<Record<string, number>>
}

export interface UnicodeNamesDataset {
  readonly entries: readonly UnicodeNameRecord[]
  readonly ranges: readonly (readonly [number, number, string])[]
}

export interface UnicodeChunkLoaders {
  emoji: () => Promise<EmojiDataset>
  entity: () => Promise<EntityDataset>
  unicodeNames: () => Promise<UnicodeNamesDataset>
}

const defaultLoaders: UnicodeChunkLoaders = {
  emoji: async () => {
    const mod = await import('~/generated/unicode/emojiData')
    return { records: mod.EMOJI_DATA, byShortcode: mod.EMOJI_BY_SHORTCODE }
  },
  entity: async () => {
    const mod = await import('~/generated/unicode/entityData')
    return { records: mod.ENTITY_DATA, byName: mod.ENTITY_BY_NAME }
  },
  unicodeNames: async () => {
    const mod = await import('~/generated/unicode/unicodeNamesData')
    return { entries: mod.UNICODE_NAMES_DATA, ranges: mod.UNICODE_NAME_RANGES }
  },
}

let loaders: UnicodeChunkLoaders = defaultLoaders

function createDatasetLoader<T>(read: () => Promise<T>) {
  let pending: Promise<T> | undefined
  let loaded: T | undefined
  return {
    peek: () => loaded,
    load: () => {
      if (pending)
        return pending
      const request = read().then((data) => {
        if (pending === request)
          loaded = data
        return data
      }, (err: unknown) => {
        if (pending === request)
          pending = undefined
        throw err
      })
      pending = request
      return request
    },
    reset: () => {
      pending = undefined
      loaded = undefined
    },
  }
}

const emoji = createDatasetLoader(() => loaders.emoji())
const entity = createDatasetLoader(() => loaders.entity())
const names = createDatasetLoader(() => loaders.unicodeNames())

export const loadEmojiDataset = emoji.load
export const loadEntityDataset = entity.load
export const loadUnicodeNamesDataset = names.load
export const peekEmojiDataset = emoji.peek
export const peekEntityDataset = entity.peek

export function setUnicodeChunkLoadersForTests(next: Partial<UnicodeChunkLoaders> = {}): void {
  loaders = { ...defaultLoaders, ...next }
  emoji.reset()
  entity.reset()
  names.reset()
}
