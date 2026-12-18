import { expect } from '@playwright/test'
import { BackgroundTaskKind } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { hermesDelegateToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { backgroundTaskRows, expandBackgroundTasksSection } from '../helpers/subagentRegistry'
import { sendMessage, waitForAgentIdle } from '../helpers/ui'
import { expectRowsInWorkflowGroup } from '../helpers/workflowGrouping'
import { hermesTest } from '../hermes-fixtures'
import { answerChildReports, waitForChildReports } from './childScenario'

// One delegate_task call with several tasks is the native batch of Hermes, and each child states its batch.
hermesTest('groups the children of one native batch and keeps the group after reload', async ({ native }) => {
  const { page, modelScript } = native
  const parent = await currentNativeAgent(native)
  const marker = uniqueMarker()
  const children = ['FIRST', 'SECOND'].map(name => ({
    task: `HERMES${name}${marker} complete this assignment.`,
    gate: `batch-${name.toLowerCase()}-${marker}`,
    rule: `the ${name.toLowerCase()} child of the batch`,
  }))
  const heading = 'Batch of 2 subagents'
  await answerChildReports(native)
  await modelScript.rule(...children.map(({ task, gate, rule }) => ({
    name: rule,
    when: { user: task },
    once: true,
    respond: { text: 'The child of the batch completed.', gate },
  })))
  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        toolCalls: [
          hermesDelegateToolCall('native-batch', children.map(({ task }, index) => ({
            description: `Batch work ${index}`,
            prompt: modelScript.prompt(task),
          }))),
        ],
      },
      { text: 'The native batch runs.' },
    )
    await sendMessage(page, modelScript.prompt('Delegate the two assignments in one batch.'))
    await modelScript.waitForSteps(start + 2)
    for (const { gate } of children)
      await modelScript.waitForGate(gate)
    await expandBackgroundTasksSection(page)
    const rows = backgroundTaskRows(page, { kind: 'subagent' })
    await expect(rows).toHaveCount(2)
    await expectRowsInWorkflowGroup([
      rows.nth(0),
      rows.nth(1),
    ], heading)
    const groups = async () => {
      const { backgroundTasks } = await readNativeSidebarSnapshot(native, parent.id)
      const subagents = backgroundTasks.filter(task => task.kind === BackgroundTaskKind.SUBAGENT)
      return subagents.map(task => ({ id: task.id, groupKey: task.groupKey, groupLabel: task.groupLabel }))
    }
    const running = await groups()
    expect(running).toHaveLength(2)
    expect(new Set(running.map(task => task.groupKey)).size, 'both children state the same batch').toBe(1)
    expect(running[0]?.groupKey).not.toBe('')
    for (const { gate } of children)
      await modelScript.releaseGate(gate)
    for (const row of await rows.all())
      await expect(row).toHaveAttribute('data-status', 'succeeded')
    await waitForChildReports(native)
    const { ruleMatches } = await modelScript.status()
    expect(children.map(({ rule }) => ruleMatches[rule])).toEqual([1, 1])
    await page.reload()
    await waitForAgentIdle(page)
    await expandBackgroundTasksSection(page)
    await expect(rows).toHaveCount(2)
    await expectRowsInWorkflowGroup([
      rows.nth(0),
      rows.nth(1),
    ], heading)
    expect(await groups()).toEqual(running)
  }, () => finishCleanup(children.map(({ gate }) => modelScript.releaseGateIfHeld(gate))))
})

hermesTest('keeps a single child out of every group', async ({ native }) => {
  const { page, modelScript } = native
  const task = `HERMESSINGLE${uniqueMarker()} complete this assignment.`
  await answerChildReports(native)
  await modelScript.rule({
    name: 'the single child',
    when: { user: task },
    once: true,
    respond: { text: 'The single child completed.' },
  })
  const start = await modelScript.queue(
    {
      toolCalls: [
        hermesDelegateToolCall('native-single', [
          {
            description: 'Single work',
            prompt: modelScript.prompt(task),
          },
        ]),
      ],
    },
    { text: 'The native child runs.' },
  )
  await sendMessage(page, modelScript.prompt('Delegate one assignment.'))
  await modelScript.waitForSteps(start + 2)
  await waitForChildReports(native)
  const tasks = (await readNativeSidebarSnapshot(native)).backgroundTasks
  expect(tasks).toHaveLength(1)
  expect(tasks[0]).toMatchObject({ groupKey: '', groupLabel: '' })
})
