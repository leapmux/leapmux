import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { codeExecutionToolCall } from '../helpers/providerToolCalls'
import { backgroundTaskRows, expandBackgroundTasksSection } from '../helpers/subagentRegistry'
import { sendMessage, waitForAgentIdle, waitForNativeSettingsHydrated } from '../helpers/ui'
import { expectRowsInWorkflowGroup } from '../helpers/workflowGrouping'
import { DEVIN_CHILD } from './childScenario'
import { openScriptingAgent } from './scriptedTools'

const BRANCHES = ['alpha', 'beta'] as const

// One script is the batch of Devin: each call inside it states the run that it belongs to.
devinTest('groups the subagents that one native script starts', async ({ nativeWithoutAgent: native }) => {
  const { page, modelScript } = native
  await openScriptingAgent(native)
  const task = (branch: string) => `Inspect the ${branch} branch of the scripted run.`
  for (const branch of BRANCHES) {
    await modelScript.rule({
      name: `the ${branch} branch reports`,
      when: DEVIN_CHILD.childTask(task(branch)),
      respond: { text: `The ${branch} branch is ready.` },
    })
  }
  const calls = BRANCHES.map(branch => `tools.run_subagent(${JSON.stringify({
    title: `Inspect ${branch}`,
    task: modelScript.prompt(task(branch)),
    profile: 'subagent_general',
    is_background: false,
  })})`)
  const start = await modelScript.queue(
    {
      toolCalls: [
        codeExecutionToolCall(native.provider, 'devin-scripted-batch', `const reports = await Promise.all([${calls.join(', ')}]); text(String(reports.length));`),
      ],
    },
    { text: 'Both branches reported.' },
  )
  await sendMessage(page, modelScript.prompt('Inspect both branches in one script.'))
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)

  const rows = BRANCHES.map(branch => backgroundTaskRows(page, { kind: 'subagent' }).filter({ hasText: `Inspect ${branch}` }).first())
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForNativeSettingsHydrated(page)
    }
    await expandBackgroundTasksSection(page)
    for (const row of rows)
      await expect(row).toHaveAttribute('data-status', 'succeeded')
    await expectRowsInWorkflowGroup(rows, 'Scripted run')
  }
})
