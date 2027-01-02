/** The shared memory in the app: the view, two clients, the review notices of an agent, the import, and what the Hub sees. */

import type { Locator, Page } from '@playwright/test'
import { mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI, openPinnedModeAgentViaAPI, signUpViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { recordHubTraffic } from './helpers/hubTraffic'
import { addMemoryEntryViaAPI, addMemoryRoleViaAPI, readMemoryViaAPI, repositoryLevel, roleLevel, setMemoryInstructionsViaAPI, setMemoryViaAPI, USER_LEVEL, workspaceLevel } from './helpers/memory'
import { OH_MY_PI_PROFILE } from './helpers/mockAgentEnvironment'
import { withExtraClients } from './helpers/multiClient'
import { withNativeWorker } from './helpers/nativeWorker'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { clickRowMenuItem, clickWorkspaceMenuItem, openAgentInfoCard, openAppAs, openPaletteWithKeys, openPreferencesDialog, openWorkspace, PLATFORM_MOD, sidebarSectionHeader, stableBox, tabById, workspaceRow } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo, git } from './helpers/worktree'

const PAYMENTS = 'github.com/acme/payments-api'

function repoWithRemote(name: string): string {
  const repo = createGitRepo(createTestDirectory('shared-memory-'), name)
  git(repo, ['remote', 'add', 'origin', `git@github.com:acme/${name}.git`])
  return realpathSync(repo)
}

