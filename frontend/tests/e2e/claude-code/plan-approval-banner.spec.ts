import { Buffer } from 'node:buffer'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { CLAUDE_MODE } from '../../../src/generated/contracts/claude-protocol'
import { claudeTest } from '../claude-fixtures'
import { attachmentPills } from '../helpers/attachments'
import { waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { enterAndExitPlanMode, enterPlanMode, exitPlanMode } from '../helpers/plan-mode'
import { bashToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { createTestDirectory } from '../helpers/runDirectory'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { agentTabs, answerControl, answerPlanReview, choosePlanClearContext, choosePlanPermissions, chooseSettingsOption, composerEditor, controlBanner, enterControlFeedback, expectNoControlBanner, expectSettingsChip, focusComposer, measureBubbleEdges, openAgentInfoCard, planReviewButton, PLATFORM_MOD, sendMessage, settingsBar, userBubbles, visibleOnly, waitForAgentIdle, waitForControlBanner, waitForEditorDraft, waitForSettingsIdle, waitForWorkspaceReady } from '../helpers/ui'
import { listAgentsViaAPI } from '../helpers/workerTabs'
import { CLAUDE_AGENT } from './scenarios'

claudeTest.describe('control request draft persistence', () => {
  claudeTest('restores the ExitPlanMode draft after reload', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    // Enter plan mode, write a dummy plan, and exit.
    const banner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider })
    await expect(banner.getByText('Plan ready for review')).toBeVisible()

    // Type a rejection reason in the editor.
    await enterControlFeedback(page, 'draft rejection reason')

    // Wait for the debounced save to actually land, not for a fixed margin.
    await waitForEditorDraft(page, leapmuxServer.adminUserId, 'draft rejection reason')

    // Reload the page.
    await page.reload()

    // Wait for the control banner to reappear (control requests are persisted server-side).
    await waitForControlBanner(page)

    // Verify the editor still contains the rejection reason.
    await expect(composerEditor(page)).toContainText('draft rejection reason')
  })
})

