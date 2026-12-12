import type { PDFScenario } from '../helpers/pdfPathScenario'
import { expect } from '@playwright/test'
import { systemText } from '../helpers/mockModelScript'
import { selectedAgentTabId } from '../helpers/nativeScenario'
import { exercisePDFChild, exercisePDFPathSend, exercisePDFPathSteer, exerciseRefusalWithoutUpload, openPDFWorkspace, pdfApprovalButton, pdfRouteTitle, withPDFChildApprovals } from '../helpers/pdfPathScenario'
import { spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { expectRowBecomesFinal, openChildTabFromRow, requireRegistryRow } from '../helpers/subagentRegistry'
import { assistantBubbles, expectSettingsChip, sendMessage, waitForAgentIdle, waitForSettingsHydrated } from '../helpers/ui'
import { kimiTest } from '../kimi-fixtures'
import { KIMI_SUBAGENT_REMINDER, kimiChildTurn } from './childScenario'
import { readKimiPDFToolResult } from './pdfToolResult'
import { nativeContext } from './scenarios'

kimiTest.describe('Kimi Code attachments', () => {
  kimiTest('refuses a binary file', async ({ native }) => {
    await exerciseRefusalWithoutUpload(native, 'binary')
  })
})

for (const route of ['ordinary', 'nested', 'before']) {
  kimiTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    context.readToolResult = readKimiPDFToolResult
    const directory = await openPDFWorkspace(context, route === 'nested')
    await waitForSettingsHydrated(page)
    await expectSettingsChip(page, 'Always Ask')
    const options: PDFScenario = { directory }
    if (route === 'before')
      await exercisePDFPathSteer(context, options, 'before', 2)
    else
      await exercisePDFPathSend(context, options)
  })
}

kimiTest('delivers a PDF to the addressed child on idle child send', async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  context.readToolResult = readKimiPDFToolResult
  const directory = await openPDFWorkspace(context, false)
  await waitForSettingsHydrated(page)
  await expectSettingsChip(page, 'Always Ask')
  const parentId = await selectedAgentTabId(page)
  await modelScript.rule({
    name: 'first child turn',
    when: kimiChildTurn('KIMI_CHILD_FIRST'),
    respond: { text: 'KIMI_CHILD_FIRST' },
    once: true,
  })
  const spawnDescription = 'Run the first probe'
  const start = await modelScript.queue({
    toolCalls: [
      spawnSubagentToolCall(context.provider, 'spawn-kimi', {
        description: spawnDescription,
        prompt: modelScript.prompt('Reply with exactly KIMI_CHILD_FIRST.'),
      }),
    ],
  }, { text: 'KIMI_ROOT_DONE' })
  const release = async () => {}
  await withPDFChildApprovals(context, async () => {
    await sendMessage(page, modelScript.prompt('Spawn one child and report the answer.'))
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
  }, pdfApprovalButton(page, parentId, spawnDescription), release)
  const row = await requireRegistryRow(page)
  await expectRowBecomesFinal(page, row)
  const childId = await openChildTabFromRow(page, row)
  await expect(assistantBubbles(page).filter({ hasText: 'KIMI_CHILD_FIRST' })).toHaveCount(1)
  await exercisePDFChild(context, {
    directory,
    owner: request => systemText(request.protocol, request.body).includes(KIMI_SUBAGENT_REMINDER)
      ? 'target'
      : 'other',
  }, {
    parentId,
    childId,
    approvalOwner: parentId,
    active: false,
    matches: kimiChildTurn,
    complete: text => ({ text }),
    release,
  })
})
