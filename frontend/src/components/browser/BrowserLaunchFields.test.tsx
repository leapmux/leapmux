import type { NewBrowserTabChoice } from './BrowserLaunchFields'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { testLaunch } from '~/test-support/launch'
import { menuOptionLabels, menuTriggerText, openMenu, pickMenuValue } from '~/test-support/menu'
import { BrowserLaunchFields } from './BrowserLaunchFields'

// The names that each Worker's system info states.
const names = vi.hoisted(() => new Map<string, string>())
const fetchWorkerInfo = vi.hoisted(() => vi.fn(async (_workerId: string, _opts?: { force?: boolean }) => null))
const shouldPrefetchOnline = vi.hoisted(() => vi.fn((_workerId: string) => true))
const resetOnlinePrefetch = vi.hoisted(() => vi.fn())
const refreshBrowserProfiles = vi.hoisted(() => vi.fn(async (_workerId: string) => {}))
vi.mock('~/stores/browserProfiles.store', () => ({
  browserProfilesStore: {
    get: () => [],
    refresh: refreshBrowserProfiles,
  },
}))
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo,
    getName: (id: string) => names.get(id) ?? '',
    getOs: () => '',
    getAppearance: () => null,
  },
  shouldPrefetchOnline,
  resetOnlinePrefetch,
}))

const HOST = 'new-browser-tab-host'
const NETWORK = 'new-browser-tab-network'
function online(...ids: string[]): Worker[] {
  return ids.map(id => create(WorkerSchema, { id, online: true }))
}

function renderDialog(initialWorkerId = 'w-laptop', workers = online('w-laptop', 'w-build')) {
  const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
  const launch = testLaunch('browser', initialWorkerId)
  render(() => (
    <BrowserLaunchFields
      launch={launch}
      workers={() => workers}
      onOpen={onOpen}
    />
  ))
  return { onOpen }
}

function openButton(): HTMLButtonElement {
  return screen.getByRole('button', { name: 'Open' }) as HTMLButtonElement
}

function typeUrl(text: string): void {
  fireEvent.input(screen.getByTestId('new-browser-tab-url'), {
    target: { value: text },
  })
}

beforeEach(() => {
  names.clear()
  names.set('w-laptop', 'laptop.local')
  names.set('w-build', 'build-box')
  fetchWorkerInfo.mockClear()
  refreshBrowserProfiles.mockClear()
  shouldPrefetchOnline.mockReset()
  shouldPrefetchOnline.mockReturnValue(true)
})

afterEach(() => {
  cleanup()
})

