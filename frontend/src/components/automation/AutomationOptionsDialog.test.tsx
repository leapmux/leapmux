import type { AutomationOptionsDialogProps, RunOptions } from './AutomationOptionsDialog'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { settle } from '~/test-support/async'
import { outcome } from '~/test-support/automationForm'
import { menuOptionLabels, menuTriggerText, pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { reasonOf } from '~/test-support/tooltipReason'
import { AutomationOptionsDialog } from './AutomationOptionsDialog'

vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)

const NEW: RunOptions = { condition: { command: '', shell: '' }, runLimitMs: 7_200_000, notifyWhenDone: false }

function open(patch: Partial<AutomationOptionsDialogProps> = {}) {
  const onDone = vi.fn()
  const onClose = vi.fn()
  const onTest = vi.fn<AutomationOptionsDialogProps['onTest']>(async () => outcome({ answer: 2, exitCode: 0, durationMs: 800 }))
  render(withPreferences(() => (
    <AutomationOptionsDialog
      options={NEW}
      shells={{ shells: () => ['/bin/zsh'], defaultShell: () => '/bin/zsh', shell: () => '/bin/zsh', setShell: () => {}, loading: () => false, refresh: async () => {} }}
      faultAt={() => undefined}
      place="w-1"
      onTest={onTest}
      onDone={onDone}
      onClose={onClose}
      {...patch}
    />
  )))
  return { onDone, onClose, onTest }
}
const dialog = () => screen.getByRole('dialog', { name: 'Run Options' })
const button = (name: string) => within(dialog()).getByRole('button', { name })
const command = () => within(dialog()).getByLabelText('Only if')

afterEach(cleanup)

describe('AutomationOptionsDialog', () => {
  it('starts quiet, without a condition', () => {
    open()
    expect(command()).toHaveAttribute('placeholder', 'Without a command, each event starts a run.')
    expect(within(dialog()).getByText('LeapMux runs this command directly before each run. Exit code 0: the run starts. 1: no run starts. Another code is an error.')).toBeVisible()
    expect(button('Test Condition')).toBeDisabled()
    expect(menuTriggerText('automation-run-limit')).toBe('2 hours')
    expect(within(dialog()).getByText('The time stops while a run waits for you. How many finished runs stay is a setting of the machine.')).toBeVisible()
    expect(within(dialog()).getByRole('radio', { name: 'Quiet' })).toBeChecked()
    expect(within(dialog()).getByText('You always hear about a question, an error, and the time limit.')).toBeVisible()
  })

  it('gives every value at Done, and nothing before', () => {
    const { onDone, onClose } = open()
    fireEvent.input(command(), { target: { value: 'true' } })
    pickMenuValue('automation-run-limit', '1800000')
    fireEvent.click(within(dialog()).getByRole('radio', { name: 'Tell Me' }))
    expect(onDone).not.toHaveBeenCalled()
    fireEvent.click(button('Done'))
    expect(onDone).toHaveBeenCalledExactlyOnceWith({ condition: { command: 'true', shell: '' }, runLimitMs: 1_800_000, notifyWhenDone: true })
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('asks before it drops a change, and never without one', () => {
    const { onDone, onClose } = open()
    fireEvent.click(button('Cancel'))
    expect(onClose).toHaveBeenCalledOnce()
    fireEvent.input(command(), { target: { value: 'true' } })
    fireEvent.click(button('Cancel'))
    expect(onClose).toHaveBeenCalledOnce()
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Discard Your Changes' })).getByRole('button', { name: 'Discard' }))
    expect(onClose).toHaveBeenCalledTimes(2)
    expect(onDone).not.toHaveBeenCalled()
  })

  it('offers a stored limit that the menu does not have, in its order', () => {
    open({ options: { ...NEW, runLimitMs: 5_400_000 } })
    expect(menuTriggerText('automation-run-limit')).toBe('1 hour 30 minutes')
    expect(menuOptionLabels('automation-run-limit')).toEqual(['5 minutes', '15 minutes', '30 minutes', '1 hour', '1 hour 30 minutes', '2 hours', '4 hours', '8 hours', '12 hours', '24 hours'])
  })

  it.each([
    ['only_if', () => command()],
    ['only_if_shell', () => within(dialog()).getByTestId('shell-select-menu-trigger')],
    ['stop_after', () => within(dialog()).getByTestId('automation-run-limit-trigger')],
  ])('gives the focus to the field that the Worker refused: %s', (field, control) => {
    open({ options: { ...NEW, condition: { command: 'true', shell: '' } }, faultAt: name => name === field ? 'It is wrong.' : undefined })
    expect(control()).toHaveFocus()
    expect(document.getElementById(control().getAttribute('aria-describedby')!)).toHaveTextContent('It is wrong.')
  })

  it('tests the command that stands there', async () => {
    const { onTest } = open()
    fireEvent.input(command(), { target: { value: 'false' } })
    fireEvent.click(button('Test Condition'))
    await settle()
    expect(onTest).toHaveBeenCalledExactlyOnceWith({ command: 'false', shell: '' }, expect.any(AbortSignal))
    expect(within(dialog()).getByText('A run would start.')).toBeVisible()
  })

  it('refuses a command that is too long', () => {
    const { onDone } = open()
    fireEvent.input(command(), { target: { value: 'c'.repeat(16_385) } })
    expect(button('Done')).toBeDisabled()
    expect(reasonOf(button('Done'))).toBe('The command has 16385 bytes. Use at most 16384.')
    fireEvent.keyDown(command(), { key: 'Enter', ctrlKey: true })
    expect(onDone).not.toHaveBeenCalled()
  })

  it('shows a fault of the last save until the user changes the value', () => {
    open({ options: { ...NEW, condition: { command: 'x', shell: 'zsh' } }, faultAt: field => ({ only_if: 'The condition is wrong.', only_if_shell: 'This machine has no zsh.', stop_after: 'The limit is too long.' })[field] })
    for (const text of ['The condition is wrong.', 'This machine has no zsh.', 'The limit is too long.'])
      expect(within(dialog()).getByText(text)).toBeVisible()
    fireEvent.input(command(), { target: { value: 'y' } })
    pickMenuValue('automation-run-limit', '3600000')
    expect(within(dialog()).queryByText('The condition is wrong.')).toBeNull()
    expect(within(dialog()).queryByText('The limit is too long.')).toBeNull()
    expect(within(dialog()).getByText('This machine has no zsh.')).toBeVisible()
    expect(button('Done')).toBeEnabled()
  })
})
