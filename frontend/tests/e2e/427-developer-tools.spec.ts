import type { Locator, Page } from '@playwright/test'
import { createHash, randomUUID } from 'node:crypto'
import { createReadStream } from 'node:fs'
import { appendFile, copyFile, lstat, mkdir, readFile, realpath, writeFile } from 'node:fs/promises'
import { delimiter, dirname, join } from 'node:path'
import process from 'node:process'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { TAURI_IPC_HEADER_SESSION_BINDING } from '../../src/generated/contracts/desktop'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { ApplySetupRequestSchema, ApplySetupResponseSchema, GetSetupResultRequestSchema, GetSetupResultResponseSchema, InspectSetupResponseSchema, ListSetupResultsResponseSchema, PreviewSetupRequestSchema, PreviewSetupResponseSchema, SetupAction, SetupDirectory, SetupMode, SetupOutcome, SetupReceiptSchema, SetupRecovery, SetupRunState, SetupShell, SetupSuggestion } from '../../src/generated/proto/leapmux/v1/setup_pb'
import { WorkerSystemService } from '../../src/generated/proto/leapmux/v1/worker_system_pb'
import { deferred } from '../../src/test-support/async'
import { test } from './fixtures'
import { createWorkspaceViaAPI, getTestChannel } from './helpers/api'
import { cleanupOnFailure, finishCleanup } from './helpers/cleanup'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { runDeveloperToolsCLI, startDeveloperToolsWorker, suiteDeveloperToolsHome } from './helpers/developerTools'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { isInsideDirectory } from './helpers/runRoot'
import { getGlobalState } from './helpers/server'
import { appMenuTrigger, loginViaToken, openWorkspace, waitForWorkspaceReady, workspaceRow, workspaceRowTitle } from './helpers/ui'

async function fileDigest(path: string) {
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(path))
    hash.update(chunk)
  return hash.digest('hex')
}

async function expectSetupFooter(primary: Locator) {
  await expect(primary).toBeVisible()
  const layout = await primary.evaluate((button) => {
    const footer = button.parentElement!
    const group = footer.getBoundingClientRect()
    const action = button.getBoundingClientRect()
    const css = getComputedStyle(footer)
    return {
      rightAligned: Math.abs(group.right - Number.parseFloat(css.paddingRight) - action.right) <= 1,
      wraps: css.display === 'flex' && css.flexWrap === 'wrap',
    }
  })
  expect(layout).toEqual({ rightAligned: true, wraps: true })
}

async function openDeveloperTools(page: Page) {
  await appMenuTrigger(page).click()
  await page.getByRole('menuitem', { name: 'Developer tools...' }).click()
  return page.getByTestId('developer-tools')
}

test('shows the saved Worker result when the Apply reply is lost', setupFixtureRequired, async ({ browser, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const worker = await startDeveloperToolsWorker(leapmuxServer, 'Lost reply')
  const context = await cleanupOnFailure(() => browser.newContext({ baseURL: hubUrl }), worker.dispose)
  try {
    const page = await context.newPage()
    let holdReplies = false
    const interruptedRelay = deferred<() => void>()
    await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (client) => {
      const server = client.connectToServer()
      server.onMessage((message) => {
        if (holdReplies) {
          interruptedRelay.resolve(() => {
            client.close({ code: 1001 })
            server.close({ code: 1001 })
          })
        }
        else {
          client.send(message)
        }
      })
    })
    const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Apply reply')
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace)
    const panel = await openDeveloperTools(page)
    await panel.getByTestId(`setup-destination-${worker.workerId}`).check()
    await panel.getByRole('checkbox', { name: /^User/ }).check()
    await panel.getByRole('button', { name: 'Review & Apply…' }).click()
    const reviewDialog = page.getByRole('dialog', { name: 'Review changes' })
    await expect(reviewDialog).toBeVisible()

    const channel = await getTestChannel(hubUrl, adminToken)
    const { destinationId, recoveryScopeId } = await channel.callWorker(worker.workerId, WorkerSystemService.method.inspectSetup, {})
    const history = () => channel.callWorker(worker.workerId, WorkerSystemService.method.listSetupResults, { destinationId, recoveryScopeId })
    expect((await history()).results).toHaveLength(0)
    holdReplies = true
    await reviewDialog.getByRole('button', { name: 'Apply changes' }).click()
    const operationId = await retryUntilPass(async () => {
      const { results } = await history()
      expect(results.map(result => result.state)).toEqual([SetupRunState.COMPLETE])
      return results[0]!.operationId
    })
    const close = await interruptedRelay.promise
    holdReplies = false
    close()
    const resultsDialog = page.getByRole('dialog', { name: 'Setup results' })
    await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeVisible()
    await resultsDialog.getByText('Technical details').click()
    await expect(resultsDialog.getByText(operationId, { exact: true })).toBeVisible()
    const { receipt } = await channel.callWorker(worker.workerId, WorkerSystemService.method.getSetupResult, { destinationId, operationId, recoveryScopeId })
    const applied = receipt?.items.find(item => item.outcome === SetupOutcome.APPLIED && item.detail)
    expect(applied).toBeDefined()
    await expect(resultsDialog.getByText(applied!.detail, { exact: true }).first()).toBeVisible()
    await expect(resultsDialog.getByRole('button', { name: /retire an unstarted operation/ })).toHaveCount(0)
  }
  finally {
    await finishCleanup([
      context.close(),
      worker.dispose(),
    ])
  }
})

