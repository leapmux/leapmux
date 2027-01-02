/**
 * Automations created, edited, deleted, or granted tidies_memory by agents:
 * - New Automation with check + Bypass -> active immediately -> Needs Attention shows command & Bypass -> Pause in one click
 * - Changed Automation (command + pause) -> Restore version 1 brings back command & active state
 * - Dismiss -> subsequent agent edit (command + tidies_memory) raises Changed Automation again with the tidying right
 * - Deleted Automation (including run --text before delete) -> Deleted Automation stays -> Restore brings it back
 * - A family of Automations spanning two Workers (Worker A run creates Automation on Worker B; family list and pause span both).
 */

import type { HarnessWorker } from './helpers/multiWorker'
import { realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from './agentSettings'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { getAutomationViaAPI, listAutomationsViaAPI, runAutomationViaAPI, saveAutomationViaAPI } from './helpers/automations'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { withExtraClients } from './helpers/multiClient'
import { startMultiWorkerHarness } from './helpers/multiWorker'
import { bashToolCall } from './helpers/providerToolCalls'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { clickWorkspaceMenuItem, needsAttentionRows, openAppAs } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

function indentBlock(text: string): string {
  return text.split('\n').map(line => `  ${line}`).join('\n')
}

test('surfaces New, Changed, Deleted, and tidies_memory Automations by agents and restores them cleanly', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const dir = createTestDirectory('auto-by-agent-')
  const repo = realpathSync(createGitRepo(dir, 'agent-auto-repo'))
  const ws = await createWorkspaceViaAPI(hubUrl, adminToken, 'Agent Authoring')

  // 1. User creates an Automation that an agent will later edit and pause.
  const userAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'User Watch',
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.SMART,
    },
    instruction: modelScript.prompt('Check the service.'),
    events: [
      {
        title: 'Health check',
        kind: {
          case: 'check',
          value: {
            command: 'echo ok; exit 0',
            intervalSeconds: 300,
          },
        },
      },
    ],
    runLimitMs: BigInt(30 * 60 * 1000),
  })

  // Prepare YAML files the scripted agent will apply/create.
  const agentBypassYaml = join(dir, 'agent-bypass.yaml')
  writeFileSync(agentBypassYaml, `name: Agent Bypass Watch
agent:
  provider: claude
  working_dir: ${repo}
  permissions: bypass
events:
  - check: |
      echo "agent check cmd"
      exit 0
    every: 10m
    title: Agent check
instruction: |
${indentBlock(modelScript.prompt('Watch the endpoint (AGENT_BYPASS_RUN).'))}
`)

  const editedUserYaml = join(dir, 'edited-user.yaml')
  writeFileSync(editedUserYaml, `name: User Watch
agent:
  provider: claude
  working_dir: ${repo}
  permissions: smart
events:
  - check: |
      echo "changed by agent"; exit 0
    every: 10m
    title: Health check
instruction: |
${indentBlock(modelScript.prompt('Check the **service**.'))}
`)

  const tempDeleteYaml = join(dir, 'temp-delete.yaml')
  writeFileSync(tempDeleteYaml, `name: Ephemeral Agent Job
agent:
  provider: claude
  scratch: true
events:
  - time: weekdays 09:00
    zone: UTC
instruction: |
${indentBlock(modelScript.prompt('Quick job (EPHEMERAL_RUN_MARKER).'))}
`)

  const tidyEscalationYaml = join(dir, 'agent-tidy-upgrade.yaml')
  writeFileSync(tidyEscalationYaml, `name: Agent Bypass Watch
agent:
  provider: claude
  working_dir: ${repo}
  permissions: bypass
tidies_memory: true
events:
  - check: |
      echo "agent check cmd v2"
      exit 0
    every: 10m
    title: Agent check
instruction: |
${indentBlock(modelScript.prompt('Watch the endpoint (AGENT_BYPASS_RUN).'))}
`)

  await modelScript.rule(
    {
      name: 'ephemeral-run-reply',
      priority: 'high',
      when: { body: 'EPHEMERAL_RUN_MARKER' },
      respond: { text: 'Ephemeral run answered.' },
    },
    {
      name: 'agent-author-step1-done',
      priority: 'high',
      when: { body: 'call_agent_auto_step1' },
      respond: { text: 'Created bypass automation, edited user automation, and created-ran-deleted ephemeral job.' },
    },
    {
      name: 'agent-author-step1',
      priority: 'high',
      when: { body: 'AGENT_AUTO_STEP_1' },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_agent_auto_step1',
            [
              `leapmux automation create "${agentBypassYaml}"`,
              `leapmux automation apply "${editedUserYaml}"`,
              `leapmux automation pause "${userAuto.automationId}"`,
              `EPH=$(leapmux automation create "${tempDeleteYaml}" -q)`,
              `leapmux automation run "$EPH" --text "one-off run before delete"`,
              `leapmux automation delete "$EPH"`,
            ].join(' && '),
          ),
        ],
      },
    },
  )

  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['agent:write', 'automation:write', 'worker:read', 'workspace:read'] })
  const authorId = await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'agent authoring automations'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Author Agent',
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, ws, 1)
  await runCLI(cli, ['agent', 'send', authorId, modelScript.prompt('Manage automations (AGENT_AUTO_STEP_1).')])

  await openAppAs(page, adminToken)

  // Verify New Automation (Agent Bypass Watch) appears with command and Bypass, and Pause works in one step.
  const newCard = needsAttentionRows(page).filter({ hasText: 'Agent Bypass Watch' })
  await expect(newCard).toBeVisible()
  await expect(newCard).toContainText('agent check cmd')
  await expect(newCard).toContainText(/Bypass/i)
  await newCard.getByRole('button', { name: 'Pause' }).click()
  await retryUntilPass(async () => {
    const all = await listAutomationsViaAPI(leapmuxServer)
    const found = all.find(a => a.name === 'Agent Bypass Watch')
    expect(found).toBeDefined()
    expect(found!.pauseReason).not.toBe(0)
  })

  // Verify Changed Automation (User Watch) appears, and Restore version 1 brings back original command + active state.
  const changedCard = needsAttentionRows(page).filter({ hasText: 'User Watch' })
  await expect(changedCard).toBeVisible()
  await changedCard.getByRole('button', { name: /Review/i }).first().click()
  const reviewDialog = page.getByRole('dialog')
  await expect(reviewDialog).toBeVisible()
  await expect(reviewDialog).toContainText('changed by agent')
  await expect(reviewDialog.locator('strong').filter({ hasText: 'service' }).first()).toBeVisible()
  await expect(reviewDialog.getByRole('button', { name: 'Acknowledge' })).toBeVisible()
  await reviewDialog.getByRole('button', { name: 'Show Source' }).first().click()
  await expect(reviewDialog).toContainText('Check the **service**.')
  await reviewDialog.getByRole('button', { name: 'Restore' }).last().click()
  await retryUntilPass(async () => {
    const detail = await getAutomationViaAPI(leapmuxServer, userAuto.automationId)
    expect(detail.automation?.pauseReason).toBe(0)
    const ev = detail.spec?.events[0]?.kind
    expect(ev?.case === 'check' ? ev.value.command : '').toContain('echo ok; exit 0')
  })

  // Verify Deleted Automation (Ephemeral Agent Job) stays in Needs Attention and Restore brings it back.
  const deletedCard = needsAttentionRows(page).filter({ hasText: 'Ephemeral Agent Job' })
  await expect(deletedCard).toBeVisible()
  await deletedCard.getByRole('button', { name: 'Restore' }).click()
  await retryUntilPass(async () => {
    const all = await listAutomationsViaAPI(leapmuxServer)
    const restored = all.find(a => a.name === 'Ephemeral Agent Job')
    expect(restored).toBeDefined()
    expect(restored!.news).toBe(0)
  })

  // Dismiss Agent Bypass Watch, then have an agent edit its command and add tidies_memory: true -> Needs Attention raises Changed Automation again.
  await newCard.getByRole('button', { name: 'Dismiss' }).click()
  await expect(newCard).toHaveCount(0)

  await modelScript.rule(
    {
      name: 'agent-author-step2-done',
      priority: 'high',
      when: { body: 'call_agent_auto_step2' },
      respond: { text: 'Updated command and added tidies_memory to Agent Bypass Watch.' },
    },
    {
      name: 'agent-author-step2',
      priority: 'high',
      when: { body: 'AGENT_AUTO_STEP_2' },
      respond: {
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'call_agent_auto_step2', `leapmux automation apply "${tidyEscalationYaml}"`),
        ],
      },
    },
  )
  const author2Id = await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'agent upgrading automation tidies_memory'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Author Agent 2',
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, ws, 2)
  await runCLI(cli, ['agent', 'send', author2Id, modelScript.prompt('Enable tidying (AGENT_AUTO_STEP_2).')])

  const tidyAlert = needsAttentionRows(page).filter({ hasText: 'Agent Bypass Watch' })
  await expect(tidyAlert).toBeVisible()
  await expect(tidyAlert).toContainText('Changed Automation')
  await expect(tidyAlert).toContainText('agent check cmd v2')
  await tidyAlert.getByRole('button', { name: /Review/i }).first().click()
  await expect(page.getByRole('dialog')).toContainText(/tidies|memory/i)
})

