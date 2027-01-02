import type { Locator, Page } from '@playwright/test'
import { existsSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI, trackCreatedWorkspaces } from './helpers/api'
import { askInBackground, attentionEntry } from './helpers/backgroundPrompt'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { settleFrames } from './helpers/frames'
import { writeMcpPermissionServer } from './helpers/mcpPermissionServer'
import { mcpServersConfig } from './helpers/mcpProbeServer'
import { withExtraClients } from './helpers/multiClient'
import { bashToolCall, editToolCall, readToolCall, writeToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { focusActiveTerminal } from './helpers/terminal'
import { selectLines, selectText } from './helpers/textSelection'
import { assistantBubbles, chatScrollContainer, chatScrollTop, clickBranchMenuItem, clickContextMenuItem, clickWorkspaceMenuItem, composerEditor, focusComposer, loginViaToken, messageBubbles, openAppAs, openSettingsAt, openWorkspace, openWorkspaceRowMenu, pickMenuOption, platformModifier, reopenWorkspace, selectedTabRow, sendMessage, sidebarSectionHeader, tabById, treeRow, visibleOnly, waitForAgentIdle, waitForControlBanner, workspaceMenuItem, workspaceRow } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

/** Select lines of the file on screen by a drag down the line numbers, and write a review comment on them. */
async function commentOnLines(page: Page, from: number, to: number, text: string, files?: Array<{ name: string, mimeType: string, buffer: Buffer }>): Promise<void> {
  await selectLines(page, from, to)
  await page.getByTestId('comment-selection-button').click()
  const form = page.locator('[data-testid="inline-comment-composer"]:visible [data-testid="draft-comment-editor-form"]')
  await expect(form).toBeVisible()
  const editor = form.locator('[contenteditable="true"]')
  await expect(editor).toBeVisible()
  await editor.locator(':scope > :first-child').click()
  await editor.fill(text)
  if (files && files.length > 0)
    await form.getByTestId('draft-comment-file-input').setInputFiles(files)
  await form.getByTestId('draft-comment-submit').click()
  await expect(page.locator('[data-testid="inline-comment-composer"]:visible')).toHaveCount(0)
}

const palette = (page: Page) => page.getByTestId('command-palette')
const openPaletteWithKeys = (page: Page) => page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)

test('reviews the commits of an agent against a base branch, and sends two comments in one message', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const repo = createGitRepo(dataDir, 'branch-review')
  git(repo, ['branch', 'release'])
  commitFile(repo, 'src/base.ts', 'export const base = 0\n', 'Add the base')
  git(repo, ['checkout', '-b', 'feature'])
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { optionValues: { permissionMode: 'bypassPermissions' } })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()

  await page.getByTestId('files-filter-branch').click()
  const base = page.getByTestId('files-base-branch')
  await expect(base).toHaveText('0 changed since main')

  await modelScript.queue({
    toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'commit_the_login', [
      'printf \'export const state = 1\\nexport const verifier = 2\\n\' > src/login.ts',
      'printf \'export const session = 3\\n\' > src/session.ts',
      'git add src',
      'git commit -m \'Add the login\'',
    ].join(' && '))],
  }, { text: 'I committed the login.' })
  await sendMessage(page, modelScript.prompt('Write and commit the login.'))
  await modelScript.waitForSteps()
  await waitForAgentIdle(page)

  // The commit is no uncommitted change, and the branch shows it.
  await expect(base).toHaveText('2 changed since main')
  const progress = page.getByTestId('files-branch-viewed')
  await expect(progress).toHaveText('0 of 2 viewed')
  await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  const files = page.getByTestId('files-flat-list')
  await files.getByText('src/login.ts').click()
  await expect(page.locator('[data-testid="diff-mode-toolbar"]:visible')).toBeVisible()
  await page.locator('[data-testid="review-mark-viewed"]:visible').check()
  await expect(progress).toHaveText('1 of 2 viewed')

  await commentOnLines(page, 1, 2, modelScript.prompt('Why do we need both values?'))
  await commentOnLines(page, 2, 2, 'Name this constant.')
  const drafts = page.locator('[data-testid="inline-comment-card"]:visible')
  await expect(drafts).toHaveCount(2)
  await expect(page.locator('[data-testid="review-open-drafts"]:visible')).toContainText('Drafts (2)')
  // The working file is the right side of the diff, so the comments stand below the same line there.
  const modes = page.locator('[data-testid="diff-mode-toolbar"]:visible')
  const expectBelowLine = (line: number) => expect.poll(async () => {
    const number = await page.locator(`[data-testid="file-viewer-content"]:visible [data-column-number="${line}"]`).filter({ visible: true }).last().boundingBox()
    const first = await drafts.first().boundingBox()
    const gap = number && first ? first.y - (number.y + number.height) : Number.NaN
    return gap >= 0 && gap < number!.height
  }, `the comments stand below line ${line}`).toBe(true)
  await expectBelowLine(2)
  await modes.getByRole('button', { name: 'Working', exact: true }).click()
  await expect(drafts).toHaveCount(2)
  await expectBelowLine(2)
  await expect(page.locator('[data-testid="review-hidden-comments"]:visible')).toHaveCount(0)

  // Somebody adds a line above the commented ones. Each card stays at its line, and says that the text is not there.
  const login = join(repo, 'src/login.ts')
  const commented = readFileSync(login, 'utf8')
  const movedBadges = drafts.getByTestId('anchor-moved')
  await expect(movedBadges).toHaveCount(0)
  writeFileSync(login, `// The state of a login.\n${commented}`)
  await expect(movedBadges).toHaveText(['Anchor moved', 'Anchor moved'])
  await expect(drafts.getByTestId('comment-quote')).toContainText(['export const state = 1', 'export const verifier = 2'])
  await expectBelowLine(2)
  await movedBadges.first().hover()
  await expect(page.getByRole('tooltip')).toHaveText('These lines no longer hold the text that you selected.')
  await page.getByTestId('titlebar-drafts-pill').click()
  const draftsDrawer = page.getByTestId('draft-comments-drawer')
  await expect(draftsDrawer.getByTestId('draft-drawer-anchor-moved')).toHaveCount(2)
  await draftsDrawer.getByTestId('draft-drawer-close').click()
  await expect(draftsDrawer).toHaveCount(0)
  await modes.getByTestId('diff-mode-unified').click()
  await expect(movedBadges).toHaveCount(2)
  await modes.getByRole('button', { name: 'Working', exact: true }).click()
  writeFileSync(login, commented)
  await expect(movedBadges).toHaveCount(0)
  await expect(drafts.getByTestId('comment-quote')).toHaveCount(0)
  await expect(drafts).toHaveCount(2)

  // The editor of a new comment shows in the same views as the comment will, and keeps its text.
  await selectLines(page, 1, 1)
  await page.getByTestId('comment-selection-button').click()
  const newComment = page.locator('[data-testid="inline-comment-composer"]:visible')
  const newText = newComment.locator('[contenteditable="true"]')
  await newText.locator(':scope > :first-child').click()
  await newText.fill('Not saved yet.')
  await modes.getByTestId('diff-mode-unified').click()
  await expect(newText).toHaveText('Not saved yet.')
  await modes.getByRole('button', { name: 'HEAD', exact: true }).click()
  await expect(newComment).toHaveCount(0)
  const hiddenEditor = page.locator('[data-testid="review-hidden-unsaved-comments"]:visible')
  await expect(hiddenEditor).toContainText('1 unsaved comment in another version')
  await hiddenEditor.getByRole('button', { name: 'Show Unsaved Comment' }).click()
  await expect(newText).toHaveText('Not saved yet.')
  await expect(newComment).toBeInViewport()
  await expect(hiddenEditor).toHaveCount(0)
  await newComment.getByTestId('draft-comment-cancel').click()
  await newComment.getByTestId('draft-comment-discard').click()
  await expect(newComment).toHaveCount(0)

  // HEAD is another version, where the same number can mean another line.
  await modes.getByRole('button', { name: 'HEAD', exact: true }).click()
  await expect(drafts).toHaveCount(0)
  const hidden = page.locator('[data-testid="review-hidden-comments"]:visible')
  await expect(hidden).toContainText('2 comments in another version')
  await hidden.getByRole('button', { name: 'Show Comment' }).click()
  await expect(drafts).toHaveCount(2)
  await expect(hidden).toHaveCount(0)
  await expectBelowLine(2)
  await modelScript.queue({ text: 'I answer both comments.' })
  await page.getByRole('button', { name: 'Send 2 Comments' }).click()
  await modelScript.waitForSteps()
  await expect(drafts).toHaveCount(0)
  await tabById(page, agentId).click()
  const message = messageBubbles(page).filter({ hasText: 'Review comments on the branch feature:' })
  await expect(message).toHaveCount(1)
  await expect(message).toContainText('Why do we need both values?')
  await expect(message).toContainText('Name this constant.')
  await waitForAgentIdle(page)

  // Another base changes the files and the label, and the choice survives a reload.
  await base.click()
  await page.getByTestId('files-base-branch-option-refs/heads/release').click()
  await expect(base).toHaveText('3 changed since release')
  await expect(files).toContainText('src/base.ts')
  await expect(progress).toHaveText('1 of 3 viewed')
  await page.reload()
  await page.getByTestId('files-filter-branch').click()
  await expect(base).toHaveText('3 changed since release')
})