/** Open the memory from the menu beside **Workspaces**, and show one level of it. */
async function openMemory(page: Page, level?: string): Promise<Locator> {
  const item = page.getByTestId('sidebar-open-memory').filter({ visible: true })
  await clickRowMenuItem(null, sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-menu-workspaces_in_progress'), item)
  const dialog = page.getByTestId('memory-tab')
  await expect(dialog).toBeVisible()
  if (level)
    await showLevel(dialog, level)
  return dialog
}

async function showLevel(dialog: Locator, name: string): Promise<void> {
  const row = dialog.getByTestId('memory-levels').getByRole('button', { name })
  await row.click()
  await expect(row).toHaveAttribute('aria-current', 'true')
}

function entry(dialog: Locator, title: string): Locator {
  // The test before can leave a deleted entry whose text has the same words.
  return dialog.locator('[data-memory-entry]').and(dialog.getByRole('listitem', { name: title, exact: true }))
}

async function chooseInEntryMenu(page: Page, dialog: Locator, title: string, item: string): Promise<void> {
  const menuItem = page.getByRole('menuitem', { name: item, exact: true }).filter({ visible: true })
  await clickRowMenuItem(null, entry(dialog, title).getByTestId('memory-entry-more'), menuItem)
}

test('turns the memory on, and shows each change of an entry on two devices', async ({ page, browser, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout')
  const traffic = recordHubTraffic(page)
  await openAppAs(page, adminToken)
  await openWorkspace(page, workspaceId)
  const dialog = await openMemory(page)
  await expect(dialog.getByTestId('memory-switch-card')).toContainText('Claude Code, Codex, and Muse Code start without their own memories in LeapMux.')
  await dialog.getByRole('button', { name: 'Turn On' }).click()
  await expect(dialog.getByTestId('memory-switch-card')).toHaveCount(0)
  await dialog.getByTestId('memory-levels').getByRole('button', { name: 'Import Memories…' }).click()
  const importer = dialog.getByRole('region', { name: 'Import Memories' })
  await importer.getByRole('button', { name: 'Cancel' }).click()
  await expect(importer).toBeHidden()

  const add = async (title: string, text: string) => {
    await dialog.getByRole('button', { name: 'Add Entry' }).click()
    const form = dialog.getByTestId('memory-new-entry')
    await form.getByLabel('Title', { exact: true }).fill(title)
    await form.getByLabel('Text', { exact: true }).fill(text)
    await form.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(entry(dialog, title)).toBeVisible()
  }
  await add('Port of the test database', 'It needs port 5432.')
  await add('Each commit is small', 'I read each commit alone.')

  await withExtraClients(browser, leapmuxServer, 1, async ([peer]) => {
    await openAppAs(peer, adminToken)
    await openWorkspace(peer, workspaceId)
    const other = await openMemory(peer)
    await expect(entry(other, 'Port of the test database')).toContainText('It needs port 5432.')

    // Both devices edit one entry, and the second one decides.
    await entry(other, 'Port of the test database').getByRole('button', { name: /^Edit/ }).click()
    await other.getByLabel('Text', { exact: true }).fill('It needs port 6432.')
    await entry(dialog, 'Port of the test database').getByRole('button', { name: /^Edit/ }).click()
    await dialog.getByLabel('Text', { exact: true }).fill('It needs port 5433.')
    await dialog.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(entry(dialog, 'Port of the test database')).toContainText('It needs port 5433.')
    await other.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(other.getByRole('button', { name: 'Save Mine' })).toBeVisible()
    await expect(other.getByRole('group', { name: 'Two Versions' })).toContainText('It needs port 5433.')
    await other.getByRole('button', { name: 'Keep Theirs' }).click()
    await expect(entry(other, 'Port of the test database')).toContainText('It needs port 5433.')

    // Two entries move together, and one undo brings both back.
    for (const title of ['Port of the test database', 'Each commit is small']) {
      await entry(dialog, title).hover()
      await entry(dialog, title).getByRole('checkbox').check()
    }
    await dialog.getByRole('button', { name: 'Move to' }).filter({ visible: true }).last().click()
    await page.getByRole('menuitemradio', { name: 'Checkout' }).click()
    await expect(dialog.locator('[data-memory-entry]')).toHaveCount(0)
    await expect(other.locator('[data-memory-entry]')).toHaveCount(0)
    await page.getByRole('button', { name: 'Undo' }).filter({ visible: true }).last().click()
    await expect(other.locator('[data-memory-entry]')).toHaveCount(2)

    await chooseInEntryMenu(page, dialog, 'Each commit is small', 'Delete')
    await expect(entry(other, 'Each commit is small')).toHaveCount(0)
    await showLevel(other, 'Deleted')
    await entry(other, 'Each commit is small').getByRole('button', { name: 'Restore' }).click()
    await expect(entry(dialog, 'Each commit is small')).toBeVisible()
  })

  // The recorder sees the traffic, so an absent text is a finding and not a blind spot.
  expect(await traffic.contains(workspaceId)).toBe(true)
  for (const text of ['Port of the test database', 'It needs port 5433.', 'Each commit is small'])
    expect(await traffic.contains(text), text).toBe(false)
})

test('edits a text with the Markdown editor, and changes only what the user edits', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  // The editor would write each of these blocks in another form.
  const text = '규칙\n====\n- a\n    - [a.md](a.md)\n\nRead the [guide](http://x.test/guide).\n\n\n~~~js\nconst a = 1\n~~~'
  const id = await addMemoryEntryViaAPI(leapmuxServer, 'The rules', text)
  const saved = async () => (await runCLI(cli, ['memory', 'get', id]) as { text: string }).text
  await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
  const dialog = await openMemory(page)
  const field = dialog.getByRole('textbox', { name: 'Text', exact: true })
  const edit = async () => {
    await entry(dialog, 'The rules').getByRole('button', { name: /^Edit/ }).click()
    await expect(field).toBeFocused()
  }
  expect(await dialog.locator('.ProseMirror').count()).toBe(0)

  // Without an edit, a save changes nothing.
  await edit()
  const { change_id: before } = await runCLI(cli, ['memory', 'get', id]) as { change_id: string }
  await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
  await expect(field).toHaveCount(0)
  expect(await runCLI(cli, ['memory', 'get', id])).toMatchObject({ text, change_id: before })

  // Enter is a new line, and one edited paragraph leaves the other blocks as they are.
  await edit()
  await field.getByText('Read the').click()
  await page.keyboard.press('End')
  await page.keyboard.press('Enter')
  await page.keyboard.type('Never sleep in a_b.ts.')
  await expect(field).toHaveAccessibleDescription(/^\d+ of 4,096 bytes$/)
  await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
  await expect(field).toHaveCount(0)
  await expect.poll(saved).toBe(text.replace('guide).', 'guide).\n\nNever sleep in a_b.ts.'))

  // On a phone, each menu of the editor stands in the window. Escape closes the menu first, and then the form.
  await page.setViewportSize({ width: 390, height: 844 })
  const card = await entry(dialog, 'The rules').elementHandle()
  const gap = await dialog.getByTestId('memory-level-trigger').evaluate((el, other) => el.getBoundingClientRect().right - other!.getBoundingClientRect().right, card)
  expect(gap, 'the menu of the levels ends where the cards end').toBeCloseTo(0, 0)
  await edit()
  const box = dialog.getByTestId('memory-text-box')
  for (const [target, menu] of [
    [field.getByText('guide', { exact: true }), box.getByTestId('link-popover')],
    [field.getByTestId('code-lang-label'), box.getByTestId('code-lang-popover')],
  ] as const) {
    await target.click()
    await expect(menu).toBeVisible()
    await expect.poll(async () => {
      const box = await menu.boundingBox()
      return box && box.x >= 0 && box.y >= 0 && box.x + box.width <= 390 && box.y + box.height <= 844
    }).toBe(true)
    await page.keyboard.press('Escape')
    await expect(menu).toBeHidden()
    await expect(field).toBeVisible()
  }
  await field.focus()
  await page.keyboard.press('Escape')
  await expect(field).toHaveCount(0)
  await expect(dialog).toBeVisible()
})

test('answers the memory command of an agent, and posts a review notice for a high-impact entry', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout')
  const agentId = await openPinnedModeAgentViaAPI(leapmuxServer, workspaceId, repoWithRemote('payments-api'))
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await openAppAs(page, adminToken)
  await openWorkspace(page, workspaceId)
  await tabById(page, agentId).click()
  const run = async (id: string, command: string) => {
    await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, id, command)] })
    await modelScript.queue({ text: 'I saved what I learned.' })
    await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Save what you learned.')])
    await modelScript.waitForSteps()
  }

  await run('save_fact', 'leapmux memory create "The tests need Docker." --title "Docker" --level repository')
  await expect(page.getByText('Allowed by LeapMux').first()).toBeVisible()
  await expect(page.getByTestId('needs-attention-row')).toHaveCount(0)

  // A review notice belongs to the memory, so the muted mode of the tab does not hide it.
  await runCLI(cli, ['tab', 'set-attention', agentId, 'muted'])
  await run('save_everybody', 'leapmux memory create "Rotate the token each month." --title "Token rotation" --level user')
  const notice = page.getByTestId('needs-attention-row')
  await expect(notice).toContainText('New Entry: Token rotation')
  await expect(notice).toContainText('Rotate the token each month.')
  await expect(notice.getByTestId('needs-attention-dismiss')).not.toHaveAttribute('aria-disabled', 'true')
  await notice.getByTestId('needs-attention-dismiss').click()
  await expect(notice).toHaveCount(0)

  const dialog = await openMemory(page, 'You')
  await expect(entry(dialog, 'Token rotation')).toBeVisible()
  await showLevel(dialog, 'payments-api')
  const docker = entry(dialog, 'Docker')
  await expect(docker.getByText('New', { exact: true })).toBeVisible()
  await expect(docker).toContainText('Claude Code')
  await tabById(page, agentId).click()
  await openMemory(page)
  await expect(page.getByRole('tab', { name: 'Memory', exact: true })).toHaveCount(1)
  await expect(entry(dialog, 'Docker').getByText('New', { exact: true }), 'the user saw it').toHaveCount(0)
  await tabById(page, agentId).click()
  await expect(dialog).toBeHidden()

  // The card of the agent, and the palette.
  const card = await openAgentInfoCard(page)
  const row = card.getByTestId('info-row-memory')
  await expect(row).toContainText(/^Memory(?!Loading)/)
  await row.getByRole('button').click()
  await expect(dialog.getByText('What this agent gets from the shared memory')).toBeVisible()
  await expect(entry(dialog, 'Docker')).toBeVisible()
  await tabById(page, agentId).click()
  await expect(dialog).toBeHidden()
  await openPaletteWithKeys(page)
  await page.keyboard.type('docker')
  await page.getByRole('menuitemradio', { name: /Docker/ }).first().click()
  await expect(entry(dialog, 'Docker')).toBeVisible()
})

