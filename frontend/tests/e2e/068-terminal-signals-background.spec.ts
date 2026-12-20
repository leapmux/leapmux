import { expect } from '@playwright/test'
import { test } from './fixtures'
import { tabbarLabels } from './helpers/tabLabels'
import { typeInTerminal, waitForTerminalText } from './helpers/terminal'
import { clearRecordedToasts, expectToastRecorded } from './helpers/toast'
import { agentTabs, openTerminalViaUI, terminalTabs, waitForWorkspaceReady } from './helpers/ui'

test.describe('Terminal signals while backgrounded', () => {
  test('bell, title, and OSC 9 reach a hidden terminal tab', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await waitForWorkspaceReady(page)

    await openTerminalViaUI(page)
    const termTab = terminalTabs(page).first()

    // Seed a marker so we can prove the screen is still current after switch-back.
    await typeInTerminal(page, 'echo SIGMARKER')
    await waitForTerminalText(page, 'SIGMARKER')

    // Cover the terminal with the workspace's existing agent tab.
    const agentTab = agentTabs(page).first()
    await agentTab.click()
    await expect(agentTab).toHaveAttribute('aria-selected', 'true')

    // Re-select the terminal briefly to fire the escape sequences, then hide it
    // again so the resulting NOTIFY events land while it is not workspace-active.
    await termTab.click()
    await expect(termTab).toHaveAttribute('aria-selected', 'true')

    // Queue signals that fire after a short delay, then hide the tab before they
    // land. The trailing sleep is load-bearing for the title assertion below:
    // the default shell re-emits its OWN OSC title (user@host: cwd) on every
    // new prompt, so once this command finishes, the prompt would overwrite
    // 'newtitle' before the hover happens. Sleeping keeps the shell from
    // printing a new prompt — and re-setting the title — until the assertions
    // are done.
    // Clear the toast record, so the OSC 9 check below reads only the toasts
    // that this command raised.
    await clearRecordedToasts(page)
    await typeInTerminal(page, 'sleep 0.4; printf \'\\a\'; sleep 0.2; printf \'\\033]0;newtitle\\a\'; sleep 0.2; printf \'\\033]9;hi\\a\'; echo SIGNALS_DONE; sleep 15')
    await agentTab.click()
    await expect(agentTab).toHaveAttribute('aria-selected', 'true')

    // Bell badges the backgrounded terminal in the same trailing slot as its close button.
    const tabDot = termTab.locator('[data-testid="tab-notification"]')
    const tabClose = termTab.locator('[data-testid="tab-close"]')
    await expect(tabDot).toBeVisible()
    await expect(tabDot).toHaveCSS('opacity', '1')
    await expect(tabClose).toHaveCSS('opacity', '0')
    const dotBox = (await tabDot.boundingBox())!
    const closeBox = (await tabClose.boundingBox())!
    expect(Math.abs((dotBox.x + dotBox.width / 2) - (closeBox.x + closeBox.width / 2))).toBeLessThanOrEqual(1)

    // The OSC title arrives without the tab being visible -- as the tab's
    // TOOLTIP, not its label. The worker gives every terminal the name `Terminal <Name>`
    // at creation and `tabDisplayLabel` prefers that name, so a PTY title is a
    // live overlay (`ptyTitle`) that yields to it; the worker never persists it
    // either (see the SignalTitle case in terminal.go).
    await termTab.hover()
    await expect(tabDot).toHaveCSS('opacity', '0')
    await expect(tabClose).toHaveCSS('opacity', '1')
    await expect(page.locator('[role="tooltip"]').filter({ hasText: 'newtitle' })).toBeVisible()

    // ...and the label is still the name the worker assigned, which is the
    // half of the rule that keeps a user's rename from being clobbered. The
    // whole label must be that name: the label reader strips the chrome of the
    // tab, its closed menu included, so no other text can satisfy the check.
    expect((await tabbarLabels(page, 'terminal'))[0]).toMatch(/^Terminal [A-Z][A-Za-z]+$/)

    // OSC 9 badges (already) and toasts when OS notifications are not opted in.
    await expectToastRecorded(page, 'hi')

    // Switch back: retained buffer + catch-up keep the screen current.
    await termTab.click()
    await expect(termTab).toHaveAttribute('aria-selected', 'true')
    await waitForTerminalText(page, 'SIGNALS_DONE')
    await waitForTerminalText(page, 'SIGMARKER')
  })
})
