import { expect } from '@playwright/test'
import { DEVIN_CONFIG } from '../../../src/generated/contracts/devin-protocol'
import { devinTest } from '../devin-fixtures'
import { DEVIN_MODEL_ID } from '../helpers/devinSurface'
import { currentNativeAgent, nativeOptionValue } from '../helpers/nativeScenario'
import { exerciseNativeOptionSequence } from '../helpers/nativeSettings'

// The fast variant of a level is a model of its own.
devinTest('enables and disables the fast serving with the model and the effort fixed', async ({ native }) => {
  await exerciseNativeOptionSequence(native, {
    groupId: 'speed',
    steps: [
      { value: 'standard', via: 'default' },
      { value: 'fast', via: 'choose' },
      { value: 'fast', via: 'reload' },
      { value: 'standard', via: 'choose' },
    ],
    nativeProof: async (request, step) => {
      expect(request.body).toHaveProperty('model', step.value === 'fast'
        ? `${DEVIN_MODEL_ID}-fast`
        : DEVIN_MODEL_ID)
      const agent = await currentNativeAgent(native)
      expect(nativeOptionValue(agent, 'model')).toBe(DEVIN_MODEL_ID)
      expect(nativeOptionValue(agent, DEVIN_CONFIG.ThoughtLevel)).toBe('medium')
    },
  })
})