/**
 * The name, the age, and **Restore** of a version stand on its first line. So does the source beside them, and on a
 * phone the source has the line below them.
 */
async function expectFirstLines(page: Page): Promise<void> {
  const version = page.getByTestId('memory-history').getByRole('listitem').filter({ has: page.getByRole('button', { name: 'Restore' }) })
  await expect(version).toBeVisible()
  const lines = await version.evaluate((item) => {
    /** The middle of the first line of a text. */
    const middle = (part: Element) => {
      const range = document.createRange()
      range.selectNodeContents(part)
      const line = [...range.getClientRects()].find(({ width }) => width > 0)!
      return line.top + line.height / 2
    }
    const [name, source] = [...item.querySelectorAll(':scope > div:first-child > span')]
    const actions = item.querySelector(':scope > div:first-child > div')!
    return { name: middle(name!), source: middle(source!), age: middle(actions.querySelector('time') ?? actions.firstElementChild!), restore: middle(actions.querySelector('button')!) }
  })
  for (const part of ['age', 'restore'] as const)
    expect(Math.abs(lines[part] - lines.name), `${part} beside the name of the version`).toBeLessThanOrEqual(2)
  if (page.viewportSize()!.width > 640)
    expect(Math.abs(lines.source - lines.name), 'the source beside the name of the version').toBeLessThanOrEqual(2)
  else
    expect(lines.source - lines.name, 'the source below the name of the version').toBeGreaterThan(10)
}