claudeTest.describe('plan mode', () => {
  claudeTest('enter plan mode, reject exit, then approve exit', async ({ page, authenticatedWorkspace, modelScript }) => {
    const trigger = settingsBar(page)
    await expect(trigger).toBeVisible()

    // Verify initial state: Default mode
    await expectSettingsChip(page, 'Default')

    // ── Step 1: Enter plan mode ──
    await enterPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider }, { testId: 'plan-mode' })

    // Verify dropdown switches to Plan Mode (EnterPlanMode is auto-approved)
    await expectSettingsChip(page, 'Plan Mode')

    // ── Step 2: Exit plan mode (produces control_request banner) ──
    const exitBanner1 = await exitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider }, { testId: 'plan-mode' })
    await expect(exitBanner1.getByText('Plan ready for review')).toBeVisible()

    // ── Step 3: Reject the plan with a comment ──
    await enterControlFeedback(page, 'not ready yet')
    // The click waits until the button is enabled.
    await answerPlanReview(page, 'reject')

    // Verify we are still in Plan Mode after rejection
    await expectSettingsChip(page, 'Plan Mode')

    // Wait for the control banner to disappear (rejection was processed)
    await expectNoControlBanner(page)

    // The rejection returns to the model, which the fallback answers.
    await waitForAgentIdle(page)

    // ── Step 4: Exit plan mode again ──
    const exitBanner2 = await exitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider }, { testId: 'plan-mode-again' })
    await expect(exitBanner2.getByText('Plan ready for review')).toBeVisible()

    // ── Step 5: Verify clear context checkbox is visible and unchecked ──
    const clearContextCheckbox = page.locator('[data-testid="plan-clear-context-checkbox"]:visible input[type="checkbox"]')
    await expect(clearContextCheckbox).toBeVisible()
    await expect(clearContextCheckbox).not.toBeChecked()

    // ── Step 6: Approve the plan (without clearing context) ──
    await expect(page.getByRole('radiogroup', { name: 'Permissions' }).getByRole('radio', { name: 'Smart' })).toBeChecked()
    await answerPlanReview(page, 'approve')

    // Claude's Smart preset selects Auto Mode.
    await expectSettingsChip(page, 'Auto Mode')

    // Without clear context, the agent continues in current context —
    // no plan_execution notification, so no plan file row in the popover.
  })

  claudeTest('approve with clear context checkbox checked', async ({ page, authenticatedWorkspace, modelScript }) => {
    // Enter plan mode, then exit — get the approval banner.
    const banner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider }, { testId: 'clear-ctx' })
    await expect(banner.getByText('Plan ready for review')).toBeVisible()

    // Verify checkbox is visible and unchecked by default.
    const clearContextCheckbox = page.locator('[data-testid="plan-clear-context-checkbox"]:visible input[type="checkbox"]')
    await expect(clearContextCheckbox).toBeVisible()
    await expect(clearContextCheckbox).not.toBeChecked()

    // Check the clear context checkbox.
    await clearContextCheckbox.check()
    await expect(clearContextCheckbox).toBeChecked()

    // Approve the plan. The click waits until the button is enabled.
    await answerPlanReview(page, 'approve')

    // Verify control banner disappears.
    await expectNoControlBanner(page)

    // Verify context_cleared notification appears in the chat.
    //
    // `visibleOnly`, because this is a transcript row. ChatView keeps a hidden
    // premeasure copy of a row until its height is known, and the real row is
    // hidden in place while it measures, so an unscoped locator matches TWO
    // elements in that window. Playwright does not retry a strict-mode
    // violation, so this failed at once instead of waiting for the row to settle.
    //
    // A SUBSTRING match, never `exact`. `notificationRenderers.tsx` joins
    // adjacent text notifications into one element, so this row reads
    // "Context cleared" until the plan hand-off lands and then
    // "Context cleared, Executing plan" -- an exact match stops matching the
    // moment the row grows, and waits out its whole timeout on a row that is
    // plainly on screen.
    await expect(visibleOnly(page.getByText('Context cleared'))).toBeVisible()

    // The worker persists the plan hand-off with a USER source, so it wears the
    // same end-of-line card a typed message wears and takes the same rule to the
    // right panel edge. Only a real browser resolves that rule: the bleed is CSS
    // var arithmetic that cancels the list gutter, and it works around paint
    // containment on the virtual row. The sibling assertion for a typed message
    // lives in 040-chat-message-rendering.spec.ts.
    const planCard = userBubbles(page).filter({ hasText: 'Execute plan' }).first()
    await expect(planCard).toBeVisible()
    const edges = await measureBubbleEdges(planCard)
    expect(Math.abs(edges.rightGap)).toBeLessThanOrEqual(1)
    // Still a card on the left: inset by at least the gutter, not stretched across.
    expect(edges.leftGap).toBeGreaterThan(20)
    // A rounded corner flush against the edge would read as a mistake.
    expect(edges.radius).toBe('0px')
    // Top edge on the row's, like every other bubble -- the row places it.
    expect(Math.abs(edges.topGapInRow)).toBeLessThanOrEqual(1)

    // Verify Plan File is shown in the popover (plan_execution fires on clear context).
    const popover = await openAgentInfoCard(page)
    await expect(popover.locator('[data-testid="info-row-plan-file"]')).toBeVisible()
  })
})

