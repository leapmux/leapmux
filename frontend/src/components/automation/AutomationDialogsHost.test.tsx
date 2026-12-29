import { create } from '@bufbuild/protobuf'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { GetAutomationResponseSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { automationSpec, form, idle } from '~/test-support/automationForm'
import { forgetAutomations, known, sendAutomations } from '~/test-support/automations'
import { automationWorkerRpc } from '~/test-support/automationWorker'
import { withPreferences } from '~/test-support/preferencesProvider'
import { automationDialogTarget, automationFormTarget, closeAutomationDialog, newAutomation, openAutomationDialog, refOf } from './automationShell'
import '~/components/chat/providers'

vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)
const { AutomationDialogsHost } = await import('./AutomationDialogsHost')

const watched = known()
const mount = () => render(withPreferences(() => <AutomationDialogsHost shown={() => ({ workerId: '', workingDir: '' })} repoGitStore={createRepoGitStore()} />))
const dialog = async (name: string) => expect(await screen.findByRole('heading', { name })).toBeVisible()

beforeEach(() => {
  setStorageAccountForTests('user-1')
  sendAutomations(watched)
  automationWorkerRpc.workerAutomation.getAutomation.mockResolvedValue(create(GetAutomationResponseSchema, { automation: watched.automation, spec: automationSpec() }))
})
afterEach(() => {
  cleanup()
  forgetAutomations()
  vi.clearAllMocks()
})

describe('AutomationDialogsHost', () => {
  it('shows nothing until somebody asks for a dialog', async () => {
    mount()
    await idle()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it.each([
    ['pause', 'Pause Watch payments-api'],
    ['resume', 'Resume Watch payments-api'],
    ['text', 'Run Now with Text'],
  ] as const)('shows the dialog %s, and closes it', async (kind, title) => {
    mount()
    openAutomationDialog({ kind, automation: refOf(watched) })
    await dialog(title)
    closeAutomationDialog()
    await idle()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('replaces an open review with another dialog, and says that the review closed', async () => {
    const onClosed = vi.fn()
    mount()
    openAutomationDialog({ kind: 'review', known: watched, onClosed })
    expect(await screen.findByTestId('automation-review')).toBeVisible()
    expect(onClosed).not.toHaveBeenCalled()
    openAutomationDialog({ kind: 'pause', automation: refOf(watched) })
    await dialog('Pause Watch payments-api')
    expect(screen.queryByTestId('automation-review')).toBeNull()
    expect(onClosed).toHaveBeenCalledOnce()
  })

  it('shows the form also, and closes everything with the shell', async () => {
    const { unmount } = mount()
    newAutomation()
    await idle()
    expect(form()).toBeVisible()
    openAutomationDialog({ kind: 'pause', automation: refOf(watched) })
    unmount()
    expect(automationFormTarget()).toBeUndefined()
    expect(automationDialogTarget()).toBeUndefined()
  })
})