test('shows the branch of an entry until an agent merges it', async ({ page, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Token store')
  const repo = repoWithRemote('payments-api')
  const worktree = `${repo}-token-store`
  git(repo, ['worktree', 'add', '-b', 'feat/token-store', worktree])
  const open = async (folder: string) => {
    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, folder)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    return agentId
  }
  const send = async (agentId: string, text: string) => {
    const step = await modelScript.queue({ text: 'Done.' })
    await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt(text)])
    await modelScript.waitForSteps()
    return JSON.stringify(await modelScript.requestAt(step))
  }

  const writer = await open(worktree)
  await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'commit', 'echo tokens.db > store.conf && git add store.conf && git commit -m "Store the tokens"')] })
  await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'save', 'leapmux memory create "store.conf has the name of the file." --title "The tokens stand in tokens.db" --level repository')] })
  await send(writer, 'Store the tokens.')

  await openAppAs(page, adminToken)
  await openWorkspace(page, workspaceId)
  const dialog = await openMemory(page, 'payments-api')
  const tokens = entry(dialog, 'The tokens stand in tokens.db')
  await expect(tokens).toContainText('from feat/token-store')
  const reader = await open(repo)
  expect(await send(reader, 'Where do the tokens stand?')).toMatch(/repository, \d{4}-\d\d-\d\d, from feat\/token-store: The tokens stand in tokens\.db/)

  // LeapMux looks at once after an agent merged. After a merge in another terminal, it looks once an hour.
  await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'merge', 'git merge --no-edit feat/token-store')] })
  await send(reader, 'Merge the branch.')
  await expect(tokens).not.toContainText('feat/token-store')
  await expect(tokens).toBeVisible()
  const saved = (await runCLI(cli, ['memory', 'list']) as { entries: { id: string }[] }).entries[0]!.id
  await runCLI(cli, ['memory', 'edit', saved, '--append', 'Close the store before you copy it.'])
  await clickRowMenuItem(null, tokens.getByTestId('memory-entry-more'), page.getByRole('menuitem', { name: 'History…' }).filter({ visible: true }))
  await expect(tokens.getByTestId('memory-history')).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expectFirstLines(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await expectFirstLines(page)
  expect(await send(await open(repo), 'Where do the tokens stand?')).toMatch(/repository, confirmed, \d{4}-\d\d-\d\d: The tokens stand in tokens\.db/)
})

