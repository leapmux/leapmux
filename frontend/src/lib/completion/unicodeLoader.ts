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
    return { entries: mod.UNICODE_NAMES_DATA }
  },
}

let loaders: UnicodeChunkLoaders = defaultLoaders
let emojiPromise: Promise<EmojiDataset> | undefined
let entityPromise: Promise<EntityDataset> | undefined
let unicodeNamesPromise: Promise<UnicodeNamesDataset> | undefined

let loadedEmoji: EmojiDataset | undefined
let loadedEntity: EntityDataset | undefined
let loadedUnicodeNames: UnicodeNamesDataset | undefined

export function peekEmojiDataset(): EmojiDataset | undefined {
  return loadedEmoji
}

export function peekEntityDataset(): EntityDataset | undefined {
  return loadedEntity
}

export function peekUnicodeNamesDataset(): UnicodeNamesDataset | undefined {
  return loadedUnicodeNames
}

export function loadEmojiDataset(): Promise<EmojiDataset> {
  if (!emojiPromise) {
    const pending = loaders.emoji().then((data) => {
      if (emojiPromise === pending)
        loadedEmoji = data
      return data
    }).catch((err: unknown) => {
      if (emojiPromise === pending)
        emojiPromise = undefined
      throw err
    })
    emojiPromise = pending
  }
  return emojiPromise
}

export function loadEntityDataset(): Promise<EntityDataset> {
  if (!entityPromise) {
    const pending = loaders.entity().then((data) => {
      if (entityPromise === pending)
        loadedEntity = data
      return data
    }).catch((err: unknown) => {
      if (entityPromise === pending)
        entityPromise = undefined
      throw err
    })
    entityPromise = pending
  }
  return entityPromise
}

export function loadUnicodeNamesDataset(): Promise<UnicodeNamesDataset> {
  if (!unicodeNamesPromise) {
    const pending = loaders.unicodeNames().then((data) => {
      if (unicodeNamesPromise === pending)
        loadedUnicodeNames = data
      return data
    }).catch((err: unknown) => {
      if (unicodeNamesPromise === pending)
        unicodeNamesPromise = undefined
      throw err
    })
    unicodeNamesPromise = pending
  }
  return unicodeNamesPromise
}

export function setUnicodeChunkLoadersForTests(next: Partial<UnicodeChunkLoaders> = {}): void {
  loaders = { ...defaultLoaders, ...next }
  emojiPromise = undefined
  entityPromise = undefined
  unicodeNamesPromise = undefined
  loadedEmoji = undefined
  loadedEntity = undefined
  loadedUnicodeNames = undefined
}
