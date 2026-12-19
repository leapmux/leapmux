import { expect } from '@playwright/test'
import { ANTIGRAVITY_OPTION } from '../../../src/generated/contracts/antigravity-protocol'
import { antigravityTest } from '../antigravity-fixtures'
import { nativeModelLastUserText } from '../helpers/nativeScenario'
import { exerciseNativeOptionSequence, expectSettingsOptionsOffered } from '../helpers/nativeSettings'

antigravityTest('sends ordinary prompts with the native swarm skill only while Swarm is on, across reload', async ({ native }) => {
  const groupId = ANTIGRAVITY_OPTION.SwarmMode
  await expectSettingsOptionsOffered(native.page, groupId, ['false', 'true'])
  await exerciseNativeOptionSequence(native, {
    groupId,
    steps: [
      { value: 'false', via: 'default' },
      { value: 'true', via: 'choose' },
      { value: 'true', via: 'reload' },
      { value: 'false', via: 'choose' },
    ],
    nativeProof: async (request, step, index) => {
      const prompt = nativeModelLastUserText(request)
      expect(prompt).toContain(`step ${index}`)
      expect(prompt.includes('/native_swarm/SKILL.md</SKILL>')).toBe(step.value === 'true')
    },
  })
})
