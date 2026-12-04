import type { NewBrowserTabChoice } from './NewBrowserTabDialog'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { deferred, settle } from '~/test-support/async'
import { menuOptionLabels, menuTrigger, menuTriggerText, openMenu, pickMenuValue } from '~/test-support/menu'
import { NewBrowserTabDialog } from './NewBrowserTabDialog'

// The names that each Worker's system info states.
const names = vi.hoisted(() => new Map<string, string>())
const fetchWorkerInfo = vi.hoisted(() => vi.fn(async (_workerId: string) => null))
const shouldPrefetchOnline = vi.hoisted(() => vi.fn((_workerId: string) => true))
vi.mock('~/stores/workerInfo.store', () => ({
  workerInfoStore: {
    fetchWorkerInfo,
    getName: (id: string) => names.get(id) ?? '',
  },
  shouldPrefetchOnline,
}))

const HOST = 'new-browser-tab-host'
const NETWORK = 'new-browser-tab-network'
const PROFILE = 'new-browser-tab-profile'

// The profiles of each Worker; a Worker that this map does not hold lists none.
const profilesByWorker = new Map<string, readonly string[] | Error>()
const listProfiles = vi.fn(async (workerId: string): Promise<readonly string[]> => {
  const profiles = profilesByWorker.get(workerId) ?? []
  if (profiles instanceof Error)
    throw profiles
  return profiles
})

function online(...ids: string[]): Worker[] {
  return ids.map(id => create(WorkerSchema, { id, online: true }))
}

function renderDialog(initialWorkerId = 'w-laptop', workers = online('w-laptop', 'w-build')) {
  const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
  const onClose = vi.fn()
  render(() => (
    <NewBrowserTabDialog
      initialWorkerId={initialWorkerId}
      workers={() => workers}
      listProfiles={listProfiles}
      onOpen={onOpen}
      onClose={onClose}
    />
  ))
  return { onOpen, onClose }
}

/** Waits until the Profile row lists the host's profiles. */
async function profilesLoaded(): Promise<void> {
  await waitFor(() => expect(menuTrigger(PROFILE)).not.toBeDisabled())
}

function typeProfileName(text: string): void {
  fireEvent.input(screen.getByTestId('new-browser-tab-profile-name'), {
    target: { value: text },
  })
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
  shouldPrefetchOnline.mockReset()
  shouldPrefetchOnline.mockReturnValue(true)
  profilesByWorker.clear()
  listProfiles.mockClear()
})

afterEach(() => {
  cleanup()
})

