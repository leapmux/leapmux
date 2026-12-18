import { expect } from '@playwright/test'
import { compactionNoticeRow } from '../helpers/compaction'
import { sendMessage, waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { exerciseHermesCompaction } from './compactionScenarios'

hermesTest('accepts an empty-history compact command and then replaces the model context through native compaction', async ({ native }) => {
  const { page, modelScript } = native
  await sendMessage(page, '/compact')
  await waitForAgentIdle(page)
  await expect(compactionNoticeRow(page)).toHaveCount(0)
  // Hermes has nothing to summarize, so no model request arrives.
  expect((await modelScript.status()).requests).toHaveLength(0)
  await exerciseHermesCompaction(native)
})