test('shows the review of another device and of the command line at once, and delivers the comments once', async ({ page, browser, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'live-review')
  git(repo, ['checkout', '-b', 'feature'])
  commitFile(repo, 'src/login.ts', 'export const state = 1\nexport const verifier = 2\n', 'Add the login')
  commitFile(repo, 'src/session.ts', 'export const session = 3\n', 'Add the session')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  const review = (...args: string[]) => runCLI(cli, ['git', 'review', ...args, '--dir', repo, '--worker', workerId])

  /** Show the file in the review. Nothing after this step loads the page or the files again. */
  const openReview = async (client: Page) => {
    await tabById(client, agentId).click()
    await client.getByTestId('files-filter-branch').click()
    await expect(client.getByTestId('files-branch-viewed')).toHaveText('0 of 2 viewed')
    await client.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
    await client.getByTestId('files-flat-list').getByText('src/login.ts').click()
    await expect(client.locator('[data-testid="review-mark-viewed"]:visible')).toBeVisible()
  }
  const drafts = (client: Page) => client.locator('[data-testid="inline-comment-card"]:visible')

  await openReview(page)
  await withExtraClients(browser, leapmuxServer, 1, async ([other]) => {
    await loginViaToken(other, adminToken)
    await openWorkspace(other, workspaceId)
    await openReview(other)

    await page.locator('[data-testid="review-mark-viewed"]:visible').check()
    await expect(other.locator('[data-testid="review-mark-viewed"]:visible')).toBeChecked()
    await review('mark', 'src/session.ts')
    for (const client of [page, other])
      await expect(client.getByTestId('files-branch-viewed')).toHaveText('2 of 2 viewed')
    await review('unmark', 'src/login.ts')
    for (const client of [page, other])
      await expect(client.getByTestId('files-branch-viewed')).toHaveText('1 of 2 viewed')

    const question = modelScript.prompt('Why do we need both values?')
    await commentOnLines(other, 1, 2, question)
    await expect(drafts(page)).toHaveText([/Why do we need both values/])
    await review('comment', 'create', 'src/login.ts:2', 'Name this constant.')
    for (const client of [page, other]) {
      await expect(drafts(client)).toHaveCount(2)
      // The command line and the other device quote the lines that this device shows.
      await expect(drafts(client).getByTestId('anchor-moved')).toHaveCount(0)
    }

    // Both users click at the same moment. The agent gets one message.
    await modelScript.queue({ text: 'I answer both comments.' })
    await Promise.all([page, other].map(client => client.getByRole('button', { name: 'Send 2 Comments' }).click()))
    await modelScript.waitForSteps()
    for (const client of [page, other])
      await expect(drafts(client)).toHaveCount(0)
    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
    await expect(messageBubbles(page).filter({ hasText: 'Review comments on the branch feature:' })).toHaveCount(1)
  })
})

test('keeps the first line of a reviewed file below the toolbar, in a narrow tile and on a phone', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const repo = createGitRepo(dataDir, 'narrow-review')
  git(repo, ['checkout', '-b', 'feature'])
  commitFile(repo, 'src/login.ts', 'export const state = 1\nexport const verifier = 2\n', 'Add the login')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()
  await page.getByTestId('files-filter-branch').click()
  await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  await page.getByTestId('files-flat-list').getByText('src/login.ts').click()

  const bar = page.locator('[data-testid="file-viewer-top-bar"]:visible')
  const firstLine = page.locator('[data-testid="file-viewer-content"]:visible [data-line-type]').first()
  await expect(firstLine).toBeVisible()
  /** The space between the bar and the code. A negative one means that the bar covers the code. */
  const gap = async () => {
    const [above, line] = await Promise.all([bar.boundingBox(), firstLine.boundingBox()])
    // The highlighted view replaces the plain rows, and between the two there is no line. The poll then reads again.
    return above && line ? Math.round(line.y - above.y - above.height) : Number.NaN
  }
  const height = async () => Math.round((await bar.boundingBox())!.height)
  await expect.poll(gap).toBeGreaterThanOrEqual(0)
  const oneRow = await height()

  await page.locator('[data-testid="tile"]').first().getByTestId('split-vertical').click()
  await expect(page.locator('[data-testid="tile"]')).toHaveCount(2)
  await expect.poll(height, 'the bar wraps in a narrow tile').toBeGreaterThan(oneRow)
  await expect.poll(gap).toBeGreaterThanOrEqual(0)

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByRole('button', { name: 'Toggle Workspaces' })).toBeVisible()
  await expect(firstLine).toBeVisible()
  await expect.poll(height, 'two rows are enough on a phone').toBeLessThanOrEqual(oneRow * 2 + 10)
  await expect.poll(gap).toBeGreaterThanOrEqual(0)
})

test('opens a tall diff at the top of the file, and in a short window at its first change, right below the toolbar', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const repo = createGitRepo(dataDir, 'tall-review')
  // The lines are short, so none of them wraps in a narrow tile. More lines change than a tile shows.
  const text = (changed: string) => Array.from({ length: 240 }, (_, index) => `row ${index + 1}${index >= 60 && index < 200
    ? changed
    : ''}\n`).join('')
  commitFile(repo, 'tall.txt', text(' old'), 'Add a long file')
  git(repo, ['checkout', '-b', 'feature'])
  commitFile(repo, 'tall.txt', text(' new'), 'Change most lines')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()
  await page.getByTestId('files-filter-branch').click()
  await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  await page.getByTestId('files-flat-list').getByText('tall.txt').click()

  const bar = page.locator('[data-testid="file-viewer-top-bar"]:visible')
  const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
  const firstChange = viewer.locator('[data-line-type^="change-"]').first()
  const barHeight = async () => Math.round((await bar.boundingBox())!.height)
  /** The viewer scrolled past the lines before the first change, and the header sits flush above it. */
  const expectFirstChangeBelowBar = async () => {
    await expect.poll(async () => {
      const [above, content, line] = await Promise.all([bar.boundingBox(), viewer.boundingBox(), firstChange.boundingBox()])
      return {
        viewerBelowBar: Math.round(content!.y - above!.y - above!.height),
        changeBelowViewer: Math.round(line!.y - content!.y),
        changeBelowBar: Math.round(line!.y - above!.y - above!.height),
      }
    }, 'the first change sits flush below the viewer header').toEqual({
      viewerBelowBar: 0,
      changeBelowViewer: 0,
      changeBelowBar: 0,
    })
    expect(await viewer.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
  }
  // The diff folds the equal lines, so its first change stands in the upper half of the viewer.
  await expect(firstChange).toBeInViewport()
  await settleFrames(page)
  expect(await viewer.evaluate(element => element.scrollTop), 'the bar covers no line of the file').toBe(0)
  const oneRow = await barHeight()

  await page.locator('[data-testid="tile"]').first().getByTestId('split-vertical').click()
  await expect(page.locator('[data-testid="tile"]')).toHaveCount(2)
  await expect.poll(barHeight, 'the bar wraps in a narrow tile').toBeGreaterThan(oneRow)
  // In a viewer with a height of 200 pixels, the first change stands in the lower half.
  const { width, height: tallHeight } = page.viewportSize()!
  const height = tallHeight - await viewer.evaluate(element => element.clientHeight) + 200
  await page.setViewportSize({ width, height })
  // Each layout of the diff has a position of its own, so this one opens at its first change.
  await page.locator('[data-testid="diff-mode-split"]:visible').click()
  await expect(viewer.locator('pre[data-diff-type="split"]')).toBeVisible()
  await expectFirstChangeBelowBar()

  // The height of the bar changes after the viewer chose its position.
  await page.setViewportSize({ width: width + 500, height })
  await expect.poll(barHeight).toBe(oneRow)
  await expectFirstChangeBelowBar()
  await page.setViewportSize({ width, height })
  await expect.poll(barHeight).toBeGreaterThan(oneRow)
  await expectFirstChangeBelowBar()
})

