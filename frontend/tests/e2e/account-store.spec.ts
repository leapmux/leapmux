/**
 * The titles of the workspaces live on every machine of the user, and never at the Hub. This spec drives machines that
 * start, stop, and leave, and it checks what each browser shows then.
 *
 * It uses a Hub with separate Worker processes, because the Worker of the normal suite lives in the process of its Hub.
 */

import type { Page } from '@playwright/test'
import type { HarnessWorker, MultiWorkerHarness } from './helpers/multiWorker'
import { expect } from '@playwright/test'
import { WorkerMemoryService } from '../../src/generated/proto/leapmux/v1/memory_pb'
import { WorkerPrivateService } from '../../src/generated/proto/leapmux/v1/worker_private_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, getTestChannel, listOnlineWorkerIDsViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { addMemoryEntryViaAPI, setMemoryViaAPI } from './helpers/memory'
import { withExtraClients } from './helpers/multiClient'
import { startMultiWorkerHarness } from './helpers/multiWorker'
import { spawnRegisteredWorker, spawnWorkerProcess } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { expectToastRecorded } from './helpers/toast'
import { clickWorkspaceMenuItem, expandSidebarSection, openAppAs, openWorkspaceRowMenu, sidebarSectionHeader, workspaceMenuItem, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createGitRepo } from './helpers/worktree'

const POST_QUANTUM = ['--encryption-mode', 'post-quantum']

async function waitForOnline(harness: MultiWorkerHarness, workerId: string, online: boolean): Promise<void> {
  await retryUntilPass(async () => {
    expect((await listOnlineWorkerIDsViaAPI(harness.hubUrl, harness.adminToken)).includes(workerId)).toBe(online)
  })
}

async function stopMachine(harness: MultiWorkerHarness, machine: HarnessWorker): Promise<void> {
  await stopProcess(machine.proc)
  await waitForOnline(harness, machine.id, false)
}

/** Start a stopped machine again, with the same database. */
async function startMachine(harness: MultiWorkerHarness, machine: HarnessWorker): Promise<void> {
  machine.proc = await spawnWorkerProcess({
    hubUrl: harness.hubUrl,
    name: machine.name,
    dataDir: machine.dataDir,
    extraArgs: POST_QUANTUM,
    output: harness.output,
  })
  await waitForOnline(harness, machine.id, true)
}

/** Wait until one machine has these titles, by the workspace. */
async function waitForTitles(harness: MultiWorkerHarness, workerId: string, titles: Record<string, string>): Promise<void> {
  await retryUntilPass(async () => {
    const channel = await getTestChannel(harness.hubUrl, harness.adminToken)
    const { workspaces } = await channel.callWorker(workerId, WorkerPrivateService.method.listWorkspaceInfo, {})
    expect(Object.fromEntries(workspaces.map(({ workspaceId, info }) => [workspaceId, info?.title ?? '']))).toEqual(titles)
  })
}

/** Wait until one machine has exactly these entries of the shared memory, by their title. */
async function waitForMemory(harness: MultiWorkerHarness, workerId: string, titles: string[]): Promise<void> {
  await retryUntilPass(async () => {
    const channel = await getTestChannel(harness.hubUrl, harness.adminToken)
    const { entries } = await channel.callWorker(workerId, WorkerMemoryService.method.listMemory, {})
    expect(entries.map(({ entry }) => entry?.title).toSorted()).toEqual(titles.toSorted())
  })
}

async function renameViaUI(page: Page, workspaceId: string, title: string): Promise<void> {
  await clickWorkspaceMenuItem(page, workspaceId, 'Rename')
  const input = workspaceRow(page, workspaceId).locator('input')
  await input.fill(title)
  await input.press('Enter')
}

async function openDeregisterDialog(page: Page, name: string) {
  const section = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(section)
  const row = section.getByTestId('worker-row').filter({ hasText: name })
  await row.hover()
  await row.locator('button[aria-expanded]').click()
  await page.getByRole('menuitem', { name: 'Deregister…' }).click()
  return page.getByTestId('worker-settings-dialog')
}