describe('NewBrowserTabDialog', () => {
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
    const { onOpen, onClose } = renderDialog()
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: '',
      profile: '',
    })
    expect(onClose).toHaveBeenCalledOnce()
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
      profile: '',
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
      profile: '',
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
      profile: '',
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
      profile: '',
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
      profile: '',
    })
  })

  // The Worker the user chose for the network went offline meanwhile.
  it('opens nothing through a network Worker that is no longer online', () => {
    const [workers, setWorkers] = createSignal<readonly Worker[]>(online('w-laptop', 'w-build'))
    const onOpen = vi.fn<(choice: NewBrowserTabChoice) => void>()
    render(() => (
      <NewBrowserTabDialog
        initialWorkerId="w-laptop"
        workers={workers}
        listProfiles={listProfiles}
        onOpen={onOpen}
        onClose={vi.fn()}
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
  it('asks nothing and opens nothing with no target Worker', async () => {
    renderDialog('')
    await settle()
    expect(fetchWorkerInfo).not.toHaveBeenCalled()
    expect(listProfiles).not.toHaveBeenCalled()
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
      profile: '',
    })
  })

  it('names a Worker by its id until its name arrives', () => {
    names.clear()
    renderDialog()
    expect(menuOptionLabels(HOST)).toEqual(['w-laptop', 'w-build'])
  })

  it('closes without opening on Cancel', () => {
    const { onOpen, onClose } = renderDialog()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onOpen).not.toHaveBeenCalled()
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('lists the host\'s profiles between the fresh context and a new profile', async () => {
    profilesByWorker.set('w-laptop', ['home', 'work'])
    renderDialog()
    await profilesLoaded()
    expect(listProfiles).toHaveBeenCalledWith('w-laptop')
    expect(menuTriggerText(PROFILE)).toContain('(fresh, isolated)')
    expect(menuOptionLabels(PROFILE)).toEqual([
      '(fresh, isolated)',
      'home',
      'work',
      'New profile...',
    ])
  })

  it('opens the tab in the profile that the user chose', async () => {
    profilesByWorker.set('w-laptop', ['home', 'work'])
    const { onOpen } = renderDialog()
    await profilesLoaded()
    pickMenuValue(PROFILE, 'work')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: '',
      profile: 'work',
    })
  })

  it('opens the tab in a new profile with a name that matches the rule', async () => {
    const { onOpen } = renderDialog()
    await profilesLoaded()
    pickMenuValue(PROFILE, '_new')
    expect(openButton().disabled).toBe(true)
    expect(screen.queryByRole('alert')).toBeNull()

    typeProfileName('Work/1')
    expect(screen.getByRole('alert').textContent).toBe('A profile name is 1 to 32 lowercase letters, digits, or hyphens, and starts with a letter or a digit.')
    expect(openButton().disabled).toBe(true)
    fireEvent.submit(openButton().closest('form')!)
    expect(onOpen).not.toHaveBeenCalled()

    typeProfileName(' e2e ')
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: '',
      profile: 'e2e',
    })
  })

  // A profile lives on its Worker, so another host lists its own and starts
  // again at the fresh context.
  it('lists the profiles of another host, and starts again at the fresh context', async () => {
    profilesByWorker.set('w-laptop', ['home'])
    profilesByWorker.set('w-build', ['ci'])
    const { onOpen } = renderDialog()
    await profilesLoaded()
    pickMenuValue(PROFILE, 'home')
    pickMenuValue(HOST, 'w-build')
    await profilesLoaded()
    expect(menuOptionLabels(PROFILE)).toEqual(['(fresh, isolated)', 'ci', 'New profile...'])
    expect(menuTriggerText(PROFILE)).toContain('(fresh, isolated)')
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-build',
      networkWorkerId: '',
      url: '',
      profile: '',
    })
  })

  // A list of an earlier host that arrives after the host changed is dropped.
  it('drops the profiles of a host that is no longer chosen', async () => {
    const slow = deferred<readonly string[]>()
    listProfiles.mockImplementationOnce(() => slow.promise)
    profilesByWorker.set('w-build', ['ci'])
    renderDialog()
    pickMenuValue(HOST, 'w-build')
    await profilesLoaded()
    slow.resolve(['home'])
    await Promise.resolve()
    expect(menuOptionLabels(PROFILE)).toEqual(['(fresh, isolated)', 'ci', 'New profile...'])
  })

  // A failure of an earlier host that arrives after the host changed is
  // dropped too: it is no fact about the host that the dialog shows.
  it('drops a failure of a host that is no longer chosen', async () => {
    const slow = deferred<readonly string[]>()
    listProfiles.mockImplementationOnce(() => slow.promise)
    profilesByWorker.set('w-build', ['ci'])
    renderDialog()
    pickMenuValue(HOST, 'w-build')
    await profilesLoaded()
    slow.reject(new Error('the Worker is offline'))
    await settle()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(menuOptionLabels(PROFILE)).toEqual(['(fresh, isolated)', 'ci', 'New profile...'])
  })

  it.each(['resolves', 'rejects'])('keeps the latest list when the first request of the same host %s last', async (result) => {
    const first = deferred<readonly string[]>()
    listProfiles.mockImplementationOnce(() => first.promise)
    renderDialog()
    pickMenuValue(HOST, 'w-build')
    await profilesLoaded()
    profilesByWorker.set('w-laptop', ['current'])
    pickMenuValue(HOST, 'w-laptop')
    await profilesLoaded()
    if (result === 'resolves')
      first.resolve(['removed'])
    else
      first.reject(new Error('the first lookup failed'))
    await settle()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(menuOptionLabels(PROFILE)).toEqual(['(fresh, isolated)', 'current', 'New profile...'])
  })

  it('refuses a new profile name of white space alone', async () => {
    const { onOpen } = renderDialog()
    await profilesLoaded()
    pickMenuValue(PROFILE, '_new')
    typeProfileName('   ')
    expect(screen.getByRole('alert').textContent).toBe('A profile name is 1 to 32 lowercase letters, digits, or hyphens, and starts with a letter or a digit.')
    expect(screen.getByTestId('new-browser-tab-profile-name')).toHaveAttribute('aria-invalid', 'true')
    expect(openButton().disabled).toBe(true)
    fireEvent.submit(openButton().closest('form')!)
    expect(onOpen).not.toHaveBeenCalled()
  })

  // Leaving New profile... for the fresh context drops the name field and
  // whatever it held.
  it('opens a fresh context after the user leaves New profile...', async () => {
    const { onOpen } = renderDialog()
    await profilesLoaded()
    pickMenuValue(PROFILE, '_new')
    typeProfileName('Bad/Name')
    pickMenuValue(PROFILE, '_fresh')
    expect(screen.queryByTestId('new-browser-tab-profile-name')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: '',
      profile: '',
    })
  })

  it('states a host that cannot list its profiles, and still opens a fresh context', async () => {
    profilesByWorker.set('w-laptop', new Error('browsers are disabled on this Worker'))
    const { onOpen } = renderDialog()
    await profilesLoaded()
    expect(screen.getByRole('alert').textContent).toContain('browsers are disabled on this Worker')
    expect(menuOptionLabels(PROFILE)).toEqual(['(fresh, isolated)', 'New profile...'])
    fireEvent.click(openButton())
    expect(onOpen).toHaveBeenCalledWith({
      hostWorkerId: 'w-laptop',
      networkWorkerId: '',
      url: '',
      profile: '',
    })
  })

  it('holds the Profile row until the host\'s profiles arrive', () => {
    listProfiles.mockImplementationOnce(() => new Promise(() => {}))
    renderDialog()
    expect(menuTriggerText(PROFILE)).toContain('Loading profiles...')
    expect(menuTrigger(PROFILE)).toBeDisabled()
  })
})