// Unchanged sends no mode with the approval. Claude Code then returns to the mode from before the plan, and LeapMux shows
// the mode that Claude Code reports. A tool call after the approval proves which mode runs: Default asks before it
// changes a file, and Bypass Permissions does not. Accept Edits, a wrong guess, would do neither: it changes a file
// without a question, and it asks before the command.
claudeTest.describe('plan approval with unchanged permissions', () => {
  claudeTest('returns to Default, which asks before a file change', async ({ native }) => {
    const { page, modelScript, provider } = native
    await chooseSettingsOption(page, `permissionMode-${CLAUDE_MODE.Default}`)
    await waitForSettingsIdle(page)
    await enterAndExitPlanMode({ page, modelScript, provider })
    const file = join(createTestDirectory('claude-plan-default-'), 'changed.txt')
    const start = await modelScript.queue(
      {
        toolCalls: [
          writeToolCall(provider, 'write-after-plan', { path: file, content: 'changed' }),
        ],
      },
    )
    await choosePlanPermissions(page, 'Unchanged')
    await answerPlanReview(page, 'approve')
    await modelScript.waitForSteps(start + 1)
    await expect(controlBanner(page)).toContainText('Permission required')
    await expectSettingsChip(page, 'Default')
    expect(existsSync(file)).toBe(false)
    await answerControl(page, 'deny')
    await waitForAgentIdle(page)
    await waitForNativeOptionApplied(native, 'permissionMode', CLAUDE_MODE.Default)
  })

  claudeTest('returns to Bypass Permissions, which runs a command without a question', async ({ native }) => {
    const { page, modelScript, provider } = native
    await chooseSettingsOption(page, `permissionMode-${CLAUDE_MODE.BypassPermissions}`)
    await waitForSettingsIdle(page)
    await enterAndExitPlanMode({ page, modelScript, provider })
    const file = join(createTestDirectory('claude-plan-bypass-'), 'changed.txt')
    const start = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(provider, 'command-after-plan', `printf changed > ${quotePosixShellArgument(file)}`),
        ],
      },
      { text: 'The command ran.' },
    )
    await choosePlanPermissions(page, 'Unchanged')
    await answerPlanReview(page, 'approve')
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)
    await expectNoControlBanner(page)
    expect(readFileSync(file, 'utf8')).toBe('changed')
    await waitForNativeOptionApplied(native, 'permissionMode', CLAUDE_MODE.BypassPermissions)
    await expectSettingsChip(page, 'Bypass Permissions')
    await page.reload()
    await waitForWorkspaceReady(page)
    await expectSettingsChip(page, 'Bypass Permissions')
  })

  claudeTest('starts the new session of Clear Context in the mode from before the plan', async ({ native }) => {
    const { page, modelScript, provider } = native
    await chooseSettingsOption(page, `permissionMode-${CLAUDE_MODE.DontAsk}`)
    await waitForSettingsIdle(page)
    const planned = await waitForNativeOptionApplied(native, 'permissionMode', CLAUDE_MODE.DontAsk)
    await enterPlanMode({ page, modelScript, provider }, { testId: 'unchanged-clear' })
    // The call states no plan, as the schema of the tool allows. Claude Code puts its plan file into the request.
    const start = await modelScript.queue(
      {
        toolCalls: [
          { id: 'exit-from-file', name: 'ExitPlanMode', arguments: {} },
        ],
      },
    )
    await sendMessage(page, modelScript.prompt('Present the plan for approval.'))
    await modelScript.waitForSteps(start + 1)
    await expect(await waitForControlBanner(page)).toContainText('Plan ready for review')
    await expectSettingsChip(page, 'Plan Mode')
    await choosePlanPermissions(page, 'Unchanged')
    await choosePlanClearContext(page)
    await answerPlanReview(page, 'approve')
    await expectNoControlBanner(page)
    await expect(visibleOnly(page.getByText('Context cleared'))).toBeVisible()
    // The ended session can send one more request while it closes, so the first request of the new one has no fixed index.
    await expect.poll(async () => (await modelScript.status()).requests.map(request => JSON.stringify(request.body)).filter(body => body.includes('Execute the following plan:') && body.includes('# Dummy plan unchanged-clear')), { message: 'the new session gets the whole plan' }).not.toEqual([])
    await waitForAgentIdle(page)
    const executing = await waitForNativeOptionApplied(native, 'permissionMode', CLAUDE_MODE.DontAsk)
    expect(executing.agentSessionId).not.toBe(planned.agentSessionId)
    await expectSettingsChip(page, 'Don\'t Ask')
  })
})

