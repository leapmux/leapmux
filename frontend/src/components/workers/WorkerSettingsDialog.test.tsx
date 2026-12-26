/// <reference types="vitest/globals" />
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStoreLevelSchema, AccountStoreMachineSchema, AccountStoreStatus, GetAccountStoreResponseSchema } from '~/generated/proto/leapmux/v1/account_store_pb'
import { RpcErrorReason, RpcErrorSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { accountStore } from '~/stores/accountStore.store'
import { WorkerSettingsDialog } from './WorkerSettingsDialog'

const mockDeregister = vi.fn()
vi.mock('~/api/clients', () => ({ workerClient: { deregisterWorker: (...a: unknown[]) => mockDeregister(...a) } }))
const mockGetAccountStore = vi.fn()
vi.mock('~/api/workerRpc', () => ({ workerPrivate: { getAccountStore: (...a: unknown[]) => mockGetAccountStore(...a) } }))
vi.mock('~/stores/workerInfo.store', () => ({ workerInfoStore: { getName: (id: string) => id === 'w1' ? 'mac-mini' : '' } }))

/** The Hub refuses the only machine with a copy, as `lastAccountCopyError` of the Hub does. */
function refusal(): ConnectError {
  return new ConnectError('no other machine has a copy', Code.FailedPrecondition, undefined, [
    { desc: RpcErrorSchema, value: { reason: RpcErrorReason.LAST_ACCOUNT_COPY } },
  ])
}

function ready(workerId: string, position: bigint, waitingChanges = 0): void {
  accountStore.applyLevel(workerId, create(AccountStoreLevelSchema, { status: AccountStoreStatus.READY, position, waitingChanges }))
}

function machines(...onlyCopies: string[]) {
  return create(GetAccountStoreResponseSchema, {
    machines: ['w1', 'w2'].map(workerId => create(AccountStoreMachineSchema, { workerId, onlyCopy: onlyCopies.includes(workerId) })),
  })
}

function open(workerId = 'w1') {
  const onDeregistered = vi.fn()
  render(() => <WorkerSettingsDialog worker={create(WorkerSchema, { id: workerId })} onClose={vi.fn()} onDeregistered={onDeregistered} />)
  return { onDeregistered, confirm: screen.getByTestId('deregister-confirm') }
}

const ONLY_COPY = 'Only mac-mini keeps the titles of your workspaces and the shared memory. After the removal, they come back only when you register mac-mini again. To keep them, add another machine first, and wait until it has its copy.'

beforeEach(() => {
  vi.clearAllMocks()
  mockDeregister.mockResolvedValue({})
  mockGetAccountStore.mockResolvedValue(machines())
})
afterEach(() => accountStore.clear())

describe('WorkerSettingsDialog', () => {
  it('removes a machine that is not the only copy without another question', async () => {
    ready('w2', 2n)
    ready('w1', 1n)
    const { onDeregistered, confirm } = open()
    await waitFor(() => expect(mockGetAccountStore).toHaveBeenCalledExactlyOnceWith('w2', { refresh: true }))
    expect(screen.queryByTestId('removal-only-copy')).not.toBeInTheDocument()
    expect(screen.queryByTestId('removal-unsent-changes')).not.toBeInTheDocument()
    expect(confirm).toBeEnabled()
    fireEvent.click(confirm)
    await waitFor(() => expect(onDeregistered).toHaveBeenCalledOnce())
    expect(mockDeregister).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', acceptLastCopy: false })
  })

  it('needs the confirmation for the only copy', async () => {
    ready('w1', 1n)
    mockGetAccountStore.mockResolvedValue(machines('w1'))
    const { onDeregistered, confirm } = open()
    expect(await screen.findByTestId('removal-only-copy')).toHaveTextContent(ONLY_COPY)
    expect(confirm).toBeDisabled()
    fireEvent.click(confirm)
    expect(mockDeregister).not.toHaveBeenCalled()

    const accept = screen.getByTestId('removal-accept-only-copy')
    fireEvent.click(accept)
    expect(confirm).toBeEnabled()
    fireEvent.click(accept)
    expect(confirm, 'the user takes the confirmation back').toBeDisabled()
    fireEvent.click(accept)
    fireEvent.click(confirm)
    await waitFor(() => expect(onDeregistered).toHaveBeenCalledOnce())
    expect(mockDeregister).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', acceptLastCopy: true })
  })

  it('keeps the confirmation when the list of the machines arrives again', async () => {
    ready('w1', 1n)
    mockGetAccountStore.mockResolvedValue(machines('w1'))
    const [worker, setWorker] = createSignal(create(WorkerSchema, { id: 'w1' }))
    render(() => <WorkerSettingsDialog worker={worker()} onClose={vi.fn()} onDeregistered={vi.fn()} />)
    fireEvent.click(await screen.findByTestId('removal-accept-only-copy'))
    expect(screen.getByTestId('deregister-confirm')).toBeEnabled()
    setWorker(create(WorkerSchema, { id: 'w1', online: true }))
    expect(screen.getByTestId('removal-only-copy')).toBeInTheDocument()
    expect(screen.getByTestId('deregister-confirm')).toBeEnabled()
  })

  it('says nothing about another machine that has the only copy, such as for a new one', async () => {
    ready('w1', 1n)
    mockGetAccountStore.mockResolvedValue(machines('w1'))
    const { confirm } = open('w2')
    await waitFor(() => expect(mockGetAccountStore).toHaveBeenCalled())
    await Promise.resolve()
    expect(screen.queryByTestId('removal-only-copy')).not.toBeInTheDocument()
    expect(confirm).toBeEnabled()
  })

  it('learns it from the refusal when no machine is online', async () => {
    mockDeregister.mockRejectedValueOnce(refusal())
    const { onDeregistered, confirm } = open()
    expect(mockGetAccountStore).not.toHaveBeenCalled()
    fireEvent.click(confirm)
    expect(await screen.findByTestId('removal-only-copy')).toHaveTextContent(ONLY_COPY)
    expect(screen.queryByText('no other machine has a copy'), 'the warning stands in place of the error').not.toBeInTheDocument()
    expect(onDeregistered).not.toHaveBeenCalled()
    expect(confirm).toBeDisabled()

    const accept = screen.getByTestId('removal-accept-only-copy')
    await waitFor(() => expect(accept, 'the first request is over').toBeEnabled())
    fireEvent.click(accept)
    expect(confirm).toBeEnabled()
    fireEvent.click(confirm)
    await waitFor(() => expect(onDeregistered).toHaveBeenCalledOnce())
    expect(mockDeregister.mock.calls.map(([req]) => req.acceptLastCopy)).toEqual([false, true])
  })

  it('shows every other error as it is', async () => {
    mockDeregister.mockRejectedValueOnce(new ConnectError('the hub is restarting', Code.Unavailable))
    const { confirm } = open()
    fireEvent.click(confirm)
    expect(await screen.findByText(/the hub is restarting/)).toBeInTheDocument()
    expect(screen.queryByTestId('removal-only-copy')).not.toBeInTheDocument()
    await waitFor(() => expect(confirm).toBeEnabled())
  })

  it.each([
    [1, '1 change on this machine did not reach your other machines. It is lost for them.'],
    [2, '2 changes on this machine did not reach your other machines. They are lost for them.'],
  ])('says how many changes the machine did not send: %i', async (count, text) => {
    ready('w1', 1n, count)
    ready('w2', 2n, 5)
    const { confirm } = open()
    expect(screen.getByTestId('removal-unsent-changes')).toHaveTextContent(text)
    expect(confirm, 'this needs no confirmation').toBeEnabled()
    expect(screen.queryByTestId('removal-accept-only-copy')).not.toBeInTheDocument()
  })

  it('stays usable when nobody can answer the question about the copies', async () => {
    ready('w1', 1n)
    mockGetAccountStore.mockRejectedValue(new Error('the machine went offline'))
    const { confirm } = open()
    await waitFor(() => expect(mockGetAccountStore).toHaveBeenCalled())
    expect(confirm).toBeEnabled()
    expect(screen.queryByText('the machine went offline')).not.toBeInTheDocument()
  })
})