test('reviews two real Workers, preserves a changed file and recovers the original batch after a later installation', setupFixtureRequired, async ({ page, leapmuxServer }, testInfo) => {
  // The Worker discovers an executable called Nu, but there is no runtime
  // profile to read. Preview and Apply still use the production planner.
  const probeDir = createTestDirectory('unresolved-shell-')
  const { binaryPath, runRoot } = getGlobalState()
  const unresolved = join(probeDir, process.platform === 'win32'
    ? 'nu.exe'
    : 'nu')
  await copyFile(binaryPath, unresolved)
  const first = await startDeveloperToolsWorker(leapmuxServer, 'Studio', {
    ...leapmuxServer.agentEnv,
    PATH: [probeDir, leapmuxServer.agentEnv.PATH].filter(Boolean).join(delimiter),
  })
  try {
    const second = await startDeveloperToolsWorker(leapmuxServer, 'Build')
    try {
      const { hubUrl, adminToken } = leapmuxServer
      const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Developer tools')
      const channel = await getTestChannel(hubUrl, adminToken)
      const inspect = (id: string) => channel.callWorker(id, WorkerSystemService.method.inspectSetup, {})
      const third = await inspect(leapmuxServer.workerId)
      expect(third.home).toBe(suiteDeveloperToolsHome())
      expect(isInsideDirectory(third.home, runRoot)).toBe(true)
      const family = process.platform === 'win32'
        ? SetupShell.POWERSHELL
        : SetupShell.ZSH
      const familyName = process.platform === 'win32'
        ? 'powershell'
        : 'zsh'
      if (process.platform === 'win32') {
        for (const w of [first, second]) {
          const host = await inspect(w.workerId)
          const pwsh = host.installedShells.find(s => s.shell === family && s.isDefault)
          expect(pwsh).toBeDefined()
          const profile = join(w.home, 'Documents', 'SetupFixtureProfile.ps1')
          const confirmed = await runDeveloperToolsCLI(w, [
            'setup',
            'resolve-profile',
            '--shell',
            familyName,
            '--profile-id',
            pwsh!.profileId,
            '--profile-path',
            profile,
            '--yes',
          ])
          expect(confirmed.exitCode, confirmed.stderr).toBe(0)
        }
      }
      const a = await inspect(first.workerId)
      const b = await inspect(second.workerId)
      expect(isInsideDirectory(a.home, runRoot)).toBe(true)
      expect(isInsideDirectory(b.home, runRoot)).toBe(true)
      expect(new Set([a.destinationId, b.destinationId, third.destinationId]).size).toBe(3)
      const unresolvedProfile = a.installedShells.find(s => s.executable === unresolved)
      expect(unresolvedProfile?.shell).toBe(SetupShell.NUSHELL)
      expect(unresolvedProfile?.profileResolved).toBe(false)
      const shell = a.installedShells.find(s => s.shell === family && s.profileResolved)
      const secondShell = b.installedShells.find(s => s.shell === family && s.profileResolved)
      expect(shell).toBeDefined()
      expect(secondShell).toBeDefined()
      const link = b.resources.find(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === SetupDirectory.USER && r.name === 'lmx')!
      // Start with the reviewed parent in place so only the alias changes after review.
      expect(isInsideDirectory(dirname(link.path), second.home)).toBe(true)
      await mkdir(dirname(link.path), { recursive: true })
      const firstProfile = shell!.interactiveProfile
      expect(isInsideDirectory(firstProfile, first.home)).toBe(true)
      await mkdir(dirname(firstProfile), { recursive: true })
      const originalProfile = process.platform === 'win32'
        ? '# Studio profile\n'
        : '# Studio profile\ncompinit\n'
      await writeFile(firstProfile, originalProfile, { flag: 'wx' })
      const optOut = await runDeveloperToolsCLI(second.home, [
        'setup',
        '--this-computer',
        '--completion',
        '--shell',
        familyName,
        '--no-startup-file',
        familyName,
        '--yes',
      ])
      expect(optOut.exitCode, optOut.stderr).toBe(0)
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspace)
      const panel = await openDeveloperTools(page)
      const local = panel.getByTestId(`setup-destination-${leapmuxServer.workerId}`)
      await local.check()
      const machinesRegion = panel.getByRole('region', { name: 'Machines', exact: true })
      await expect(machinesRegion.getByRole('checkbox', { name: 'Select all available' })).toBeVisible()
      const startupSwitch = panel.getByRole('switch', { name: /Keep skills updated when Worker starts/ })
      await startupSwitch.click()
      const stickyReview = panel.getByRole('button', { name: 'Review & Apply…' })
      await stickyReview.press('Enter')
      const reviewDialog = page.getByRole('dialog', { name: 'Review changes' })
      await expect(reviewDialog.getByRole('heading', { name: 'Review changes' })).toBeVisible()
      await reviewDialog.getByRole('button', { name: 'Edit selection' }).press('Enter')
      await expect(stickyReview).toBeFocused()
      await panel.getByRole('button', { name: 'Discard' }).click()
      await local.uncheck()

      const studio = panel.getByRole('checkbox', { name: /^Studio ·/ })
      const build = panel.getByRole('checkbox', { name: /^Build ·/ })
      await expect(studio).toHaveAttribute('data-testid', `setup-destination-${first.workerId}`)
      await expect(build).toHaveAttribute('data-testid', `setup-destination-${second.workerId}`)
      await studio.check()
      await expect(panel.getByRole('checkbox', { name: 'Select all available' })).toBeChecked({ indeterminate: true })
      const shellChoice = panel.getByRole('checkbox', {
        name: new RegExp(`^${familyName}`, 'i'),
      })
      const profile = panel.getByRole('checkbox', {
        name: new RegExp(`^Update ${familyName} startup file`, 'i'),
      }).filter({ visible: true })
      const undo = panel.getByRole('button', {
        name: new RegExp(`^Undo Update ${familyName}`, 'i'),
      })
      // On Studio alone (where completion is not yet installed), turning the
      // shell off disables the child startup-file checkbox and Undo restores
      // focus to the parent shell checkbox.
      await shellChoice.check()
      await profile.press('Space')
      await shellChoice.press('Space')
      await expect(profile).toBeDisabled()
      await undo.press('Enter')
      await expect(shellChoice).toBeFocused()
      await expect(shellChoice).toBeInViewport()

      await build.check()
      await panel.getByRole('checkbox', { name: /^User/ }).check()
      await shellChoice.check()
      await panel.getByRole('checkbox', { name: /^Nushell/ }).check()
      await expect(profile).toBeChecked({ indeterminate: true })
      await page.screenshot({
        path: testInfo.outputPath('tool-choices-desktop.png'),
      })
      await page.setViewportSize({ width: 320, height: 640 })
      const completionSection = panel.getByRole('region', { name: 'Shell completion', exact: true })
      await expect(completionSection.getByRole('heading', { name: 'Shell completion', exact: true })).toHaveCount(1)
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme })
        await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
        await expect(profile).toBeChecked({ indeterminate: true })
        expect(await profile.evaluate(el => getComputedStyle(el, '::after').content)).toBe('""')
        await expect.poll(() => panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
        const frames = [
          {
            name: 'shell-control-order',
            anchor: panel.getByRole('heading', { name: 'Shell completion' }),
          },
          { name: 'startup-choices', anchor: profile },
        ]
        for (const { name, anchor } of frames) {
          await anchor.scrollIntoViewIfNeeded()
          const label = `${name}-${colorScheme}-320px`
          const path = testInfo.outputPath(`${label}.png`)
          await page.screenshot({ path })
          await testInfo.attach(label, { path, contentType: 'image/png' })
        }
      }
      await profile.focus()
      await page.keyboard.press('Space')
      await expect(profile).toBeChecked()
      await page.keyboard.press('Space')
      await expect(profile).not.toBeChecked()
      await undo.focus()
      await page.keyboard.press('Enter')
      await expect(profile).toBeChecked({ indeterminate: true })
      await expect(profile).toBeFocused()

      await panel.getByRole('button', { name: 'Review & Apply…' }).focus()
      await page.keyboard.press('Enter')
      const reviewHeading = reviewDialog.getByRole('heading', { name: 'Review changes' })
      await expect(reviewHeading).toBeFocused()
      await expect(reviewHeading).toHaveCSS('outline-style', 'solid')
      await reviewDialog.getByRole('button', { name: 'Edit selection' }).click()
      await panel.getByRole('button', { name: 'Review & Apply…' }).click()
      await expect(reviewHeading).toBeFocused()
      await expect(reviewHeading).toHaveCSS('outline-style', 'none')
      await expectSetupFooter(reviewDialog.getByRole('button', { name: 'Apply changes' }))
      const primary = a.resources.find(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === SetupDirectory.USER && r.name === 'leapmux')!
      expect(isInsideDirectory(primary.path, first.home)).toBe(true)
      await expect(reviewDialog.getByText(link.path, { exact: true })).toBeVisible()
      const reviewedProfile = reviewDialog.locator('article').filter({
        has: page.getByText(firstProfile, { exact: true }),
      })
      await expect(reviewedProfile.getByText('Apply will save a backup of the original file.')).toBeVisible()
      expect(isInsideDirectory(link.path, second.home)).toBe(true)
      expect(isInsideDirectory(shell!.interactiveProfile, first.home)).toBe(true)
      expect(isInsideDirectory(secondShell!.interactiveProfile, second.home)).toBe(true)
      const staleContents = 'a local file that appeared after review'
      await writeFile(link.path, staleContents, { flag: 'wx' })
      await reviewDialog.getByRole('button', { name: 'Apply changes' }).click()
      const resultsDialog = page.getByRole('dialog', { name: 'Setup results' })
      await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeFocused()
      expect(await readFile(link.path, 'utf8')).toBe(staleContents)
      expect(await readFile(shell!.interactiveProfile, 'utf8')).toContain('leapmux')
      await expect(readFile(secondShell!.interactiveProfile, 'utf8')).rejects.toMatchObject({ code: 'ENOENT' })
      expect(isInsideDirectory(dirname(primary.path), first.home)).toBe(true)
      expect(isInsideDirectory(binaryPath, runRoot)).toBe(true)
      const entry = await lstat(primary.path)
      if (process.platform === 'win32') {
        expect(entry.isFile()).toBe(true)
        expect(await fileDigest(primary.path)).toBe(await fileDigest(binaryPath))
      }
      else {
        expect(entry.isSymbolicLink()).toBe(true)
        expect(await realpath(primary.path)).toBe(await realpath(binaryPath))
      }
      const unselected = join(first.home, '.agents', 'skills', 'leapmux', 'SKILL.md')
      await expect(readFile(unselected)).rejects.toMatchObject({ code: 'ENOENT' })

      await expectSetupFooter(resultsDialog.getByRole('button', { name: 'Done' }))
      await resultsDialog.getByRole('button', { name: 'Done' }).click()
      await panel.getByTestId(`setup-destination-${second.workerId}`).uncheck()
      const skillsSection = panel.getByRole('region', { name: 'Agent Skills', exact: true })
      await skillsSection.getByRole('button', { name: 'Select all' }).last().click()
      await panel.getByRole('button', { name: 'Review & Apply…' }).click()
      await reviewDialog.getByRole('button', { name: 'Apply changes' }).click()
      await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeVisible()
      expect(await readFile(unselected, 'utf8')).toContain('leapmux')
      const retainedSkill = join(first.home, '.agents', 'skills', 'leapmux-help', 'SKILL.md')
      const retainedBytes = await readFile(retainedSkill)
      const installedBytes = await readFile(unselected)
      await appendFile(unselected, '\nLocal skill edit\n')
      try {
        await resultsDialog.getByRole('button', { name: 'Done' }).press('Enter')
        const leapmuxSkill = skillsSection.getByRole('region', { name: 'leapmux', exact: true })
        await leapmuxSkill.getByRole('button', { name: 'Details' }).press('Enter')
        const editSkill = leapmuxSkill.getByRole('button', { name: 'Resolve conflict…' })
        await editSkill.press('Enter')
        await page.getByRole('dialog', { name: 'Resolve file conflict' }).getByRole('button', { name: 'Keep my copy' }).press('Enter')
        await reviewDialog.getByRole('button', { name: 'Back' }).press('Enter')
        await expect(leapmuxSkill.getByRole('button', { name: 'Hide details' })).toHaveAttribute('aria-expanded', 'true')
        await expect(editSkill).toBeFocused()
      }
      finally {
        await writeFile(unselected, installedBytes)
      }
      await panel.getByRole('button', { name: 'Refresh' }).click()
      const enableStartup = skillsSection.getByRole('switch', { name: /Keep skills updated when Worker starts/ })
      await expect(enableStartup).toBeEnabled()
      await enableStartup.click()
      await panel.getByRole('button', { name: 'Review & Apply…' }).click()
      await reviewDialog.getByRole('button', { name: 'Apply changes' }).click()
      await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeFocused()
      await resultsDialog.getByRole('button', { name: 'Done' }).click()
      await expect(skillsSection.getByRole('switch', { name: /Keep skills updated when Worker starts/ })).toBeChecked()

      await panel.getByRole('button', { name: 'Uninstall skills…' }).click()
      const uninstallDialog = page.getByRole('dialog', { name: 'Uninstall Agent Skills' })
      await expect(uninstallDialog.getByRole('checkbox', { name: /Worker startup/ })).toHaveCount(0)
      const otherSkills = uninstallDialog.getByRole('checkbox', { name: /^leapmux-/ })
      expect(await otherSkills.count()).toBeGreaterThan(0)
      for (const skill of await otherSkills.all())
        await skill.uncheck()
      await uninstallDialog.getByRole('checkbox', { name: /^leapmux$/ }).check()
      await uninstallDialog.getByRole('button', { name: 'Review removal…' }).click()
      await reviewDialog.getByRole('button', { name: 'Apply changes' }).click()
      await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeFocused()
      await expect(readFile(unselected)).rejects.toMatchObject({ code: 'ENOENT' })
      expect(await readFile(retainedSkill)).toEqual(retainedBytes)
      await resultsDialog.getByRole('button', { name: 'Done' }).click()
      await expect(skillsSection.getByRole('switch', { name: /Keep skills updated when Worker starts/ })).toBeChecked()

      await page.reload()
      await panel.getByRole('button', { name: 'History' }).click()
      const historyDialog = page.getByRole('dialog', { name: 'Setup history' })
      await expectSetupFooter(historyDialog.locator('footer').getByRole('button', { name: 'Close' }))
      await historyDialog.getByRole('button', { name: 'View results for 2 machines' }).click()
      await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeVisible()
      await expect(resultsDialog.getByText(link.path, { exact: true })).toBeVisible()
      const originalPrimary = resultsDialog.locator('article').filter({
        has: page.getByText(primary.path, { exact: true }),
      })
      await expect(originalPrimary.getByText('Applied', { exact: true })).toBeVisible()
      const originalProfileResult = resultsDialog.locator('article').filter({
        has: page.getByText(firstProfile, { exact: true }),
      })
      const profileBackup = await originalProfileResult.getByText(/^Backup:/).locator('code').textContent() ?? ''
      expect(isInsideDirectory(profileBackup, first.home)).toBe(true)
      expect(await readFile(profileBackup, 'utf8')).toBe(originalProfile)

      const needProfile = resultsDialog.locator('article').filter({ hasText: `${unresolved}) needs a startup profile.` })
      await needProfile.getByRole('button', { name: 'Inspect profile' }).press('Enter')
      await expect(panel.getByText(new RegExp(`--profile-id ${unresolvedProfile!.profileId} `))).toBeVisible()
      await panel.getByRole('button', { name: 'All machine results' }).click()

      const stale = resultsDialog.locator('article').filter({
        has: page.getByText(link.path, { exact: true }),
      })
      await stale.getByRole('button', { name: 'Review remaining changes' }).press('Enter')
      await expect(reviewDialog.getByRole('heading', { name: 'Review changes' })).toBeFocused()
      const localRepair = reviewDialog.locator('article').filter({
        has: page.getByText(link.path, { exact: true }),
      }).getByRole('button', { name: 'Resolve conflict…' })
      await localRepair.focus()
      await page.keyboard.press('Enter')
      const repair = page.getByRole('dialog', { name: 'Resolve file conflict' })
      const keep = repair.getByRole('button', { name: 'Keep my copy' })
      await expect(keep).toBeFocused()
      await expectSetupFooter(keep)
      const repairImage = testInfo.outputPath('repair-dialog-320px.png')
      await repair.screenshot({ path: repairImage })
      await testInfo.attach('repair-dialog-320px', { path: repairImage, contentType: 'image/png' })
      await expect(repair.getByText(link.path, { exact: true })).toBeVisible()
      await repair.getByRole('button', { name: 'Back up and replace…' }).press('Enter')
      await repair.getByRole('button', { name: 'Confirm backup and replacement' }).press('Enter')
      const backupNotice = reviewDialog.locator('article').filter({
        has: page.getByText(link.path, { exact: true }),
      }).getByText('Apply will save a backup of the original file.')
      await expect(backupNotice).toBeVisible()
      await expect(reviewDialog.getByRole('heading', { name: 'Review changes' })).toBeFocused()
      const sibling = b.resources.find(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === SetupDirectory.USER && r.name === 'leapmux')!
      expect(isInsideDirectory(dirname(sibling.path), second.home)).toBe(true)
      const siblingBefore = await lstat(sibling.path)
      const siblingDigest = await fileDigest(sibling.path)
      await reviewDialog.getByRole('button', { name: 'Apply changes' }).press('Enter')
      await expect(resultsDialog.getByRole('heading', { name: 'Setup results' })).toBeFocused()
      await expect(stale.getByText('Applied', { exact: true })).toBeVisible()
      const backup = await stale.getByText(/^Backup:/).locator('code').textContent() ?? ''
      expect(isInsideDirectory(backup, second.home)).toBe(true)
      expect(await readFile(backup, 'utf8')).toBe(staleContents)
      expect(await fileDigest(link.path)).toBe(await fileDigest(binaryPath))
      expect(await fileDigest(sibling.path)).toBe(siblingDigest)
      expect((await lstat(sibling.path)).ino).toBe(siblingBefore.ino)
    }
    finally {
      await second.dispose()
    }
  }
  finally {
    await first.dispose()
  }
})