test('asks where the entries of a deleted workspace go', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  const remaining = await createWorkspaceViaAPI(hubUrl, adminToken, 'Remaining')
  const kept = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout')
  const lost = await createWorkspaceViaAPI(hubUrl, adminToken, 'Experiment')
  await runCLI(cli, ['terminal', 'open', '--workspace', kept, '--worker', workerId, '--dir', repoWithRemote('payments-api'), '--no-focus'])
  await addMemoryEntryViaAPI(leapmuxServer, 'The port of the mobile tests', 'It is 4327.', workspaceLevel(kept))
  await addMemoryEntryViaAPI(leapmuxServer, 'The cause', 'It was the cache.', workspaceLevel(lost))
  await openAppAs(page, adminToken)
  await openWorkspace(page, remaining)
  const remove = async (workspaceId: string) => {
    await clickWorkspaceMenuItem(page, workspaceId, 'Delete')
    return page.getByRole('dialog', { name: 'Delete Workspace' })
  }
  // The first click arms the button.
  const confirm = async (dialog: Locator) => {
    await dialog.getByRole('button', { name: 'Delete', exact: true }).click()
    await dialog.getByRole('button', { name: 'Confirm?' }).click()
  }
  const first = await remove(kept)
  await expect(first.getByTestId('delete-workspace-memory')).toContainText('The memory of this workspace has 1 entry.')
  await expect(first.getByRole('radio', { name: /^Move it to/ })).toBeChecked()
  await confirm(first)
  await expect(workspaceRow(page, kept)).toHaveCount(0)

  const second = await remove(lost)
  await expect(second.getByTestId('delete-workspace-memory')).toContainText('Its 1 entry goes to Memory → Deleted for 30 days.')
  await confirm(second)
  await expect(workspaceRow(page, lost)).toHaveCount(0)

  const dialog = await openMemory(page, 'payments-api')
  await expect(entry(dialog, 'The port of the mobile tests')).toBeVisible()
  await showLevel(dialog, 'Deleted')
  await expect(entry(dialog, 'The cause')).toBeVisible()
  await expect(entry(dialog, 'The port of the mobile tests')).toHaveCount(0)
})

