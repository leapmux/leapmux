/// <reference types="vitest/globals" />
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { GetRegistrationApprovalResponseSchema, WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { ApproveWorkerDialog } from './ApproveWorkerDialog'

const mockGetApproval = vi.fn()
const mockApprove = vi.fn()
vi.mock('~/api/clients', () => ({
  workerClient: {
    getRegistrationApproval: (...a: unknown[]) => mockGetApproval(...a),
    approveRegistration: (...a: unknown[]) => mockApprove(...a),
  },
}))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    getName: (id: string) => (id === 'w-new'
      ? 'gpu-node'
      : ''),
  },
}))

const online = (id: string) => create(WorkerSchema, { id, online: true })

beforeEach(() => {
  vi.clearAllMocks()
  mockGetApproval.mockResolvedValue(create(GetRegistrationApprovalResponseSchema, { ipAddress: '203.0.113.7' }))
  mockApprove.mockResolvedValue({})
})

describe('ApproveWorkerDialog', () => {
  it('looks up the code of the link, and leaves out every way to add another machine', async () => {
    render(() => (
      <ApproveWorkerDialog
        code="ABC-234"
        workers={[
          online('gw'),
        ]}
        onClose={vi.fn()}
      />
    ))
    expect(await screen.findByTestId('registration-approval')).toHaveTextContent('A machine at 203.0.113.7')
    expect(mockGetApproval).toHaveBeenCalledExactlyOnceWith({ userCode: 'ABC234' })
    expect(mockApprove).not.toHaveBeenCalled()
    expect(screen.getByTestId('registration-code-input')).toHaveValue('ABC-234')
    expect(screen.getByTestId('start-command')).toHaveTextContent('leapmux daemon worker start')
    for (const absent of [
      'registration-command',
      'email-registration-instructions',
      'register-worker-connect-ssh',
      'register-worker-local-offer',
      'register-worker-ssh-hint',
    ])
      expect(screen.queryByTestId(absent)).not.toBeInTheDocument()
  })

  it('announces the machine when its Worker comes online, and does not close by itself', async () => {
    const onClose = vi.fn()
    const [workers, setWorkers] = createSignal<Worker[] | undefined>([
      online('w-old'),
    ])
    render(() => <ApproveWorkerDialog code="ABC-234" workers={workers()} onClose={onClose} />)
    await screen.findByTestId('registration-approval')
    expect(screen.getByText('Cancel')).toBeInTheDocument()

    setWorkers([
      online('w-old'),
      online('w-new'),
    ])
    expect(screen.getByTestId('register-worker-online-banner')).toHaveTextContent('gpu-node is online.')
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.queryByText('Cancel')).not.toBeInTheDocument()

    fireEvent.click(screen.getByText('Close'))
    expect(onClose).toHaveBeenCalledOnce()
  })

  // The link opens the dialog while the page loads, before the Workers are known.
  it('announces no Worker that the first list already holds', async () => {
    const [workers, setWorkers] = createSignal<Worker[] | undefined>()
    render(() => <ApproveWorkerDialog code="ABC-234" workers={workers()} onClose={vi.fn()} />)
    await screen.findByTestId('registration-approval')

    setWorkers([
      online('w-old'),
    ])
    expect(screen.queryByTestId('register-worker-online-banner')).not.toBeInTheDocument()

    setWorkers([
      online('w-old'),
      online('w-other'),
    ])
    expect(screen.getByTestId('register-worker-online-banner')).toHaveTextContent('A new Worker is online.')
  })

  it('takes a new baseline after the Workers of the account were unknown again', async () => {
    const [workers, setWorkers] = createSignal<Worker[] | undefined>([
      online('w-old'),
    ])
    render(() => <ApproveWorkerDialog code="ABC-234" workers={workers()} onClose={vi.fn()} />)
    await screen.findByTestId('registration-approval')
    setWorkers(undefined)
    setWorkers([
      online('w-new'),
    ])
    expect(screen.queryByTestId('register-worker-online-banner')).not.toBeInTheDocument()
  })

  it('leaves through the Cancel button', async () => {
    const onClose = vi.fn()
    render(() => <ApproveWorkerDialog code="ABC-234" workers={[]} onClose={onClose} />)
    await screen.findByTestId('registration-approval')
    fireEvent.click(screen.getByText('Cancel'))
    expect(onClose).toHaveBeenCalledOnce()
  })
})
