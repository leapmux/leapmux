import { expect } from '@playwright/test'
import { escapeRegExp } from '../../../src/lib/regexp'
import { grokTest } from '../grok-fixtures'
import { grokBackgroundExecuteToolCall } from '../helpers/providerToolCalls'
import { backgroundTaskRows, expandBackgroundTasksSection, expectRowBecomesFinal } from '../helpers/subagentRegistry'
import { assistantBubbles, openWorkspace, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { expectRowsInWorkflowGroup } from '../helpers/workflowGrouping'
import { openProviderAgent } from '../helpers/workspace'
import { grokChildTurn } from './childScenario'
import { GROK_AGENT } from './scenarios'

grokTest.describe('Grok Build workflow grouping', () => {
  // On the daemon route of Grok Build 2.0, a background `Execute` cell is a workflow run. Grok names the run of a cell
  // that imports no workflow `execute-1`, and each `host.agent` call of the cell starts one agent of the run.
  grokTest('groups a native workflow run with its agent', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
    await openProviderAgent(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, GROK_AGENT, {
      optionValues: { approvalMode: 'always-approve' },
    })
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)

    const name = 'execute-1'
    const childPrompt = modelScript.prompt('Reply with GROK_WORKFLOW_CHILD.')
    const code = [
      `const answer = await host.agent(${JSON.stringify(childPrompt)}, { label: 'Probe/child', readonly: true }).wait();`,
      'answer.text',
    ].join('\n')
    await modelScript.rule({
      name: 'the workflow child answers',
      when: grokChildTurn('Reply with GROK_WORKFLOW_CHILD'),
      respond: { text: 'GROK_WORKFLOW_CHILD' },
      once: true,
    })
    const start = await modelScript.queue(
      {
        toolCalls: [
          grokBackgroundExecuteToolCall('run-workflow', code),
        ],
      },
      { text: 'The workflow started.' },
    )
    await modelScript.fallback({ text: 'The workflow notification arrived.' })
    await sendMessage(page, modelScript.prompt('Run the native workflow with one child.'))
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    await expect(assistantBubbles(page).filter({ hasText: 'The workflow started.' }).first()).toBeVisible()

    await expandBackgroundTasksSection(page)
    const workflow = backgroundTaskRows(page, { kind: 'workflow' }).first()
    await expectRowBecomesFinal(page, workflow)
    await expect(workflow).toHaveAttribute('data-status', 'succeeded')
    expect((await modelScript.status()).ruleMatches['the workflow child answers']).toBe(1)

    const child = backgroundTaskRows(page, { kind: 'subagent' }).first()
    await expectRowBecomesFinal(page, child)
    // No spec states the full heading text, so the pattern requires only the run name inside it.
    await expectRowsInWorkflowGroup([workflow, child], new RegExp(escapeRegExp(name)))
  })
})