test('imports the notes of the programs from a home folder', async ({ page, leapmuxServer }) => {
  const home = realpathSync(createTestDirectory('memory-home-'))
  await setMemoryViaAPI(leapmuxServer, true)
  const env = {
    HOME: home,
    XDG_DATA_HOME: join(home, '.local/share'),
    XDG_STATE_HOME: join(home, '.local/state'),
    CODEX_HOME: join(home, '.codex'),
    HERMES_HOME: join(home, '.hermes'),
    GROK_HOME: join(home, '.grok'),
  }
  await withNativeWorker(leapmuxServer, { workerName: 'notes-box', dataDirPrefix: 'memory-notes-', env }, async ({ server: { agentEnv } }) => {
    const write = (folder: string | undefined, path: string, text: string) => {
      const file = join(folder!, path)
      mkdirSync(dirname(file), { recursive: true })
      writeFileSync(file, text)
    }
    // A run with a setup spec gives each Worker another home than `env` does, so only the environment of the Worker
    // says where the programs keep their notes.
    write(agentEnv.XDG_DATA_HOME, 'muse/memory/personal/dates.md', '---\ndescription: Dates\n---\n\nWrite a date as 2026-12-26.\n')
    write(agentEnv.CODEX_HOME, 'memories/MEMORY.md', '# Task Group: Retry tests\n\napplies_to: cwd=/nowhere\n\nThe retry tests use a fake clock.\n')
    const wrapped = 'Run the integration tests for the database before every change to the payment service.'
    const notes = ['The user prefers small commits.', wrapped, ...Array.from({ length: 36 }, (_, i) => `Run test number ${i + 1} before each push.`)]
    write(agentEnv.HERMES_HOME, 'memories/USER.md', notes.join('\n§\n'))
    write(agentEnv.HOME, join('.omp/profiles', OH_MY_PI_PROFILE, 'agent/memories/--nowhere--/learned.md'), '- Generate the mocks again after a change of an interface. _(context: a test failed)_\n')
    write(agentEnv.GROK_HOME, 'memory-v2/global/observations/_inbox/one.md', '---\nschema_version: 7\n---\n\n# Unknown\n\nText.\n')
    await openAppAs(page, leapmuxServer.adminToken)
    await openPreferencesDialog(page, 'memory')
    const dialog = page.getByTestId('memory-import')
    const openImport = async () => {
      await page.getByRole('button', { name: 'Import Memories…' }).click()
      await clickRowMenuItem(null, dialog.getByTestId('memory-import-machine-trigger'), page.getByRole('menuitemradio', { name: /notes-box/ }))
    }
    await openImport()
    const choose = async (program: string) => {
      // The menu of the last choice can still close.
      await clickRowMenuItem(null, dialog.getByTestId('memory-import-program-trigger'), page.getByRole('menuitemradio', { name: new RegExp(`^${program}`) }))
    }
    const note = (title: string) => dialog.locator('[data-memory-import]').filter({ hasText: title })
    await choose('Hermes')
    await expect(note('The user prefers small commits.')).toBeVisible()
    await note('The user prefers small commits.').getByRole('checkbox').check()
    const submit = dialog.getByRole('button', { name: 'Import 1 Entry' })
    const cancel = dialog.getByRole('button', { name: 'Cancel', exact: true })
    for (const width of [1024, 390]) {
      await page.setViewportSize({ width, height: 460 })
      await expect(submit).toBeInViewport({ ratio: 1 })
      await expect(cancel).toBeInViewport({ ratio: 1 })
      const top = await submit.evaluate(button => button.getBoundingClientRect().top)
      const list = dialog.locator(':scope > div > section')
      await expect(list).toHaveCSS('overflow-y', 'auto')
      const offsets = await dialog.getByRole('checkbox').evaluateAll(boxes => boxes.map((box) => {
        const item = box.closest('[data-memory-import]')
        const title = item
          ? item.querySelector('button[aria-expanded]')!
          : box.closest('section[aria-label]')!.querySelector('span:not(:empty):not(:has(input))')!
        const range = document.createRange()
        range.selectNodeContents(title)
        const line = range.getClientRects()[0]!
        const rect = box.getBoundingClientRect()
        return Math.abs(rect.top + rect.height / 2 - line.top - line.height / 2)
      }))
      expect(Math.max(...offsets), `checkbox offset at ${width}px`).toBeLessThanOrEqual(2)
      await test.info().attach(`memory-first-line-${width}`, { body: await dialog.screenshot(), contentType: 'image/png' })
      const last = note('Run test number 36 before each push.')
      await last.scrollIntoViewIfNeeded()
      await expect(last).toBeInViewport({ ratio: 1 })
      expect(await list.evaluate(el => el.scrollTop)).toBeGreaterThan(0)
      await test.info().attach(`memory-import-${width}`, { body: await dialog.screenshot(), contentType: 'image/png' })
      expect(await submit.evaluate(button => button.getBoundingClientRect().top)).toBeCloseTo(top, 0)
      await cancel.click({ trial: true })
      await submit.click({ trial: true })
      await note('The user prefers small commits.').scrollIntoViewIfNeeded()
    }
    await submit.click()
    await page.setViewportSize({ width: 1280, height: 800 })
    await expect(dialog).toBeHidden()
    await openImport()
    await choose('Hermes')
    await expect(note('The user prefers small commits.')).toContainText('Saved already')
    await choose('Codex')
    await expect(note('Retry tests')).toBeVisible()
    await choose('Muse Code')
    await expect(note('Dates')).toBeVisible()
    await choose('Oh My Pi')
    await expect(note('Generate the mocks again after a change of an interface.')).toBeVisible()
    await choose('Grok Build')
    await expect(dialog).toContainText(/does not know|cannot read/)
  })
})

