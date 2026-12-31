import { beforeEach, describe, expect, it } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import {
  recordEmojiUsage,
  resolveEmojiCompletions,
  resolveExactEmojiShortcode,
} from './emojiSource'

useTestStorage()

describe('emojiSource', () => {
  beforeEach(() => {
    setStorageAccountForTests(TEST_ACCOUNT)
  })

  it('resolves exact curated aliases (:laugh: -> 😆, :joy: -> 😂) and applies skin tone variants', async () => {
    expect(await resolveExactEmojiShortcode('laugh')).toBe('😆')
    expect(await resolveExactEmojiShortcode('joy')).toBe('😂')

    const defaultWave = await resolveExactEmojiShortcode('wave', 0)
    const tonedWave = await resolveExactEmojiShortcode('wave', 3)
    expect(defaultWave).toBe('👋')
    expect(tonedWave).toBe('👋🏽')
  })

  it('ranks frequently used emojis higher via persisted frecency', async () => {
    recordEmojiUsage('rocket')
    recordEmojiUsage('rocket')
    const res = await resolveEmojiCompletions(
      { trigger: 'emoji', prefix: ':', query: 'roc', from: 0, to: 4 },
      0,
    )
    expect(res.items[0]?.glyph).toBe('🚀')
  })
})
