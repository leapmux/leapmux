import { expect } from '@playwright/test'
import { exerciseNativePlanInstructions } from '../helpers/nativePlanMode'
import { nativeOptionGroup, nativeOptionValue } from '../helpers/nativeScenario'
import { qoderTest } from '../qoder-fixtures'

qoderTest('adds actual native planning instructions and preserves the selected mode after reload', async ({ native }) => {
  await exerciseNativePlanInstructions(native, {
    keptSettings: (before, after) => {
      for (const groupId of ['model', 'effort']) {
        if (!nativeOptionGroup(before, groupId))
          throw new Error(`The native ${groupId} catalog is absent.`)
        // A new agent holds no effort, so its effort value is empty, and Plan mode keeps that too.
        expect(nativeOptionValue(after, groupId), `the Plan mode keeps the ${groupId}`).toBe(nativeOptionValue(before, groupId))
      }
      expect(nativeOptionValue(before, 'model'), 'the agent runs a model').toBeTruthy()
    },
  })
})
