import { expect } from '@playwright/test'
import { OH_MY_PI_DIALOG_METHOD, OH_MY_PI_EVENT } from '../../../src/generated/contracts/ohmypi-protocol'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { withCleanup } from '../helpers/cleanup'
import { watchNativeControls } from '../helpers/nativeControlWatch'
import { readNativeMessageSnapshot } from '../helpers/nativeMessages'
import { currentNativeAgent, nativeAgentById, nativeModelContextText } from '../helpers/nativeScenario'
import { readNativeStoredControlDecision, readObservedNativeDecision, waitForOneNativeControl } from '../helpers/nativeStoredControlDecision'
import { bashToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { answerPlanReview, assistantBubbles, chatScrollContainer, controlActions, controlBanner, enterControlFeedback, expectSettingsChip, expectSettingsOptionChosen, messageContents, openWorkspace, planReviewButton, savedControlAnswer, sendMessage, userBubbles, visibleOnly, waitForAgentIdle } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('approves a native Oh My Pi plan, reads the full plan file, and executes in the same turn', async ({ native, page, leapmuxServer, modelScript }) => {
  const agent = await currentNativeAgent(native)
  const watch = await watchNativeControls(leapmuxServer, agent.id)
  // More than 12 lines so omp truncates the dialog title preview and LeapMux must read planFilePath.
  const longPlan = [
    '# Full Approval Plan',
    '',
    ...Array.from({ length: 14 }, (_, i) => `- Step ${i + 1}: keep files clean`),
    '- Final line beyond omp title preview: FULL_PLAN_TAIL_MARKER',
  ].join('\n')

  await withCleanup(async () => {
    await sendMessage(page, '/plan')
    await expect(chatScrollContainer(page)).toContainText('Plan mode on.')
    await waitForAgentIdle(page)
    await expectSettingsChip(page, 'Plan')

    const start = await modelScript.queue(
      {
        toolCalls: [
          writeToolCall(AgentProvider.OH_MY_PI, 'write-approval-plan', { path: 'local://approval-plan.md', content: longPlan }),
          bashToolCall(AgentProvider.OH_MY_PI, 'propose-approval-plan', 'propose approval'),
        ],
      },
      { text: 'OMP_PLAN_APPROVED' },
    )
    await sendMessage(page, modelScript.prompt('Propose the long plan.'))
    await modelScript.waitForSteps(start + 1)

    const banner = controlBanner(page)
    await expect(banner).toContainText('Plan ready for review')
    await expect(chatScrollContainer(page)).toContainText('FULL_PLAN_TAIL_MARKER')
    const observed = await waitForOneNativeControl(watch)
    await answerPlanReview(page, 'approve')

    await expect(banner).toHaveCount(0)
    await modelScript.waitForSteps(start + 2)
    const continuation = await modelScript.requestAt(start + 1)
    expect(nativeModelContextText(continuation)).toContain('Plan approved.')
    await expect(assistantBubbles(page).filter({ hasText: 'OMP_PLAN_APPROVED' }).last()).toBeVisible()
    await waitForAgentIdle(page)
    await expect(savedControlAnswer(page)).toHaveText('Approve')
    await expectSettingsChip(page, 'Default')

    const { decision } = await readObservedNativeDecision(native, agent, watch, observed)
    expect(decision.request).toMatchObject({
      type: OH_MY_PI_EVENT.ExtensionUIRequest,
      id: observed.requestId,
      method: OH_MY_PI_DIALOG_METHOD.Select,
      options: ['Approve and execute', 'Refine plan'],
    })
    expect(decision.response).toEqual({
      type: OH_MY_PI_EVENT.ExtensionUIResponse,
      id: observed.requestId,
      value: 'Approve and execute',
    })

    await page.reload()
    await expect(savedControlAnswer(page)).toHaveText('Approve')
    await expectSettingsChip(page, 'Default')
    await expect(chatScrollContainer(page)).toContainText('FULL_PLAN_TAIL_MARKER')
  }, async () => watch.cancel())
})

ohMyPiTest('rejects a native Oh My Pi plan with feedback and keeps planning', async ({ native, page, leapmuxServer, modelScript }) => {
  const agent = await currentNativeAgent(native)
  const watch = await watchNativeControls(leapmuxServer, agent.id)
  const plan = '# Refine Probe Plan\n\n- Change no files.'

  await withCleanup(async () => {
    await sendMessage(page, '/plan')
    await expect(chatScrollContainer(page)).toContainText('Plan mode on.')
    await waitForAgentIdle(page)
    await expectSettingsChip(page, 'Plan')

    const start = await modelScript.queue(
      {
        toolCalls: [
          writeToolCall(AgentProvider.OH_MY_PI, 'write-refine-plan', { path: 'local://refine-plan.md', content: plan }),
          bashToolCall(AgentProvider.OH_MY_PI, 'propose-refine-plan', 'propose refine'),
        ],
      },
      { text: 'WAITING_FOR_REFINEMENT' },
      {
        toolCalls: [
          writeToolCall(AgentProvider.OH_MY_PI, 'write-refined-plan', { path: 'local://refine-plan.md', content: '# Refined Read-Only Plan\n\n- Keep changes read-only.' }),
          bashToolCall(AgentProvider.OH_MY_PI, 'propose-refined-plan', 'propose refine'),
        ],
      },
      { text: 'REFINED_PLAN_APPROVED' },
    )
    await sendMessage(page, modelScript.prompt('Propose the plan to refine.'))
    await modelScript.waitForSteps(start + 1)

    const banner = controlBanner(page)
    await expect(banner).toContainText('Plan ready for review')
    const observed = await waitForOneNativeControl(watch)
    await enterControlFeedback(page, 'Keep changes read-only')
    await expect(planReviewButton(page, 'reject')).toHaveText('Send Feedback')
    await answerPlanReview(page, 'reject')

    await modelScript.waitForSteps(start + 3)
    const feedbackRequest = await modelScript.requestAt(start + 2)
    expect(nativeModelContextText(feedbackRequest)).toContain('Keep changes read-only')
    await expect(userBubbles(page).getByText('Keep changes read-only', { exact: true })).toBeVisible()

    const snapshot = await readNativeMessageSnapshot(native, agent.id)
    expect(readNativeStoredControlDecision(snapshot, observed.requestId).response).toEqual({
      type: OH_MY_PI_EVENT.ExtensionUIResponse,
      id: observed.requestId,
      value: 'Refine plan',
    })

    // Plan mode stayed active, so the follow-up turn proposed a refined plan.
    await expectSettingsChip(page, 'Plan')
    await expect(banner).toContainText('Plan ready for review')
    await expect(chatScrollContainer(page)).toContainText('Refined Read-Only Plan')
    await answerPlanReview(page, 'approve')
    await expect(banner).toHaveCount(0)
    await modelScript.waitForSteps(start + 4)
    await expect(assistantBubbles(page).filter({ hasText: 'REFINED_PLAN_APPROVED' }).last()).toBeVisible()
    await waitForAgentIdle(page)
    await expectSettingsChip(page, 'Default')
  }, async () => watch.cancel())
})

ohMyPiTest('approves a native Oh My Pi plan with Clear Context into a fresh session', async ({ native, page, modelScript }) => {
  const agent = await currentNativeAgent(native)
  const originalSession = agent.agentSessionId
  expect(originalSession).not.toBe('')

  await sendMessage(page, '/plan')
  await expect(chatScrollContainer(page)).toContainText('Plan mode on.')
  await waitForAgentIdle(page)
  await expectSettingsChip(page, 'Plan')

  const plan = modelScript.prompt('# Clear Context Plan\n\n- Complete without touching any file.')
  const start = await modelScript.queue(
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'write-clear-plan', { path: 'local://clear-plan.md', content: plan }),
        bashToolCall(AgentProvider.OH_MY_PI, 'propose-clear-plan', 'propose clear'),
      ],
    },
    { text: 'OMP_FRESH_PLAN_DONE' },
  )
  await sendMessage(page, modelScript.prompt('Propose the clear-context plan.'))
  await modelScript.waitForSteps(start + 1)

  await expect(controlBanner(page)).toContainText('Plan ready for review')
  await visibleOnly(page.getByTestId('plan-clear-context-checkbox')).locator('input[type="checkbox"]').check()
  await answerPlanReview(page, 'approve')

  await retryUntilPass(async () => {
    const current = (await nativeAgentById(native, agent.id))?.agentSessionId ?? ''
    expect(current).not.toBe('')
    expect(current).not.toBe(originalSession)
  })
  await modelScript.waitForSteps(start + 2)
  await expect(messageContents(page).filter({ hasText: 'Context cleared' })).toHaveCount(1)
  await expect(chatScrollContainer(page).getByText('OMP_FRESH_PLAN_DONE', { exact: true })).toHaveCount(1)
  await waitForAgentIdle(page)
  await expectSettingsChip(page, 'Default')
  const freshRequest = await modelScript.requestAt(start + 1)
  expect(nativeModelContextText(freshRequest)).toContain('Clear Context Plan')
})

