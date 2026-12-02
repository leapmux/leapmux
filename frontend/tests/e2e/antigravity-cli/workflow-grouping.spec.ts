import type { Locator } from '@playwright/test'
import type { NativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { expect } from '@playwright/test'
import { BackgroundTaskKind, BackgroundTaskStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { escapeRegExp } from '../../../src/lib/regexp'
import { antigravityTest } from '../antigravity-fixtures'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { currentNativeAgent, selectedAgentTabId } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE, antigravityManageTaskToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { backgroundTaskRows, expandBackgroundTasksSection, expectRowBecomesFinal } from '../helpers/subagentRegistry'
import { assistantBubbles, chooseSettingsOption, expectNoControlBanner, sendMessage, toolCallRow, waitForAgentIdle, waitForSettingsIdle } from '../helpers/ui'
import { exerciseUngroupedNativeChildren, expectRowsInWorkflowGroup } from '../helpers/workflowGrouping'
import { openAntigravityRunningChild, scriptAntigravityWorkflow } from './childScenarios'

/** Expect `count` agent rows, each with the status. */
async function expectAgentRowStatuses(rows: Locator, count: number, status: 'running' | 'succeeded' | 'stopped'): Promise<void> {
  await expect(rows).toHaveCount(count)
  for (const row of await rows.all())
    await expect(row).toHaveAttribute('data-status', status)
}

/** The group of each background task of the snapshot, ordered by task. */
function groupings(snapshot: NativeSidebarSnapshot): { id: string, groupKey: string, groupLabel: string }[] {
  return snapshot.backgroundTasks
    .map(task => ({ id: task.id, groupKey: task.groupKey, groupLabel: task.groupLabel }))
    .sort((left, right) => left.id.localeCompare(right.id))
}

antigravityTest('keeps two exact native child UUIDs distinct without an invented workflow group', async ({ native }) => {
  await exerciseUngroupedNativeChildren(native, {
    openChild: slot => openAntigravityRunningChild(native, slot.index),
  })
})

/**
 * Each agent of a `run_workflow` runs in a cascade of its own, and only the workflow step's agent cards state it. A
 * Worker that does not follow those cascades never sees the permission of an agent's first command, and the workflow
 * hangs. In Bypass, the Worker must answer that permission, and also the permission of the workflow script itself.
 */
antigravityTest('runs the agents of a native workflow under its group, with commands that Bypass approves, across a reload', async ({ native }) => {
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-bypass')
  await waitForSettingsIdle(page)
  const parent = await currentNativeAgent(native)
  const workflow = await scriptAntigravityWorkflow(native, { agentCount: 2, gated: true })
  const gates = workflow.gates
  const heading = new RegExp(escapeRegExp(workflow.description))
  await withCleanup(async () => {
    const finalAnswer = 'The native workflow finished.'
    const start = await modelScript.queue(
      {
        toolCalls: [
          workflow.toolCall,
        ],
      },
      { text: 'The parent waits for the native workflow.' },
      { text: finalAnswer },
    )
    await sendMessage(page, modelScript.prompt('Run the native workflow of two agents.'))
    // Both agents reach the model only after Bypass answered the permission of the workflow script.
    for (const gate of gates)
      await modelScript.waitForGate(gate)
    await modelScript.waitForSteps(start + 2)
    await expectNoControlBanner(page)

    await expandBackgroundTasksSection(page)
    const agentRows = backgroundTaskRows(page, { kind: 'subagent' })
    await expectAgentRowStatuses(agentRows, workflow.agents.length, 'running')
    await expectRowsInWorkflowGroup([
      agentRows.nth(0),
      agentRows.nth(1),
    ], heading)
    const running = await readNativeSidebarSnapshot(native, parent.id)
    const runs = running.backgroundTasks.filter(task => task.kind === BackgroundTaskKind.WORKFLOW)
    expect(runs).toHaveLength(1)
    const run = runs[0]
    if (!run?.groupKey)
      throw new Error('The native workflow row has no group key.')
    expect(run.title).toBe(workflow.description)
    expect(run.titleIsCommand, 'a workflow title is prose, not a command').toBe(false)
    const owned = running.backgroundTasks.filter(task => task.kind === BackgroundTaskKind.SUBAGENT)
    expect(owned.map(task => task.title).sort()).toEqual(workflow.agents.map(agent => agent.title).sort())
    expect(new Set(owned.map(task => task.childAgentId)).size, 'each workflow agent has an agent of its own').toBe(2)
    expect(owned.every(task => task.childAgentId !== '' && task.groupKey === run.groupKey && task.groupLabel === run.groupLabel)).toBe(true)

    await Promise.all(gates.map(gate => modelScript.releaseGate(gate)))
    await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)
    const status = await modelScript.status()
    for (const agent of workflow.agents) {
      expect(status.ruleMatches[agent.commandRule], agent.commandRule).toBe(1)
      // The finish rule answers only a request that holds the command output, so the approved command ran.
      expect(status.ruleMatches[agent.finishRule], agent.finishRule).toBe(1)
    }
    const wake = JSON.stringify((await modelScript.requestAt(start + 2)).body)
    for (const agent of workflow.agents)
      expect(wake, 'the workflow returns each agent result to the parent').toContain(agent.result)
    await expect(assistantBubbles(page).filter({ hasText: finalAnswer }).first()).toBeVisible()
    await expectNoControlBanner(page)

    // The parent's transcript draws the workflow call as the agents that its script launched.
    const workflowCall = toolCallRow(page, workflow.toolCall.id)
    const proveLaunchedAgents = async () => {
      for (const agent of workflow.agents)
        await expect(workflowCall).toContainText(agent.title)
    }
    await proveLaunchedAgents()

    const workflowRow = backgroundTaskRows(page, { kind: 'workflow' }).first()
    const proveFinished = async () => {
      await expandBackgroundTasksSection(page)
      await expectRowBecomesFinal(page, workflowRow)
      await expect(workflowRow).toHaveAttribute('data-status', 'succeeded')
      await expectAgentRowStatuses(agentRows, workflow.agents.length, 'succeeded')
      await expectRowsInWorkflowGroup([
        agentRows.nth(0),
        agentRows.nth(1),
      ], heading)
    }
    await proveFinished()
    await page.reload()
    await proveFinished()
    await proveLaunchedAgents()
    const restored = await readNativeSidebarSnapshot(native, parent.id)
    expect(groupings(restored)).toEqual(groupings(running))

    // The agent card on the parent's workflow call opens the agent's own tab, which holds its transcript with the
    // output of the command that Bypass approved.
    const first = workflow.agents[0]
    const firstTask = owned.find(task => task.title === first?.title)
    if (!first || !firstTask?.childAgentId)
      throw new Error('The scripted workflow has no agent with a transcript.')
    await workflowCall.getByTestId('agent-run-open').filter({ hasText: first.title }).click()
    await expect.poll(() => selectedAgentTabId(page), { message: 'the card opens the tab of its agent' }).toBe(firstTask.childAgentId)
    await expect(toolCallRow(page, first.commandCallId)).toContainText(first.output)
  }, () => finishCleanup(gates.map(gate => modelScript.releaseGateIfHeld(gate))))
})

/**
 * The parent can kill its own workflow. The language server then cancels each agent of the workflow by itself, without
 * a LeapMux interrupt, and the Worker must close the agent rows and the workflow row as stopped, not as succeeded.
 */
antigravityTest('stops the agents of a native workflow that the parent kills', async ({ native }) => {
  const { page, modelScript } = native
  await chooseSettingsOption(page, 'permissionMode-bypass')
  await waitForSettingsIdle(page)
  const parent = await currentNativeAgent(native)
  const workflow = await scriptAntigravityWorkflow(native, { agentCount: 2, gated: true })
  const killGate = `antigravity-workflow-kill-${uniqueMarker()}`
  const gates = [
    ...workflow.gates,
    killGate,
  ]
  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        toolCalls: [
          workflow.toolCall,
        ],
      },
      {
        toolCalls: [
          antigravityManageTaskToolCall('antigravity-workflow-kill', 'kill', '{{taskId}}'),
        ],
        captures: { taskId: ANTIGRAVITY_BACKGROUND_TASK_ID_CAPTURE },
        gate: killGate,
      },
      { text: 'The parent killed the native workflow.' },
    )
    // The language server can wake the parent again when the killed task ends, and the number of such turns is its own.
    await modelScript.fallback({ text: 'The parent saw the native workflow end.' })
    await sendMessage(page, modelScript.prompt('Run the native workflow of two agents, then kill it.'))
    // Hold the kill until both agents run, so the kill cancels two live agents.
    for (const gate of gates)
      await modelScript.waitForGate(gate)
    await expandBackgroundTasksSection(page)
    const agentRows = backgroundTaskRows(page, { kind: 'subagent' })
    await expectAgentRowStatuses(agentRows, workflow.agents.length, 'running')

    await modelScript.releaseGate(killGate)
    await modelScript.waitForSteps(start + 3)
    await waitForAgentIdle(page)
    const workflowRow = backgroundTaskRows(page, { kind: 'workflow' }).first()
    // The killed workflow's call still lists the agents that it had launched.
    const workflowCall = toolCallRow(page, workflow.toolCall.id)
    const proveStopped = async () => {
      await expandBackgroundTasksSection(page)
      await expectRowBecomesFinal(page, workflowRow)
      await expect(workflowRow).toHaveAttribute('data-status', 'stopped')
      await expectAgentRowStatuses(agentRows, workflow.agents.length, 'stopped')
      for (const agent of workflow.agents)
        await expect(workflowCall).toContainText(agent.title)
    }
    await proveStopped()
    const snapshot = await readNativeSidebarSnapshot(native, parent.id)
    const agents = snapshot.backgroundTasks.filter(task => task.kind === BackgroundTaskKind.SUBAGENT)
    expect(agents).toHaveLength(2)
    expect(agents.every(task => task.status === BackgroundTaskStatus.STOPPED && task.endedAt !== ''), JSON.stringify(agents)).toBe(true)
    const status = await modelScript.status()
    for (const agent of workflow.agents)
      expect(status.ruleMatches[agent.finishRule] ?? 0, 'no killed agent ran its command').toBe(0)
    await page.reload()
    await proveStopped()
  }, () => finishCleanup(gates.map(gate => modelScript.releaseGateIfHeld(gate))))
})
