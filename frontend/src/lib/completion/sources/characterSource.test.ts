import { beforeEach, describe, expect, it } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import {
  resolveCharacterCompletions,
  resolveExactVisibleEntity,
} from './characterSource'

useTestStorage()

describe('characterSource', () => {
  beforeEach(() => {
    setStorageAccountForTests(TEST_ACCOUNT)
  })

  it('auto-replaces visible entities (&middot; -> ·) and blocks invisible/BiDi entities (&nbsp;, &rlm;, &zwj;)', async () => {
    expect(await resolveExactVisibleEntity('middot')).toBe('·')
    expect(await resolveExactVisibleEntity('nbsp')).toBeNull()
    expect(await resolveExactVisibleEntity('rlm')).toBeNull()
    expect(await resolveExactVisibleEntity('zwj')).toBeNull()
  })

  it('resolves direct &U+XXXX / &#xXXXX codepoints and falls back to Tier-2 DerivedName for descriptive queries', async () => {
    const cpRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'U+2192',
      from: 0,
      to: 7,
    })
    expect(cpRes.items[0]?.insertText).toBe('→')

    const tier2Res = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'INTERROBANG',
      from: 0,
      to: 12,
    })
    expect(tier2Res.items.some(i => i.insertText === '‽')).toBe(true)
  })
})