test('keeps the titles on every machine, and shows them while no machine is online', async ({ browser }) => {
  const harness = await startMultiWorkerHarness(2)
  const [first, second] = harness.workers as [HarnessWorker, HarnessWorker]
  try {
    const { hubUrl, adminToken } = harness
    const repo = createGitRepo(createTestDirectory('account-store-repo-'), 'secret-repo')
    const work = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout retry')
    const empty = await createWorkspaceViaAPI(hubUrl, adminToken, 'Quarterly plan')
    await openAgentViaAPI({ hubUrl, adminToken, workerId: first.id }, work, repo)
    const cli = await mintCLITokenForAdmin(harness)
    await runCLI(cli, ['terminal', 'open', '--workspace', work, '--worker', first.id, '--dir', repo])
    await waitForTitles(harness, second.id, { [work]: 'Checkout retry', [empty]: 'Quarterly plan' })
    const onFirst = { hubUrl, adminToken, workerId: first.id }
    await setMemoryViaAPI(onFirst, true)
    await addMemoryEntryViaAPI(onFirst, 'Small commits', 'I read each commit alone.')
    await waitForMemory(harness, second.id, ['Small commits'])

    await withExtraClients(browser, harness, 2, async ([phone, laptop]) => {
      await Promise.all([openAppAs(phone, adminToken), openAppAs(laptop, adminToken)])
      await expect(workspaceRowTitle(phone, work)).toHaveText('Checkout retry')
      await expect(workspaceRowTitle(laptop, work)).toHaveText('Checkout retry')

      // The second machine is off during the rename.
      await stopMachine(harness, second)
      await renameViaUI(phone, work, 'Checkout retry, second try')
      await addMemoryEntryViaAPI(onFirst, 'The staging port', 'The staging port is 4327.')
      await expect(workspaceRowTitle(phone, work)).toHaveText('Checkout retry, second try')
      await expect(workspaceRowTitle(laptop, work)).toHaveText('Checkout retry, second try')
      await startMachine(harness, second)
      await waitForTitles(harness, second.id, { [work]: 'Checkout retry, second try', [empty]: 'Quarterly plan' })
      await waitForMemory(harness, second.id, ['Small commits', 'The staging port'])

      // A machine that joins later gets everything also.
      const third = await harness.addWorker('worker-C')
      await waitForTitles(harness, third.id, { [work]: 'Checkout retry, second try', [empty]: 'Quarterly plan' })
      await waitForMemory(harness, third.id, ['Small commits', 'The staging port'])
      await Promise.all([first, second, third].map(machine => stopMachine(harness, machine)))

      // A known browser has its titles without a machine, also after a reload.
      await phone.reload()
      await expect(workspaceRowTitle(phone, work)).toHaveText('Checkout retry, second try')
      await expect(workspaceRowTitle(phone, empty)).toHaveText('Quarterly plan')
      await expect(phone.getByTestId('titles-offline-notice')).toHaveCount(0)
      await openWorkspaceRowMenu(phone, work, 'Rename')
      await expect(workspaceMenuItem(phone, work, 'Rename')).toBeDisabled()
      await phone.keyboard.press('Escape')
    })

    // A new browser never saw the titles, and the Hub cannot give them.
    await withExtraClients(browser, harness, 1, async ([fresh]) => {
      await openAppAs(fresh, adminToken)
      await expect(workspaceRowTitle(fresh, work)).toHaveText('1 agent, 1 terminal')
      await expect(workspaceRowTitle(fresh, empty)).toHaveText('No tabs')
      const row = workspaceRow(fresh, work)
      await expect(row.getByRole('button', { name: /^Title unavailable: 1 agent, 1 terminal/ })).toBeVisible()
      await expect(row).not.toContainText('secret-repo')
      await expect(row).not.toContainText('main')
      const notice = fresh.getByTestId('titles-offline-notice').filter({ visible: true })
      await expect(notice).toHaveText('No machine is online. Your machines keep the titles of your workspaces, so start one of them.')
      await expect(notice.getByRole('button')).toHaveCount(0)

      await startMachine(harness, second)
      await expect(workspaceRowTitle(fresh, work)).toHaveText('Checkout retry, second try')
      await expect(notice).toHaveCount(0)
    })
  }
  finally {
    await stopProcess(second.proc)
    await harness.stop()
  }
})