test('closes the Files drawer of a phone when a file opens from it, and not before', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const repo = createGitRepo(dataDir, 'phone-files')
  git(repo, ['checkout', '-b', 'feature'])
  commitFile(repo, 'src/login.ts', 'export const state = 1\n', 'Add the login')
  await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Phone agent' })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await page.setViewportSize({ width: 390, height: 844 })
  await reopenWorkspace(page, workspaceId)
  await expect(composerEditor(page)).toBeVisible()

  const drawer = page.getByTestId('mobile-drawer-right')
  const toggle = page.getByRole('button', { name: 'Toggle Files' })
  /** The drawer is off the screen, no screen reader stays in it, and the file has the focus. */
  const expectFile = async (name: string) => {
    await expect(drawer).not.toBeInViewport()
    await expect(drawer).toHaveAttribute('inert')
    await expect(page.getByRole('tabpanel', { name })).toBeFocused()
  }

  await toggle.click()
  await expect(drawer).toBeInViewport()
  await treeRow(page, 'src').click()
  await expect(treeRow(page, 'login.ts')).toBeVisible()
  await expect(drawer, 'a folder keeps the drawer').toBeInViewport()
  await treeRow(page, 'login.ts').click()
  await expectFile('login.ts')

  // The file is open already, and the other tab of Files shows it also.
  await toggle.click()
  await drawer.getByTestId('files-filter-branch').click()
  await expect(drawer.getByTestId('files-branch-viewed')).toHaveText('0 of 1 viewed')
  await expect(drawer, 'another tab of Files keeps the drawer').toBeInViewport()
  await drawer.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  await drawer.getByTestId('files-flat-list').getByText('src/login.ts').click()
  await expectFile('login.ts')

  // A child tab opens through a dialog, so the drawer closes only after it.
  await toggle.click()
  await drawer.getByTestId('files-filter-all').click()
  await clickContextMenuItem(treeRow(page, 'login.ts'), page.getByRole('menuitem', { name: 'Open as Child Tab…' }))
  const dialog = page.getByRole('dialog', { name: 'Open File', exact: true })
  await expect(dialog).toBeVisible()
  await expect(drawer).not.toHaveAttribute('inert')
  await dialog.getByRole('button', { name: /Parent tab|Choose Parent Tab/ }).click()
  await page.getByRole('combobox', { name: 'Filter tabs' }).fill('Phone agent')
  await page.getByRole('menuitemradio', { name: /Phone agent/ }).click()
  await dialog.getByRole('button', { name: 'Open File', exact: true }).click()
  await expect(dialog).toBeHidden()
  await expectFile('login.ts')
})

test('keeps the buttons for a new workspace in view on a phone, above the approvals', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  try {
    const asked: string[] = []
    for (const title of ['First', 'Second', 'Third'])
      asked.push((await askInBackground(leapmuxServer, cli, modelScript, title)).agentId)
    // More workspaces than the whole screen shows, so the list can scroll at any height of the approvals.
    for (let i = 1; i <= 30; i++)
      await createWorkspaceViaAPI(hubUrl, adminToken, `Workspace ${i}`)
    await page.setViewportSize({ width: 390, height: 844 })
    await openWorkspace(page, authenticatedWorkspace.workspaceId)
    // The click of `openWorkspace` can move the list. After a reload, only the app did.
    await reopenWorkspace(page, authenticatedWorkspace.workspaceId)
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    await expect(page.locator('[data-testid="needs-attention-row"]:visible')).toHaveCount(asked.length)

    const header = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('section-header-workspaces_in_progress-summary')
    const list = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-scroll')
    const before = await header.boundingBox()
    expect(await list.evaluate(el => el.scrollTop)).toBe(0)
    expect(await list.evaluate((el) => {
      el.scrollTop = 1000
      return el.scrollTop
    })).toBeGreaterThan(0)
    expect((await header.boundingBox())!.y).toBe(before!.y)
    await expectCreationButtons(header, 'icons')
    const approval = await attentionEntry(page, asked[0]!).boundingBox()
    expect(before!.y + before!.height).toBeLessThanOrEqual(approval!.y)
    await test.info().attach('phone-header', { body: await header.screenshot(), contentType: 'image/png' })
    await expectAnswerRow(page, attentionEntry(page, asked[0]!))

    for (const agentId of asked) {
      await modelScript.queue({ text: 'I leave the file alone.' })
      await runCLI(cli, ['agent', 'deny', agentId])
      await modelScript.waitForSteps()
    }
  }
  finally {
    await workspaces.deleteAll()
  }
})

async function expectCreationButtons(header: Locator, form: 'words' | 'icons'): Promise<void> {
  const words = form === 'words'
  const scratch = header.getByRole('button', { name: 'New Scratch Agent', exact: true })
  const workspace = header.getByRole('button', { name: 'New Workspace', exact: true })
  await expect(scratch).toBeInViewport({ ratio: 1 })
  await expect(workspace).toBeInViewport({ ratio: 1 })
  await expect(scratch.getByText('Scratch', { exact: true })).toBeVisible({ visible: words })
  await expect(scratch.locator('.lucide-box')).toBeVisible()
  await expect(workspace.getByText('New Workspace', { exact: true })).toBeVisible({ visible: words })
  await expect(workspace.locator('.lucide-plus')).toBeVisible()
  const title = header.locator(':scope > span', { hasText: /^Workspaces$/ })
  expect(await title.evaluate(el => el.scrollWidth <= el.clientWidth), 'the Workspaces title fits').toBe(true)
}

/**
 * The snooze stands at the left end of the row, and **Allow** at the right end. The menu of each one lines up with its
 * end of the row, inside the window.
 */
async function expectAnswerRow(page: Page, entry: Locator): Promise<void> {
  const actions = entry.getByTestId('needs-attention-actions')
  const edges = await actions.evaluate((row) => {
    const at = (testId: string) => row.querySelector(`[data-testid="needs-attention-${testId}"]`)!.getBoundingClientRect()
    const box = row.getBoundingClientRect()
    return {
      start: Math.round(Math.abs(at('snooze').left - box.left)),
      end: Math.round(Math.abs(box.right - at('allow-choose').right)),
      inOrder: at('snooze-choose').right < at('deny').left && at('deny').right < at('allow').left,
    }
  })
  expect(edges).toEqual({ start: 0, end: 0, inOrder: true })
  const row = (await actions.boundingBox())!
  const window = page.viewportSize()!
  for (const [button, menu, edge] of [['Choose How Long', 'snooze', 'left'], ['More Ways to Allow', 'allow', 'right']] as const) {
    await entry.getByRole('button', { name: button }).click()
    const opened = entry.getByTestId(`needs-attention-${menu}-menu`)
    await expect(opened).toBeVisible()
    // The menu is smaller while its opening animation runs.
    await expect.poll(async () => {
      const box = (await opened.boundingBox())!
      return edge === 'left'
        ? box.x - row.x
        : box.x + box.width - row.x - row.width
    }, `the ${edge} edge of the menu of ${button}, beside the one of the row`).toBeCloseTo(0, 0)
    const box = (await opened.boundingBox())!
    expect(box.x).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width).toBeLessThanOrEqual(window.width)
    expect(box.y + box.height).toBeLessThanOrEqual(window.height)
    await page.keyboard.press('Escape')
    await expect(opened).toBeHidden()
  }
}

// For a single output file Claude includes the absolute blocked_path,
// which can fill the sidebar. Use two short lines with separate files.
const shortCommand = 'printf approved > approved.txt\nprintf ok > check.txt'

test('answers and snoozes the prompts of agents whose tabs are not open, and keeps the chat where it is', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const { hubUrl, adminToken } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const modeOf = async (agentId: string) => (await runCLI(cli, ['agent', 'get', agentId]) as { permission_mode: string }).permission_mode
  try {
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Write a long list.',
      answer: Array.from({ length: 120 }, (_, index) => `- Item ${index + 1}`).join('\n'),
    })
    await chatScrollContainer(page).hover()
    await page.mouse.wheel(0, -600)
    await expect.poll(() => chatScrollContainer(page).evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeGreaterThan(200)
    const position = await chatScrollTop(page)

    const once = await askInBackground(leapmuxServer, cli, modelScript, 'Allows once', shortCommand)
    const first = attentionEntry(page, once.agentId)
    await expect(first.getByTestId('needs-attention-subject')).toHaveText(shortCommand)
    await modelScript.queue({ text: 'Done once.' })
    await first.getByRole('button', { name: 'Allow', exact: true }).click()
    await modelScript.waitForSteps()
    expect(readFileSync(once.marker, 'utf8')).toBe('approved')
    expect(await modeOf(once.agentId)).toBe('default')
    expect(await chatScrollTop(page)).toBe(position)

    // The browser never showed this agent, so it reads the options of the agent for the menu.
    const smart = await askInBackground(leapmuxServer, cli, modelScript, 'Allows with Smart', shortCommand)
    const second = attentionEntry(page, smart.agentId)
    await second.getByRole('button', { name: 'More Ways to Allow' }).click()
    const allowMenu = second.getByTestId('needs-attention-allow-menu')
    await expect(allowMenu.getByRole('menuitem')).toHaveText(['Allow and Use Smart Permissions', 'Allow and Use Bypass Permissions'])
    expect(await modeOf(smart.agentId)).toBe('default')
    await modelScript.queue({ text: 'Done with Smart.' })
    await allowMenu.getByRole('menuitem', { name: 'Allow and Use Smart Permissions' }).click()
    await modelScript.waitForSteps()
    expect(readFileSync(smart.marker, 'utf8')).toBe('approved')
    await expect.poll(() => modeOf(smart.agentId)).toBe('auto')
    expect(await chatScrollTop(page)).toBe(position)

    const later = await askInBackground(leapmuxServer, cli, modelScript, 'Waits for later')
    const third = attentionEntry(page, later.agentId)
    await third.getByRole('button', { name: 'Choose How Long' }).click()
    await third.getByRole('menuitem', { name: '2 Hours' }).click()
    await expect(third).toHaveCount(0)
    const { tabs } = await runCLI(cli, ['tab', 'list', '--workspace', later.workspaceId]) as { tabs: Array<{ id: string, snoozed_until?: string }> }
    const until = tabs.find(tab => tab.id === later.agentId)?.snoozed_until
    const minutes = (Date.parse(until ?? '') - Date.now()) / 60_000
    expect(minutes).toBeGreaterThan(115)
    expect(minutes).toBeLessThanOrEqual(120)
    // The snooze only hides the prompt, so the agent still takes an answer.
    await modelScript.queue({ text: 'I leave the file alone.' })
    await runCLI(cli, ['agent', 'deny', later.agentId])
    await modelScript.waitForSteps()
    expect(existsSync(later.marker)).toBe(false)
  }
  finally {
    await workspaces.deleteAll()
  }
})

