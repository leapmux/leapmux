import { expect } from '@playwright/test'
import { DEVIN_CONFIG } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { expectMissingSetting } from '../helpers/unsupportedConfiguration'
import { relatedNativeProof } from './scenarios'

// Devin labels its reasoning effort "Thinking". That group holds levels, and none of them turns the thinking off.
devinTest('proves the missing extended-thinking setting against the live catalog and a native tool', async ({ native }) => {
  await expectMissingSetting(native, {
    feature: 'extended-thinking',
    otherSettings: [DEVIN_CONFIG.ThoughtLevel],
    relatedProof: () => relatedNativeProof(native),
  })
  const levels = (await currentNativeAgent(native)).optionGroups.find(group => group.id === DEVIN_CONFIG.ThoughtLevel)
  expect(levels?.options.map(option => option.id)).toEqual([
    'max',
    'xhigh',
    'high',
    'medium',
    'low',
  ])
})