test('tracks and pauses an Automation family spanning two Workers', async ({ browser, modelScript }) => {
  const harness = await startMultiWorkerHarness(2)
  const [workerA, workerB] = harness.workers as [HarnessWorker, HarnessWorker]
  try {
    const onA = { hubUrl: harness.hubUrl, adminToken: harness.adminToken, workerId: workerA.id }
    const onB = { hubUrl: harness.hubUrl, adminToken: harness.adminToken, workerId: workerB.id }

    const dir = createTestDirectory('auto-two-worker-family-')
    const repo = realpathSync(createGitRepo(dir, 'family-repo'))
    const childYaml = join(dir, 'family-child-b.yaml')
    writeFileSync(childYaml, `name: Family Child B
agent:
  provider: claude
  scratch: true
events:
  - time: weekdays 09:00
    zone: UTC
instruction: |
${indentBlock(modelScript.prompt('Child automation on Worker B.'))}
`)

    const FAMILY_START = 'AUTO_FAMILY_TWO_WORKER_CREATE'
    await modelScript.rule(
      {
        name: 'auto-family-done',
        priority: 'high',
        when: { body: 'call_auto_family_create_b' },
        respond: { text: 'Created child Automation on Worker B.' },
      },
      {
        name: 'auto-family-start',
        priority: 'high',
        when: { body: FAMILY_START },
        respond: {
          toolCalls: [
            bashToolCall(
              AgentProvider.CLAUDE_CODE,
              'call_auto_family_create_b',
              `leapmux automation create "${childYaml}" --worker "${workerB.id}"`,
            ),
          ],
        },
      },
    )

    const parentAuto = await saveAutomationViaAPI(onA, {
      name: 'Family Parent A',
      launch: {
        agentProvider: AgentProvider.CLAUDE_CODE,
        workingDir: repo,
        permissionPreset: PermissionPresetKind.BYPASS,
      },
      instruction: modelScript.prompt(`Create a child Automation on Worker B (${FAMILY_START}).`),
      events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
      runLimitMs: BigInt(30 * 60 * 1000),
    })
    const parentWsId = parentAuto.response.automation!.workspaceId

    await runAutomationViaAPI(onA, parentAuto.automationId)

    let childAutoId = ''
    await retryUntilPass(async () => {
      const onBList = await listAutomationsViaAPI(onB)
      const child = onBList.find(a => a.name === 'Family Child B')
      expect(child).toBeDefined()
      expect(child!.ancestors.some(a => a.automationId === parentAuto.automationId)).toBe(true)
      childAutoId = child!.automationId
    })

    await withExtraClients(browser, harness, 1, async ([clientPage]) => {
      await openAppAs(clientPage, harness.adminToken)

      // Needs Attention identifies the child on Worker B as created by a run of Family Parent A.
      const childNotice = needsAttentionRows(clientPage).filter({ hasText: 'Family Child B' })
      await expect(childNotice).toBeVisible()
      await expect(childNotice).toContainText('by a run of Family Parent A')

      // Show Runs… on Family Parent A lists Family Child B in its family section across Workers.
      await clickWorkspaceMenuItem(clientPage, parentWsId, 'Show Runs…')
      const runsDialog = clientPage.getByRole('dialog', { name: 'Family Parent A' })
      await expect(runsDialog).toBeVisible()
      const familySection = runsDialog.getByTestId('automation-runs-family')
      await expect(familySection).toBeVisible()
      await expect(familySection).toContainText('Family Child B')
      await clientPage.keyboard.press('Escape')
      await expect(runsDialog).toBeHidden()

      // Pausing Family Parent A offers the family dialog; opting in pauses Family Child B on Worker B also.
      await clickWorkspaceMenuItem(clientPage, parentWsId, 'Pause')
      const familyDialog = clientPage.getByTestId('automation-family-dialog')
      await expect(familyDialog).toBeVisible()
      await familyDialog.getByRole('checkbox').check()
      await familyDialog.getByRole('button', { name: 'Pause', exact: true }).click()
      await expect(familyDialog).toBeHidden()

      await retryUntilPass(async () => {
        const [parentDetail, childDetail] = await Promise.all([
          getAutomationViaAPI(onA, parentAuto.automationId),
          getAutomationViaAPI(onB, childAutoId),
        ])
        expect(parentDetail.automation?.pauseReason).not.toBe(0)
        expect(childDetail.automation?.pauseReason).not.toBe(0)
      })
    })
  }
  finally {
    await harness.stop()
  }
})
