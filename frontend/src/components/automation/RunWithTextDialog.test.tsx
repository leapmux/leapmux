import type { AutomationRunStatus as RunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { ChannelError } from '~/lib/channelError'
import { automationsStore } from '~/stores/automations.store'
import { deferred } from '~/test-support/async'
import { automationSpec } from '~/test-support/automationForm'
import { automation, forgetAutomations, known, sendAutomations } from '~/test-support/automations'
import { reasonOf } from '~/test-support/tooltipReason'

const rpc = vi.hoisted(() => ({ getAutomation: vi.fn(), listAutomationRuns: vi.fn(), runAutomation: vi.fn() }))
vi.mock('~/api/workerRpc', () => ({ workerAutomation: rpc }))
const { RunWithTextDialog } = await import('./RunWithTextDialog')

const AS_DATA = 'The agent gets this text as data, beside the instruction.'
const AS_MESSAGE = 'A run that you started still works. Its agent gets this text as your message, and no time limit stops this run any more.'

function runs(...working: { eventId: string, status?: RunStatus }[]) {
  rpc.listAutomationRuns.mockResolvedValue({ runs: working.map(run => ({ status: AutomationRunStatus.WORKING, ...run })) })
}
async function open() {
  const onClose = vi.fn()
  sendAutomations(known())
  render(() => <RunWithTextDialog automation={{ automationId: 'a-1', name: 'Watch payments-api', workerId: 'w-1', workspaceId: 'ws-1' }} onClose={onClose} />)
  await vi.waitFor(() => expect(rpc.listAutomationRuns).toHaveBeenCalled())
  await Promise.resolve()
  return onClose
}
const field = () => screen.getByRole('textbox')
const write = (value: string) => fireEvent.input(field(), { target: { value } })
const send = () => screen.getByTestId('run-with-text-send')
const requests = () => rpc.runAutomation.mock.calls.map(([, request]) => request)

beforeEach(() => {
  runs()
  rpc.getAutomation.mockResolvedValue({ automation: automation(), spec: automationSpec({ launch: { workingDir: '/src/api' } }) })
  rpc.runAutomation.mockResolvedValue({})
})
afterEach(() => {
  cleanup()
  forgetAutomations()
  vi.clearAllMocks()
})

describe('RunWithTextDialog', () => {
  it('starts a run with the text, and closes', async () => {
    const onClose = await open()
    expect(field()).toHaveAccessibleName('Text for the agent of “Watch payments-api”')
    expect(field()).toHaveAccessibleDescription(AS_DATA)
    expect(send()).toHaveTextContent('Run Now')
    write('Look at the timeouts.')
    fireEvent.click(send())
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(requests()).toEqual([{ automationId: 'a-1', requestId: expect.stringMatching(/.+/), text: 'Look at the timeouts.' }])
  })

  it('needs a text, and one that is not too long', async () => {
    await open()
    expect(send()).toBeDisabled()
    expect(reasonOf(send())).toBe('Write a text first.')
    write(' \n')
    expect(reasonOf(send())).toBe('Write a text first.')
    write('é'.repeat(8193))
    expect(reasonOf(send())).toBe('The text has 16,386 bytes. Use at most 16,384.')
    expect(screen.getByRole('alert')).toHaveTextContent('The text has 16,386 bytes.')
    write('é'.repeat(8192))
    expect(send()).toBeEnabled()
  })

  it('sends the text to the run by hand that works, also when the run starts while the dialog is open', async () => {
    await open()
    runs({ eventId: '' })
    automationsStore.runsChanged('w-1', 'a-1')
    await vi.waitFor(() => expect(send()).toHaveTextContent('Send'))
    expect(field()).toHaveAccessibleDescription(AS_MESSAGE)
  })

  it('starts no run beside another one in the same folder', async () => {
    runs({ eventId: 'e-1' })
    await open()
    write('x')
    await vi.waitFor(() => expect(send()).toBeDisabled())
    expect(reasonOf(send())).toBe('Another run works in this folder.')
  })

  it('works also when the machine does not say which runs work', async () => {
    rpc.listAutomationRuns.mockRejectedValue(new Error('x'))
    await open()
    write('x')
    expect(send()).toBeEnabled()
  })

  it('keeps the text after a failure, and repeats the same request, but not with another text', async () => {
    const text = 'The run that you started opens its tab now, so its agent cannot read this text yet. Try again in a moment.'
    rpc.runAutomation.mockRejectedValue(new ChannelError('rpc', text, { code: Code.Unavailable }))
    const onClose = await open()
    write('One')
    fireEvent.click(send())
    expect(await screen.findByText(text)).toBeVisible()
    expect(field()).toHaveValue('One')
    fireEvent.click(send())
    await vi.waitFor(() => expect(requests()).toHaveLength(2))
    await vi.waitFor(() => expect(send()).toBeEnabled())
    write('Two')
    rpc.runAutomation.mockResolvedValue({})
    fireEvent.click(send())
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    const [first, second, third] = requests()
    expect(second).toEqual(first)
    expect(third.text).toBe('Two')
    expect(third.requestId).not.toBe(first.requestId)
  })

  it('sends one request for two presses, also with the keyboard', async () => {
    const answer = deferred<object>()
    rpc.runAutomation.mockReturnValue(answer.promise)
    await open()
    write('x')
    fireEvent.keyDown(field(), { key: 'Enter' })
    expect(requests()).toHaveLength(0)
    fireEvent.keyDown(field(), { key: 'Enter', metaKey: true })
    fireEvent.click(send())
    expect(requests()).toHaveLength(1)
    expect(field()).toHaveAttribute('readonly')
    answer.resolve({})
  })

  it('asks before it drops a text, and not without one', async () => {
    const onClose = await open()
    write('x')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByRole('heading', { name: 'Discard Your Text' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Keep Editing' }))
    write('')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onClose).toHaveBeenCalledOnce()
  })
})
