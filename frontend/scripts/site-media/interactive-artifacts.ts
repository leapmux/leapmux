import type { Browser } from '@playwright/test'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { ClipRect } from '../sitePageHelpers'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { E2E_BROWSER_HOST } from '../../tests/e2e/helpers/hubTransport'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { assistantBubbles } from '../../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import { hideSiteMediaTooltips, parseSessionCookie, requireBox, snap, typeComposerAndSend, VIEWPORT, waitForTheme } from '../sitePageHelpers'

const prompt = 'Show the release build queue and the runtimes for the last three checks.'
const marker = 'The release build ran three checks in parallel.'
export const interactiveArtifactsRule: MockModelRule = {
  name: 'interactive-artifacts',
  priority: 'high',
  when: { user: prompt },
  respond: {
    text: [
      marker,
      '',
      '```mermaid',
      'flowchart LR',
      '  Queue --> Build',
      '  Queue --> Tests',
      '  Queue --> Lint',
      '  Build --> Ready',
      '  Tests --> Ready',
      '  Lint --> Ready',
      '```',
      '',
      '```csv',
      'Check,Seconds,Result',
      'Build,42,Passed',
      'Tests,78,Passed',
      'Lint,13,Passed',
      '```',
    ].join('\n'),
  },
}

export async function captureInteractiveArtifacts(
  browser: Browser,
  server: { hubUrl: string, adminToken: string, workerId: string },
  workingDir: string,
  recorded: Record<string, ClipRect>,
) {
  const { hubUrl, adminToken, workerId } = server
  const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Release build')
  const context = await browser.newContext({
    baseURL: hubUrl,
    viewport: VIEWPORT,
    deviceScaleFactor: 2,
    colorScheme: 'light',
  })
  try {
    await hideSiteMediaTooltips(context)
    const cookie = parseSessionCookie(adminToken)
    await context.addCookies([
      {
        ...cookie,
        domain: E2E_BROWSER_HOST,
        path: '/',
        httpOnly: true,
      },
    ])
    await openAgentViaAPI(server, workspace, deliberateWorkingDir(workingDir, 'documentation artifact screenshots'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, {
        optionValues: { permissionMode: 'default' },
      }),
      title: 'Build analyst',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspace, 1, 45_000)
    const page = await context.newPage()
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const row = page.locator(`[data-testid="workspace-item-${workspace}"]:visible`).first()
    await row.waitFor({ state: 'visible', timeout: 25_000 })
    if (await row.getAttribute('data-active') !== 'true')
      await row.getByTestId('workspace-title').click()
    await typeComposerAndSend(page, prompt)
    const reply = assistantBubbles(page).filter({ hasText: marker }).first()
    await reply.getByRole('cell', { name: '78', exact: true }).waitFor({ state: 'visible', timeout: 25_000 })
    await reply.locator('[data-artifact-title="Mermaid diagram"]').getByRole('button', { name: 'Turn into artifact' }).click()
    const reader = page.getByRole('region', { name: 'Mermaid diagram' }).and(page.locator(':visible'))
    await reader.locator('[data-mermaid-block] svg').waitFor({ state: 'visible', timeout: 20_000 })
    // The reader fills the tile. Measure the card after the theme and
    // viewport settle so the crop ends just below the diagram.
    const diagramClip = async (): Promise<ClipRect> => {
      const [pane, card] = await Promise.all([
        requireBox(reader, 'artifact reader'),
        requireBox(reader.locator('[data-mermaid-card]'), 'diagram card'),
      ])
      const bottom = Math.ceil(card.y + card.height + 12)
      if (bottom > pane.y + pane.height)
        throw new Error('The artifact reader cannot show the full diagram and its bottom margin.')
      return {
        x: pane.x,
        y: 0,
        width: pane.width,
        height: bottom,
      }
    }
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'interactive-artifacts', theme, diagramClip, recorded)
    }

    await page.setViewportSize({ width: 390, height: 700 })
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await snap(page, 'interactive-artifacts-mobile', theme, diagramClip, recorded)
    }
  }
  finally {
    await context.close()
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspace)
  }
}