describe('BrowserLaunchFields', () => {
  it('starts with the target Worker as the host and as the network', () => {
    renderDialog()
    expect(menuTriggerText(HOST)).toContain('laptop.local')
    expect(menuTriggerText(NETWORK)).toContain('laptop.local')
    expect(menuOptionLabels(HOST)).toEqual(['laptop.local', 'build-box'])
    expect(menuOptionLabels(NETWORK)).toEqual(['laptop.local', 'build-box'])
    expect(screen.queryByTestId('new-browser-tab-network-note')).toBeNull()
    expect(fetchWorkerInfo).toHaveBeenCalledWith('w-laptop')
  })

  it('opens a blank page on the host Worker with its own network', () => {
    const { onOpen } = renderDialog()
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: '',
    })
  })

  // A user who only moves the browser also moves its network, as a tab with
  // no route does.
  it('moves the network with the host until the user chooses a network', () => {
    const { onOpen } = renderDialog()
    pickMenuValue(HOST, 'w-build')
    expect(menuTriggerText(NETWORK)).toContain('build-box')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-build',
      networkWorkerId: '',
      url: '',
    })
  })

  it('sends the network Worker that the user chose, and says where the URL resolves', () => {
    const { onOpen } = renderDialog()
    pickMenuValue(NETWORK, 'w-build')
    expect(screen.getByTestId('new-browser-tab-network-note').textContent)
      .toBe('The URL resolves on build-box: localhost is that Worker\'s machine.')
    typeUrl('5173')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: 'w-build',
      url: 'http://localhost:5173',
    })
  })

  // Once the user chose a network, a later host keeps it.
  it('keeps a chosen network when the host changes', () => {
    const { onOpen } = renderDialog()
    pickMenuValue(NETWORK, 'w-laptop')
    pickMenuValue(HOST, 'w-build')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-build',
      networkWorkerId: 'w-laptop',
      url: '',
    })
  })

  it('reads the URL field as the toolbar does', () => {
    const { onOpen } = renderDialog()
    typeUrl('localhost:5173/x')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: 'http://localhost:5173/x',
    })
  })

  it('refuses a URL field that names no URL', () => {
    const { onOpen } = renderDialog()
    typeUrl('two words')
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toBe('Enter a URL, a host name, or a port, such as 5173.')
    // A screen reader reaches the error from the field.
    const field = screen.getByTestId('new-browser-tab-url')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(field.getAttribute('aria-describedby')).toBe(alert.id)
    expect(alert.id).not.toBe('')
    expect(openButton().disabled).toBe(true)
    fireEvent.submit(openButton().closest('form')!)
    expect(onOpen).not.toHaveBeenCalled()

    typeUrl('')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(field).toHaveAttribute('aria-invalid', 'false')
    expect(field).not.toHaveAttribute('aria-describedby')
    expect(openButton().disabled).toBe(false)
  })

  it('trims the white space around the URL, and opens a blank page for white space alone', () => {
    const { onOpen } = renderDialog()
    typeUrl('   ')
    expect(screen.queryByRole('alert')).toBeNull()
    typeUrl('  5173  ')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: 'http://localhost:5173',
    })
  })

  // The Worker the user chose for the network went offline meanwhile.
  it('opens nothing through a network Worker that is no longer online', () => {
    const [workers, setWorkers] = createSignal<readonly Worker[]>(online('w-laptop', 'w-build'))
    const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
    const launch = testLaunch('browser', 'w-laptop')
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={workers}
        onOpen={onOpen}
      />
    ))
    pickMenuValue(NETWORK, 'w-build')
    expect(screen.getByTestId('new-browser-tab-network-note')).toBeInTheDocument()
    setWorkers(online('w-laptop'))
    expect(openButton().disabled).toBe(true)
    expect(screen.queryByTestId('new-browser-tab-network-note')).toBeNull()
    fireEvent.submit(openButton().closest('form')!)
    expect(onOpen).not.toHaveBeenCalled()
  })

  // No Worker was the target, as when every Worker went offline first.
  it('offers the sole available host but still waits for confirmation', () => {
    const { onOpen } = renderDialog('', online('only'))
    expect(openButton().disabled).toBe(false)
    expect(onOpen).not.toHaveBeenCalled()
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledExactlyOnceWith({ hostWorkerId: 'only', networkWorkerId: '', url: '' })
  })

  it.each([
    [],
    online('w-laptop', 'w-build'),
  ].map(workers => ({ workers })))('asks nothing and opens nothing with no target Worker among $workers', ({ workers }) => {
    renderDialog('', workers)
    expect(fetchWorkerInfo).not.toHaveBeenCalled()
    expect(openButton().disabled).toBe(true)
  })

  // One E2EE call per Worker, as `WorkerSelector` makes, and only for a
  // Worker whose name this session has not fetched.
  it('fetches the names of the Workers when a menu opens', () => {
    shouldPrefetchOnline.mockImplementation(workerId => workerId !== 'w-laptop')
    renderDialog()
    fetchWorkerInfo.mockClear()
    openMenu(HOST)
    expect(fetchWorkerInfo.mock.calls).toEqual([
      ['w-build'],
    ])
  })

  // The target's Worker went offline between the click and the dialog.
  it('waits for a host when the target Worker is not online', () => {
    const { onOpen } = renderDialog('w-gone')
    expect(openButton().disabled).toBe(true)
    pickMenuValue(HOST, 'w-build')
    pickMenuValue(NETWORK, 'w-build')
    expect(openButton().disabled).toBe(false)
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-build',
      networkWorkerId: '',
      url: '',
    })
  })

  it.each([
    {
      name: 'takes the only online Worker',
      workers: online('w-build'),
      host: 'w-build',
    },
    {
      name: 'asks for a host when several Workers are online',
      workers: online('w-build', 'w-other'),
      host: '',
    },
  ])('leaves the offline Worker of the active tab and $name', ({ workers, host }) => {
    const launch = testLaunch('browser', 'w-laptop', '/repo')
    render(() => <BrowserLaunchFields launch={launch} workers={() => workers} workersLoaded={() => true} onOpen={vi.fn()} />)
    expect(launch.form).toMatchObject({ workerId: host, workingDir: '' })
    expect(openButton().disabled).toBe(!host)
  })

  it('keeps the online Worker and the folder of the active tab, also after the Worker goes offline', () => {
    const [workers, setWorkers] = createSignal(online('w-laptop', 'w-build'))
    const launch = testLaunch('browser', 'w-laptop', '/repo')
    render(() => <BrowserLaunchFields launch={launch} workers={workers} workersLoaded={() => true} onOpen={vi.fn()} />)
    expect(launch.form).toMatchObject({ workerId: 'w-laptop', workingDir: '/repo' })
    setWorkers(online('w-build'))
    expect(launch.form).toMatchObject({ workerId: 'w-laptop', workingDir: '/repo' })
  })

  it('names a Worker by its id until its name arrives', () => {
    names.clear()
    renderDialog()
    expect(menuOptionLabels(HOST)).toEqual(['w-laptop', 'w-build'])
  })

  it('clears the folder immediately when switching host Worker', () => {
    const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
    const launch = testLaunch('browser', 'w-laptop', '/repo')
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={() => online('w-laptop', 'w-build')}
        onOpen={onOpen}
      />
    ))
    pickMenuValue(HOST, 'w-build')
    expect(launch.form.workerId).toBe('w-build')
    expect(launch.form.workingDir).toBe('')
  })

  it('reads form.url directly so external edits update the URL input', () => {
    const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
    const launch = testLaunch('browser', 'w-laptop')
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={() => online('w-laptop', 'w-build')}
        onOpen={onOpen}
      />
    ))
    launch.edit({ url: 'http://localhost:8080' })
    expect(screen.getByTestId('new-browser-tab-url')).toHaveValue('http://localhost:8080')
  })

  it('renders URL before Host and Network menus, and shows WorkerSetupPanel only once workersLoaded is true with 0 online workers', () => {
    const [loaded, setLoaded] = createSignal(false)
    const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
    const launch = testLaunch('browser', '')
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={() => []}
        workersLoaded={loaded}
        onOpen={onOpen}
      />
    ))
    const urlInput = screen.getByTestId('new-browser-tab-url')
    const hostTrigger = screen.getByTestId(`${HOST}-trigger`)
    expect(urlInput.compareDocumentPosition(hostTrigger) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.queryByTestId('worker-setup-panel')).toBeNull()
    expect(openButton().disabled).toBe(true)

    setLoaded(true)
    expect(screen.getByTestId('worker-setup-panel')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open' })).toBeNull()
  })

  it('refreshes workers and force-fetches selected host and network worker info via refreshRef', async () => {
    resetOnlinePrefetch.mockReset()
    fetchWorkerInfo.mockReset()
    const onRefreshWorkers = vi.fn(async () => {})
    const launch = testLaunch('browser', 'w-laptop')
    launch.edit({ networkWorkerId: 'w-build' })
    let refresh: (() => Promise<void>) | undefined
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={() => online('w-laptop', 'w-build')}
        onRefreshWorkers={onRefreshWorkers}
        refreshRef={(fn) => { refresh = fn }}
        onOpen={vi.fn()}
      />
    ))
    fetchWorkerInfo.mockClear()

    await refresh?.()

    expect(resetOnlinePrefetch).toHaveBeenCalledOnce()
    expect(onRefreshWorkers).toHaveBeenCalledOnce()
    expect(fetchWorkerInfo).toHaveBeenCalledWith('w-laptop', { force: true })
    expect(fetchWorkerInfo).toHaveBeenCalledWith('w-build', { force: true })
  })

  it('deduplicates worker info fetch when host equals network and tolerates onRefreshWorkers failure', async () => {
    resetOnlinePrefetch.mockReset()
    fetchWorkerInfo.mockReset()
    const onRefreshWorkers = vi.fn(async () => {
      throw new Error('fleet offline')
    })
    const launch = testLaunch('browser', 'w-laptop')
    let refresh: (() => Promise<void>) | undefined
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={() => online('w-laptop')}
        onRefreshWorkers={onRefreshWorkers}
        refreshRef={(fn) => { refresh = fn }}
        onOpen={vi.fn()}
      />
    ))
    fetchWorkerInfo.mockClear()

    await expect(refresh?.()).resolves.toBeUndefined()

    expect(resetOnlinePrefetch).toHaveBeenCalledOnce()
    expect(onRefreshWorkers).toHaveBeenCalledOnce()
    expect(fetchWorkerInfo).toHaveBeenCalledTimes(1)
    expect(fetchWorkerInfo).toHaveBeenCalledWith('w-laptop', { force: true })
  })

  it('overlaps selected worker info refresh with worker registry refresh and skips follow-up fetches after unmount', async () => {
    resetOnlinePrefetch.mockReset()
    fetchWorkerInfo.mockReset()
    let resolveWorkers!: () => void
    const onRefreshWorkers = vi.fn(() => new Promise<void>((resolve) => {
      resolveWorkers = resolve
    }))
    const [workers, setWorkers] = createSignal(online('w-laptop'))
    const launch = testLaunch('browser', 'w-laptop')
    let refresh: (() => Promise<void>) | undefined
    const view = render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={workers}
        onRefreshWorkers={onRefreshWorkers}
        refreshRef={(fn) => { refresh = fn }}
        onOpen={vi.fn()}
      />
    ))
    fetchWorkerInfo.mockClear()

    const pending = refresh?.()
    // Initial host info fetch starts immediately without waiting for onRefreshWorkers to finish.
    expect(onRefreshWorkers).toHaveBeenCalledOnce()
    expect(fetchWorkerInfo).toHaveBeenCalledExactlyOnceWith('w-laptop', { force: true })

    // Changing selected worker and unmounting before onRefreshWorkers finishes skips any follow-up fetch.
    setWorkers(online('w-new'))
    launch.edit({ workerId: 'w-new' })
    view.unmount()
    resolveWorkers()
    await pending

    expect(fetchWorkerInfo).toHaveBeenCalledTimes(1)
  })

  it('invokes onPickerClose when the profile menu closes and refreshes browser profiles via refreshRef', async () => {
    const onPickerClose = vi.fn()
    const launch = testLaunch('browser', 'w-laptop')
    let refresh: (() => Promise<void>) | undefined
    render(() => (
      <BrowserLaunchFields
        launch={launch}
        workers={() => online('w-laptop', 'w-build')}
        onPickerClose={onPickerClose}
        refreshRef={(fn) => { refresh = fn }}
        onOpen={vi.fn()}
      />
    ))
    pickMenuValue('new-browser-tab-profile', '')
    expect(onPickerClose).toHaveBeenCalledOnce()

    refreshBrowserProfiles.mockClear()
    await refresh?.()
    expect(refreshBrowserProfiles).toHaveBeenCalledExactlyOnceWith('w-laptop')
  })
})
