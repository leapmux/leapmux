import type { AgentWorkspace } from './helpers/workspace'
import { expect } from '@playwright/test'
import { captureFailoverMedia, captureOverviewMedia, capturePhase2, captureSideQuestionMedia } from '../../scripts/site-media/phase2'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { currentNativeAgent } from './helpers/nativeScenario'
import { gitRepositoryWorkingDir } from './helpers/providerWorkingDir'
import { activeWorkspaceId, assistantBubbles, PLATFORM_MOD, sendMessage, tabById, waitForAgentIdle } from './helpers/ui'
import { authenticatedAgentWorkspace } from './helpers/workspace'

test.use({ deviceScaleFactor: 2 })

const sideQuestionTest = test.extend<{ sideQuestionWorkspace: AgentWorkspace }>({
  sideQuestionWorkspace: authenticatedAgentWorkspace({ provider: AgentProvider.CLAUDE_CODE, prefix: 'side-question' }),
})

const failoverTest = test.extend<{ failoverWorkspace: AgentWorkspace }>({
  failoverWorkspace: authenticatedAgentWorkspace({ provider: AgentProvider.CODEX, prefix: 'failover', workingDir: gitRepositoryWorkingDir }),
})

sideQuestionTest('answers side questions without changing the live transcript or waiting for the running turn', async ({ page, modelScript, sideQuestionWorkspace, leapmuxServer }) => {
  const { id } = await currentNativeAgent({ page, leapmuxServer })
  expect(await activeWorkspaceId(page)).toBe(sideQuestionWorkspace.workspaceId)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const gate = 'phase2-hold-main-turn'
  const mainPrompt = modelScript.prompt('Continue the existing turn when released.')
  const uiQuestion = 'What does the invoice retry test cover?'
  const cliQuestion = modelScript.prompt('Which queue owns the input?')
  await modelScript.queue(
    { text: 'The main turn finished.', gate },
    { text: 'It covers a concurrent retry and an unchanged invoice ID.' },
    { text: 'The live agent owns the queue.' },
  )

  await sendMessage(page, mainPrompt)
  await modelScript.waitForGate(gate)
  try {
    const before = await assistantBubbles(page).count()
    await sendMessage(page, `/btw ${uiQuestion}`)
    const answer = page.getByTestId('side-question-answer')
    await expect(answer).toHaveText('It covers a concurrent retry and an unchanged invoice ID.')
    await expect(page.getByTestId('side-question-popover').getByRole('status')).toContainText('Answered by')
    await expect(assistantBubbles(page)).toHaveCount(before)
    const panel = page.getByTestId('agent-editor-panel')
    await capturePhase2(panel, 'composer-and-side-question')
    await captureSideQuestionMedia(page, panel)
    await page.getByTestId('side-question-popover').getByRole('button', { name: 'Dismiss' }).click()

    const output = await runCLIText(cli, ['agent', 'btw', id, cliQuestion])
    expect(output.stdout).toContain('The live agent owns the queue.')
    await expect(assistantBubbles(page)).toHaveCount(before)
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }
  await expect(assistantBubbles(page).filter({ hasText: 'The main turn finished.' })).toHaveCount(1)
})

