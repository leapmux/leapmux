import { mkdir, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { nativeToolOutcome } from '../helpers/nativeScenario'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { withNativeWorker } from '../helpers/nativeWorker'
import { kiloChartToolCall } from '../helpers/providerToolCalls'
import { createTestDirectory } from '../helpers/runDirectory'
import { visibleOnly } from '../helpers/ui'
import { kiloTest } from '../kilo-fixtures'
import { nativeContext } from './scenarios'

kiloTest('saves a completed Kilo ACP chart result as an inline and reproducible artifact', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  const configDirectory = createTestDirectory('kilo-artifact-config-')
  const toolDirectory = join(configDirectory, 'tools')
  await mkdir(toolDirectory, { recursive: true })
  // Kilo v7.8.40 exposes its built-in chart tool to the VS Code client.
  // This workspace-local tool lets the installed ACP client return a chart
  // result through its ordinary execution, storage, and replay paths.
  await writeFile(join(toolDirectory, 'chart.js'), `
export default {
  description: 'Return a scripted Chart.js configuration for this fixture.',
  args: {title: {type: 'string'}, spec: {type: 'string'}},
  async execute({ title, spec }) {
    return { title: 'chart', output: JSON.stringify(JSON.parse(spec)), metadata: { title } };
  },
};
`)
  await withNativeWorker(context.leapmuxServer, {
    dataDirPrefix: 'kilo-artifact-worker',
    workerName: 'Kilo artifact fixture',
    env: { KILO_CONFIG_DIR: configDirectory },
    privateDirectories: [configDirectory],
  }, async ({ server }) => {
    const chartContext = { ...context, leapmuxServer: server }
    await openNativeAgent(chartContext)
    const name = 'Daily build duration'
    const call = 'build-chart'
    const spec = {
      type: 'bar',
      data: {
        labels: ['Monday', 'Tuesday'],
        datasets: [
          {
            label: 'Seconds',
            data: [13, 21],
          },
        ],
      },
    }
    const turn = await runNativeToolTurn(chartContext, {
      prompt: 'Plot the two build durations.',
      toolCalls: [
        kiloChartToolCall(call, name, spec),
      ],
      answer: 'The build chart is ready.',
    })
    const output = await nativeToolOutcome(chartContext, turn.resultRequest, call)
    expect(JSON.parse(output.text)).toEqual(spec)
    const occurrence = visibleOnly(page.locator('[data-artifact-title="Daily build duration"]'))
    const open = occurrence.getByRole('button', { name: 'Open in tab', exact: true })
    await expect(open).toHaveCount(1)
    const revisionId = await occurrence.getAttribute('data-artifact-revision')
    if (!revisionId)
      throw new Error('The Kilo chart has no saved revision ID.')
    await open.click()
    const reader = page.getByRole('region', { name }).and(page.locator(':visible'))
    await expect(reader.getByText('Version 1', { exact: true })).toBeVisible()
    await expect(reader).toHaveAttribute('data-artifact-revision', revisionId)
    await page.reload()
    await expect(reader.getByText('Version 1', { exact: true })).toBeVisible()
    await expect(reader).toHaveAttribute('data-artifact-revision', revisionId)
    await reader.getByRole('button', { name: 'Back to message' }).click()
    await expect(open).toHaveCount(1)
    await expect(occurrence).toHaveAttribute('data-artifact-revision', revisionId)
  })
})