test('keeps the first agent available beside the Desktop invitation and coalesces the authenticated local Worker', setupFixtureRequired, async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const channel = await getTestChannel(hubUrl, adminToken)
  const inspected = await channel.callWorker(workerId, WorkerSystemService.method.inspectSetup, {})
  expect(inspected.home).toBe(suiteDeveloperToolsHome())
  const first = await createWorkspaceViaAPI(hubUrl, adminToken, 'First workspace')
  const second = await createWorkspaceViaAPI(hubUrl, adminToken, 'Second workspace')
  const sections = deferred<void>()
  const claim = deferred<void>()
  let claimCalls = 0
  await page.route('**/leapmux.v1.SectionService/ListSections', async (route) => {
    await sections.promise
    await route.continue()
  })
  await page.exposeFunction('claimFixtureSetupSuggestion', async () => {
    const claimed = ++claimCalls <= 2
    await claim.promise
    return claimed
  })
  await installDesktopBridgeMock(page, { sessionBinding: 'fixture-session' })
  let currentSuggestions = inspected.suggestions || SetupSuggestion.AVAILABLE
  const recoveryScopeId = 'fixture-desktop-recovery-scope'
  const suggestionsDigest = 'fixture-suggestions-digest'
  const preview = Array.from(toBinary(PreviewSetupResponseSchema, create(PreviewSetupResponseSchema, {
    destinationId: inspected.destinationId,
    recoveryScopeId,
    reviewDigest: suggestionsDigest,
    changes: [
      {
        id: 'suggestions-change',
        action: SetupAction.SUGGESTIONS,
        summary: 'Change setup suggestions.',
        actionable: true,
      },
    ],
  })))
  const predecessor = {
    operationId: randomUUID(),
    unitId: 'startup-marker',
    journalRevision: 'startup-revision',
  }
  const marker = join(inspected.home, '.agents', 'skills', 'leapmux', '.leapmux-skill.json')
  const held = create(SetupReceiptSchema, {
    destinationId: inspected.destinationId,
    recoveryScopeId,
    operationId: predecessor.operationId,
    journalRevision: predecessor.journalRevision,
    requestedMode: SetupMode.CONFIGURE,
    state: SetupRunState.INTERRUPTED,
    items: [
      {
        detail: 'An earlier startup captured the marker.',
        paths: [marker],
        canSupersede: true,
        unitId: predecessor.unitId,
        nextAction: SetupRecovery.REVIEW_MARKER,
        recoveryMode: SetupMode.RECOVER_SKILL_UNIT,
      },
    ],
  })
  const receipts = new Map([
    [held.operationId, held],
  ])
  const reviewChange = {
    id: 'restore-marker',
    unitId: predecessor.unitId,
    precondition: 'marker-evidence',
    summary: 'Restore the verified ownership marker.',
    paths: [marker],
    actionable: true,
  }
  const reviewDigest = 'fixture-marker-digest'
  let markerApplies = 0
  let suggestionsApplies = 0
  await page.exposeFunction('fixtureSetupCommand', (cmd: string, bytes: number[]) => {
    const input = Uint8Array.from(bytes)
    if (cmd === 'inspect_setup') {
      return Array.from(toBinary(InspectSetupResponseSchema, { ...inspected, suggestions: currentSuggestions, recoveryScopeId }))
    }
    if (cmd === 'list_setup_results') {
      return Array.from(toBinary(ListSetupResultsResponseSchema, create(ListSetupResultsResponseSchema, {
        results: [
          { operationId: held.operationId, outstandingItems: 1, recoveryScopeId },
        ],
      })))
    }
    if (cmd === 'get_setup_result') {
      const req = fromBinary(GetSetupResultRequestSchema, input)
      expect(req.recoveryScopeId).toBe(recoveryScopeId)
      return Array.from(toBinary(GetSetupResultResponseSchema, create(GetSetupResultResponseSchema, {
        receipt: receipts.get(req.operationId),
      })))
    }
    const apply = cmd === 'apply_setup'
    const req = apply
      ? fromBinary(ApplySetupRequestSchema, input)
      : fromBinary(PreviewSetupRequestSchema, input)
    if (req.intent && req.intent.setSuggestions !== SetupSuggestion.UNSPECIFIED) {
      if (!apply)
        return preview
      const applyReq = fromBinary(ApplySetupRequestSchema, input)
      currentSuggestions = req.intent.setSuggestions
      suggestionsApplies++
      const receipt = create(SetupReceiptSchema, {
        operationId: applyReq.operationId,
        destinationId: inspected.destinationId,
        recoveryScopeId,
        state: SetupRunState.COMPLETE,
        items: [
          {
            detail: 'Updated workspace setup invitation.',
            action: SetupAction.SUGGESTIONS,
            outcome: SetupOutcome.APPLIED,
          },
        ],
      })
      receipts.set(applyReq.operationId, receipt)
      return Array.from(toBinary(ApplySetupResponseSchema, create(ApplySetupResponseSchema, { receipt })))
    }
    expect(req.intent).toMatchObject({
      destinationId: inspected.destinationId,
      mode: SetupMode.RECOVER_SKILL_UNIT,
      predecessors: [predecessor],
      tools: [],
      changes: [],
      repairs: [],
      setSuggestions: SetupSuggestion.UNSPECIFIED,
    })
    if (!apply) {
      return Array.from(toBinary(PreviewSetupResponseSchema, create(PreviewSetupResponseSchema, {
        destinationId: inspected.destinationId,
        changes: [reviewChange],
        reviewDigest,
        recoveryScopeId,
      })))
    }
    expect(req).toMatchObject({
      reviewDigest,
      recoveryScopeId,
      approved: [
        { changeId: reviewChange.id, unitId: predecessor.unitId, precondition: reviewChange.precondition },
      ],
    })
    const { operationId } = fromBinary(ApplySetupRequestSchema, input)
    const receipt = create(SetupReceiptSchema, {
      operationId,
      destinationId: inspected.destinationId,
      recoveryScopeId,
      state: SetupRunState.COMPLETE,
      items: [
        {
          detail: 'Restored the verified ownership marker.',
          paths: [marker],
          action: SetupAction.INSTALL_SKILL,
          outcome: SetupOutcome.APPLIED,
        },
      ],
    })
    receipts.set(operationId, receipt)
    markerApplies++
    return Array.from(toBinary(ApplySetupResponseSchema, create(ApplySetupResponseSchema, { receipt })))
  })
  await page.addInitScript(({ sessionHeader }) => {
    const win = window as unknown as Window & {
      __TAURI_INVOKE__?: (cmd: string, args: Uint8Array, options?: { headers?: Record<string, string> }) => Promise<unknown>
      claimFixtureSetupSuggestion: () => Promise<boolean>
      fixtureSetupCommand: (cmd: string, args: number[]) => Promise<number[]>
    }
    win.__TAURI_INVOKE__ = async (cmd, args, options) => {
      if ((cmd.includes('setup') || cmd === 'claim_setup_suggestion') && options?.headers?.[sessionHeader] !== 'fixture-session')
        throw new Error('The fixture requires the authenticated Desktop session binding.')
      switch (cmd) {
        case 'get_runtime_state': return {
          shellMode: 'solo',
          connected: true,
          hubUrl: window.location.origin,
          localWorkerRunning: false,
          localWorkerId: '',
          capabilities: {
            mode: 'tauri-desktop-solo',
            tunnels: true,
            localWorker: false,
            appControl: true,
            windowControl: true,
            systemPermissions: true,
            localSolo: true,
          },
        }
        case 'get_startup_info': return {
          config: {
            mode: 'solo',
            hub_url: '',
            window_width: 1280,
            window_height: 800,
            window_mode: 'normal',
          },
          build_info: { version: '0.0.0-e2e', branch: 'main' },
          launch_visibility: 'normal',
        }
        case 'claim_setup_suggestion': {
          const fresh = await win.claimFixtureSetupSuggestion()
          return new Uint8Array(fresh
            ? [8, 1]
            : []).buffer
        }
        case 'inspect_setup': case 'preview_setup': case 'apply_setup': case 'list_setup_results': case 'get_setup_result':
          return Uint8Array.from(await win.fixtureSetupCommand(cmd, Array.from(args))).buffer
        case 'check_full_disk_access': return true
        case 'list_external_apps': return []
        case 'list_tunnels': return { tunnels: [], channelEpoch: 'fixture' }
        case 'save_window_geometry': case 'set_desktop_behavior': case 'reset_tunnels': return
        default: throw new Error(`Unexpected Desktop command ${cmd}`)
      }
    }
  }, { sessionHeader: TAURI_IPC_HEADER_SESSION_BINDING })
  await loginViaToken(page, adminToken)
  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  try {
    await page.goto('/')
    const launcher = page.getByTestId('empty-tile-open-agent').first()
    await expect(launcher).toBeAttached()
    await expect(launcher).toBeHidden()
    expect(claimCalls).toBe(0)
    sections.resolve()
    await expect(launcher).toBeVisible()
    await expect.poll(() => claimCalls).toBe(1)
    const next = await workspaceRow(page, first).getAttribute('data-active') === 'true'
      ? second
      : first
    await workspaceRowTitle(page, next).click()
    await expect(workspaceRow(page, next)).toHaveAttribute('data-active', 'true')
    await waitForWorkspaceReady(page)
    await expect(invitation).toBeHidden()
    claim.resolve()
    await expect(invitation).toBeVisible()
    expect(claimCalls).toBe(1)
  }
  finally {
    sections.resolve()
    claim.resolve()
  }
  await page.getByTestId('empty-tile-open-agent').click()
  const agent = page.getByRole('dialog', { name: /New agent/i })
  await expect(agent).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(agent).toBeHidden()
  await expect(invitation.getByRole('button', { name: 'Set up…' })).toBeVisible()
  await invitation.getByRole('button', { name: 'Dismiss' }).click()
  await expect(invitation).toBeHidden()
  const panel = await openDeveloperTools(page)
  const refused = await page.evaluate(async () => {
    const bridge = window.__TAURI_INTERNALS__ as { invoke: (command: string, data: Uint8Array) => Promise<unknown> }
    try {
      await bridge.invoke('inspect_setup', new Uint8Array())
      return false
    }
    catch { return true }
  })
  expect(refused).toBe(true)
  await expect(panel.locator('[data-selected-route="desktop"]')).toBeVisible()
  await expect(panel.getByTestId(`setup-destination-${workerId}`)).toHaveCount(0)

  const suggestions = panel.getByRole('switch', { name: /Workspace setup invitation/ })
  const initialChecked = await suggestions.isChecked()
  await suggestions.click()
  await expect.poll(() => suggestionsApplies).toBe(1)
  await expect(suggestions).toBeEnabled()
  await expect(suggestions).toBeChecked({ checked: !initialChecked })

  const historyButton = panel.getByRole('button', { name: 'History' })
  await expect(historyButton).toBeEnabled()
  await historyButton.press('Enter')
  const historyDialog = page.getByRole('dialog', { name: 'Setup history' })
  await historyDialog.getByText('Unlinked machine operations (1)').click()
  await historyDialog.getByRole('button', { name: predecessor.operationId }).press('Enter')
  const resultsDialog = page.getByRole('dialog', { name: 'Setup results' })
  const reviewMarker = resultsDialog.getByRole('button', { name: 'Review remaining skill update' })
  await reviewMarker.press('Enter')
  const reviewDialog = page.getByRole('dialog', { name: 'Review changes' })
  await reviewDialog.getByRole('button', { name: 'Back' }).press('Enter')
  await expect(reviewMarker).toBeFocused()
  await page.keyboard.press('Enter')
  const markerReview = reviewDialog.getByRole('article')
  await expect(markerReview).toHaveCount(1)
  await expect(markerReview.getByText(marker, { exact: true })).toBeVisible()
  await reviewDialog.getByRole('button', { name: 'Apply changes' }).press('Enter')
  await expect(resultsDialog.getByText('Restored the verified ownership marker.')).toBeVisible()
  expect(markerApplies).toBe(1)
  await resultsDialog.getByRole('button', { name: 'Done' }).press('Enter')
  await page.setViewportSize({ width: 320, height: 640 })
  await expect(panel.getByRole('button', { name: 'Refresh' })).toBeVisible()
  await expect.poll(() => panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeHidden()
  await expect(appMenuTrigger(page)).toBeVisible()
  // Second claim on reload verifies the Set up… CTA opens Preferences -> Developer tools.
  await page.reload()
  await expect(invitation).toBeVisible()
  await invitation.getByRole('button', { name: 'Set up…' }).click()
  await expect(invitation).toBeHidden()
  await expect(page.getByTestId('developer-tools')).toBeVisible()
})
