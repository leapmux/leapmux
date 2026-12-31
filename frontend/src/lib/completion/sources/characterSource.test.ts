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

  it('resolves direct &U+XXXX / &#xXXXX codepoints, flags invisibleOrBidi items, and falls back to Tier-2 DerivedName for descriptive queries', async () => {
    const cpRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'U+2192',
      from: 0,
      to: 7,
    })
    expect(cpRes.items[0]?.insertText).toBe('→')
    expect(cpRes.items[0]?.invisibleOrBidi).toBe(false)

    const hexRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: '#x2192',
      from: 0,
      to: 7,
    })
    expect(hexRes.items[0]?.insertText).toBe('→')
    expect(hexRes.items[0]?.invisibleOrBidi).toBe(false)

    const nbspRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'nbsp',
      from: 0,
      to: 5,
    })
    const nbspItem = nbspRes.items.find(item => item.label === '&nbsp;')
    expect(nbspItem?.invisibleOrBidi).toBe(true)
    expect(nbspItem?.badge).toBe('Invisible')

    const zwspRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: '#x200B',
      from: 0,
      to: 7,
    })
    expect(zwspRes.items[0]?.invisibleOrBidi).toBe(true)

    const middotRes = await resolveCharacterCompletions({
      trigger: 'character',
      prefix: '&',
      query: 'middot',
      from: 0,
      to: 7,
    })
    const middotItem = middotRes.items.find(item => item.label === '&middot;')
    expect(middotItem?.invisibleOrBidi).toBe(false)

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
