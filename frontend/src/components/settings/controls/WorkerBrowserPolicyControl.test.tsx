import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerBrowserAgentPolicy } from '~/generated/proto/leapmux/v1/worker_system_pb'

const mockListAllWorkers = vi.fn()
const mockGetPolicy = vi.fn()
const mockUpdatePolicy = vi.fn()

vi.mock('~/lib/listAllWorkers', () => ({
  listAllWorkers: () => mockListAllWorkers(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerSystem: {
    getWorkerBrowserPolicy: (...args: unknown[]) => mockGetPolicy(...args),
    updateWorkerBrowserPolicy: (...args: unknown[]) => mockUpdatePolicy(...args),
  },
}))

const names: Record<string, string> = {
  'w-laptop': 'laptop.local',
  'w-build': 'build-box',
}

const mockFetchWorkerInfo = vi.hoisted(() => vi.fn(async (_workerId: string) => null))

vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    getName: (id: string) => names[id] ?? '',
    fetchWorkerInfo: mockFetchWorkerInfo,
  },
}))

const { WorkerBrowserPolicyControl } = await import('./WorkerBrowserPolicyControl')

const LAPTOP = { id: 'w-laptop', online: true }
const BUILD = { id: 'w-build', online: true }
const CI = { id: 'w-ci', online: false }

beforeEach(() => {
  mockListAllWorkers.mockResolvedValue([CI, LAPTOP, BUILD])
  mockGetPolicy.mockImplementation(async (workerId: string) => ({
    agentPolicy: workerId === 'w-build'
      ? WorkerBrowserAgentPolicy.ASK
      : WorkerBrowserAgentPolicy.ON,
  }))
  mockUpdatePolicy.mockImplementation(async (_workerId: string, request: { agentPolicy: WorkerBrowserAgentPolicy }) => ({
    agentPolicy: request.agentPolicy,
  }))
})

afterEach(() => {
  vi.clearAllMocks()
})

function rowOf(workerId: string): HTMLElement {
  const found = screen.getAllByTestId('worker-browser-policy-row').find(row => row.dataset.workerId === workerId)
  if (!found)
    throw new Error(`no row for ${workerId}`)
  return found
}

/** The radio of one policy in a Worker's row. */
function radio(workerId: string, label: string): HTMLElement {
  return within(rowOf(workerId)).getByRole('radio', { name: label })
}

