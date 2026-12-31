import type { Browser, Page } from '@playwright/test'
import type { ClipRect } from '../sitePageHelpers'
import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import { fixtureGit } from '../fixtureGit'
import { BACKOFF_AFTER, BACKOFF_TEST, createPaymentsRepo } from '../siteFixtures'
import {
  clampClip,
  dragPointer,
  openSiteMediaPage,
  requireBox,
  requireSyntaxColors,
  snap,
  waitFor,
  waitForNoToast,
  waitForTheme,
} from '../sitePageHelpers'

const VIEW = { width: 1320, height: 820 }

const WEBHOOK_BRANCH_MOD = `package handler

import (
\t"net/http"
\t"strconv"
)

func HandleWebhook(w http.ResponseWriter, r *http.Request) {
\tif attempt, err := strconv.Atoi(r.Header.Get("X-Retry-Attempt")); err == nil && attempt > 0 {
\t\tw.Header().Set("X-Backoff-Policy", "full-jitter")
\t\tw.Header().Set("X-Backoff-Cap", "30s")
\t}
\tw.WriteHeader(http.StatusAccepted)
}
`

type Server = Parameters<typeof openAgentViaAPI>[0]

function writeFixtureFile(path: string, content: string): void {
  mkdirSync(dirname(path), { recursive: true })
  writeFileSync(path, content, 'utf8')
}

async function addLineComment(page: Page, fromLine: number, toLine: number, text: string, pick: 'first' | 'last' = 'first'): Promise<void> {
  const viewer = page.locator('[data-testid="file-viewer-content"]:visible').first()
  const lineBox = async (line: number) => {
    const matches = viewer.locator(`[data-column-number="${line}"]`).filter({ visible: true })
    const cell = pick === 'last' ? matches.last() : matches.first()
    await cell.waitFor({ state: 'visible', timeout: 15_000 })
    return requireBox(cell, `diff line number ${line}`)
  }
  const [start, end] = [await lineBox(fromLine), await lineBox(toLine)]
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(end.x + end.width / 2, end.y + end.height / 2, { steps: 10 })
  await page.mouse.up()
  await page.getByTestId('comment-selection-button').click()
  const form = page.locator('[data-testid="inline-comment-composer"]:visible [data-testid="draft-comment-editor-form"]').first()
  await form.waitFor({ state: 'visible', timeout: 10_000 })
  const editor = form.locator('[contenteditable="true"]')
  await editor.locator(':scope > :first-child').click()
  await editor.fill(text)
  await form.getByTestId('draft-comment-submit').click()
  await waitFor('inline comment composer closed', async () => {
    return (await page.locator('[data-testid="inline-comment-composer"]:visible').count()) === 0
  }, 10_000)
}

/** Capture `branch-review-comments` in light and dark themes. */
export async function captureBranchReview(
  browser: Browser,
  server: Server,
  runDir: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const repoDir = join(runDir, 'branch-review', 'payments-api')
  createPaymentsRepo(repoDir)
  fixtureGit(repoDir, 'checkout', '-b', 'feat/retry-jitter')
  writeFixtureFile(join(repoDir, 'internal/retry/backoff.go'), BACKOFF_AFTER)
  writeFixtureFile(join(repoDir, 'internal/retry/backoff_test.go'), BACKOFF_TEST)
  fixtureGit(repoDir, 'add', '.')
  fixtureGit(repoDir, 'commit', '-m', 'feat(retry): add full-jitter backoff and tests')
  // Keep one uncommitted edit on the branch as well so the Branch filter shows committed + uncommitted changes together.
  writeFixtureFile(join(repoDir, 'internal/handler/webhook.go'), WEBHOOK_BRANCH_MOD)

  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: VIEW })
  let workspaceId: string | undefined
  try {
    workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Retry jitter review')
    await openAgentViaAPI(server, workspaceId, deliberateWorkingDir(repoDir, 'documentation screenshot of branch review comments'), {
      ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'default' } }),
      title: 'Retry jitter',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 1, 45_000)

    await page.goto('/', { waitUntil: 'domcontentloaded' })
    const wsRow = page.locator(`[data-testid="workspace-item-${workspaceId}"]:visible`).first()
    await wsRow.waitFor({ state: 'visible', timeout: 25_000 })
    await wsRow.getByTestId('workspace-title').click()

    // Widen the right Files sidebar slightly so full repository paths fit without truncation.
    const rightHandle = await requireBox(page.locator('[data-testid="resize-handle"]').nth(1), 'right sidebar resize handle')
    await dragPointer(
      page,
      rightHandle.x + rightHandle.width / 2,
      VIEW.height / 2,
      rightHandle.x + rightHandle.width / 2 - 84,
      VIEW.height / 2,
    )
    await page.waitForTimeout(200)

    await page.getByTestId('files-filter-branch').click()
    await waitFor('branch files loaded', async () => {
      const text = await page.getByTestId('files-base-branch').textContent().catch(() => '')
      return Boolean(text && text.includes('3 changed since main'))
    }, 15_000)

    await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
    const flatList = page.getByTestId('files-flat-list')
    await flatList.getByText('internal/handler/webhook.go').click()
    const markViewed = page.locator('[data-testid="review-mark-viewed"]:visible').first()
    await markViewed.waitFor({ state: 'visible', timeout: 15_000 })
    await markViewed.check()
    await waitFor('webhook.go marked as viewed', async () => {
      const progress = await page.getByTestId('files-branch-viewed').textContent().catch(() => '')
      return Boolean(progress && progress.includes('1 of 3 viewed'))
    }, 10_000)

    // Add one draft comment on webhook.go so the batch count shows multiple comments across files.
    await addLineComment(page, 10, 11, 'Return X-Backoff-Cap only when X-Backoff-Policy is set.')

    // Open backoff.go as the active diff tab and add a visible inline draft comment on the new jitter calculation lines.
    await flatList.getByText('internal/retry/backoff.go').click()
    await page.locator('[data-testid="diff-mode-toolbar"]:visible').first().waitFor({ state: 'visible', timeout: 15_000 })
    await addLineComment(page, 18, 19, 'Accept a random source or helper so unit tests can assert deterministic jitter bounds.', 'last')

    await waitFor('Send 2 Comments button visible', async () => {
      return page.getByRole('button', { name: 'Send 2 Comments' }).isVisible().catch(() => false)
    }, 10_000)

    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
    const tile0 = page.locator('[data-testid="tile"]').first()
    const tile0Box = await requireBox(tile0, 'branch review diff tile')
    const clip = clampClip({
      x: Math.max(0, tile0Box.x - 12),
      y: 0,
      width: VIEW.width - Math.max(0, tile0Box.x - 12),
      height: VIEW.height,
    }, VIEW)

    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await waitForNoToast(page)
      await requireSyntaxColors(page, 'branch-review-comments')
      await page.mouse.move(VIEW.width - 12, VIEW.height - 12)
      await page.waitForTimeout(200)
      await snap(page, 'branch-review-comments', theme, clip, recorded)
    }
  }
  finally {
    await ctx.close()
    await finishCleanup([
      workspaceId ? deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId) : Promise.resolve(),
    ])
  }
}