claudeTest.describe('plan mode - bypass permissions', () => {
  claudeTest('approve and switches toggle with feedback on editor content', async ({ page, authenticatedWorkspace, modelScript }) => {
    // Enter plan mode, write a dummy plan, and exit
    const banner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider })
    await expect(banner.getByText('Plan ready for review')).toBeVisible()

    // The visible copy of each control. A count of zero visible copies proves that no copy of the control is visible.
    const control = (testId: string) => page.getByTestId(testId).filter({ visible: true })

    // The empty editor shows Reject, Approve, the Clear Context switch, and the permission pills.
    await expect(planReviewButton(page, 'reject')).toBeVisible()
    await expect(planReviewButton(page, 'approve')).toBeVisible()
    await expect(control('plan-clear-context-checkbox')).toBeVisible()
    await expect(control('control-permissions-pill-group')).toBeVisible()

    // Type rejection text in the editor
    await enterControlFeedback(page, 'needs changes')

    // With editor content: Send feedback is visible and Approve is hidden.
    await expect(planReviewButton(page, 'reject')).toHaveText('Send Feedback')
    await expect(planReviewButton(page, 'approve')).toHaveCount(0)
    await expect(control('plan-clear-context-checkbox')).toHaveCount(0)
    await expect(control('control-permissions-pill-group')).toHaveCount(0)

    // Clear the editor
    await page.keyboard.press(`${PLATFORM_MOD}+a`)
    await page.keyboard.press('Backspace')

    // Reject and Approve visible again
    await expect(planReviewButton(page, 'reject')).toBeVisible()
    await expect(planReviewButton(page, 'approve')).toBeVisible()
  })

  claudeTest('lays the pill radios and their moving copies out identically', async ({ page, authenticatedWorkspace, modelScript }) => {
    const banner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider })
    await expect(banner.getByText('Plan ready for review')).toBeVisible()

    const group = page.getByRole('radiogroup', { name: 'Permissions' })
    await expect(group).toBeVisible()

    // A serif face, far from the UA control font. A `<button>` takes its family
    // from the UA stylesheet unless the rule states `inherit`, and on some
    // platforms that family and `system-ui` resolve to the SAME face -- which
    // would let a font divergence pass unseen here. The write goes through the
    // CSSOM, which the page's content security policy does not restrict.
    await page.evaluate(() => {
      document.documentElement.style.setProperty('--font-sans', '"Times New Roman", serif')
    })
    await expect.poll(async () => group.evaluate(el =>
      getComputedStyle(el.querySelector('[role="radio"]')!).fontFamily)).toContain('Times New Roman')

    const measured = await group.evaluate((element) => {
      const metrics = (el: Element | null | undefined) => {
        if (!el)
          return undefined
        const rect = el.getBoundingClientRect()
        const style = getComputedStyle(el)
        return {
          x: rect.x,
          width: rect.width,
          font: style.fontFamily,
          fontSize: style.fontSize,
          padding: style.padding,
        }
      }
      const radios = [
        ...element.querySelectorAll('[role="radio"]'),
      ]
      const copies = [
        ...element.querySelectorAll('[data-pill-selection-labels] [data-label]'),
      ]
      return radios.map((radio, index) => ({
        label: radio.textContent ?? '',
        radio: metrics(radio),
        copy: metrics(copies[index]),
      }))
    })

    // The group paints each label twice: the real radio carries the text, and
    // the sliding overlay repeats it as a copy that must cover that radio
    // exactly. The fill is clipped to the RADIO, so a copy that lays out to a
    // different width drags its 1px divider off the boundary and the primary
    // window appears to spill into the next option. Every metric that decides
    // the width is compared, so a rule that reaches one row and not the other
    // fails here whatever property it sets.
    expect(measured.length).toBeGreaterThan(1)
    for (const option of measured) {
      expect(option.copy?.font).toBe(option.radio?.font)
      expect(option.copy?.fontSize).toBe(option.radio?.fontSize)
      expect(option.copy?.padding).toBe(option.radio?.padding)
      expect(Math.abs((option.copy?.x ?? 0) - (option.radio?.x ?? 0))).toBeLessThanOrEqual(0.5)
      expect(Math.abs((option.copy?.width ?? 0) - (option.radio?.width ?? 0))).toBeLessThanOrEqual(0.5)
    }
  })
})

