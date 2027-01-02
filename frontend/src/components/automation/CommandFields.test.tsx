import type { CommandFieldsProps } from './CommandFields'
import type { AutomationCommandOutcome } from '~/generated/proto/leapmux/v1/automation_pb'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AutomationAnswer } from '~/generated/proto/leapmux/v1/automation_pb'
import { deferred, settle } from '~/test-support/async'
import { outcome } from '~/test-support/automationForm'
import { menuOptionValues, menuTriggerText, pickMenuValue } from '~/test-support/menu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { reasonOf } from '~/test-support/tooltipReason'
import { CommandFields, outcomeWords } from './CommandFields'

vi.mock('~/api/workerRpc', async () => (await import('~/test-support/automationWorker')).automationWorkerRpc)

const { RUN, NO_RUN, UNSPECIFIED } = AutomationAnswer

const SHELLS = ['/bin/zsh', '/bin/tcsh', '/opt/nu', 'C:\\Windows\\cmd.exe']

function open(patch: Partial<CommandFieldsProps> = {}) {
  const [value, setValue] = createSignal({ command: 'df -Pk /', shell: '' })
  const [place, setPlace] = createSignal('w-1 /src')
  const onTest = vi.fn((_signal: AbortSignal) => Promise.resolve(outcome({ answer: NO_RUN, exitCode: 0, durationMs: 200 })))
  render(withPreferences(() => (
    <CommandFields
      kind="check"
      label="Command"
      placeholder="A command"
      value={value()}
      onChange={change => setValue(prev => ({ ...prev, ...change }))}
      shells={{ shells: () => SHELLS, defaultShell: () => '/bin/zsh', shell: () => '/bin/zsh', setShell: () => {}, loading: () => false, refresh: async () => {} }}
      notes={<p>The notes.</p>}
      commandFault={undefined}
      shellFault={undefined}
      place={place()}
      onTest={onTest}
      {...patch}
    />
  )))
  return { value, setValue, setPlace, onTest }
}
async function test(name = 'Test Check') {
  fireEvent.click(screen.getByRole('button', { name }))
  await settle()
}
const result = () => screen.getByRole('status').textContent
const output = () => screen.queryByTestId('automation-test-output')

beforeEach(() => vi.useRealTimers())
afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('outcomeWords', () => {
  const words = (kind: 'check' | 'condition', init: Parameters<typeof outcome>[0]) => {
    const { icon: _icon, ...rest } = outcomeWords(kind, outcome(init) as AutomationCommandOutcome)
    return rest
  }

  it('says what a check found', () => {
    expect(words('check', { answer: RUN, exitCode: 1, durationMs: 220, output: 'x' })).toEqual({ look: 'attention', detail: 'Exit code 1 after 0.2 seconds. The check found a problem. A run would start.', outputLabel: 'Check output', output: 'x' })
    expect(words('check', { answer: NO_RUN, exitCode: 0, durationMs: 12_400, output: '' })).toMatchObject({ look: 'good', detail: 'Exit code 0 after 12 seconds. The check found no problem. No run would start.', outputLabel: 'The output:' })
  })

  it('says why a check could not look', () => {
    expect(words('check', { answer: UNSPECIFIED, exitCode: 127, durationMs: 100, failure: 'The check ended with the exit code 127.', output: 'zsh: command not found: jqq' })).toMatchObject({ look: 'failed', detail: 'Exit code 127 after 0.1 seconds. The check itself failed.', outputLabel: 'The output:' })
    expect(words('check', { answer: UNSPECIFIED, timedOut: true, durationMs: 60_000, failure: 'The check did not end within 60 seconds.' })).toMatchObject({ detail: 'The check did not end within 60 seconds. The check itself failed.' })
    // The code 0 explains nothing here, so the sentence of the Worker stands there.
    expect(words('check', { answer: UNSPECIFIED, exitCode: 0, durationMs: 100, failure: 'The profile ended the shell before the check started.' })).toMatchObject({ detail: 'The profile ended the shell before the check started. The check itself failed.' })
  })

  it('gives the exit code of a condition the opposite meaning, in words', () => {
    expect(words('condition', { answer: RUN, exitCode: 0, durationMs: 800, output: 'x' })).toEqual({ look: 'good', answer: 'A run would start.', detail: 'Exit code 0 after 0.8 seconds' })
    expect(words('condition', { answer: NO_RUN, exitCode: 1, durationMs: 700, output: 'x' })).toEqual({ look: 'neutral', answer: 'No run would start.', detail: 'Exit code 1 after 0.7 seconds' })
    expect(words('condition', { answer: UNSPECIFIED, exitCode: 2, durationMs: 300, output: 'x' })).toEqual({ look: 'attention', answer: 'The condition failed, so no run would start.', detail: 'Exit code 2 after 0.3 seconds', output: 'x' })
    expect(words('condition', { answer: UNSPECIFIED, timedOut: true, durationMs: 60_000, failure: 'The condition did not end within 60 seconds.' })).toMatchObject({ detail: 'The condition did not end within 60 seconds.' })
  })
})

