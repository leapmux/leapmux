import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { codewhaleTest } from '../codewhale-fixtures'
import { exerciseImageAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { codewhaleConfig } from '../helpers/codewhaleEnvironment'
import { CODEWHALE_VISION_MODEL_ID, MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { getGlobalState } from '../helpers/server'
import { chooseSettingsOption, expectSettingsOptionChosen, waitForSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'

import { nativeContext } from './scenarios'

codewhaleTest.describe('attachments for Codewhale', () => {
  codewhaleTest('delivers an image attachment to the model', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const { tmpDir, mockModelUrl } = getGlobalState()
    // Codewhale keeps authenticated catalogs in memory. Only the local keyless route reads our saved vision offering.
    await withNativeConfigurationFile({
      path: join(leapmuxServer.agentEnv.CODEWHALE_HOME!, 'config.toml'),
      runDir: tmpDir,
      content: codewhaleConfig({
        baseURL: `${mockModelUrl}/v1`,
        modelID: MOCK_MODELS.deepseek,
        visionModelID: CODEWHALE_VISION_MODEL_ID,
        modelKey: null,
      }),
    }, async () => {
      await openNativeAgent(native)
      await waitForSettingsHydrated(page)
      await chooseSettingsOption(page, `model-${CODEWHALE_VISION_MODEL_ID}`)
      await waitForSettingsIdle(page)
      await expectSettingsOptionChosen(page, `model-${CODEWHALE_VISION_MODEL_ID}`)
      for (const request of await exerciseImageAttachmentDelivery(native, 'codewhale-shot.png')) {
        if (!isObject(request.body))
          throw new Error('The Codewhale image request must state its selected model.')
        expect(request.body.model, 'the Codewhale image request states the selected vision model').toBe(CODEWHALE_VISION_MODEL_ID)
      }
    })
  })
})
