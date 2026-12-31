import { beforeEach, describe, expect, it } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import { loadEmojiDataset } from '../unicodeLoader'
import {
  recordEmojiUsage,
  resolveEmojiCompletions,
  resolveExactEmojiShortcodeSync,
} from './emojiSource'

useTestStorage()

describe('emojiSource', () => {
  beforeEach(() => {
    setStorageAccountForTests(TEST_ACCOUNT)
  })

  it('resolves exact curated aliases (:laugh: -> 😆, :joy: -> 😂) and applies skin tone variants', async () => {
    await loadEmojiDataset()
    expect(resolveExactEmojiShortcodeSync('laugh')).toBe('😆')
    expect(resolveExactEmojiShortcodeSync('joy')).toBe('😂')

    const defaultWave = resolveExactEmojiShortcodeSync('wave', 0)
    const tonedWave = resolveExactEmojiShortcodeSync('wave', 3)
    expect(defaultWave).toBe('👋')
    expect(tonedWave).toBe('👋🏽')
  })

  it('uses the same glyph for a suggested shortcode and automatic replacement', async () => {
    const result = await resolveEmojiCompletions({ trigger: 'emoji', prefix: ':', query: 'dog', from: 0, to: 4 }, 0)
    expect(result.items.filter(i => i.label === ':dog:').map(i => i.insertText)).toEqual(['🐶'])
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

  it('decays aged frecency scores across half-lives so recent usage outranks stale usage', async () => {
    const now = Date.now()
    const sixtyDaysAgo = now - 60 * 24 * 60 * 60 * 1000

    // Heavily used 60 days ago (~4.3 half-lives -> decayed count ~0.26, boost ~77).
    for (let i = 0; i < 5; i++)
      recordEmojiUsage('smile', sixtyDaysAgo)
    // Used once right now (boost 300).
    recordEmojiUsage('smiley', now)

    const res = await resolveEmojiCompletions(
      { trigger: 'emoji', prefix: ':', query: 'smil', from: 0, to: 5 },
      0,
    )
    const smileIdx = res.items.findIndex(item => item.label === ':smile:')
    const smileyIdx = res.items.findIndex(item => item.label === ':smiley:')
    expect(smileIdx).toBeGreaterThanOrEqual(0)
    expect(smileyIdx).toBeGreaterThanOrEqual(0)
    expect(smileyIdx).toBeLessThan(smileIdx)
    expect((res.items[smileyIdx]?.score ?? 0)).toBeGreaterThan(res.items[smileIdx]?.score ?? 0)
  })
})