claudeTest.describe('tab titles in plan mode', () => {
  claudeTest('auto-names tab from plan title, respects manual rename', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const agentTab = agentTabs(page).first()

    // ── Step 1: Verify initial tab name contains "Agent" ──
    await expect(agentTab).toBeVisible()
    await expect(agentTab).toContainText('Agent')

    // ── Step 2: Enter plan mode, write the plan file, and exit ──
    // The plan body includes "Never execute this plan." so that after
    // approval the plan execution restart finishes quickly instead of
    // the agent spending minutes exploring the codebase.
    const exitBanner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider }, { testId: 'first' })

    // Tab should be renamed by now (plan_updated with update_agent_title:true fires on Write).
    await expect(agentTab).toContainText('Dummy plan first')

    // ── Step 3: Approve the plan ──
    await expect(exitBanner.getByText('Plan ready for review')).toBeVisible()
    await answerPlanReview(page, 'approve')

    // Wait for plan execution to finish. The agent sees
    // "Never execute this plan." in the plan content and finishes quickly.
    // The "Executing plan" text may appear too briefly to catch, so wait for
    // the turn to end. Asserting the thinking indicator is absent RIGHT after
    // the approve click passes against a turn that has not started yet;
    // waitForAgentIdle requires authoritative Worker state before the test continues.
    await waitForAgentIdle(page)

    // ── Step 4: Manually rename the tab ──
    await agentTab.dblclick()
    const editInput = agentTab.locator('input')
    await expect(editInput).toBeVisible()
    await editInput.fill('My Custom Name')
    await page.keyboard.press('Enter')

    // Verify manual rename took effect.
    await expect(agentTab).toContainText('My Custom Name')

    // ── Step 5: Verify manual rename persists after page reload ──
    // Instead of entering plan mode again (which is LLM-dependent and fragile),
    // verify that the manual rename persists across a page reload.
    //
    // Wait for the WORKER to hold the new title before reloading. The rename
    // handler patches local metadata and fires renameAgent without awaiting it,
    // so the tabbar shows the new name immediately while the RPC is still in
    // flight -- and a reload started in that window cancels it, leaving the
    // agent with the plan title. Polling the server here is what makes the
    // assertion below about PERSISTENCE rather than about timing.
    const { hubUrl, adminToken, workerId } = leapmuxServer
    await retryUntilPass(async () => {
      const agents = await listAgentsViaAPI(hubUrl, adminToken, workerId, authenticatedWorkspace.workspaceId)
      expect(agents.map(a => a.title), 'the Worker stores the new agent name').toContain('My Custom Name')
    })

    await page.reload()
    await waitForWorkspaceReady(page)
    await expect(agentTab).toContainText('My Custom Name')
  })
})

claudeTest.describe('send feedback button labels', () => {
  claudeTest('the plan banner shows Reject when editor is empty and Send feedback when typing', async ({ page, authenticatedWorkspace, modelScript }) => {
    // Enter plan mode, write a dummy plan, and exit. The agent of `authenticatedWorkspace` is a Claude Code agent.
    const banner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider })
    await expect(banner.getByText('Plan ready for review')).toBeVisible()

    const rejectBtn = planReviewButton(page, 'reject')

    // With empty editor, button should say "Reject"
    await expect(rejectBtn).toHaveText('Reject')

    // Type feedback into the editor. The button must switch to "Send feedback".
    await focusComposer(page)
    await page.keyboard.type('Please reconsider this approach')
    await expect(rejectBtn).toHaveText('Send Feedback')
  })

  claudeTest('rejects a plan with an attached file and delivers its staged upload path', async ({ page, authenticatedWorkspace, modelScript }) => {
    const banner = await enterAndExitPlanMode({ page, modelScript, provider: CLAUDE_AGENT.provider }, { testId: 'attach-reject' })
    await expect(banner.getByText('Plan ready for review')).toBeVisible()

    const before = (await modelScript.status()).requests.length
    await page.getByTestId('file-input').setInputFiles({
      name: 'plan-feedback.txt',
      mimeType: 'text/plain',
      buffer: Buffer.from('Plan revision notes'),
    })
    await expect(attachmentPills(page)).toContainText('plan-feedback.txt')
    const ordered = await page.evaluate(() => {
      const box = [...document.querySelectorAll('[data-testid="composer-box"]')].find(el => (el as HTMLElement).offsetParent !== null)
      if (!box)
        return false
      const b = box.querySelector('[data-testid="control-banner"]')
      const s = box.querySelector('[data-testid="attachment-strip"]')
      const e = box.querySelector('[data-testid="composer-editor"]')
      if (!b || !s || !e)
        return false
      return Boolean(b.compareDocumentPosition(s) & Node.DOCUMENT_POSITION_FOLLOWING)
        && Boolean(s.compareDocumentPosition(e) & Node.DOCUMENT_POSITION_FOLLOWING)
    })
    expect(ordered).toBe(true)

    await expect(planReviewButton(page, 'reject')).toHaveText('Send Feedback')
    await answerPlanReview(page, 'reject')
    await expectNoControlBanner(page)
    await waitForAgentIdle(page)

    const status = await modelScript.status()
    const followupBodies = status.requests.slice(before).map(req => JSON.stringify(req.body)).join('\n')
    expect(followupBodies).toContain('Attached file (read with your tools):')
    const match = followupBodies.match(/(\/[^\s"'`<>\\]+\/\.leapmux\/uploads\/[^\s"'`<>\\]+plan-feedback\.txt)/)
    expect(match?.[1]).toBeTruthy()
    expect(existsSync(match![1]!)).toBe(true)
    expect(readFileSync(match![1]!, 'utf8')).toBe('Plan revision notes')
  })
})
