import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { exerciseNativeGoalPauseAndResume } from '../helpers/nativeGoalLifecycle'
import { interruptButton } from '../helpers/ui'

// Devin has no request that pauses a goal. The pause cancels the running round, and Devin then pauses the goal.
devinTest('pauses the running round of a native goal and resumes new model work', async ({ native }) => {
  await exerciseNativeGoalPauseAndResume(native, {
    pauseTiming: 'at-once',
    pausedProof: () => expect(interruptButton(native.page)).toHaveCount(0),
  })
})
