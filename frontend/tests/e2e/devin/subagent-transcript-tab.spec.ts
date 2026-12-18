import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { expectNoRegistryRows, expectRowBecomesFinal, expectSectionPersists, openChildTabFromRow, requireRegistryRow } from '../helpers/subagentRegistry'
import { sendMessage, subagentReportBubble, userBubbles, waitForAgentIdle } from '../helpers/ui'
import { allowDevinSubagents, DEVIN_CHILD } from './childScenario'

const TASK = 'Report the release marker of the probe.'
const REPORT = 'The release marker is DEVINCHILDREPORT.'

for (const background of [false, true]) {
  devinTest(`keeps the prompt and the report of a ${background ? 'background' : 'foreground'} subagent in its own tab`, async ({ native }) => {
    const { page, modelScript } = native
    await allowDevinSubagents(native)
    await expectNoRegistryRows(page, native.leapmuxServer)
    await modelScript.rule({
      name: 'the Devin child reports the marker',
      when: DEVIN_CHILD.childTask(TASK),
      respond: { text: REPORT },
    })
    const start = await modelScript.queue({
      toolCalls: [
        spawnSubagentToolCall(native.provider, 'spawn-devin', {
          description: 'Find the release marker',
          prompt: modelScript.prompt(TASK),
          background,
        }),
      ],
    })
    // A background subagent wakes its parent when it ends, so the parent can answer once or twice.
    await modelScript.fallback({ text: 'The parent read the report.' })
    await sendMessage(page, modelScript.prompt('Let a subagent find the release marker.'))
    await modelScript.waitForSteps(start + 1)

    const row = await requireRegistryRow(page)
    await expect(row).toContainText('Find the release marker')
    await expectRowBecomesFinal(page, row)
    await expect(row).toHaveAttribute('data-status', 'succeeded')
    await waitForAgentIdle(page)
    await expectSectionPersists(page)
    await openChildTabFromRow(page, row)
    await expect(userBubbles(page).filter({ hasText: TASK })).toHaveCount(1)
    await expect(subagentReportBubble(page, /DEVINCHILDREPORT/)).toBeVisible()
  })
}
