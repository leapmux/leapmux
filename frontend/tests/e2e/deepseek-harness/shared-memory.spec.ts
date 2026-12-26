import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { DEEPSEEK_HARNESS_ALT_MODEL_ID } from '../helpers/deepseekHarnessEnvironment'
import { exerciseNativeOption } from '../helpers/nativeSettings'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

deepseekHarnessTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})

// The program saves each selected model as its default, and LeapMux selects the model of an agent at every start.
deepseekHarnessTest('keeps the default model of the user', async ({ native, leapmuxServer }) => {
  const home = leapmuxServer.agentEnv.DSH_HOME
  if (!home)
    throw new Error('The private DeepSeek Harness home is absent.')
  const profile = () => readFileSync(join(home, 'cordis.patch.yml'), 'utf8')
  const before = profile()
  expect(before).toContain('deepseek-flash')
  await exerciseNativeOption(native, {
    groupId: 'model',
    value: DEEPSEEK_HARNESS_ALT_MODEL_ID,
    nativeProof: request => expect(request.body).toMatchObject({ model: 'deepseek-v4-pro' }),
  })
  expect(profile()).toBe(before)
})