ohMyPiTest('approves a native Oh My Pi plan from Write mode into Bypass mode live', async ({ page, askingOhMyPiWorkspace, modelScript }) => {
  await openWorkspace(page, askingOhMyPiWorkspace.workspaceId)
  await expectSettingsChip(page, 'Default')
  await expectSettingsOptionChosen(page, 'permissionMode-write')

  await sendMessage(page, '/plan')
  await expect(chatScrollContainer(page)).toContainText('Plan mode on.')
  await waitForAgentIdle(page)
  await expectSettingsChip(page, 'Plan')

  const start = await modelScript.queue(
    {
      toolCalls: [
        writeToolCall(AgentProvider.OH_MY_PI, 'write-bypass-plan', { path: 'local://bypass-plan.md', content: '# Bypass Plan\n\n- Run a shell echo.' }),
        bashToolCall(AgentProvider.OH_MY_PI, 'propose-bypass-plan', 'propose bypass'),
      ],
    },
    {
      toolCalls: [
        bashToolCall(AgentProvider.OH_MY_PI, 'post-bypass-bash', 'printf "OMPBYPASS%s\\n" "$((20 + 22))"'),
      ],
    },
    { text: 'OMP_BYPASS_DONE' },
  )
  await sendMessage(page, modelScript.prompt('Propose a plan and run a command after approval.'))
  await modelScript.waitForSteps(start + 1)

  const banner = controlBanner(page)
  await expect(banner).toContainText('Plan ready for review')
  await controlActions(page).getByRole('radiogroup', { name: 'Permissions' }).getByRole('radio', { name: 'Bypass' }).check()
  await answerPlanReview(page, 'approve')

  await expect(banner).toHaveCount(0)
  await modelScript.waitForSteps(start + 3)
  await expect(assistantBubbles(page).filter({ hasText: 'OMP_BYPASS_DONE' }).last()).toBeVisible()
  await waitForAgentIdle(page)
  await expectSettingsChip(page, 'Default')
  await expectSettingsOptionChosen(page, 'permissionMode-yolo')
  const bashResultRequest = await modelScript.requestAt(start + 2)
  expect(nativeModelContextText(bashResultRequest)).toContain('OMPBYPASS42')
})