test('takes the whole memory to another account in one file', async ({ page, leapmuxServer }) => {
  const { hubUrl } = leapmuxServer
  await setMemoryViaAPI(leapmuxServer, true)
  await setMemoryInstructionsViaAPI(leapmuxServer, USER_LEVEL, 'Answer in English.')
  await setMemoryInstructionsViaAPI(leapmuxServer, repositoryLevel(PAYMENTS), 'Never push to main.')
  const roleId = await addMemoryRoleViaAPI(leapmuxServer, {
    name: 'Reviewer',
    instructions: 'Report only a defect that you can prove.',
    agents: [{
      provider: AgentProvider.CLAUDE_CODE,
      permissions: { case: 'permissionPreset', value: PermissionPresetKind.SMART },
    }],
  })
  await addMemoryEntryViaAPI(leapmuxServer, 'Dates', 'Write a date as 2026-12-26.')
  await addMemoryEntryViaAPI(leapmuxServer, 'Port of the test database', 'It needs port 5433.', repositoryLevel(PAYMENTS))
  await addMemoryEntryViaAPI(leapmuxServer, 'The pager', 'The pager uses UTC.', roleLevel(roleId))
  const memory = await readMemoryViaAPI(leapmuxServer)
  expect([memory.entries, memory.instructions, memory.roles].map(({ length }) => length)).toEqual([3, 2, 1])
  const file = join(createTestDirectory('memory-file-'), 'memory.md')
  await runCLI(await mintCLITokenForAdmin(leapmuxServer), ['memory', 'export', '--output', file])

  const username = `memory-${Date.now()}`
  const cookie = await signUpViaAPI(hubUrl, username, 'Second-Account-E2E-Pass-2026!', '', `${username}@test.local`)
  await withNativeWorker({ ...leapmuxServer, adminToken: cookie }, { workerName: 'second-account', dataDirPrefix: 'memory-second-' }, async ({ server }) => {
    expect(await readMemoryViaAPI(server)).toEqual({ entries: [], instructions: [], roles: [] })
    await openAppAs(page, cookie)
    await openPreferencesDialog(page, 'memory')
    await page.getByRole('button', { name: 'Import Memories…' }).click()
    const dialog = page.getByTestId('memory-import')
    const chooser = page.waitForEvent('filechooser')
    await clickRowMenuItem(null, dialog.getByTestId('memory-import-program-trigger'), page.getByRole('menuitemradio', { name: 'Exported File…' }))
    await (await chooser).setFiles(file)
    await expect(dialog.locator('[data-memory-import]')).toHaveCount(6)
    await expect(dialog.locator('[data-memory-import]').getByRole('checkbox', { checked: true })).toHaveCount(6)
    await dialog.getByRole('button', { name: 'Import 6 Items' }).click()
    await expect(dialog).toBeHidden()
    expect(await readMemoryViaAPI(server)).toEqual(memory)
  })
})

test('brings a deleted entry back from an exported file', async ({ page, leapmuxServer }) => {
  await setMemoryViaAPI(leapmuxServer, true)
  const id = await addMemoryEntryViaAPI(leapmuxServer, 'Port of the test database', 'It needs port 5433.', repositoryLevel(PAYMENTS))
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const file = join(createTestDirectory('memory-file-'), 'memory.md')
  await runCLI(cli, ['memory', 'export', '--output', file])
  await runCLI(cli, ['memory', 'delete', id])
  await openAppAs(page, leapmuxServer.adminToken)
  await openPreferencesDialog(page, 'memory')
  await page.getByRole('button', { name: 'Import Memories…' }).click()
  const dialog = page.getByTestId('memory-import')
  await dialog.getByTestId('memory-import-file').setInputFiles(file)
  const item = dialog.locator('[data-memory-import]').filter({ hasText: 'Port of the test database' })
  await expect(item).toContainText('Deleted before')
  await item.getByRole('checkbox').check()
  await dialog.getByRole('button', { name: 'Import 1 Item' }).click()
  await expect(dialog).toBeHidden()
  expect(await runCLI(cli, ['memory', 'get', id])).toMatchObject({ title: 'Port of the test database', state: 'saved' })
})