describe('WorkerBrowserPolicyControl', () => {
  it('lists the online Workers first, each with its policy in a pill group', async () => {
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    expect(screen.getAllByTestId('worker-browser-policy-row').map(row => row.dataset.workerId)).toEqual(['w-laptop', 'w-build', 'w-ci'])
    expect(rowOf('w-laptop')).toHaveTextContent('laptop.local')
    expect(within(rowOf('w-laptop')).getByRole('radiogroup')).toHaveAccessibleName('Agents may use browsers on laptop.local')
    expect(within(rowOf('w-laptop')).getAllByRole('radio').map(option => option.textContent)).toEqual(['Off', 'Ask', 'On'])
    await waitFor(() => expect(radio('w-build', 'Ask')).toHaveAttribute('aria-checked', 'true'))
    expect(mockGetPolicy).toHaveBeenCalledWith('w-laptop')
    expect(mockGetPolicy).toHaveBeenCalledWith('w-build')
  })

  it('shows an offline Worker as unavailable, with no control, and asks it nothing', async () => {
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(rowOf('w-ci')).toBeInTheDocument())
    const row = rowOf('w-ci')
    expect(row).toHaveTextContent('w-ci (offline)')
    expect(within(row).getByTestId('worker-browser-policy-unavailable')).toHaveTextContent('unavailable')
    expect(within(row).queryByRole('radiogroup')).toBeNull()
    expect(mockGetPolicy).not.toHaveBeenCalledWith('w-ci')
  })

  it('sets a Worker\'s policy, and shows what the Worker answers', async () => {
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(radio('w-laptop', 'Off'))
    expect(mockUpdatePolicy).toHaveBeenCalledExactlyOnceWith('w-laptop', { agentPolicy: WorkerBrowserAgentPolicy.OFF })
    await waitFor(() => expect(radio('w-laptop', 'Off')).toHaveAttribute('aria-checked', 'true'))
    // Only that Worker changed.
    expect(radio('w-build', 'Ask')).toHaveAttribute('aria-checked', 'true')
  })

  it('sends nothing for the policy that the Worker has', async () => {
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(radio('w-laptop', 'On'))
    expect(mockUpdatePolicy).not.toHaveBeenCalled()
  })

  it('shows the choice while it travels, and takes no other until the Worker answers', async () => {
    let release!: () => void
    mockUpdatePolicy.mockImplementationOnce(() => new Promise((resolve) => {
      release = () => resolve({ agentPolicy: WorkerBrowserAgentPolicy.ASK })
    }))
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(radio('w-laptop', 'Ask'))
    expect(radio('w-laptop', 'Ask')).toHaveAttribute('aria-checked', 'true')
    expect(radio('w-laptop', 'Off')).toBeDisabled()
    // Another Worker's row takes its own choice meanwhile.
    expect(radio('w-build', 'Off')).toBeEnabled()
    fireEvent.click(radio('w-laptop', 'Off'))
    expect(mockUpdatePolicy).toHaveBeenCalledOnce()

    release()
    await waitFor(() => expect(radio('w-laptop', 'Off')).toBeEnabled())
    expect(radio('w-laptop', 'Ask')).toHaveAttribute('aria-checked', 'true')
  })

  it('keeps the policy and states the failure when the Worker refuses the change', async () => {
    mockUpdatePolicy.mockRejectedValueOnce(new Error('permission denied'))
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(radio('w-laptop', 'Off'))
    expect(await within(rowOf('w-laptop')).findByRole('alert')).toHaveTextContent('Cannot change the policy of this Worker: permission denied')
    expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true')
  })

  // The Worker may store another policy than the one asked for, such as one
  // that its own configuration pins; the row shows what it stores.
  it('shows the policy that the Worker answers, not the one asked for', async () => {
    mockUpdatePolicy.mockResolvedValueOnce({ agentPolicy: WorkerBrowserAgentPolicy.ASK })
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(radio('w-laptop', 'Off'))
    await waitFor(() => expect(radio('w-laptop', 'Ask')).toHaveAttribute('aria-checked', 'true'))
    expect(radio('w-laptop', 'Off')).toHaveAttribute('aria-checked', 'false')
    expect(radio('w-laptop', 'Off')).toBeEnabled()
  })

  it('clears the failure when a later change succeeds', async () => {
    mockUpdatePolicy.mockRejectedValueOnce(new Error('permission denied'))
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(radio('w-laptop', 'On')).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(radio('w-laptop', 'Off'))
    expect(await within(rowOf('w-laptop')).findByRole('alert')).toHaveTextContent('permission denied')
    await waitFor(() => expect(radio('w-laptop', 'Off')).toBeEnabled())
    fireEvent.click(radio('w-laptop', 'Off'))
    expect(within(rowOf('w-laptop')).queryByRole('alert')).toBeNull()
    await waitFor(() => expect(radio('w-laptop', 'Off')).toHaveAttribute('aria-checked', 'true'))
    expect(mockUpdatePolicy).toHaveBeenCalledTimes(2)
  })

  it('shows a spinner until the Worker answers with its policy', async () => {
    mockGetPolicy.mockImplementation(() => new Promise(() => {}))
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(rowOf('w-laptop')).toBeInTheDocument())
    expect(within(rowOf('w-laptop')).getByTestId('worker-browser-policy-loading')).toBeInTheDocument()
    expect(within(rowOf('w-laptop')).queryByRole('radiogroup')).toBeNull()
  })

  // A name arrives through each Worker's system info, which an offline Worker
  // cannot answer.
  it('fetches the names of the online Workers only', async () => {
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(rowOf('w-ci')).toBeInTheDocument())
    expect(mockFetchWorkerInfo.mock.calls.map(([id]) => id).sort()).toEqual(['w-build', 'w-laptop'])
  })

  it('states a Worker whose policy cannot be read, with no control', async () => {
    mockGetPolicy.mockImplementation(async (workerId: string) => {
      if (workerId === 'w-build')
        throw new Error('the Worker does not answer')
      return { agentPolicy: WorkerBrowserAgentPolicy.ON }
    })
    render(() => <WorkerBrowserPolicyControl />)
    const alert = await within(await waitFor(() => rowOf('w-build'))).findByRole('alert')
    expect(alert).toHaveTextContent('Cannot read the policy of this Worker: the Worker does not answer')
    expect(within(rowOf('w-build')).queryByRole('radiogroup')).toBeNull()
    expect(within(rowOf('w-build')).queryByTestId('worker-browser-policy-loading')).toBeNull()
  })

  it('names a Worker that this client has no name for by its id', async () => {
    mockListAllWorkers.mockResolvedValue([
      { id: 'w-new', online: true },
    ])
    render(() => <WorkerBrowserPolicyControl />)
    await waitFor(() => expect(rowOf('w-new')).toHaveTextContent('w-new'))
  })

  it('asks the user to connect a Worker when the account has none', async () => {
    mockListAllWorkers.mockResolvedValue([])
    render(() => <WorkerBrowserPolicyControl />)
    expect(await screen.findByTestId('worker-browser-policy-no-worker')).toHaveTextContent('Connect a Worker to choose whether agents may use browsers on it.')
  })

  it('states a failed listing of the Workers', async () => {
    mockListAllWorkers.mockRejectedValue(new Error('the Hub is offline'))
    render(() => <WorkerBrowserPolicyControl />)
    expect(await screen.findByRole('alert')).toHaveTextContent('Cannot list the Workers: the Hub is offline')
    expect(screen.queryByTestId('worker-browser-policy-no-worker')).toBeNull()
  })
})
