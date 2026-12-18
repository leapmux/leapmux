import { expect } from '@playwright/test'
import { exerciseSessionResume } from '../helpers/nativeLifecycle'
import { expectNativeResumeContext } from '../helpers/nativeResume'
import { nativeModelContextText, nativeModelConversationTurns } from '../helpers/nativeScenario'
import { hermesTest } from '../hermes-fixtures'

hermesTest('keeps prior context in the actual native request after reopening the session', async ({ native }) => {
  const resumed = await exerciseSessionResume(native)
  const text = nativeModelContextText(resumed.request)
  expect(text).toContain('RESUMEPROMPT')
  expect(text).toContain('RESUMEANSWER')
  expectNativeResumeContext(nativeModelConversationTurns(resumed.request), resumed)
})
