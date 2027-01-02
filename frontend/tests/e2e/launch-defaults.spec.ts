/**
 * Launch defaults in Preferences -> Agents, the fresh agent launcher, agent-opened agents,
 * the New Automation form, `leapmux agent defaults` CLI, and Needs Attention review notices.
 */

import { readFileSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, DefaultPermission, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from './agentSettings'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { deleteAllAutomationsViaAPI, saveAutomationViaAPI } from './helpers/automations'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { resetMemoryViaAPI, setLaunchDefaultsViaAPI } from './helpers/memory'
import { MOCK_MODELS } from './helpers/mockAgentEnvironment'
import { bashToolCall } from './helpers/providerToolCalls'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import {
  assistantBubbles,
  clickRowMenuItem,
  clickWorkspaceMenuItem,
  expectSettingsOptionChosen,
  needsAttentionRows,
  openAppAs,
  openPreferencesDialog,
  openWorkspace,
  preferencesView,
  sendMessage,
  setWorkingDir,
  sidebarSectionHeader,
  visibleLauncher,
  waitForSettingsHydrated,
  waitForWorker,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

test('configures launch defaults in Preferences -> Agents, persists across reload, pre-fills fresh launcher, and clears model/effort on agent switch', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const repo = realpathSync(createGitRepo(createTestDirectory('launch-def-codex-'), 'codex-repo'))
  const ws = await createWorkspaceViaAPI(hubUrl, adminToken, 'Codex Defaults Workspace')

  // Configure New agent tabs in Preferences -> Agents -> Launch defaults: Codex + Smart.
  await openAppAs(page, adminToken)
  await openPreferencesDialog(page)
  const prefs = preferencesView(page)
  await expect(prefs).toBeVisible()
  await prefs.getByTestId('preferences-nav-agents').click()
  const newTabsRow = prefs.getByTestId('launch-defaults-newTabs')
  await expect(newTabsRow).toBeVisible()
  const smartRadio = newTabsRow.getByRole('radio', { name: 'Smart', exact: true })
  await expect(newTabsRow.getByRole('radio', { name: 'Agent’s Default', exact: true })).toHaveAttribute('aria-checked', 'true')
  await smartRadio.click()
  await expect(smartRadio).toBeEnabled()
  await expect(smartRadio).toHaveAttribute('aria-checked', 'true')

  // Pick Codex, then pick GPT-5.6-Luna via the model picker, then pick non-default High effort in New agent tabs.
  await newTabsRow.getByTestId('launcher-model-picker-trigger').click()
  const pickerMenu = page.locator('[data-testid="launcher-model-picker-menu"]:visible')
  await expect(pickerMenu).toBeVisible()
  await pickerMenu.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`).click()
  await expect(newTabsRow.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await newTabsRow.getByTestId('launcher-model-picker-trigger').click()
  const modelMenu = page.locator('[data-testid="launcher-model-picker-menu"]:visible')
  await expect(modelMenu).toBeVisible()
  await modelMenu.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-${MOCK_MODELS.openai}`).click()
  await expect(newTabsRow.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await expect(newTabsRow.getByTestId('launcher-model-picker-trigger')).toContainText('GPT-5.6-Luna')
  const effortTrigger = newTabsRow.getByTestId('launch-defaults-newTabs-effort-trigger')
  await expect(effortTrigger).toBeEnabled()
  await effortTrigger.click()
  await page.locator('[data-testid="launch-defaults-newTabs-effort-high"]:visible').click()
  await expect(effortTrigger).toContainText('High')

  // Reload the page and confirm agent, model, effort, and permissions all persisted.
  await page.reload()
  await openPreferencesDialog(page)
  const reloadedPrefs = preferencesView(page)
  await reloadedPrefs.getByTestId('preferences-nav-agents').click()
  const reloadedNewTabs = reloadedPrefs.getByTestId('launch-defaults-newTabs')
  await expect(reloadedNewTabs.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await expect(reloadedNewTabs.getByTestId('launcher-model-picker-trigger')).toContainText('GPT-5.6-Luna')
  await expect(reloadedNewTabs.getByTestId('launch-defaults-newTabs-effort-trigger')).toContainText('High')
  await expect(reloadedNewTabs.getByRole('radio', { name: 'Smart', exact: true })).toHaveAttribute('aria-checked', 'true')
  await page.keyboard.press('Escape')
  await expect(reloadedPrefs).toBeHidden()

  // Open a fresh workspace launcher: Codex, GPT-5.6-Luna, High effort, and Smart permissions are pre-filled.
  await openWorkspace(page, ws)
  const launcher = visibleLauncher(page)
  await waitForWorker(page)
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('GPT-5.6-Luna')
  await expect(launcher.getByTestId('launcher-effort-trigger')).toContainText('High')

  const moreTrigger = launcher.getByTestId('launcher-more-options-trigger')
  const moreMenu = launcher.getByTestId('launcher-more-options-menu')
  await moreTrigger.click()
  await expect(moreMenu).toBeVisible()
  const approvalPolicy = moreMenu.getByTestId('launcher-opt-permissionMode-trigger')
  await expect(approvalPolicy).toContainText('Approval Policy')
  await expect(approvalPolicy).toContainText('Approve for Me')
  await expect(moreMenu.getByTestId(`launcher-preset-${PermissionPresetKind.SMART}`)).toHaveAttribute('aria-checked', 'true')
  await page.keyboard.press('Escape')
  await expect(moreMenu).toBeHidden()

  // Switching to Claude Code clears Codex default model and effort while keeping Smart permissions.
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  const switchMenu = page.locator('[data-testid="launcher-model-picker-menu"]:visible')
  await expect(switchMenu).toBeVisible()
  await switchMenu.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Claude Code')
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).not.toContainText('GPT-5.6-Luna')
  await expect(launcher.getByTestId('launcher-mode-trigger')).toContainText(/Auto|Smart/i)
  await expect(launcher.getByTestId('launcher-effort-trigger')).not.toContainText('High')

  // Switch back to Codex + GPT-5.6-Luna and launch.
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  const backMenu = page.locator('[data-testid="launcher-model-picker-menu"]:visible')
  await expect(backMenu).toBeVisible()
  await backMenu.getByTestId(`agent-provider-option-${AgentProvider.CODEX}`).click()
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  const backModelMenu = page.locator('[data-testid="launcher-model-picker-menu"]:visible')
  await expect(backModelMenu).toBeVisible()
  await backModelMenu.getByTestId(`launcher-model-option-${AgentProvider.CODEX}-${MOCK_MODELS.openai}`).click()
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('GPT-5.6-Luna')

  // Launch Codex with Smart permissions and verify it runs with Approve for Me.
  await setWorkingDir(page, repo)
  await launcher.getByTestId('launch-agent').click()
  await expect(launcher).toHaveCount(0)

  await waitForSettingsHydrated(page, 'permissionMode')
  await expectSettingsOptionChosen(page, 'permissionMode-auto-review')
  await expectSettingsOptionChosen(page, 'permission_profile-:workspace')

  const step = await modelScript.queue({ text: 'Codex is working with launch defaults.' })
  await sendMessage(page, modelScript.prompt('Confirm Codex works with launch defaults.'))
  await modelScript.waitForSteps(step + 1)
  await expect(assistantBubbles(page).filter({ hasText: 'Codex is working with launch defaults.' })).toHaveCount(1)

  await resetMemoryViaAPI(leapmuxServer)
})

test('applies launch defaults to agent-opened children, New Automation form, CLI read/set/reset, and Needs Attention review notices', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const dir = createTestDirectory('launch-def-')
  const repo = realpathSync(createGitRepo(dir, 'defaults-repo'))
  const readOut = join(dir, 'tab-defaults-read.json')
  const writeOut = join(dir, 'tab-defaults-write.json')
  const ws = await createWorkspaceViaAPI(hubUrl, adminToken, 'Launch Defaults Workspace')
  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['agent:write', 'worker:read', 'workspace:read', 'memory:read', 'memory:write'] })

  // 1. Configure defaults via CLI (`leapmux agent defaults`), verify read/set/reset.
  const setOpened = await runCLI(cli, ['agent', 'defaults', '--context', 'opened-by-agents', '--provider', 'codex', '--model', MOCK_MODELS.openai, '--effort', 'high', '--permissions', 'bypass']) as {
    opened_by_agents: { provider?: string, model?: string, effort?: string, permissions: string }
  }
  expect(setOpened.opened_by_agents).toMatchObject({ provider: 'codex', model: MOCK_MODELS.openai, effort: 'high', permissions: 'bypass' })

  const setAuto = await runCLI(cli, ['agent', 'defaults', '--context', 'new-automations', '--provider', 'codex', '--model', MOCK_MODELS.openai, '--effort', 'high', '--permissions', 'bypass']) as {
    new_automations: { provider?: string, model?: string, effort?: string, permissions: string }
  }
  expect(setAuto.new_automations).toMatchObject({ provider: 'codex', model: MOCK_MODELS.openai, effort: 'high', permissions: 'bypass' })

  const readAll = await runCLI(cli, ['agent', 'defaults']) as {
    new_tabs: { permissions: string }
    opened_by_agents: { provider?: string, model?: string, effort?: string, permissions: string }
    new_automations: { provider?: string, model?: string, effort?: string, permissions: string }
  }
  expect(readAll.opened_by_agents).toMatchObject({ provider: 'codex', model: MOCK_MODELS.openai, effort: 'high', permissions: 'bypass' })
  expect(readAll.new_automations).toMatchObject({ provider: 'codex', model: MOCK_MODELS.openai, effort: 'high', permissions: 'bypass' })

  // 2. New Automation form reflects new_automations (Codex + GPT-5.6-Luna + High + Bypass),
  //    while editing an existing Automation ignores later new_automations changes.
  await openAppAs(page, adminToken)
  await openWorkspace(page, ws)
  const section = sidebarSectionHeader(page, 'workspaces_in_progress')
  await clickRowMenuItem(null, section.getByTestId('sidebar-section-menu-workspaces_in_progress'), page.getByRole('menuitem', { name: 'New Automation…' }))
  const autoDialog = page.getByTestId('automation-dialog')
  await expect(autoDialog).toBeVisible()
  await expect(autoDialog.getByTestId('launcher-model-picker-trigger')).toContainText('Codex')
  await expect(autoDialog.getByTestId('launcher-model-picker-trigger')).toContainText('GPT-5.6-Luna')
  await expect(autoDialog.getByTestId('launcher-effort-trigger')).toContainText('High')
  await expect(autoDialog).toContainText(/Bypass/i)
  await page.keyboard.press('Escape')
  await expect(autoDialog).toBeHidden()

  // Create an existing Automation on Claude Code + Sonnet + Smart, then mutate new_automations to Claude + Opus + High + Bypass
  // and verify opening the existing Automation for editing retains its stored launch settings.
  const createdAuto = await saveAutomationViaAPI(leapmuxServer, {
    name: 'Existing Launch Defaults Auto',
    instruction: 'Check repository status.',
    runLimitMs: BigInt(30 * 60 * 1000),
    launch: {
      agentProvider: AgentProvider.CLAUDE_CODE,
      workingDir: repo,
      permissionPreset: PermissionPresetKind.SMART,
      options: { model: MOCK_MODELS.anthropic },
    },
    events: [{ title: 'Daily', kind: { case: 'time', value: { expression: 'daily 09:00', timeZone: 'UTC' } } }],
  })
  const createdAutoWsId = createdAuto.response.automation?.workspaceId
  expect(createdAutoWsId).toBeTruthy()
  await runCLI(cli, ['agent', 'defaults', '--context', 'new-automations', '--provider', 'claude-code', '--model', 'opus', '--effort', 'high', '--permissions', 'bypass'])
  await clickWorkspaceMenuItem(page, createdAutoWsId!, 'Edit…')
  const editAutoDialog = page.getByTestId('automation-configuration').filter({ visible: true })
  await expect(editAutoDialog).toBeVisible()
  await expect(editAutoDialog.getByTestId('launcher-model-picker-trigger')).toContainText('Claude Code')
  await expect(editAutoDialog.getByTestId('launcher-model-picker-trigger')).toContainText('Sonnet')
  await expect(editAutoDialog.getByTestId('launcher-model-picker-trigger')).not.toContainText('Opus')
  await expect(editAutoDialog.getByTestId('launcher-mode-trigger')).toContainText(/Auto|Smart/i)
  await expect(editAutoDialog.getByTestId('launcher-effort-trigger')).not.toContainText('High')
  await editAutoDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editAutoDialog).toBeHidden()
  await openWorkspace(page, ws)

  // Reset new_automations back to Smart so the agent edit below switches it to Bypass cleanly.
  await runCLI(cli, ['agent', 'defaults', '--context', 'new-automations', '--reset'])
  const afterReset = await runCLI(cli, ['agent', 'defaults', '--context', 'new-automations']) as {
    new_automations: { provider?: string, permissions: string }
  }
  expect(afterReset.new_automations.provider).toBeUndefined()
  expect(afterReset.new_automations.permissions).toBe('smart')

  // 3. A Claude Code parent agent runs `leapmux agent defaults`, sets Bypass for new-automations,
  //    and opens a child agent WITHOUT --provider or --permissions -> child inherits opened_by_agents (Codex + Bypass)!
  const AGENT_PROMPT = 'LAUNCH_DEFAULTS_TAB_CHECK'
  const CHILD_PROMPT = modelScript.prompt('LAUNCH_DEFAULTS_CHILD_HELLO')
  await modelScript.rule(
    {
      name: 'launch-def-parent-done',
      priority: 'high',
      when: { body: 'call_launch_defaults_check' },
      respond: { text: 'Checked launch defaults and opened child.' },
    },
    {
      name: 'launch-def-child-hello',
      priority: 'high',
      when: { body: 'LAUNCH_DEFAULTS_CHILD_HELLO' },
      respond: { text: 'Codex child agent ready.' },
    },
    {
      name: 'launch-def-parent',
      priority: 'high',
      when: { body: AGENT_PROMPT },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_launch_defaults_check',
            [
              `leapmux agent defaults --json > "${readOut}"`,
              `leapmux agent defaults --context new-automations --provider codex --permissions bypass --json > "${writeOut}"`,
              `leapmux agent open --child --dir "${repo}" --title "Inherited Child" --message "${CHILD_PROMPT}" -q`,
            ].join('; '),
          ),
        ],
      },
    },
  )

  const parentId = await openAgentViaAPI(leapmuxServer, ws, deliberateWorkingDir(repo, 'launch defaults parent agent'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Parent Claude Agent',
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, ws, 1)
  await runCLI(cli, ['agent', 'send', parentId, modelScript.prompt(`Inspect launch defaults and spawn child (${AGENT_PROMPT}).`)])

  // Child inherits opened_by_agents provider (codex), model, effort, and bypass permissions despite Claude Code parent!
  await retryUntilPass(async () => {
    const listed = await runCLI(cli, ['agent', 'list', '--workspace', ws]) as {
      agents: Array<{ title: string, provider?: string, model?: string, effort?: string, permission_mode?: string }>
    }
    const child = listed.agents.find(a => a.title === 'Inherited Child')
    expect(child).toBeDefined()
    expect(child!.provider).toBe('codex')
    expect(child!.model).toBe(MOCK_MODELS.openai)
    expect(child!.effort).toBe('high')
    expect(child!.permission_mode).toMatch(/never|bypass/i)
  })

  await retryUntilPass(async () => {
    const parentMsgs = await runCLI(cli, ['agent', 'messages', parentId, '--limit', '10']) as { messages: Array<{ text?: string }> }
    expect(JSON.stringify(parentMsgs)).toContain('Checked launch defaults and opened child.')
  })

  // Verify read and write output from inside the agent tab.
  const tabReadEnvelope = JSON.parse(readFileSync(readOut, 'utf8')) as {
    data: {
      opened_by_agents: { provider?: string, permissions: string }
      new_automations: { permissions: string }
    }
  }
  expect(tabReadEnvelope.data.opened_by_agents).toMatchObject({ provider: 'codex', permissions: 'bypass' })
  expect(tabReadEnvelope.data.new_automations).toMatchObject({ permissions: 'smart' })

  const tabWriteEnvelope = JSON.parse(readFileSync(writeOut, 'utf8')) as {
    data: { new_automations?: { provider?: string, permissions?: string } }
  }
  expect(tabWriteEnvelope.data.new_automations).toMatchObject({ provider: 'codex', permissions: 'bypass' })

  // 4. Post-change notice appears in Needs Attention while Shared Memory is Off, shows amber warning, and restores on Restore Version 1.
  const row = needsAttentionRows(page).filter({ hasText: 'Changed Launch Defaults' })
  await expect(row).toBeVisible()
  await expect(row).toContainText('Bypass')
  const reviewBtn = row.getByTestId('needs-attention-review')
  await expect(reviewBtn).not.toHaveAttribute('aria-disabled', 'true')
  await reviewBtn.click()
  const dialog = page.getByTestId('memory-notice-review')
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('heading', { level: 2 })).toContainText('Changed Launch Defaults')
  await expect(dialog.getByTestId('memory-notice-permission-warning')).toBeVisible()
  await expect(dialog.getByTestId('memory-notice-launch-defaults-table')).toContainText('Bypass')
  const restoreBtn = dialog.getByRole('button', { name: 'Restore Version 1' })
  await expect(restoreBtn).not.toHaveAttribute('aria-disabled', 'true')
  await restoreBtn.click()
  await expect(dialog).toBeHidden()

  // Verify Restore Version 1 reverted new_automations back to smart.
  await retryUntilPass(async () => {
    const updated = await runCLI(cli, ['agent', 'defaults', '--context', 'new-automations']) as {
      new_automations: { provider?: string, permissions: string }
    }
    expect(updated.new_automations).toMatchObject({ permissions: 'smart' })
  })

  await deleteAllAutomationsViaAPI(leapmuxServer)
  await setLaunchDefaultsViaAPI(leapmuxServer, {
    newTabs: { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.AGENT_DEFAULT },
    openedByAgents: { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.AGENT_DEFAULT },
    newAutomations: { provider: AgentProvider.UNSPECIFIED, model: '', effort: '', permission: DefaultPermission.AGENT_DEFAULT },
  })
  await resetMemoryViaAPI(leapmuxServer)
})
