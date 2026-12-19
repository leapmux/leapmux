import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { nativeModelContextText } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { ohMyPiYieldToolCall, spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { applyPermissionPreset, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { expectUngroupedChildRows } from '../helpers/workflowGrouping'
import { ohMyPiTest } from '../ohmypi-fixtures'
import { ohMyPiChildTurn } from './childScenario'

const MARKERS = ['FIRST', 'SECOND'] as const

/** The gate that holds the report of one child. */
function reportGate(marker: typeof MARKERS[number]): string {
  return `omp-group-report-${marker}`
}

// omp 19.6.0 runs each child of the bundled task agent as a background job: each `task` call returns at once, and the
// completion notice of each child runs a turn of the parent that holds the child's report. Gates release the reports
// one at a time, so each notice runs a turn of its own, in a fixed order.
ohMyPiTest('keeps two actual native task children as separate ungrouped rows', async ({ native }) => {
  const { page, modelScript } = native
  await applyPermissionPreset(page, 'bypass')
  for (const marker of MARKERS) {
    await modelScript.rule({
      name: `omp ungrouped ${marker}`,
      when: ohMyPiChildTurn(`OMPGROUP${marker}`),
      respond: {
        gate: reportGate(marker),
        toolCalls: [
          ohMyPiYieldToolCall(`omp-yield-${marker}`, `OMP_NATIVE_GROUP_REPORT_${marker}`),
        ],
      },
      once: true,
    })
  }
  const start = await modelScript.queue(
    {
      toolCalls: MARKERS.map(marker => spawnSubagentToolCall(AgentProvider.OH_MY_PI, `omp-task-${marker}`, {
        description: `Run the ${marker.toLowerCase()} group task`,
        prompt: modelScript.prompt(`OMPGROUP${marker} Report the requested result.`),
      })),
    },
    { text: 'The parent waits for both native task children.' },
    { text: 'The parent consumed the first native task report.' },
    { text: 'The parent consumed both actual native task reports.' },
  )
  await sendMessage(page, modelScript.prompt('Run both native task children and collect both reports.'))
  await modelScript.waitForSteps(start + 2)
  const spawned = await modelScript.requestAt(start + 1)
  for (const marker of MARKERS)
    expect(nativeToolResult(spawned, `omp-task-${marker}`), 'the spawn returns before the child reports').not.toContain(`OMP_NATIVE_GROUP_REPORT_${marker}`)
  for (const [index, marker] of MARKERS.entries()) {
    await modelScript.waitForGate(reportGate(marker))
    await modelScript.releaseGate(reportGate(marker))
    await modelScript.waitForSteps(start + 3 + index)
    expect(nativeModelContextText(await modelScript.requestAt(start + 2 + index)), `the notice of the ${marker} child holds its report`).toContain(`OMP_NATIVE_GROUP_REPORT_${marker}`)
  }
  await waitForAgentIdle(page)
  const status = await modelScript.status()
  for (const marker of MARKERS)
    expect(status.ruleMatches[`omp ungrouped ${marker}`]).toBe(1)
  await expectUngroupedChildRows(native, { childAgentIds: 'distinct' })
})
