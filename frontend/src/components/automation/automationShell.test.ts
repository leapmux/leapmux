import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { deferred, settle } from '~/test-support/async'
import { known } from '~/test-support/automations'
import {
  automationDialogTarget,
  automationFormTarget,
  closeAutomationDialog,
  closeAutomationForm,
  editAutomation,
  newAutomation,
  openAutomationDialog,
  provideAutomationTabOpener,
  refOf,
} from './automationShell'

const automation = refOf(known())
const runs = { kind: 'runs', automation } as const

function provide(open: () => Promise<boolean>) {
  return createRoot((dispose) => {
    provideAutomationTabOpener(open)
    onTestFinished(dispose)
    return dispose
  })
}

afterEach(() => {
  closeAutomationDialog()
  closeAutomationForm()
})

describe('Automation tab requests', () => {
  it('routes only saved edits and run lists to the tab', async () => {
    const open = vi.fn(async () => true)
    provide(open)
    editAutomation(automation)
    await settle()
    expect(automationFormTarget()).toBeUndefined()
    openAutomationDialog(runs)
    await settle()
    expect(automationDialogTarget()).toBeUndefined()
    newAutomation()
    expect(automationFormTarget()).toMatchObject({ kind: 'new' })
    const onClosed = vi.fn()
    openAutomationDialog({ kind: 'review', known: known(), onClosed })
    expect(automationDialogTarget()?.kind).toBe('review')
    expect(onClosed).not.toHaveBeenCalled()
    closeAutomationDialog()
    expect(onClosed).toHaveBeenCalledOnce()
    expect(open.mock.calls).toEqual([[automation, 'edit'], [automation, 'runs']])
  })

  it('uses the dialogs when the shell declines or has no opener', async () => {
    const dispose = provide(async () => false)
    editAutomation(automation)
    await settle()
    expect(automationFormTarget()).toEqual({ ...automation, kind: 'edit' })
    closeAutomationForm()
    openAutomationDialog(runs)
    await settle()
    expect(automationDialogTarget()).toEqual(runs)
    closeAutomationDialog()
    dispose()
    openAutomationDialog(runs)
    expect(automationDialogTarget()).toEqual(runs)
  })

  it('never replaces a newer draft or opens a dialog after the shell closes', async () => {
    const result = deferred<boolean>()
    const dispose = provide(() => result.promise)
    editAutomation(automation)
    newAutomation()
    result.resolve(false)
    await settle()
    expect(automationFormTarget()?.kind).toBe('new')
    openAutomationDialog(runs)
    dispose()
    await settle()
    expect(automationDialogTarget()).toBeUndefined()
  })
})