test('keeps the first one of two renames, and says so', async ({ browser }) => {
  const harness = await startMultiWorkerHarness(1)
  try {
    const { hubUrl, adminToken } = harness
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Release')
    await withExtraClients(browser, harness, 2, async ([one, other]) => {
      await Promise.all([openAppAs(one, adminToken), openAppAs(other, adminToken)])
      await expect(workspaceRowTitle(other, workspaceId)).toHaveText('Release')
      await clickWorkspaceMenuItem(other, workspaceId, 'Rename')
      const input = workspaceRow(other, workspaceId).locator('input')
      await input.fill('My own name')

      await expect(workspaceRowTitle(one, workspaceId)).toHaveText('Release')
      await renameViaUI(one, workspaceId, 'Release 1.5')
      await waitForTitles(harness, harness.workers[0]!.id, { [workspaceId]: 'Release 1.5' })

      await input.press('Enter')
      await expectToastRecorded(other, 'Another device renamed this workspace to "Release 1.5".')
      await expect(workspaceRowTitle(other, workspaceId)).toHaveText('Release 1.5')
      await expect(workspaceRowTitle(one, workspaceId)).toHaveText('Release 1.5')
    })
  }
  finally {
    await harness.stop()
  }
})

test('asks before it removes the only machine with the titles, and gets them back with the machine', async ({ browser }) => {
  const harness = await startMultiWorkerHarness(1)
  const [machine] = harness.workers as [HarnessWorker]
  let again: Awaited<ReturnType<typeof spawnRegisteredWorker>> | undefined
  try {
    const { hubUrl, adminToken } = harness
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Only here')
    const onMachine = { hubUrl, adminToken, workerId: machine.id }
    await setMemoryViaAPI(onMachine, true)
    await addMemoryEntryViaAPI(onMachine, 'Small commits', 'I read each commit alone.')
    await withExtraClients(browser, harness, 1, async ([page]) => {
      await openAppAs(page, adminToken)
      await expect(workspaceRowTitle(page, workspaceId)).toHaveText('Only here')

      const dialog = await openDeregisterDialog(page, machine.name)
      await expect(dialog.getByTestId('removal-only-copy')).toContainText(`Only ${machine.name} keeps the titles of your workspaces and the shared memory.`)
      await expect(dialog.getByTestId('deregister-confirm')).toBeDisabled()
      await dialog.getByTestId('deregister-cancel').click()

      // Nobody can say it while the machine is off, so the Hub refuses the first click.
      await stopMachine(harness, machine)
      await openDeregisterDialog(page, machine.name)
      await expect(dialog).toBeVisible()
      if (await dialog.getByTestId('removal-only-copy').count() === 0)
        await dialog.getByTestId('deregister-confirm').click()
      await expect(dialog.getByTestId('removal-only-copy')).toBeVisible()
      await expect(dialog.getByTestId('deregister-confirm')).toBeDisabled()
      await dialog.getByTestId('removal-accept-only-copy').check()
      await dialog.getByTestId('deregister-confirm').click()
      await expect(dialog).toHaveCount(0)
    })

    // The machine hears of its removal when it connects again. It then deletes its registration and ends, and its
    // database stays.
    const removed = await spawnWorkerProcess({ hubUrl, name: machine.name, dataDir: machine.dataDir, extraArgs: POST_QUANTUM, output: harness.output })
    await expect.poll(() => removed.exitCode, 'the removed machine ends by itself').not.toBeNull()
    again = await spawnRegisteredWorker(harness, {
      name: machine.name,
      dataDir: machine.dataDir,
      extraArgs: POST_QUANTUM,
      output: harness.output,
    })
    await withExtraClients(browser, harness, 1, async ([fresh]) => {
      await openAppAs(fresh, adminToken)
      await expect(workspaceRowTitle(fresh, workspaceId)).toHaveText('Only here')
    })
    await waitForMemory(harness, again.workerId, ['Small commits'])
  }
  finally {
    if (again)
      await stopProcess(again.proc)
    await harness.stop()
  }
})