describe('CommandFields', () => {
  it('shows the output that the agent would get, as plain text', async () => {
    const { onTest } = open()
    onTest.mockResolvedValue(outcome({ answer: RUN, exitCode: 1, durationMs: 400, output: '<b>90 %</b> <img src=x onerror=alert(1)> https://example.com' }))
    await test()
    expect(result()).toBe('Exit code 1 after 0.4 seconds. The check found a problem. A run would start.')
    expect(screen.getByText('Check output')).toBeVisible()
    expect(output()!.textContent).toBe('<b>90 %</b> <img src=x onerror=alert(1)> https://example.com')
    expect(output()!.children).toHaveLength(0)
  })

  it('says when no run would start, and when the command printed nothing', async () => {
    const { onTest } = open()
    onTest.mockResolvedValue(outcome({ answer: NO_RUN, exitCode: 0, durationMs: 200, output: 'All good' }))
    await test()
    expect(screen.getByText('The output:')).toBeVisible()
    expect(output()).toHaveTextContent('All good')
    onTest.mockResolvedValue(outcome({ answer: NO_RUN, exitCode: 0, durationMs: 200 }))
    await test()
    expect(output()).toBeNull()
    expect(screen.getByText('The command printed nothing.')).toBeVisible()
  })

  it('shows the last lines of a condition only when it failed', async () => {
    const { onTest } = open({ kind: 'condition' })
    onTest.mockResolvedValue(outcome({ answer: NO_RUN, exitCode: 1, durationMs: 700, output: 'x' }))
    await test('Test Condition')
    expect(result()).toBe('No run would start.Exit code 1 after 0.7 seconds')
    expect(output()).toBeNull()
    expect(screen.queryByText('The command printed nothing.')).toBeNull()
    onTest.mockResolvedValue(outcome({ answer: UNSPECIFIED, exitCode: 2, durationMs: 300, output: 'gh auth login' }))
    await test('Test Condition')
    expect(output()).toHaveTextContent('gh auth login')
  })

  it('counts the seconds while the command runs, and offers no second test then', async () => {
    vi.useFakeTimers()
    const answer = deferred<AutomationCommandOutcome>()
    open({ onTest: () => answer.promise })
    fireEvent.click(screen.getByRole('button', { name: 'Test Check' }))
    expect(result()).toBe('Running…')
    vi.advanceTimersByTime(1000)
    expect(result()).toBe('Running for 1 second…')
    vi.advanceTimersByTime(2000)
    expect(result()).toBe('Running for 3 seconds…')
    expect(screen.getByRole('button', { name: 'Test Check' })).toBeDisabled()
    answer.resolve(outcome({ answer: NO_RUN, exitCode: 0, durationMs: 3000 }))
    await vi.advanceTimersByTimeAsync(5000)
    expect(result()).toBe('Exit code 0 after 3.0 seconds. The check found no problem. No run would start.')
    expect(screen.getByRole('button', { name: 'Test Check' })).toBeEnabled()
  })

  it('says when the machine gave no answer', async () => {
    const { onTest } = open({ kind: 'condition' })
    onTest.mockRejectedValue(new Error('The machine is offline.'))
    await test('Test Condition')
    expect(result()).toBe('LeapMux could not test the condition. The machine is offline.')
    expect(screen.getByRole('button', { name: 'Test Condition' })).toBeEnabled()
  })

  it('drops a result that belongs to another command, shell, or folder', async () => {
    const { setValue, setPlace } = open()
    await test()
    setValue({ command: 'df', shell: '' })
    expect(result()).toBe('')
    await test()
    setValue({ command: 'df', shell: '/bin/tcsh' })
    expect(result()).toBe('')
    await test()
    setPlace('w-1 /other')
    expect(result()).toBe('')
  })

  it('ends a test whose command changed, and shows no late answer', async () => {
    const answer = deferred<AutomationCommandOutcome>()
    let signal!: AbortSignal
    const { setValue } = open({ onTest: (given) => {
      signal = given
      return answer.promise
    } })
    await test()
    setValue({ command: 'df', shell: '' })
    expect(signal.aborted).toBe(true)
    answer.resolve(outcome({ answer: RUN, exitCode: 1, durationMs: 1 }))
    await settle()
    expect(result()).toBe('')
    await test()
    cleanup()
    expect(signal.aborted, 'the form closed').toBe(true)
  })

  it('cannot test without a command', () => {
    const { setValue } = open({ kind: 'condition' })
    setValue({ command: ' \n', shell: '' })
    const button = screen.getByRole('button', { name: 'Test Condition' })
    expect(button).toBeDisabled()
    expect(reasonOf(button)).toBe('Write a command first.')
  })

  it('follows the default shell until the user selects another one', () => {
    const { value } = open()
    expect(menuTriggerText('shell-select-menu')).toBe('/bin/zsh (default)')
    expect(menuOptionValues('shell-select-menu'), 'cmd.exe reads no profile').toEqual(['/bin/zsh', '/bin/tcsh', '/opt/nu'])
    pickMenuValue('shell-select-menu', '/bin/tcsh')
    expect(value().shell).toBe('/bin/tcsh')
    pickMenuValue('shell-select-menu', '/bin/zsh')
    expect(value().shell).toBe('')
  })

  it('shows a stored shell that the machine does not list', () => {
    const { setValue } = open()
    setValue({ command: 'df', shell: 'fish' })
    expect(menuTriggerText('shell-select-menu')).toBe('fish')
  })

  it.each([
    ['check', '/bin/tcsh', 'In tcsh, a program that does not exist looks like a problem. Test the check first.'],
    ['condition', '/opt/nu', 'In nu, a command with an error looks like “no run”. Test the condition first.'],
  ] as const)('warns about a shell that hides an error of a %s', (kind, shell, text) => {
    const { setValue } = open({ kind })
    expect(screen.queryByText(text)).toBeNull()
    setValue({ command: 'df', shell })
    expect(screen.getByText(text)).toBeVisible()
  })

  it('warns about an open quote', () => {
    const { setValue } = open()
    setValue({ command: 'echo "a', shell: '' })
    expect(screen.getByRole('alert')).toHaveTextContent('The command has an open quote. Check it before you save.')
    setValue({ command: 'echo "a"', shell: '' })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows each fault below its control', () => {
    open({ commandFault: 'The command has 16385 bytes.', shellFault: 'This machine has no zsh.' })
    const command = screen.getByLabelText('Command')
    expect(command).toHaveAttribute('aria-invalid', 'true')
    expect(document.getElementById(command.getAttribute('aria-describedby')!)).toHaveTextContent('The command has 16385 bytes.')
    expect(screen.getByText('This machine has no zsh.')).toBeVisible()
  })
})
