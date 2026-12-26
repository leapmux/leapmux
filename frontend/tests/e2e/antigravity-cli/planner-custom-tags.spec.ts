import { writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { expect } from '@playwright/test'
import { antigravityTest } from '../antigravity-fixtures'
import { cssAttributeValue } from '../helpers/cssAttribute'
import { expectNoUnrenderedRow } from '../helpers/nativeConversation'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { assistantBubbles, sendMessage, visibleOnly, waitForAgentIdle } from '../helpers/ui'

antigravityTest('preprocesses Antigravity custom tags, goal markers, and links live and after reload', async ({ native, modelScript }) => {
  const { page } = native
  const agent = await currentNativeAgent(native)
  const reportPath = join(agent.workingDir, 'report.html')
  const samplePath = join(agent.workingDir, 'sample.ts')
  await writeFile(reportPath, '<h1>Embedded Preview Heading</h1><p>Generated report content.</p>\n')
  await writeFile(samplePath, 'export const answer = 42\n')

  const reportUrl = pathToFileURL(reportPath).href
  const sampleUrl = pathToFileURL(samplePath).href
  const sampleLinkHref = `${sampleUrl}:1:0-1:0`

  const scriptedReply = [
    'Install <plugin-card catalog-id="antigravity-plugins-official/plugin/gdrive"></plugin-card> or sign in <plugin-card catalog-id="gdrive" />.',
    '<credential-card kind="env" label="GitHub Token" env-var="GITHUB_TOKEN" reason="Needed for PR checks."></credential-card>',
    '<automation-card sidecar-id="team/nightly-sync" />',
    `<agent-embed src="${reportUrl}"></agent-embed>`,
    `Inspect [sample.ts](cci:7://${sampleLinkHref}), [Researcher](conversation://51d620af-a7ad-4eeb-8103-a4f2760d3312), and <conversation://9f2c1b0e-4411-4abc-8000-111111111111>.`,
    'Keep inline `<plugin-card catalog-id="example"></plugin-card>` literal.',
    '',
    '<!-- GOAL_COMPLETE -->',
  ].join('\n\n')

  const assistantTextBubbles = () => assistantBubbles(page).and(page.locator('[data-category="assistant_text"]'))

  const verifyPreprocessedBubble = async () => {
    const bubbles = assistantTextBubbles()
    await expect(bubbles).toHaveCount(1)
    const bubble = bubbles.first()
    await expect(bubble).toBeVisible()

    await expect(bubble).toContainText('Plugin: antigravity-plugins-official/plugin/gdrive — install via Antigravity /plugin.')
    await expect(bubble).toContainText('Plugin: gdrive — sign in via Antigravity /plugin.')
    await expect(bubble).toContainText('Credential: GitHub Token (GITHUB_TOKEN) — add this environment secret via Antigravity /credentials. Reason: Needed for PR checks.')
    await expect(bubble).toContainText('Automation: team/nightly-sync — manage in the Antigravity Automations dashboard.')
    await expect(bubble).toContainText('Embedded view (report.html)')
    await expect(bubble).toContainText('Researcher (51d620af)')
    await expect(bubble).toContainText('conversation 9f2c1b0e')

    const literalCode = bubble.locator('code').filter({ hasText: '<plugin-card catalog-id="example"></plugin-card>' })
    await expect(literalCode).toHaveCount(1)

    const textOutsideCode = await bubble.evaluate((element) => {
      const clone = element.cloneNode(true) as HTMLElement
      for (const code of clone.querySelectorAll('code'))
        code.remove()
      return clone.textContent ?? ''
    })
    for (const rawToken of [
      '<plugin-card',
      '<credential-card',
      '<automation-card',
      '<agent-embed',
      'cci:7://',
      'conversation://',
      '<!-- GOAL_COMPLETE -->',
    ]) {
      expect(textOutsideCode).not.toContain(rawToken)
    }

    const reportLink = bubble.locator(`[data-local-link="${cssAttributeValue(reportUrl)}"]`)
    await expect(reportLink).toHaveCount(1)
    await expect(reportLink).toHaveText('report.html')

    const sampleLink = bubble.locator(`[data-local-link="${cssAttributeValue(sampleLinkHref)}"]`)
    await expect(sampleLink).toHaveCount(1)
    await expect(sampleLink).toHaveText('sample.ts')

    await expectNoUnrenderedRow(page)
    return { bubble, reportLink }
  }

  const firstStep = await modelScript.queue({ text: scriptedReply })
  await sendMessage(page, modelScript.prompt('Show custom Antigravity notices and links.'))
  await modelScript.waitForSteps(firstStep + 1)
  await waitForAgentIdle(page)
  await verifyPreprocessedBubble()

  // A goal-marker-only planner step must not produce an empty or raw-comment bubble.
  const secondStep = await modelScript.queue({ text: '<!-- GOAL_COMPLETE -->' })
  await sendMessage(page, modelScript.prompt('Emit only a goal completion marker.'))
  await modelScript.waitForSteps(secondStep + 1)
  await waitForAgentIdle(page)
  await expect(assistantTextBubbles()).toHaveCount(1)

  // Reloading preserves the rendered notices, local links, and hidden goal-marker-only turn.
  await page.reload()
  const { reportLink } = await verifyPreprocessedBubble()

  // Clicking the rewritten <agent-embed> link opens the local HTML file in the File Viewer.
  await reportLink.click()
  const fileViewer = visibleOnly(page.getByTestId('file-viewer-content'))
  await expect(fileViewer).toBeVisible()
  await expect(fileViewer.getByRole('region', { name: 'HTML preview' }).getByText('Embedded Preview Heading')).toBeVisible()
})