test('keeps the repository name readable when the Memory actions need another row', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  await setMemoryViaAPI(leapmuxServer, true)
  await addMemoryEntryViaAPI(leapmuxServer, 'Test database', 'Use port 5433.', repositoryLevel(PAYMENTS))
  await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
  await page.setViewportSize({ width: 1280, height: 940 })
  const tab = await openMemory(page, 'acme/payments-api')
  const contentTop = await tab.evaluate(el => el.getBoundingClientRect().top + Number.parseFloat(getComputedStyle(el).paddingTop))
  expect(await tab.getByTestId('memory-levels').evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(contentTop, 0)
  const title = tab.getByRole('heading', { name: 'acme/payments-api', exact: true })
  const description = tab.getByText(PAYMENTS)
  const incorporate = tab.getByRole('button', { name: 'Incorporate into AGENTS.md…' })
  const add = tab.getByRole('button', { name: 'Add Entry' })
  const more = tab.getByTestId('memory-level-more')
  await expect(title).toBeVisible()
  await expect(description).toBeVisible()
  await page.evaluate(() => document.fonts.ready)
  for (const line of [title, description]) {
    const lines = await line.evaluate((el) => {
      const range = document.createRange()
      range.selectNodeContents(el)
      return range.getClientRects().length
    })
    expect(lines, line.toString()).toBe(1)
  }
  const belowDescription = async () => {
    const top = await incorporate.evaluate(el => el.getBoundingClientRect().top)
    return top >= await description.evaluate(el => el.getBoundingClientRect().bottom)
  }
  expect(await belowDescription()).toBe(true)
  await incorporate.press('Tab')
  await expect(add).toBeFocused()
  await add.press('Tab')
  await expect(more).toBeFocused()

  // Just above the compact layout, the actions can be wider than the details column.
  await page.setViewportSize({ width: 1160, height: 940 })
  await expect(title).toBeVisible()
  await expect(incorporate).toBeInViewport({ ratio: 1 })
  await expect(add).toBeInViewport({ ratio: 1 })
  await expect(more).toBeInViewport({ ratio: 1 })
  const [addBox, moreBox] = await Promise.all([stableBox(add), stableBox(more)])
  expect(moreBox.x).toBeGreaterThanOrEqual(addBox.x + addBox.width)
  expect(moreBox.y + moreBox.height / 2).toBeCloseTo(addBox.y + addBox.height / 2, 0)

  // Resizing the same tab must keep its repository when the list becomes a menu and back.
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(tab.getByTestId('memory-level-trigger')).toContainText('acme/payments-api')
  await expect(incorporate).toBeHidden()
  await expect(entry(tab, 'Test database')).toBeVisible()

  await page.setViewportSize({ width: 1720, height: 940 })
  await expect(title).toBeVisible()
  await expect(incorporate).toBeVisible()
  await expect.poll(belowDescription).toBe(false)
})

test('shows the levels in a menu on a phone', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  await setMemoryViaAPI(leapmuxServer, true)
  await addMemoryEntryViaAPI(leapmuxServer, 'Port of the test database', 'It needs port 5433.', repositoryLevel(PAYMENTS))
  await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
  await page.setViewportSize({ width: 390, height: 844 })
  await openPreferencesDialog(page, 'memory')
  await page.getByRole('button', { name: 'Open Memory…' }).click()
  const dialog = page.getByTestId('memory-tab')
  await dialog.getByTestId('memory-level-trigger').click()
  await page.getByRole('menuitemradio', { name: /payments-api/ }).click()
  await expect(entry(dialog, 'Port of the test database')).toBeVisible()
  expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth), 'nothing stands outside of the screen').toBe(true)
  await dialog.getByRole('button', { name: 'Add Entry' }).press('Tab')
  await expect(dialog.getByTestId('memory-level-more')).toBeFocused()
  await dialog.getByTestId('memory-level-trigger').click()
  await page.getByRole('menuitemradio', { name: 'Import Memories…' }).click()
  const importer = dialog.getByRole('region', { name: 'Import Memories' })
  await importer.getByRole('button', { name: 'Cancel' }).click()
  await expect(entry(dialog, 'Port of the test database')).toBeVisible()
})
