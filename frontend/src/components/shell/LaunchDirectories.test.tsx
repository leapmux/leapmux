import type { AdditionalDirectoryCapability } from './LaunchDirectories'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { GitMode } from '~/hooks/useGitModeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { changeDirectories, LaunchDirectories, QUICK_FOLDER_PREVIEW_LIMIT, splitQuickFolderLabel, useLaunchLocation } from './LaunchDirectories'

vi.mock('./DirectorySelector', () => ({
  DirectorySelector: (props: { state: { workingDir: () => string, setWorkingDir: (dir: string) => void } }) => (
    <input aria-label="Folder path" value={props.state.workingDir()} onInput={event => props.state.setWorkingDir(event.currentTarget.value)} />
  ),
}))

describe('LaunchDirectories', () => {
  it('keeps ordered roots when the user promotes an extra and removes the previous primary', () => {
    const start = {
      workingDir: '/a',
      additionalDirs: ['/b', '/c'],
    }
    const changed = changeDirectories(start, 'promote', 0)
    expect(changed).toEqual({
      workingDir: '/b',
      additionalDirs: ['/a', '/c'],
    })
    expect(changeDirectories(changed, 'remove', 0)).toEqual({
      workingDir: '/b',
      additionalDirs: ['/c'],
    })
    expect(changeDirectories(start, 'remove', -1)).toEqual(start)
    expect(changeDirectories({ workingDir: '/b', additionalDirs: [] }, 'remove', -1)).toEqual({ workingDir: '', additionalDirs: [] })
  })

  it.each(['unmount', 'account change'] as const)('ignores an SSH refresh that completes after %s', async (transition) => {
    const held = deferred<void>()
    const refetch = vi.fn(() => held.promise)
    const confirm = vi.fn()
    const binding = {
      ...testLaunch('agent', 'host', '/primary'),
      confirm,
    }
    binding.edit({
      additionalDirs: ['/extra'],
    })
    const [mounted, setMounted] = createSignal(true)
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch,
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    let selection: Promise<void> | undefined
    function Selector() {
      const dialog = useWorkerDialog({
        worker: { exact: true, preselectedWorkerId: 'host', defaultWorkingDir: '/primary' },
      })
      const location = useLaunchLocation(binding, dialog)
      const connect = () => {
        selection = location.onSshWorkerConnected('ssh')
      }
      return <button type="button" onClick={connect}>Finish SSH connection</button>
    }
    setStorageAccountForTests('before')
    try {
      render(() => (
        <WorkerRegistryProvider registry={registry}>
          <Show when={mounted()}><Selector /></Show>
        </WorkerRegistryProvider>
      ))
      fireEvent.click(screen.getByRole('button', { name: 'Finish SSH connection' }))
      expect(refetch).toHaveBeenCalledOnce()
      if (transition === 'unmount')
        setMounted(false)
      else
        setStorageAccountForTests('after')
      held.resolve()
      expect(selection).toBeDefined()
      await selection

      expect(confirm).not.toHaveBeenCalled()
      expect(binding.form).toMatchObject({
        workerId: 'host',
        workingDir: '/primary',
        additionalDirs: ['/extra'],
      })
    }
    finally {
      resetStorageAccountForTests()
    }
  })

  it('keeps grants on a capability change and needs consent before switching to Scratch', () => {
    const launch = testLaunch('agent', 'host')
    const [capability, setCapability] = createSignal<AdditionalDirectoryCapability>('supported')
    const [confirmation, setConfirmation] = createSignal<() => void>()
    render(() => (
      <>
        <LaunchDirectories
          binding={{
            ...launch,
            confirm: (_message, accept) => setConfirmation(() => accept),
          }}
          location={{
            workerId: () => 'host',
            setLocation: (workingDir, patch) => launch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
          }}
          tree={createDirectoryTreeState()}
          repoGitStore={createRepoGitStore()}
          agent
          additionalDirectoryCapability={capability()}
        />
        <button type="button" onClick={() => setConfirmation(undefined)} disabled={!confirmation()}>Cancel change</button>
        <button type="button" onClick={() => confirmation()?.()} disabled={!confirmation()}>Confirm change</button>
      </>
    ))
    const roots = within(screen.getByRole('region', { name: 'Working folders' }))
    const useFolder = (path: string) => {
      fireEvent.input(roots.getByLabelText('Folder path'), {
        target: { value: path },
      })
      fireEvent.click(roots.getByRole('button', { name: 'Use folder' }))
    }
    useFolder('/a')
    fireEvent.click(roots.getByRole('button', { name: 'Add folder' }))
    useFolder('/b')
    setCapability('unsupported')
    expect(roots.getByRole('button', { name: 'Add folder' })).toBeDisabled()
    expect(roots.getByRole('alert')).toHaveTextContent('Change provider or use only the primary folder.')
    expect(roots.getByTestId('primary-directory')).toHaveTextContent('/a')
    expect(roots.getByText('/b')).toBeInTheDocument()

    fireEvent.click(roots.getByRole('button', { name: /^Scratch$/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Cancel change' }))
    expect(launch.form).toMatchObject({
      scratch: false,
      workingDir: '/a',
      additionalDirs: ['/b'],
    })
    expect(roots.getByText('/b')).toBeInTheDocument()
    fireEvent.click(roots.getByRole('button', { name: /^Scratch$/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm change' }))
    expect(launch.form).toMatchObject({ scratch: true, workingDir: '', additionalDirs: [] })
    expect(roots.queryByTestId('primary-directory')).not.toBeInTheDocument()
    expect(roots.queryByText('/b')).not.toBeInTheDocument()
  })

  it('splits POSIX and Windows folder paths into basename and parent labels', () => {
    expect(splitQuickFolderLabel('/Users/trustin/Workspaces/leapmux')).toEqual({
      name: 'leapmux',
      parent: '/Users/trustin/Workspaces',
    })
    expect(splitQuickFolderLabel('/api')).toEqual({
      name: 'api',
      parent: '/',
    })
    expect(splitQuickFolderLabel('/')).toEqual({
      name: '/',
      parent: '',
    })
    expect(splitQuickFolderLabel('C:\\src\\api')).toEqual({
      name: 'api',
      parent: 'C:\\src',
    })
    expect(splitQuickFolderLabel('C:\\')).toEqual({
      name: 'C:\\',
      parent: '',
    })
  })

  it('shows Pinned and Recent folders open by default, caps each column, and supports 1-click primary and additional selection', () => {
    const launch = testLaunch('agent', 'host')
    const pins = Array.from({ length: QUICK_FOLDER_PREVIEW_LIMIT + 2 }, (_, i) => ({
      workerId: 'host',
      pinId: `pin-${i + 1}`,
      path: `/src/pinned-${i + 1}`,
      state: 'ready' as const,
    }))
    const recent = [
      '/src/pinned-1',
      '/src/recent-1',
      '/src/recent-2',
    ]
    render(() => (
      <LaunchDirectories
        binding={{
          ...launch,
          pins,
          recent,
        }}
        location={{
          workerId: () => 'host',
          setLocation: (workingDir, patch) => launch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        additionalDirectoryCapability="supported"
      />
    ))

    const quick = screen.getByTestId('launcher-quick-folders')
    expect(quick.closest('details')).toBeNull()

    // Recent excludes paths that already appear in Pinned so the two columns stay distinct.
    const initialRecentCol = within(screen.getByTestId('launcher-recent-folders'))
    expect(initialRecentCol.queryByRole('button', { name: /pinned-1/ })).toBeNull()
    expect(initialRecentCol.getAllByRole('button', { name: /recent-/ })).toHaveLength(2)

    // While no folder is selected, Pinned and Recent render BEFORE the directory tree input.
    const pickerInput = screen.getByLabelText('Folder path')
    expect(quick.compareDocumentPosition(pickerInput) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    // Pinned column is capped at QUICK_FOLDER_PREVIEW_LIMIT with a Show all toggle.
    const pinnedCol = within(screen.getByTestId('launcher-pinned-folders'))
    expect(pinnedCol.getAllByRole('button', { name: /pinned-/ })).toHaveLength(QUICK_FOLDER_PREVIEW_LIMIT)
    fireEvent.click(pinnedCol.getByRole('button', { name: `Show all (${pins.length})` }))
    expect(pinnedCol.getAllByRole('button', { name: /pinned-/ })).toHaveLength(pins.length)
    fireEvent.click(pinnedCol.getByRole('button', { name: 'Show fewer' }))
    expect(pinnedCol.getAllByRole('button', { name: /pinned-/ })).toHaveLength(QUICK_FOLDER_PREVIEW_LIMIT)

    // 1-click selects a pinned folder as primary, moves the quick-pick grid below the card, and highlights it active.
    fireEvent.click(pinnedCol.getByRole('button', { name: /pinned-1/ }))
    expect(launch.form.workingDir).toBe('/src/pinned-1')
    expect(launch.form.checkoutPinId).toBe('pin-1')
    const pinnedColAfter = within(screen.getByTestId('launcher-pinned-folders'))
    expect(pinnedColAfter.getByRole('button', { name: /pinned-1/ })).toHaveAttribute('data-active', 'true')

    // Opening Add folder keeps Pinned and Recent accessible so 1-click adds an extra directory.
    fireEvent.click(screen.getByRole('button', { name: 'Add folder' }))
    const recentCol = within(screen.getByTestId('launcher-recent-folders'))
    fireEvent.click(recentCol.getByRole('button', { name: /recent-2/ }))
    expect(launch.form.additionalDirs).toEqual(['/src/recent-2'])
  })

  it('switches Workers without confirmation when the folder is only auto-suggested and clears startupOptions', () => {
    const confirm = vi.fn()
    const binding = {
      ...testLaunch('agent', 'host', '/suggested'),
      confirm,
    }
    binding.edit({
      directoryChoice: 'suggested',
      startupOptions: { workspaceTrust: 'agent' },
    }, false)
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    let switchWorker!: (id: string) => void
    function Harness() {
      const dialog = useWorkerDialog({
        worker: { exact: false, preselectedWorkerId: 'host', defaultWorkingDir: '/suggested' },
      })
      const location = useLaunchLocation(binding, dialog)
      switchWorker = id => location.setWorkerId(id, () => true)
      return null
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <Harness />
      </WorkerRegistryProvider>
    ))
    switchWorker('other')
    expect(confirm).not.toHaveBeenCalled()
    expect(binding.form.workerId).toBe('other')
    expect(binding.form.startupOptions).toEqual({})

    // When directoryChoice is 'selected', switching Workers MUST ask for confirmation.
    binding.edit({ workingDir: '/explicit', directoryChoice: 'selected' })
    switchWorker('third')
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(binding.form.workerId).toBe('other')
  })

  it('hides redundant Choose folder button when picker is already open and trims whitespace from typed paths', () => {
    const launch = testLaunch('agent', 'host')
    render(() => (
      <LaunchDirectories
        binding={launch}
        location={{
          workerId: () => 'host',
          setLocation: (workingDir, patch) => launch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        additionalDirectoryCapability="supported"
      />
    ))
    // Picker is already inline when workingDir is empty — no redundant Choose folder button.
    expect(screen.queryByRole('button', { name: 'Choose folder' })).toBeNull()

    fireEvent.input(screen.getByLabelText('Folder path'), {
      target: { value: '  /repo/trimmed  ' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Use folder' }))
    expect(launch.form.workingDir).toBe('/repo/trimmed')
  })

  it('exposes primary-directory with data-full-path on the chip label and toggles Pinned/Recent between popover and inline', () => {
    const launch = {
      ...testLaunch('agent', 'host', '/work/leapmux-api'),
      pins: [
        {
          pinId: 'p1',
          path: '/work/leapmux-api',
          workerId: 'host',
          state: 'ready' as const,
        },
      ],
      recent: ['/work/other-repo'],
    }
    render(() => (
      <LaunchDirectories
        layout="chip"
        binding={launch}
        location={{
          workerId: () => 'host',
          setLocation: (workingDir, patch) => launch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        additionalDirectoryCapability="supported"
      />
    ))
    const primary = screen.getByTestId('primary-directory')
    expect(primary).toHaveTextContent('leapmux-api')
    expect(primary).toHaveAttribute('data-full-path', '/work/leapmux-api')
    const popover = screen.getByTestId('launcher-folder-popover')
    expect(popover.querySelector('[data-testid="launcher-quick-folders"]')).not.toBeNull()

    launch.edit({ workingDir: '' })
    expect(screen.queryByTestId('primary-directory')).toBeNull()
    expect(screen.queryByTestId('launcher-folder-popover')).toBeNull()
    expect(screen.getByTestId('launcher-quick-folders')).toBeInTheDocument()
  })

  it('resets initialGitMode and initialShell on Worker switch so untouched sticky-Git and Terminal drafts stay clean', () => {
    const confirm = vi.fn()
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }

    // 1. Sticky CreateWorktree on an untouched Agent draft: switching Workers resets initialGitMode too.
    const agentBinding = {
      ...testLaunch('agent', 'host', '/suggested'),
      confirm,
    }
    agentBinding.edit({
      directoryChoice: 'suggested',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'wt-1',
        worktreeBranchError: null,
        worktreeBaseBranch: 'main',
      },
      initialGitMode: GitMode.CreateWorktree,
    }, false)
    expect(agentBinding.draft.dirty).toBe(false)

    let switchAgentWorker!: (id: string) => void
    function AgentHarness() {
      const dialog = useWorkerDialog({
        worker: { exact: false, preselectedWorkerId: 'host', defaultWorkingDir: '/suggested' },
        ...(agentBinding.form.git
          ? {
              gitMode: { initialIntent: agentBinding.form.git },
            }
          : {}),
      })
      const location = useLaunchLocation(agentBinding, dialog)
      switchAgentWorker = id => location.setWorkerId(id, () => true)
      return null
    }
    const agentView = render(() => (
      <WorkerRegistryProvider registry={registry}>
        <AgentHarness />
      </WorkerRegistryProvider>
    ))
    switchAgentWorker('other')
    expect(confirm).not.toHaveBeenCalled()
    expect(agentBinding.form.initialGitMode).toBe(GitMode.Current)
    expect(agentBinding.draft.dirty).toBe(false)
    // A second Worker switch must NOT ask for confirmation either.
    switchAgentWorker('third')
    expect(confirm).not.toHaveBeenCalled()
    expect(agentBinding.form.workerId).toBe('third')
    agentView.unmount()

    // 2. Untouched Terminal draft with auto-loaded default shell: switching Workers clears initialShell.
    const termBinding = {
      ...testLaunch('terminal', 'host', '/suggested'),
      confirm,
    }
    termBinding.edit({ directoryChoice: 'suggested' }, false)
    termBinding.edit({ shell: '/bin/zsh' }, false)
    expect(termBinding.form.initialShell).toBe('/bin/zsh')
    expect(termBinding.draft.dirty).toBe(false)

    let switchTermWorker!: (id: string) => void
    function TermHarness() {
      const dialog = useWorkerDialog({
        worker: { exact: false, preselectedWorkerId: 'host', defaultWorkingDir: '/suggested' },
      })
      const location = useLaunchLocation(termBinding, dialog)
      switchTermWorker = id => location.setWorkerId(id, () => true)
      return null
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <TermHarness />
      </WorkerRegistryProvider>
    ))
    switchTermWorker('other')
    expect(termBinding.form.initialShell).toBeUndefined()
    // Worker B's auto-loaded default shell arrives and must keep the untouched draft clean.
    termBinding.edit({ shell: '/bin/bash' }, false)
    expect(termBinding.form.initialShell).toBe('/bin/bash')
    expect(termBinding.draft.dirty).toBe(false)
  })
})