/** The buttons of an entry, and whether its box hides a part of the text. */
function answersOf(entry: Locator) {
  return entry.evaluate((row) => {
    const box = row.querySelector('[data-testid="needs-attention-subject"]')!
    const buttons = [...row.querySelectorAll('[data-testid="needs-attention-actions"] button[data-testid]')].map(button => button.getAttribute('data-testid')!.replace('needs-attention-', ''))
    return { hidden: box.scrollHeight > box.clientHeight + 1, buttons: buttons.filter(name => !name.startsWith('snooze')) }
  })
}
const FITS = { hidden: false, buttons: ['deny', 'allow', 'allow-choose'] }
const CUT = { hidden: true, buttons: ['deny', 'review'] }

async function dragSidebarTo(page: Page, width: number): Promise<void> {
  const header = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('section-header-workspaces_in_progress-summary')
  const widthOf = async () => (await header.boundingBox())!.width
  const handle = (await page.getByTestId('resize-handle').first().boundingBox())!
  const [x, y] = [handle.x + handle.width / 2, handle.y + handle.height / 2]
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x + width - await widthOf(), y, { steps: 5 })
  await page.mouse.up()
  await expect.poll(widthOf).toBe(width)
}

test('approves a command in the sidebar only when the sidebar shows all of it', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const { hubUrl, adminToken } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const deny = async (agentId: string) => {
    await modelScript.queue({ text: 'I leave the file alone.' })
    await runCLI(cli, ['agent', 'deny', agentId])
    await modelScript.waitForSteps()
  }
  try {
    await withExtraClients(browser, leapmuxServer, 1, async ([phone]) => {
      await phone.setViewportSize({ width: 390, height: 844 })
      await openAppAs(phone, adminToken)
      await phone.getByRole('button', { name: 'Toggle Workspaces' }).click()
      const lines = (...names: string[]) => names.map(name => `printf ${name} > ${name}.txt`).join('\n')
      for (const [title, command, desktop, small] of [
        ['Three lines', lines('one', 'two', 'three'), FITS, FITS],
        ['Four lines', lines('one', 'two', 'three', 'four'), CUT, CUT],
        ['A long word', `printf ${'x'.repeat(300)} > approved.txt`, CUT, CUT],
        ['Korean', `printf '${'배포하기 전에 결제 테스트를 모두 실행하세요. '.repeat(6)}' > approved.txt`, CUT, CUT],
      ] as const) {
        const { agentId } = await askInBackground(leapmuxServer, cli, modelScript, title, command)
        await expect.poll(() => answersOf(attentionEntry(page, agentId)), `${title} at 249 pixels`).toEqual(desktop)
        await expect.poll(() => answersOf(attentionEntry(phone, agentId)), `${title} on the phone`).toEqual(small)
        await deny(agentId)
      }

      // At 249 pixels, the end of this command was invisible, and one click approved it.
      const command = 'printf approved > approved.txt && printf second > second.txt && printf third > third.txt && touch hidden.txt'
      const { agentId, marker } = await askInBackground(leapmuxServer, cli, modelScript, 'Hides its end', command)
      const entry = attentionEntry(page, agentId)
      await expect.poll(() => answersOf(entry)).toEqual(CUT)
      await expect.poll(() => answersOf(attentionEntry(phone, agentId)), 'the phone has room for all of it').toEqual(FITS)
      const review = entry.getByRole('button', { name: /^Review: / })
      await expect(review).toHaveAccessibleDescription('This list does not show the whole text.')

      await review.click()
      const dialog = page.getByTestId('prompt-review')
      await expect(dialog.getByRole('group', { name: 'Command' })).toHaveText(command)
      await expect(dialog).toContainText('in Hides its end')
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
      await expect(review).toBeFocused()
      const { requests } = await runCLI(cli, ['agent', 'requests', agentId]) as { requests: Array<{ state: string }> }
      expect(requests.map(({ state }) => state), 'closing the dialog answers nothing').toEqual(['ready'])

      // The entry follows the width of the sidebar while the prompt waits, and the button keeps the focus.
      await dragSidebarTo(page, 400)
      await expect.poll(() => answersOf(entry)).toEqual(FITS)
      await dragSidebarTo(page, 249)
      await expect.poll(() => answersOf(entry)).toEqual(CUT)

      // The whole way with the keyboard. It opens the dialog, and the held key answers nothing there.
      await expect(review).not.toHaveAttribute('aria-disabled', 'true')
      await review.focus()
      await page.keyboard.down('Enter')
      await page.keyboard.down('Enter')
      await page.keyboard.up('Enter')
      await expect(dialog).toBeVisible()
      const allow = dialog.getByRole('button', { name: 'Allow', exact: true })
      await expect(allow).not.toHaveAttribute('aria-disabled', 'true')
      for (const next of [dialog.getByRole('group', { name: 'Command' }), dialog.getByRole('button', { name: 'Deny' }), allow]) {
        await page.keyboard.press('Tab')
        await expect(next).toBeFocused()
      }
      expect(existsSync(marker)).toBe(false)
      await modelScript.queue({ text: 'Done.' })
      await page.keyboard.press('Enter')
      await expect(dialog).toBeHidden()
      await modelScript.waitForSteps()
      expect(readFileSync(marker, 'utf8')).toBe('approved')
      expect(existsSync(marker.replace('approved.txt', 'hidden.txt'))).toBe(true)

      // The menu of the dialog has the same entries as the one of the sidebar, and they do the same.
      const smart = await askInBackground(leapmuxServer, cli, modelScript, 'Allows with Smart in the dialog', lines('one', 'two', 'three', 'four'))
      await attentionEntry(page, smart.agentId).getByRole('button', { name: /^Review: / }).click()
      await expect(allow).not.toHaveAttribute('aria-disabled', 'true')
      const more = dialog.getByRole('button', { name: 'More Ways to Allow' })
      await more.click()
      await expect(dialog.getByRole('menuitem')).toHaveText(['Allow and Use Smart Permissions', 'Allow and Use Bypass Permissions'])
      await page.keyboard.press('Escape')
      await expect(dialog.getByRole('menuitem')).toHaveCount(0)
      await expect(dialog, 'Escape closes only the menu').toBeVisible()
      await modelScript.queue({ text: 'Done with Smart.' })
      await more.click()
      await dialog.getByRole('menuitem', { name: 'Allow and Use Smart Permissions' }).click()
      await expect(dialog).toBeHidden()
      await modelScript.waitForSteps()
      expect(readFileSync(join(smart.dir, 'four.txt'), 'utf8')).toBe('four')
      await expect.poll(async () => (await runCLI(cli, ['agent', 'get', smart.agentId]) as { permission_mode: string }).permission_mode).toBe('auto')

      // After an answer from another device, the dialog says so and offers only Close.
      const other = await askInBackground(leapmuxServer, cli, modelScript, 'Answered elsewhere', lines('one', 'two', 'three', 'four'))
      await attentionEntry(page, other.agentId).getByRole('button', { name: /^Review: / }).click()
      await expect(dialog).toBeVisible()
      await deny(other.agentId)
      await expect(dialog.getByRole('alert')).toContainText('This prompt does not wait any more.')
      await expect(dialog.locator('footer').getByRole('button')).toHaveText(['Close'])
      await dialog.locator('footer').getByRole('button', { name: 'Close' }).click()
      await expect(dialog).toBeHidden()
    })
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('shows the change of a file before its approval, on the desktop and on the phone', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const { hubUrl, adminToken } = leapmuxServer
  const { CLAUDE_CODE } = AgentProvider
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const file = (view: Page) => view.getByTestId('prompt-review').getByTestId('requested-file')
  /** The changed lines of the dialog, with the mark of each one. */
  const changedLines = (view: Page) => file(view).first().evaluate((element) => {
    const roots = [element, ...[...element.querySelectorAll('*')].flatMap(each => each.shadowRoot ?? [])]
    return roots.flatMap(root => [...root.querySelectorAll('[data-line-type="change-deletion"][data-line], [data-line-type="change-addition"][data-line], [data-plain-diff-change][data-plain-line]')])
      .map(line => `${/deletion/.test(line.getAttribute('data-line-type') ?? line.getAttribute('data-plain-diff-change') ?? '') ? '-' : '+'}${line.textContent!.replace(/\n$/, '')}`)
  })
  try {
    // A short path fits into the entry, but it does not say what changes.
    const edit = await askInBackground(leapmuxServer, cli, modelScript, 'Edits a file', (dir) => {
      const path = join(dir, 'port.ts')
      writeFileSync(path, 'export const port = 4327\nexport const host = "localhost"\n')
      return [readToolCall(CLAUDE_CODE, 'read-port', path), editToolCall(CLAUDE_CODE, 'edit-port', { path, before: 'port = 4327', after: 'port = 4328' })]
    })
    const path = join(edit.dir, 'port.ts')
    const entry = attentionEntry(page, edit.agentId)
    await expect(entry.getByTestId('needs-attention-subject')).toHaveText('port.ts +1 -1')
    expect((await answersOf(entry)).buttons).toEqual(['deny', 'review'])
    const review = entry.getByRole('button', { name: /^Review: / })
    await expect(review).toHaveAccessibleDescription('This changes files. Look at the change first.')
    expect((await runCLIText(cli, ['agent', 'requests', edit.agentId])).stdout).toContain(`changes:\n    edit ${path}\n      -port = 4327\n      +port = 4328\n`)
    await expect(review).not.toHaveAttribute('aria-disabled', 'true')
    await review.click()
    const dialog = page.getByTestId('prompt-review')
    await expect(file(page), 'the dialog has the complete path').toContainText(path)
    await expect.poll(() => changedLines(page)).toEqual(['-port = 4327', '+port = 4328'])
    expect(readFileSync(path, 'utf8')).toContain('4327')
    await modelScript.queue({ text: 'Done.' })
    const allow = dialog.getByRole('button', { name: 'Allow', exact: true })
    await expect(allow).not.toHaveAttribute('aria-disabled', 'true')
    await allow.click()
    await expect(dialog).toBeHidden()
    await modelScript.waitForSteps()
    expect(readFileSync(path, 'utf8')).toBe('export const port = 4328\nexport const host = "localhost"\n')

    // A long new file scrolls on the phone, and its answers stay in view.
    const text = Array.from({ length: 150 }, (_, line) => `line ${line}\n`).join('')
    const write = await askInBackground(leapmuxServer, cli, modelScript, 'Writes a file', dir => [writeToolCall(CLAUDE_CODE, 'write-notes', { path: join(dir, 'notes.txt'), content: text })])
    await withExtraClients(browser, leapmuxServer, 1, async ([phone]) => {
      await phone.setViewportSize({ width: 390, height: 844 })
      await openAppAs(phone, adminToken)
      await phone.getByRole('button', { name: 'Toggle Workspaces' }).click()
      const small = attentionEntry(phone, write.agentId)
      await expect(small.getByTestId('needs-attention-subject')).toContainText('+150')
      const smallReview = small.getByRole('button', { name: /^Review: / })
      await expect(smallReview).not.toHaveAttribute('aria-disabled', 'true')
      await smallReview.click()
      await expect.poll(async () => (await changedLines(phone)).length).toBe(150)
      await expect(file(phone)).toContainText('If the file exists, this text replaces all of its text.')
      for (const name of ['Allow', 'Deny'])
        await expect(phone.getByTestId('prompt-review').getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 })
      await modelScript.queue({ text: 'I leave the file alone.' })
      await phone.getByTestId('prompt-review').getByRole('button', { name: 'Deny' }).click()
      await modelScript.waitForSteps()
      expect(existsSync(join(write.dir, 'notes.txt'))).toBe(false)
    })

    // Nobody knows what this tool does with the file. Enter opens the chat, and in its empty composer, Enter approves.
    const unknown = await askInBackground(leapmuxServer, cli, modelScript, 'Runs a tool', (dir) => {
      writeFileSync(join(dir, '.mcp.json'), JSON.stringify(mcpServersConfig(writeMcpPermissionServer(dir))))
      return [{ id: 'unknown-tool', name: 'mcp__permission_probe__touch', arguments: { path: join(dir, 'config.json'), mode: 'compact' } }]
    })
    const unknownReview = attentionEntry(page, unknown.agentId).getByRole('button', { name: /^Review: / })
    await expect(unknownReview).not.toHaveAttribute('aria-disabled', 'true')
    await unknownReview.click()
    await expect(dialog.getByTestId('prompt-review-unknown')).toContainText('LeapMux does not know what this tool does with the file.')
    expect(JSON.parse((await dialog.getByRole('group', { name: 'Arguments' }).textContent())!)).toEqual({
      mode: 'compact',
      mcp_server: { name: 'permission_probe', source: 'project' },
      server_policy_ask_only: true,
    })
    await dialog.getByRole('button', { name: 'Open Chat' }).focus()
    // The second press without a release is a repeat of the first one.
    await page.keyboard.down('Enter')
    await expect(dialog).toBeHidden()
    const banner = await waitForControlBanner(page)
    await page.keyboard.down('Enter')
    await page.keyboard.up('Enter')
    await page.keyboard.press('Enter')
    await expect(banner).toBeVisible()
    expect((await runCLIText(cli, ['agent', 'requests', unknown.agentId])).stdout).toContain('mcp__permission_probe__touch')
    await modelScript.queue({ text: 'I leave it.' })
    await runCLI(cli, ['agent', 'deny', unknown.agentId])
    await modelScript.waitForSteps()
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('says how much is unreviewed when three workspaces have changes, and leads to the changes of one', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  void authenticatedEmptyWorkspace
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const openTerminal = async (workspaceId: string, dir: string) =>
    (await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', dir]) as { id: string }).id
  const change = async (name: string, lines: number, open: typeof openTerminal) => {
    const repo = createGitRepo(dataDir, name)
    git(repo, ['checkout', '-b', `${name}-work`])
    commitFile(repo, `${name}.txt`, 'a line\n'.repeat(lines), 'Change some lines')
    const id = await createWorkspaceViaAPI(hubUrl, adminToken, name)
    const tabId = await open(id, repo)
    await openWorkspace(page, id)
    await expect(tabById(page, tabId)).toBeVisible()
    await page.getByTestId('files-filter-branch').click()
    await expect(page.getByTestId('files-branch-viewed')).toHaveText('0 of 1 viewed')
    return { id, repo }
  }
  const secondFolder = realpathSync(createTestDirectory('debt-notes-'))
  const openAgent = (workspaceId: string, dir: string) => openAgentViaAPI(leapmuxServer, workspaceId, dir, { additionalDirs: [secondFolder] })
  const notice = page.locator('[data-testid="workspace-review-debt"]:visible')
  const entries = page.locator('[data-testid="workspace-review-debt-item"]:visible')
  /** The changed files of a workspace show, and their list has the keyboard focus. */
  const expectReview = async (name: string, { id }: { id: string }) => {
    await expect(entries).toHaveCount(0)
    const files = page.locator('[data-testid="tree-root-node"]:visible')
    await expect(files).toBeInViewport()
    await expect(treeRow(page, `${name}.txt`)).toBeVisible()
    await expect(page.locator('[data-testid="files-filter-branch"]:visible')).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByRole('tabpanel').filter({ has: files })).toBeFocused()
    await expect(workspaceRow(page, id)).toHaveAttribute('data-active', 'true')
  }
  const review = async (name: string, workspace: { id: string }) => {
    await notice.click()
    await entries.filter({ hasText: name }).click()
    await expectReview(name, workspace)
  }
  try {
    // A terminal takes the focus when it appears, and on a phone it opens the keyboard.
    const small = await change('debt-one', 1, openTerminal)
    const other = await change('debt-two', 2, openAgent)
    await expect(notice).toHaveCount(0)
    const large = await change('debt-three', 4, openAgent)
    await expect(notice).toHaveText('7 unreviewed lines in 3 workspaces')

    // The keyboard alone leads to the first file.
    await page.getByTestId('files-filter-all').click()
    await notice.focus()
    await page.keyboard.press('Enter')
    await expect(entries).toHaveText(['debt-three4', 'debt-two2', 'debt-one1'])
    await expect(page.locator('[data-testid="workspace-review-debt-menu"]:visible')).toBeFocused()
    await page.keyboard.press('ArrowDown')
    await page.keyboard.press('Enter')
    await expectReview('debt-three', large)
    await page.keyboard.press('Tab')
    await expect(page.getByTestId('files-base-branch')).toBeFocused()
    await page.keyboard.press('Tab')
    await page.keyboard.press('ArrowDown')
    await expect(page.getByRole('treeitem', { name: 'debt-three.txt' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(page.getByTestId('file-viewer-content').filter({ visible: true })).toContainText('a line')
    // Closing the file from the tree leaves the keyboard there until the user selects the agent.
    await page.keyboard.press(`${platformModifier(process.platform)}+w`)
    await expect(page.getByTestId('file-viewer-content').filter({ visible: true })).toHaveCount(0)
    await expect(page.getByRole('treeitem', { name: 'debt-three.txt' })).toBeFocused()
    await selectedTabRow(page).getByRole('tab').click()
    await expect(composerEditor(page)).toBeFocused()

    await review('debt-one', small)
    // The same from a hidden sidebar. `227-local-markdown-links.spec.ts` opens a collapsed section the same way.
    const filesHeader = sidebarSectionHeader(page, 'files')
    await page.getByRole('button', { name: /Toggle Right Sidebar/u }).click()
    await expect(filesHeader).toBeHidden()
    await review('debt-three', large)

    // Files shows the second folder of the agent, and not the checkout.
    await pickMenuOption(filesHeader, 'files-root', secondFolder)
    await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', secondFolder)
    await review('debt-three', large)

    // Files shows a pinned checkout of the workspace, and not the one of its tab.
    const guest = await openTerminal(large.id, other.repo)
    const pinned = page.getByTestId(`workspace-children-${large.id}`).locator('[data-testid="tab-tree-branch-group"]:visible').filter({ hasText: 'debt-two' })
    await clickBranchMenuItem(pinned, 'Pin Checkout')
    await runCLI(cli, ['tab', 'close', guest])
    await expect(tabById(page, guest)).toHaveCount(0)
    await clickBranchMenuItem(pinned, 'Inspect Changes')
    await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', other.repo)
    await review('debt-three', large)

    await page.setViewportSize({ width: 390, height: 844 })
    await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
    const drawer = page.getByTestId('mobile-drawer-right')
    await expect(drawer).not.toBeInViewport()
    await review('debt-one', small)
    await expect(drawer).toBeInViewport()
    await expect(page.getByTestId('mobile-drawer-left')).not.toBeInViewport()
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('opens the command palette with both shortcuts, and opens the tenth tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  // The search also reads the title of the workspace, which is a random ID here. No ID holds the word of the tenth tab.
  const tenth = 'Shell twenty'
  for (let n = 2; n <= 10; n++) {
    await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', leapmuxServer.workerId, '--title', n === 10 ? tenth : `Shell ${n}`])
  }
  await expect(page.getByTestId('tab')).toHaveCount(10)

  const opensWithBoth = async () => {
    await openPaletteWithKeys(page)
    await expect(palette(page)).toBeVisible()
    await expect(page.getByTestId('command-palette-search')).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(palette(page)).toHaveCount(0)
    await page.keyboard.press('Shift')
    await page.keyboard.press('Shift')
    await expect(palette(page)).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(palette(page)).toHaveCount(0)
  }
  await tabById(page, authenticatedWorkspace.agentId).click()
  await focusComposer(page)
  await opensWithBoth()
  await expect(composerEditor(page)).toBeFocused()

  await page.getByTestId('tab').filter({ hasText: 'Shell 2' }).click()
  await focusActiveTerminal(page)
  await opensWithBoth()

  // The first letters count, also without a wait for the palette.
  await openPaletteWithKeys(page)
  await page.keyboard.type(tenth)
  await page.keyboard.press('Enter')
  await expect(palette(page)).toHaveCount(0)
  await expect(selectedTabRow(page, tenth)).toBeVisible()
})

test('opens the prompt of an approval from the palette, and never answers it', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const asked = await askInBackground(leapmuxServer, cli, modelScript, 'Guarded release')
  try {
    await expect(attentionEntry(page, asked.agentId)).toBeVisible()
    await openPaletteWithKeys(page)
    await expect(page.getByTestId('command-palette-search')).toBeFocused()
    const option = palette(page).getByRole('menuitemradio', { name: /^Guarded release · Approval: printf approved/ })
    await expect(page.getByTestId('command-palette-search')).toHaveAttribute('aria-activedescendant', (await option.getAttribute('id'))!)

    // A second press without a release is a repeat of the held key.
    for (let press = 0; press < 5; press++)
      await page.keyboard.down('Enter')
    await expect(palette(page)).toHaveCount(0)
    await expect(tabById(page, asked.agentId)).toBeVisible()
    const banner = await waitForControlBanner(page)
    await expect(banner).toBeFocused()
    await page.keyboard.down('Enter')
    await page.keyboard.up('Enter')
    await page.keyboard.press('Enter')
    await expect(banner).toBeVisible()
    // A command that leads to the prompt, from another tab.
    await tabById(page, authenticatedWorkspace.agentId).or(workspaceRow(page, authenticatedWorkspace.workspaceId)).first().click()
    await openPaletteWithKeys(page)
    await expect(page.getByTestId('command-palette-search')).toBeFocused()
    await page.keyboard.type('Jump to Next Tab Needing')
    await page.keyboard.press('Enter')
    await expect(tabById(page, asked.agentId)).toBeVisible()
    await expect(await waitForControlBanner(page)).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(banner).toBeVisible()
    const { requests } = await runCLI(cli, ['agent', 'requests', asked.agentId]) as { requests: Array<{ state: string }> }
    expect(requests.map(request => request.state)).toEqual(['ready'])
    await modelScript.queue({ text: 'I leave the file alone.' })
    await runCLI(cli, ['agent', 'deny', asked.agentId])
    await modelScript.waitForSteps()
    expect(existsSync(asked.marker)).toBe(false)
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, adminToken, asked.workspaceId)
  }
})

test('fits the sidebar at its default width, and gives the title of a workspace the room first', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const repo = createGitRepo(dataDir, 'compact')
  git(repo, ['checkout', '-b', 'fix/token-refresh-race'])
  const open = async (title: string) => {
    const id = await createWorkspaceViaAPI(hubUrl, adminToken, title)
    await runCLI(cli, ['terminal', 'open', '--workspace', id, '--worker', workerId, '--dir', repo])
    return id
  }
  /** Whether each element stands on one line with the others, and inside the box. */
  const onOneLine = (box: Locator, parts: string) => box.evaluate((element, selector) => {
    const frame = element.getBoundingClientRect()
    const rects = Array.from(element.querySelectorAll(selector), part => part.getBoundingClientRect()).filter(rect => rect.width > 0)
    const middles = rects.map(rect => rect.top + rect.height / 2)
    return {
      parts: rects.length,
      lines: new Set(middles.map(middle => Math.round(middle / 4))).size,
      inside: rects.every(rect => rect.left >= frame.left - 0.5 && rect.right <= frame.right + 0.5),
    }
  }, parts)
  try {
    const long = await open('OAuth PKCE for the mobile sign-in')
    const short = await open('Docs')
    const asked = await askInBackground(leapmuxServer, cli, modelScript, 'Long command', shortCommand)
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)

    const entry = attentionEntry(page, asked.agentId)
    await expect(entry).toBeVisible()
    await expect(entry.getByRole('button', { name: 'More Ways to Allow' })).toBeVisible()
    expect(await onOneLine(entry, 'button[data-testid^="needs-attention-"]')).toEqual({ parts: 5, lines: 1, inside: true })
    await expectAnswerRow(page, entry)
    // Only the title stands beside the icon. Everything below it starts at the edge of the icon.
    const edges = await entry.evaluate(element => ['[data-attention-open] > [aria-hidden]', '[data-testid="needs-attention-subtitle"]', '[data-testid="needs-attention-subject"]', '[data-testid="needs-attention-actions"]']
      .map(part => Math.round(element.querySelector(part)!.getBoundingClientRect().left)))
    expect(new Set(edges).size, `the left edges ${edges.join(', ')}`).toBe(1)
    const header = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('section-header-workspaces_in_progress-summary')
    await test.info().attach('header-with-updates', { body: await header.screenshot(), contentType: 'image/png' })
    expect(await onOneLine(header, 'button')).toMatchObject({ lines: 1, inside: true })
    await expectCreationButtons(header, 'icons')

    // The place appears only beside a title that leaves it enough room.
    const row = (id: string) => workspaceRow(page, id)
    const widths = (id: string) => row(id).evaluate((element) => {
      const title = element.querySelector<HTMLElement>('[data-testid="workspace-title"]')!
      const place = element.querySelector<HTMLElement>('[data-testid="workspace-place"]')!
      const line = title.getBoundingClientRect()
      // The title's immediate parent uses display: contents. The place
      // sits directly in the flex row that gives the title its width.
      return { cut: title.scrollWidth > title.clientWidth, placeShows: place.getBoundingClientRect().top < line.bottom - 2, line: line.width, box: place.parentElement!.getBoundingClientRect().width }
    })
    await expect(row(short).getByTestId('workspace-place')).toHaveText(/fix\/token-refresh-race/)
    expect(await widths(short)).toMatchObject({ cut: false, placeShows: true })
    await expect(row(long).getByTestId('workspace-place')).toHaveText(/fix\/token-refresh-race/)
    const title = await widths(long)
    expect(title).toMatchObject({ cut: true, placeShows: false })
    expect(title.line).toBeCloseTo(title.box, 0)

    await openWorkspace(page, short)
    const filters = page.locator('[data-testid="files-filter-tab-bar"]:visible')
    await expect(filters.getByTestId('files-filter-changes')).toBeVisible()
    expect(await onOneLine(filters, '[role="tab"]')).toEqual({ parts: 3, lines: 1, inside: true })

    // The button of the base branch, with a name that is longer than the row.
    git(repo, ['branch', 'feature/a-very-long-name-of-a-base-branch'])
    await filters.getByTestId('files-filter-branch').click()
    const base = page.locator('[data-testid="files-base-branch"]:visible')
    await base.click()
    await page.getByTestId('files-base-branch-option-refs/heads/feature/a-very-long-name-of-a-base-branch').click()
    await expect(base).toHaveText('0 changed since feature/a-very-long-name-of-a-base-branch')
    expect(await base.evaluate(button => Array.from(button.querySelectorAll('span')).some(text => text.scrollWidth > text.clientWidth)), 'the name is longer than the button').toBe(true)
    expect(await onOneLine(page.locator('[data-testid="files-branch-header"]:visible'), '[data-testid="files-base-branch"], [data-testid="files-base-branch"] svg'), 'the button, the icon of the branch, and the chevron').toEqual({ parts: 3, lines: 1, inside: true })

    // Keep the title, both creation buttons and the other header actions on one line.
    for (const [width, form] of [[320, 'icons'], [450, 'words']] as const) {
      await dragSidebarTo(page, width)
      await expectCreationButtons(header, form)
      await test.info().attach(`header-${width}`, { body: await header.screenshot(), contentType: 'image/png' })
      expect(await onOneLine(header, 'button')).toMatchObject({ lines: 1, inside: true })
    }

    await modelScript.queue({ text: 'I leave the file alone.' })
    await runCLI(cli, ['agent', 'deny', asked.agentId])
    await modelScript.waitForSteps()
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('draws the same border on each side of an alert, a toast, and the active tab, and colors the text of a failure', async ({ page, authenticatedWorkspace }) => {
  const { workspaceId } = authenticatedWorkspace
  /** The widths of the four borders of a box, and the color of its text. */
  const look = (box: Locator) => box.evaluate((element) => {
    const { borderTopWidth, borderRightWidth, borderBottomWidth, borderLeftWidth } = getComputedStyle(element)
    const text = element.querySelector('.toast-message') ?? element
    return { borders: [borderTopWidth, borderRightWidth, borderBottomWidth, borderLeftWidth], color: getComputedStyle(text).color }
  })
  const thin = ['1px', '1px', '1px', '1px']

  const tab = await look(page.locator('[data-testid="tab"][aria-selected="true"]:visible'))
  expect(new Set(tab.borders).size, `the borders ${tab.borders.join(', ')} of the active tab`).toBe(1)

  const settings = await openSettingsAt(page, 'admin-advanced')
  const alert = await look(settings.getByRole('alert').filter({ hasText: 'Changes in this group apply after a restart of the Hub.' }))
  expect(alert.borders).toEqual(thin)
  await page.keyboard.press('Escape')
  await expect(settings).toBeHidden()

  // A toast leaves after three seconds, so one call reads all of its look.
  await openWorkspaceRowMenu(page, workspaceId)
  await workspaceRow(page, workspaceId).getByTestId('workspace-info-button').click()
  const information = await look(page.locator('output[data-variant="success"]').filter({ hasText: 'Workspace info copied to clipboard' }))
  // A menu that still closes takes no click.
  await expect(workspaceMenuItem(page, workspaceId, 'Pin Workspace')).toBeHidden()
  await page.route('**/leapmux.v1.WorkspaceService/SetWorkspacePinned', route => route.fulfill({
    status: 403,
    json: { code: 'permission_denied', message: 'The test refused this pin.' },
  }))
  await clickWorkspaceMenuItem(page, workspaceId, 'Pin Workspace')
  const failure = await look(page.locator('output[data-variant="danger"]').filter({ hasText: 'The test refused this pin.' }))
  expect([information.borders, failure.borders]).toEqual([thin, thin])
  expect(failure.color).not.toBe(information.color)
})

/** Select `text` inside `container` and save a draft comment through the floating comment popover. */
async function selectTextAndComment(page: Page, container: Locator, text: string, body: string): Promise<void> {
  await selectText(page, container, text)
  await page.getByTestId('comment-selection-button').click()
  const form = page.locator('[data-testid="floating-comment-popover"] [data-testid="draft-comment-editor-form"]')
  await expect(form).toBeVisible()
  const editor = form.locator('[contenteditable="true"]')
  await editor.locator(':scope > :first-child').click()
  await editor.fill(body)
  await form.getByTestId('draft-comment-submit').click()
  await expect(page.locator('[data-testid="floating-comment-popover"]')).toHaveCount(0)
}

test('manages universal draft comments with attachments across diff, artifact, and chat from the Review Drawer on desktop and mobile', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'universal-drafts')
  commitFile(repo, 'src/app.ts', 'export const a = 1\nexport const b = 2\nexport const c = 3\n', 'Initial app')
  git(repo, ['checkout', '-b', 'feat-drafts'])
  commitFile(repo, 'src/app.ts', 'export const a = 1\nexport const b = 20\nexport const c = 3\n', 'Update b')

  const primaryAgentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Primary Agent' })
  const secondaryAgentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Target Reviewer' })
  const terminalId = (await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', repo, '--title', 'Build Shell']) as { id: string }).id
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  // Produce a real chat turn with prose + a CSV table so we can anchor comments on both Chat and an Artifact tab.
  await tabById(page, primaryAgentId).click()
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Summarize the retry strategy.',
    answer: 'The worker retries three times with exponential backoff.\n\n```csv\nStage,Delay\nRetryAttempt,3000ms\n```',
  })

  // 1. Open src/app.ts in Branch diff and select across deletion + addition (mixed BOTH hunk), attaching a PNG + PDF.
  await page.getByTestId('files-filter-branch').click()
  await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  await page.getByTestId('files-flat-list').getByText('src/app.ts').click()
  await expect(page.locator('[data-testid="diff-mode-toolbar"]:visible')).toBeVisible()

  const pngBytes = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a8b0AAAAASUVORK5CYII=',
    'base64',
  )
  const pdfBytes = Buffer.from('%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n', 'utf8')

  const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
  await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toBeVisible()
  const lineTwoCells = viewer.locator('[data-column-number="2"]').filter({ visible: true })
  await expect(lineTwoCells).toHaveCount(2)
  await expect(lineTwoCells.nth(0)).toBeVisible()
  await expect(lineTwoCells.nth(1)).toBeVisible()
  await settleFrames(page)
  let delBox: { x: number, y: number, width: number, height: number } | null = null
  let addBox: { x: number, y: number, width: number, height: number } | null = null
  await expect.poll(async () => {
    ;[delBox, addBox] = await Promise.all([lineTwoCells.nth(0).boundingBox(), lineTwoCells.nth(1).boundingBox()])
    return Boolean(delBox && addBox && delBox.height > 0 && addBox.height > 0)
  }).toBe(true)
  await page.mouse.move(delBox!.x + delBox!.width / 2, delBox!.y + delBox!.height / 2)
  await page.mouse.down()
  await page.mouse.move(addBox!.x + addBox!.width / 2, addBox!.y + addBox!.height / 2, { steps: 10 })
  await page.mouse.up()
  await page.getByTestId('comment-selection-button').click()
  const diffForm = page.locator('[data-testid="inline-comment-composer"]:visible [data-testid="draft-comment-editor-form"]')
  await expect(diffForm).toBeVisible()
  const diffEditor = diffForm.locator('[contenteditable="true"]')
  await diffEditor.locator(':scope > :first-child').click()
  await diffEditor.fill(modelScript.prompt('Why change b from 2 to 20?'))
  await diffForm.getByTestId('draft-comment-file-input').setInputFiles([
    { name: 'evidence.png', mimeType: 'image/png', buffer: pngBytes },
    { name: 'spec.pdf', mimeType: 'application/pdf', buffer: pdfBytes },
  ])
  await diffForm.getByTestId('draft-comment-submit').click()
  await expect(page.locator('[data-testid="inline-comment-card"]:visible')).toHaveCount(1)
  await expect(page.locator('[data-testid="inline-comment-card"]:visible')).toContainText('evidence.png')
  await expect(page.locator('[data-testid="inline-comment-card"]:visible')).toContainText('spec.pdf')

  // 2. Turn the CSV table into an Artifact tab and add a floating comment on its table cell.
  await tabById(page, primaryAgentId).click()
  const assistantBubble = assistantBubbles(page).filter({ hasText: 'exponential backoff' }).first()
  await expect(assistantBubble).toBeVisible()
  await assistantBubble.getByRole('button', { name: 'Turn into Artifact' }).click()
  const artifactRegion = visibleOnly(page.getByRole('region', { name: 'CSV table' }))
  await expect(artifactRegion).toBeVisible()
  const artifactCell = artifactRegion.getByRole('cell', { name: 'RetryAttempt' })
  await selectTextAndComment(page, artifactCell, 'RetryAttempt', 'Cap retry delay at 2000ms.')
  await expect(artifactRegion.locator('[data-testid="floating-comment-pin"]:visible')).toHaveCount(1)

  // 3. Return to Primary Agent and add a comment on the Chat transcript.
  // Both the inline ArtifactOccurrence CSV table and the Chat message row render visible pins.
  await tabById(page, primaryAgentId).click()
  await selectTextAndComment(page, assistantBubble, 'exponential backoff', 'Document the backoff ceiling.')
  await expect(assistantBubble.locator('[data-artifact-id] [data-testid="floating-comment-pin"]:visible')).toHaveCount(1)
  const assistantRow = page.locator('[data-chat-row-id]:visible').filter({ hasText: 'exponential backoff' }).first()
  await expect(assistantRow.locator('[data-testid="floating-comment-pin"]:visible')).toHaveCount(2)

  // 4. Switch to the Terminal tab — Drafts pill stays accessible and opens the Review Drawer with all 3 comments.
  await tabById(page, terminalId).click()
  const titlebarPill = page.getByTestId('titlebar-drafts-pill')
  await expect(titlebarPill).toContainText('3')
  await titlebarPill.click()
  const drawer = page.getByTestId('draft-comments-drawer')
  await expect(drawer).toBeVisible()
  await expect(drawer.getByTestId('draft-drawer-card')).toHaveCount(3)

  // Filter across Files, Artifacts, Chat, and back to All.
  await drawer.getByRole('radio', { name: 'Files (1)' }).click()
  await expect(drawer.getByTestId('draft-drawer-card')).toHaveCount(1)
  await drawer.getByRole('radio', { name: 'Artifacts (1)' }).click()
  await expect(drawer.getByTestId('draft-drawer-card')).toHaveCount(1)
  await drawer.getByRole('radio', { name: 'Chat (1)' }).click()
  await expect(drawer.getByTestId('draft-drawer-card')).toHaveCount(1)
  await drawer.getByRole('radio', { name: 'All (3)' }).click()
  await expect(drawer.getByTestId('draft-drawer-card')).toHaveCount(3)

  // Edit the Chat comment inline inside the Review Drawer and verify the edited body persists.
  const chatCard = drawer.getByTestId('draft-drawer-card').filter({ hasText: 'Document the backoff ceiling.' })
  await chatCard.getByTestId('draft-drawer-edit').click()
  const editForm = drawer.getByTestId('draft-comment-editor-form')
  await expect(editForm).toBeVisible()
  const editEditor = editForm.locator('[contenteditable="true"]')
  await editEditor.locator(':scope > :first-child').click()
  await editEditor.fill('Document the backoff ceiling and jitter.')
  // The unsaved edit belongs to the comment, so it stays when the drawer closes and when the layout changes.
  await drawer.getByTestId('draft-drawer-close').click()
  await expect(drawer).toHaveCount(0)
  const desktopSize = page.viewportSize()!
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByTestId('mobile-drafts-trigger-pill').click()
  await expect(editEditor).toHaveText('Document the backoff ceiling and jitter.')
  await drawer.getByTestId('draft-drawer-close').click()
  await expect(drawer).toHaveCount(0)
  await page.setViewportSize(desktopSize)
  await titlebarPill.click()
  await expect(editEditor).toHaveText('Document the backoff ceiling and jitter.')
  await editForm.getByTestId('draft-comment-submit').click()
  await expect(drawer.getByTestId('draft-drawer-card').filter({ hasText: 'Document the backoff ceiling and jitter.' })).toHaveCount(1)
  await expect(drawer.getByTestId('draft-drawer-card').filter({ hasText: 'Document the backoff ceiling.' })).toHaveCount(0)

  // Pin drawer and Jump across File, Artifact, and Chat tabs while keeping the drawer open.
  await drawer.getByTestId('draft-drawer-pin').click()
  const fileCard = drawer.getByTestId('draft-drawer-card').filter({ hasText: 'Why change b from 2 to 20?' })
  await fileCard.getByTestId('draft-drawer-jump').click()
  await expect(drawer).toBeVisible()
  await expect(page.locator('[data-testid="file-viewer-content"]:visible')).toBeVisible()

  const artifactCard = drawer.getByTestId('draft-drawer-card').filter({ hasText: 'Cap retry delay at 2000ms.' })
  await artifactCard.getByTestId('draft-drawer-jump').click()
  await expect(drawer).toBeVisible()
  await expect(artifactRegion).toBeVisible()
  const artifactPopover = page.locator('[data-testid="floating-comment-popover"]:visible')
  await expect(artifactPopover).toContainText('Cap retry delay at 2000ms.')
  await artifactPopover.getByTestId('floating-comment-close').click()

  const editedChatCard = drawer.getByTestId('draft-drawer-card').filter({ hasText: 'Document the backoff ceiling and jitter.' })
  await editedChatCard.getByTestId('draft-drawer-jump').click()
  await expect(drawer).toBeVisible()
  await expect(tabById(page, primaryAgentId)).toHaveAttribute('aria-selected', 'true')
  const chatPopover = page.locator('[data-testid="floating-comment-popover"]:visible')
  await expect(chatPopover).toContainText('Document the backoff ceiling and jitter.')
  await chatPopover.getByTestId('floating-comment-close').click()

  await drawer.getByTestId('draft-drawer-close').click()
  await expect(drawer).toHaveCount(0)

  // 5. Switch to mobile viewport (390x844), verify full overlay exclusion, trigger a mobile Jump, pick Target Reviewer, and send.
  await page.setViewportSize({ width: 390, height: 844 })
  const mobilePill = page.getByTestId('mobile-drafts-trigger-pill')
  await expect(mobilePill).toBeVisible()
  await expect(mobilePill).toContainText('3')

  // Opening the left drawer first, then tapping Drafts closes the left drawer and excludes right drawer and tab sheet.
  await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
  await expect(page.getByTestId('mobile-drawer-left')).not.toHaveAttribute('inert')
  await mobilePill.click()
  await expect(page.getByTestId('draft-comments-drawer')).toBeVisible()
  await expect(page.getByTestId('mobile-drawer-left')).toHaveAttribute('inert')
  await expect(page.getByTestId('mobile-drawer-right')).toHaveAttribute('inert')
  await expect(page.getByTestId('tab-sheet')).toHaveAttribute('inert')
  await expect(page.getByTestId('tab-sheet-overlay')).toHaveCSS('pointer-events', 'none')
  await expect(page.getByTestId('tab-chip')).toHaveAttribute('aria-expanded', 'false')

  // Toggling the tab sheet closes the drafts drawer, and toggling the right drawer closes the tab sheet.
  await page.getByTestId('tab-chip').click()
  await expect(page.getByTestId('tab-sheet')).not.toHaveAttribute('inert')
  await expect(page.getByTestId('draft-comments-drawer')).toHaveCount(0)
  await page.getByRole('button', { name: 'Toggle Files' }).click()
  await expect(page.getByTestId('mobile-drawer-right')).not.toHaveAttribute('inert')
  await expect(page.getByTestId('tab-sheet')).toHaveAttribute('inert')
  await expect(page.getByTestId('draft-comments-drawer')).toHaveCount(0)

  // Re-open Drafts from mobile TabBar (closes right drawer) and Jump to the File diff comment.
  await mobilePill.click()
  const mobileDrawer = page.getByTestId('draft-comments-drawer')
  await expect(mobileDrawer).toBeVisible()
  await expect(page.getByTestId('mobile-drawer-left')).toHaveAttribute('inert')
  await expect(page.getByTestId('mobile-drawer-right')).toHaveAttribute('inert')
  await expect(page.getByTestId('tab-sheet')).toHaveAttribute('inert')
  await mobileDrawer.getByTestId('draft-drawer-card').filter({ hasText: 'Why change b from 2 to 20?' }).getByTestId('draft-drawer-jump').click()
  await expect(mobileDrawer).toHaveCount(0)
  await expect(page.locator('[data-testid="file-viewer-content"]:visible')).toBeVisible()

  // Re-open Drafts, select Target Reviewer in the drawer's TargetAgentPicker, and send all 3 comments.
  await mobilePill.click()
  await expect(mobileDrawer).toBeVisible()
  await page.getByTestId('draft-drawer-target-agent-trigger').click()
  await page.getByTestId(`target-agent-option-${secondaryAgentId}`).click()

  await modelScript.queue({ text: 'Reviewed all three comments and attachments.' })
  await page.getByTestId('draft-drawer-send').click()
  await modelScript.waitForSteps()

  await expect(page.getByTestId('mobile-drafts-trigger-pill')).toHaveCount(0)
  await page.setViewportSize({ width: 1280, height: 800 })
  await tabById(page, secondaryAgentId).click()
  await waitForAgentIdle(page)
  const sentBubble = messageBubbles(page).filter({ hasText: 'Why change b from 2 to 20?' })
  await expect(sentBubble).toHaveCount(1)
  await expect(sentBubble).toContainText('Attachments: evidence.png, spec.pdf')
  await expect(sentBubble).toContainText('Cap retry delay at 2000ms.')
  await expect(sentBubble).toContainText('Document the backoff ceiling and jitter.')
})