failoverTest('replaces a failed agent in its tile and opens Overview and the filtered Digest', async ({ page, modelScript, failoverWorkspace, leapmuxServer }) => {
  const { id: source } = await currentNativeAgent({ page, leapmuxServer })
  const { workspaceId, workingDir } = failoverWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const failure = modelScript.prompt('Exercise the provider failure path.')
  const handoff = modelScript.prompt('Continue the review with the replacement.')
  await runCLI(cli, ['tab', 'rename', source, 'Review the invoice retry'])
  const before = await runCLI(cli, ['tab', 'get', source]) as { tile_id: string }
  expect(before.tile_id).toBeTruthy()

  const failedStep = await modelScript.queue({ error: { status: 400, message: 'The fixture turn failed.', code: 'context_length_exceeded' } })
  await sendMessage(page, failure)
  await modelScript.waitForSteps(failedStep + 1)
  const banner = page.getByTestId('failed-turn-failover-banner')
  await expect(banner).toBeVisible()
  await capturePhase2(banner, 'failed-turn-failover-banner')

  await runCLI(cli, ['agent', 'queue', 'pause', source])
  await runCLI(cli, ['agent', 'send', source, modelScript.prompt('Check the staged patch.')])

  await banner.getByRole('button', { name: 'Failover…' }).click()
  const dialog = page.getByTestId('failover-agent-dialog')
  await expect(dialog.getByRole('button', { name: 'Fail Over' })).toBeEnabled()
  await capturePhase2(dialog, 'failover-agent-dialog')
  await captureFailoverMedia(page, dialog)
  const desktopViewport = page.viewportSize()
  if (desktopViewport) {
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(dialog.getByRole('button', { name: 'Fail Over' })).toBeInViewport()
    await capturePhase2(dialog, 'failover-agent-dialog-mobile')
    await page.setViewportSize(desktopViewport)
  }
  await dialog.getByRole('textbox', { name: 'Handoff note (optional)' }).fill(handoff)
  await dialog.getByRole('button', { name: 'Fail Over' }).click()
  await expect(dialog).toHaveCount(0)

  const replacement = await runCLI(cli, ['agent', 'get', source]) as { id: string }
  expect(replacement.id).not.toBe(source)
  await expect(tabById(page, replacement.id)).toBeVisible()
  const after = await runCLI(cli, ['tab', 'get', replacement.id]) as { tile_id: string }
  expect(after.tile_id).toBe(before.tile_id)
  const queued = await runCLI(cli, ['agent', 'queue', 'list', replacement.id])
  expect(JSON.stringify(queued)).toContain('Check the staged patch.')

  await page.getByTestId('agent-info-trigger').click()
  const info = page.getByTestId('agent-info-popover')
  await expect(info.getByTestId('previous-agent-attempt')).toBeVisible()
  await capturePhase2(info, 'agent-info-attempt')
  await info.getByTestId('previous-agent-attempt').click()
  await expect(page.getByTestId('previous-attempt-dialog')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByTestId('previous-attempt-dialog')).toHaveCount(0)

  await waitForAgentIdle(page)
  const other = await runCLI(cli, ['workspace', 'create', 'Separate Digest Workspace']) as { id: string }
  expect(other.id).toBeTruthy()
  const otherAgent = await runCLI(cli, ['agent', 'open', '--workspace', other.id, '--provider', 'codex', '--dir', workingDir, '--title', 'Separate Digest Agent']) as { id: string }
  const gate = 'phase2-overview-working'
  await modelScript.queue({ text: 'The other workspace finished.', gate })
  await runCLI(cli, ['agent', 'send', otherAgent.id, modelScript.prompt('Summarize the separate workspace.')])
  await modelScript.waitForGate(gate)
  const overview = page.getByTestId('overview-overlay')
  try {
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+m`)
    await expect(overview.getByText('Since You Were Away (Digest)')).toBeVisible()
    await expect(overview.getByText('Turns finished')).toBeVisible()
    await overview.getByRole('radio', { name: 'All Workspaces' }).click()
    await expect(overview.getByText('Separate Digest Workspace · Separate Digest Agent')).toBeVisible()
    await capturePhase2(overview, 'overview-overlay')
    await captureOverviewMedia(page, overview)
    if (desktopViewport) {
      await page.setViewportSize({ width: 390, height: 844 })
      await expect(overview).toBeInViewport()
      await expect(overview.getByRole('radio', { name: 'All Workspaces' })).toHaveAttribute('aria-checked', 'true')
      await expect(overview.getByText('Separate Digest Workspace · Separate Digest Agent')).toBeVisible()
      await capturePhase2(overview, 'overview-overlay-mobile')
      await page.setViewportSize(desktopViewport)
    }
    await page.keyboard.press('Escape')
    await expect(overview).toHaveCount(0)
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }

  const fleet = await runCLI(cli, ['digest']) as { agents: { workspace_id: string }[] }
  expect(fleet.agents.some(agent => agent.workspace_id === other.id)).toBe(true)
  const digest = await runCLI(cli, ['digest', '--workspace', workspaceId]) as { agents: { workspace_id: string }[] }
  expect(digest.agents.length).toBeGreaterThan(0)
  expect(digest.agents.every(agent => agent.workspace_id === workspaceId)).toBe(true)

  const next = await runCLI(cli, ['agent', 'failover', replacement.id, '--provider', 'codex', '--note', handoff]) as {
    id: string
    migrated_queue_items: number
  }
  expect(next.id).not.toBe(replacement.id)
  expect(next.migrated_queue_items).toBeGreaterThan(0)
  await expect(tabById(page, next.id)).toBeVisible()
})
