import type { AdditionalDirectoryCapability } from './LaunchDirectories'
import type { CheckoutLaunchBinding } from './useLauncher'
import type { StatFileResponse } from '~/generated/proto/leapmux/v1/file_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit, workerPrivate } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GetGitInfoResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { DeleteScratchFolderResponseSchema, ListScratchFoldersResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { GitMode } from '~/hooks/useGitModeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { resetBrowserStorageForTests, resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { splitPathTail, splitQuickFolderLabel } from '~/lib/paths'
import { rememberLastWorkerDirectory } from '~/lib/workerLaunchDirectory'
import { isDraftDirty } from '~/stores/draftTabs.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { breakpoints } from '~/styles/tokens'
import { deferred, settle } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { changeDirectories, LaunchDirectories, QUICK_FOLDER_PREVIEW_LIMIT, useLaunchLocation } from './LaunchDirectories'
import * as contextCss from './LauncherContextBar.css'

vi.mock('./DirectorySelector', () => ({
  DirectorySelector: (props: { fill?: boolean, shortcutActive?: () => boolean, state: { workingDir: () => string, setWorkingDir: (dir: string) => void } }) => (
    <input
      aria-label="Folder path"
      data-fill={props.fill ? 'true' : 'false'}
      data-has-shortcut-active={props.shortcutActive ? 'true' : 'false'}
      value={props.state.workingDir()}
      onInput={event => props.state.setWorkingDir(event.currentTarget.value)}
    />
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
    const binding = testLaunch('agent', 'host', '/primary')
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

  it('keeps grants on a capability change and switches to Scratch immediately with Undo toast when additional dirs are present', () => {
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const launch = testLaunch('agent', 'host')
    const [capability, setCapability] = createSignal<AdditionalDirectoryCapability>('supported')
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    function Harness() {
      const dialog = useWorkerDialog({
        worker: { exact: true, preselectedWorkerId: 'host', defaultWorkingDir: '' },
      })
      const location = useLaunchLocation(launch, dialog)
      return (
        <LaunchDirectories
          binding={launch}
          location={location}
          tree={createDirectoryTreeState()}
          repoGitStore={createRepoGitStore()}
          agent
          additionalDirectoryCapability={capability()}
        />
      )
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <Harness />
      </WorkerRegistryProvider>
    ))
    const useFolder = (path: string) => {
      fireEvent.input(screen.getByLabelText('Folder path'), {
        target: { value: path },
      })
      fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
    }
    useFolder('/a')
    fireEvent.click(screen.getByRole('button', { name: 'Add Folder' }))
    useFolder('/b')
    setCapability('unsupported')
    expect(screen.getByRole('button', { name: 'Add Folder' })).toBeDisabled()
    expect(screen.getByRole('alert')).toHaveTextContent('Choose another agent, or use only the primary folder.')
    expect(screen.getByTestId('primary-directory')).toHaveAttribute('data-full-path', '/a')
    expect(screen.getByTestId('additional-directory')).toHaveTextContent('/b')
    expect(screen.getByTestId('additional-directory')).toHaveAttribute('data-full-path', '/b')

    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Scratch Folder', hidden: true }))
    expect(launch.draft.scratch).toBe(true)
    expect(launch.form).toMatchObject({ workingDir: '', additionalDirs: [] })
    expect(screen.queryByTestId('primary-directory')).not.toBeInTheDocument()
    expect(screen.queryByTestId('additional-directory')).not.toBeInTheDocument()
    expect(infoToast).toHaveBeenCalledWith(
      'Switched to Scratch folder',
      expect.objectContaining({ label: 'Undo' }),
    )
    infoToast.mock.calls[0]![1]!.run()
    expect(launch.draft.scratch).toBe(false)
    expect(launch.form).toMatchObject({
      workingDir: '/a',
      additionalDirs: ['/b'],
    })
    expect(screen.getByTestId('additional-directory')).toHaveTextContent('/b')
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

  it('splits POSIX and Windows paths into exact prefix, separator, and tail segments without dropping characters', () => {
    const cases: [string, { prefix: string, sep: string, name: string }][] = [
      [
        '/Users/trustin/Workspaces/leapmux',
        { prefix: '/Users/trustin/Workspaces', sep: '/', name: 'leapmux' },
      ],
      [
        '/b',
        { prefix: '', sep: '/', name: 'b' },
      ],
      [
        '/',
        { prefix: '', sep: '', name: '/' },
      ],
      [
        '/foo/bar/',
        { prefix: '/foo', sep: '/', name: 'bar/' },
      ],
      [
        'C:\\src\\api',
        { prefix: 'C:\\src', sep: '\\', name: 'api' },
      ],
      [
        'C:\\',
        { prefix: '', sep: '', name: 'C:\\' },
      ],
      [
        'repo',
        { prefix: '', sep: '', name: 'repo' },
      ],
      [
        '',
        { prefix: '', sep: '', name: '' },
      ],
    ]
    for (const [input, expected] of cases) {
      const result = splitPathTail(input)
      expect(result).toEqual(expected)
      expect(result.prefix + result.sep + result.name).toBe(input)
    }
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
    fireEvent.click(pinnedCol.getByRole('button', { name: `Show All (${pins.length})` }))
    expect(pinnedCol.getAllByRole('button', { name: /pinned-/ })).toHaveLength(pins.length)
    fireEvent.click(pinnedCol.getByRole('button', { name: 'Show Fewer' }))
    expect(pinnedCol.getAllByRole('button', { name: /pinned-/ })).toHaveLength(QUICK_FOLDER_PREVIEW_LIMIT)

    // 1-click selects a pinned folder as primary, moves quick folders into the folder popover, and highlights it active.
    fireEvent.click(pinnedCol.getByRole('button', { name: /pinned-1/ }))
    expect(launch.form.workingDir).toBe('/src/pinned-1')
    expect(launch.form.checkoutPinId).toBe('pin-1')
    const popoverPinnedCol = within(screen.getByTestId('launcher-folder-popover'))
    expect(popoverPinnedCol.getByRole('button', { name: /pinned-1/, hidden: true })).toHaveAttribute('data-active', 'true')

    // Opening Add Folder keeps Pinned and Recent accessible inline so 1-click adds an extra directory.
    fireEvent.click(screen.getByRole('button', { name: 'Add Folder' }))
    const recentCols = screen.getAllByTestId('launcher-recent-folders')
    const inlineRecentCol = within(recentCols[recentCols.length - 1]!)
    fireEvent.click(inlineRecentCol.getByRole('button', { name: /recent-2/ }))
    expect(launch.form.additionalDirs).toEqual(['/src/recent-2'])
  })

  it('switches Workers without confirmation and preserves per-Worker state across round-trip switches', () => {
    const binding = testLaunch('agent', 'host', '/explicit')
    binding.edit({
      directoryChoice: 'selected',
      checkoutPinId: 'pin-host',
      additionalDirs: ['/extra-host'],
      provider: AgentProvider.CLAUDE_CODE,
      lastProvider: AgentProvider.CLAUDE_CODE,
      options: { model: 'sonnet' },
      startupOptions: { workspaceTrust: 'agent' },
      resume: 'sess-123',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat-host',
        worktreeBranchError: null,
        worktreeBaseBranch: 'main',
      },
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
        worker: { exact: true, preselectedWorkerId: 'host', defaultWorkingDir: '/explicit' },
        gitMode: { initialIntent: binding.form.git! },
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
    expect(binding.form).toMatchObject({
      workerId: 'other',
      additionalDirs: [],
      checkoutPinId: '',
      options: {},
      startupOptions: {},
      resume: '',
    })
    expect(binding.form.provider).toBeUndefined()
    expect(binding.form.git?.mode ?? GitMode.Current).toBe(GitMode.Current)

    // Returning to 'host' restores all worker-scoped state without loss.
    switchWorker('host')
    expect(binding.form).toMatchObject({
      workerId: 'host',
      workingDir: '/explicit',
      directoryChoice: 'selected',
      checkoutPinId: 'pin-host',
      additionalDirs: ['/extra-host'],
      provider: AgentProvider.CLAUDE_CODE,
      lastProvider: AgentProvider.CLAUDE_CODE,
      options: { model: 'sonnet' },
      startupOptions: { workspaceTrust: 'agent' },
      resume: 'sess-123',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'feat-host',
        worktreeBaseBranch: 'main',
      },
    })
  })

  it('hides redundant Choose Folder button when picker is already open and trims whitespace from typed paths', () => {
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
    // Picker is already inline when workingDir is empty — no redundant Choose Folder button.
    expect(screen.queryByRole('button', { name: 'Choose Folder' })).toBeNull()

    fireEvent.input(screen.getByLabelText('Folder path'), {
      target: { value: '  /repo/trimmed  ' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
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
    const agentBinding = testLaunch('agent', 'host', '/suggested')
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
    expect(isDraftDirty(agentBinding.draft)).toBe(false)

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
    expect(agentBinding.form.initialGitMode).toBe(GitMode.Current)
    expect(isDraftDirty(agentBinding.draft)).toBe(false)
    switchAgentWorker('third')
    expect(agentBinding.form.workerId).toBe('third')
    agentView.unmount()

    // 2. Untouched Terminal draft with auto-loaded default shell: switching Workers clears initialShell.
    const termBinding = testLaunch('terminal', 'host', '/suggested')
    termBinding.edit({ directoryChoice: 'suggested' }, false)
    termBinding.edit({ shell: '/bin/zsh' }, false)
    expect(termBinding.form.initialShell).toBe('/bin/zsh')
    expect(isDraftDirty(termBinding.draft)).toBe(false)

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
    expect(isDraftDirty(termBinding.draft)).toBe(false)
  })

  it('clears an unavailable checkoutPinId when the user re-selects the same folder without a pin', () => {
    const launch = {
      ...testLaunch('agent', 'host', '/work/repo'),
      isPinReady: () => false,
    }
    launch.edit({ checkoutPinId: 'stale-pin' }, false)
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
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(screen.getByRole('button', { name: 'Use Folder' }))
    expect(launch.form.workingDir).toBe('/work/repo')
    expect(launch.form.checkoutPinId).toBe('')
  })

  it('ignores a Scratch Undo callback after the launcher unmounts or leaves editing', () => {
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const [editing, setEditing] = createSignal(true)
    const launch = {
      ...testLaunch('agent', 'host', '/work/repo'),
      isEditing: editing,
    }
    launch.edit({
      directoryChoice: 'selected',
      additionalDirs: ['/extra'],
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
    function Harness() {
      const dialog = useWorkerDialog({
        worker: { exact: true, preselectedWorkerId: 'host', defaultWorkingDir: '/work/repo' },
      })
      const location = useLaunchLocation(launch, dialog)
      return (
        <LaunchDirectories
          binding={launch}
          location={location}
          tree={createDirectoryTreeState()}
          repoGitStore={createRepoGitStore()}
          agent
          additionalDirectoryCapability="supported"
        />
      )
    }
    const view = render(() => (
      <WorkerRegistryProvider registry={registry}>
        <Harness />
      </WorkerRegistryProvider>
    ))
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Scratch Folder', hidden: true }))
    expect(launch.draft.scratch).toBe(true)
    expect(infoToast).toHaveBeenCalledOnce()
    const undo = infoToast.mock.calls[0]![1]!.run

    setEditing(false)
    undo()
    expect(launch.draft.scratch).toBe(true)
    expect(launch.form.workingDir).toBe('')

    setEditing(true)
    view.unmount()
    undo()
    expect(launch.draft.scratch).toBe(true)
    expect(launch.form.workingDir).toBe('')
  })

  it('resets cross-Worker checkoutPinId and git state when fixedWorkerId changes externally', () => {
    const binding = testLaunch('agent', 'w-source', '/source-repo')
    const [fixedWorker, setFixedWorker] = createSignal<string | undefined>(undefined)
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    let location!: ReturnType<typeof useLaunchLocation>
    function Harness() {
      const dialog = useWorkerDialog({
        worker: {
          exact: true,
          fixedWorkerId: fixedWorker,
          preselectedWorkerId: 'w-source',
          defaultWorkingDir: '/source-repo',
        },
      })
      location = useLaunchLocation(binding, dialog)
      return null
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <Harness />
      </WorkerRegistryProvider>
    ))
    location.setWorkerId('w-other', () => true)
    location.setLocation('/other-repo', { checkoutPinId: 'pin-other' })
    binding.edit({
      git: {
        mode: GitMode.CreateBranch,
        createBranch: 'feat-other',
        createBranchError: null,
        createBranchBase: 'refs/heads/main',
      },
    })
    expect(binding.form.workerId).toBe('w-other')
    expect(binding.form.checkoutPinId).toBe('pin-other')

    setFixedWorker('w-source')
    expect(binding.form.workerId).toBe('w-source')
    expect(binding.form.workingDir).toBe('/source-repo')
    expect(binding.form.checkoutPinId).toBe('')
    expect(binding.form.git?.mode ?? GitMode.Current).toBe(GitMode.Current)
  })

  it('retries failed Scratch inventory loads when refreshScratchRef is called', async () => {
    using listScratch = vi.spyOn(workerPrivate, 'listScratchFolders')
      .mockRejectedValueOnce(new Error('worker busy'))
      .mockResolvedValueOnce(create(ListScratchFoldersResponseSchema, { folders: [] }))

    const launch = testLaunch('agent', 'host', '/work/repo')
    let refreshScratch: (() => Promise<void>) | undefined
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
        refreshScratchRef={(fn) => { refreshScratch = fn }}
      />
    ))

    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Previous Scratch Folders', hidden: true }))
    await waitFor(() => expect(listScratch).toHaveBeenCalledTimes(1))

    // Initial load failed (error set, inventory still undefined); refreshScratchRef must retry it.
    await refreshScratch?.()
    expect(listScratch).toHaveBeenCalledTimes(2)
  })

  function renderScratchHost(launch: CheckoutLaunchBinding) {
    render(() => (
      <LaunchDirectories
        binding={launch}
        location={{
          workerId: () => 'host',
          // A chosen folder ends Scratch, as in useLaunchLocation.
          setLocation: (workingDir, patch) => {
            launch.setScratch(false)
            launch.edit({ workingDir, directoryChoice: 'selected', ...patch })
          },
          restoreLocation: vi.fn(),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent={launch.mode === 'agent'}
      />
    ))
  }

  it.each(['agent', 'terminal'] as const)('turns the scratch folder on and off for a new %s with one button', (mode) => {
    using _toast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const launch: CheckoutLaunchBinding = mode === 'agent'
      ? testLaunch('agent', 'host', '/work/repo')
      : testLaunch('terminal', 'host', '/work/repo')
    renderScratchHost(launch)
    const button = screen.getByTestId('launcher-scratch')
    expect(button).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(button)
    expect(launch.draft.scratch).toBe(true)
    expect(launch.form.workingDir).toBe('')
    expect(screen.getByTestId('launcher-scratch')).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(screen.getByTestId('launcher-scratch'))
    expect(launch.draft.scratch).toBe(false)
    // The launcher suggests a folder again, as it does for a new draft.
    expect(launch.form.directoryChoice).toBe('suggested')
  })

  it('says Scratch once, and keeps the folder menu beside it', () => {
    using _toast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const launch = testLaunch('agent', 'host', '/work/repo')
    renderScratchHost(launch)
    const menu = screen.getByTestId('choose-primary')
    expect(menu).toHaveTextContent('repo')
    expect(screen.getAllByText('Scratch', { exact: true })).toHaveLength(1)

    fireEvent.click(screen.getByTestId('launcher-scratch'))
    expect(screen.getAllByText('Scratch', { exact: true })).toHaveLength(1)
    // The same button stays, so it keeps the focus and an open menu. Now it has only its icon.
    expect(screen.getByTestId('choose-primary')).toBe(menu)
    expect(menu.textContent).toBe('')
    expect(menu).toHaveAccessibleName('Choose Folder')

    fireEvent.click(menu)
    fireEvent.input(screen.getByLabelText('Folder path'), { target: { value: '/work/other' } })
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Folder', hidden: true }))
    expect(launch.form.workingDir).toBe('/work/other')
    expect(screen.getByTestId('choose-primary')).toHaveTextContent('other')
    expect(screen.getByTestId('launcher-scratch')).toHaveAttribute('aria-pressed', 'false')
  })

  it('keeps the folder chip and Add Folder joined in one chipItem while separating unselected Scratch into its own chipItem', () => {
    const launch = testLaunch('agent', 'host', '/work/repo')
    renderScratchHost(launch)
    const primary = screen.getByTestId('choose-primary')
    const addFolder = screen.getByRole('button', { name: 'Add Folder' })
    const scratchBtn = screen.getByTestId('launcher-scratch')

    const primaryItem = primary.closest(`.${contextCss.chipItem}`)
    const addFolderItem = addFolder.closest(`.${contextCss.chipItem}`)
    const scratchItem = scratchBtn.closest(`.${contextCss.chipItem}`)

    expect(primaryItem).not.toBeNull()
    expect(addFolderItem).toBe(primaryItem)
    expect(scratchItem).not.toBeNull()
    expect(scratchItem).not.toBe(primaryItem)
    expect(primary).toHaveClass(contextCss.chipJoinedStart)
    expect(addFolder).toHaveClass(contextCss.chipIconAddon)
  })

  it('hides Add Folder in Scratch mode even when workingDir is non-empty and joins Scratch with the folder menu', () => {
    const launch = testLaunch('agent', 'host', '/work/repo')
    launch.setScratch(true)
    renderScratchHost(launch)

    expect(screen.queryByRole('button', { name: 'Add Folder' })).toBeNull()

    const primary = screen.getByTestId('choose-primary')
    const scratchBtn = screen.getByTestId('launcher-scratch')
    const primaryItem = primary.closest(`.${contextCss.chipItem}`)
    const scratchItem = scratchBtn.closest(`.${contextCss.chipItem}`)

    expect(primaryItem).not.toBeNull()
    expect(scratchItem).toBe(primaryItem)
    expect(scratchBtn).toHaveClass(contextCss.chipJoinedStart)
    expect(primary).toHaveClass(contextCss.chipScratchMenu)
  })

  describe('a previous scratch folder', () => {
    const DAY_MS = 24 * 60 * 60 * 1000
    const folders = ['old', 'older'].map((id, i) => ({
      scratchId: id,
      path: `/data/scratch/${id}`,
      createdAt: new Date(Date.now() - (i + 2) * DAY_MS - 1000).toISOString(),
    }))

    async function openInventory(launch: CheckoutLaunchBinding = testLaunch('terminal', 'host', '/work/repo')) {
      const list = vi.spyOn(workerPrivate, 'listScratchFolders').mockResolvedValue(create(ListScratchFoldersResponseSchema, { folders }))
      const remove = vi.spyOn(workerPrivate, 'deleteScratchFolder')
      renderScratchHost(launch)
      fireEvent.click(screen.getByTestId('choose-primary'))
      fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Previous Scratch Folders', hidden: true }))
      await screen.findByRole('button', { name: 'Delete /data/scratch/old' })
      return { launch, list, remove }
    }

    async function confirmDelete() {
      const dialog = await screen.findByRole('dialog')
      fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
      fireEvent.click(await within(dialog).findByRole('button', { name: 'Confirm?' }))
    }

    afterEach(() => {
      vi.restoreAllMocks()
    })

    it('shows its age', async () => {
      await openInventory()
      expect(screen.getByText('2d ago', { exact: false })).toBeInTheDocument()
      expect(screen.getByText('3d ago', { exact: false })).toBeInTheDocument()
    })

    it('stays when the user cancels the confirmation', async () => {
      const { remove } = await openInventory()
      fireEvent.click(screen.getByRole('button', { name: 'Delete /data/scratch/old' }))
      const dialog = await screen.findByRole('dialog')
      expect(dialog).toHaveTextContent('This deletes every file in the folder. You cannot undo it.')
      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      expect(remove).not.toHaveBeenCalled()
      expect(screen.getByRole('button', { name: 'Delete /data/scratch/old' })).toBeInTheDocument()
    })

    it('is deleted alone after the confirmation', async () => {
      const { remove, launch } = await openInventory()
      remove.mockResolvedValue(create(DeleteScratchFolderResponseSchema))
      fireEvent.click(screen.getByRole('button', { name: 'Delete /data/scratch/old' }))
      await confirmDelete()
      await waitFor(() => expect(screen.queryByRole('button', { name: 'Delete /data/scratch/old' })).toBeNull())
      expect(remove).toHaveBeenCalledExactlyOnceWith('host', { scratchId: 'old' }, expect.anything())
      expect(screen.getByRole('button', { name: 'Delete /data/scratch/older' })).toBeInTheDocument()
      expect(launch.form.workingDir).toBe('/work/repo')
    })

    it('leaves the launcher when the launcher uses it', async () => {
      const launch = testLaunch('terminal', 'host', '/data/scratch/old')
      launch.edit({ directoryChoice: 'retained' }, false)
      const { remove } = await openInventory(launch)
      remove.mockResolvedValue(create(DeleteScratchFolderResponseSchema))
      fireEvent.click(screen.getByRole('button', { name: 'Delete /data/scratch/old' }))
      await confirmDelete()
      await waitFor(() => expect(launch.form.workingDir).toBe(''))
      expect(launch.form.directoryChoice).toBe('suggested')
    })

    it('stays with the reason when the Worker refuses', async () => {
      const { remove } = await openInventory()
      remove.mockRejectedValue(new Error('a tab uses this folder'))
      fireEvent.click(screen.getByRole('button', { name: 'Delete /data/scratch/old' }))
      await confirmDelete()
      await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('a tab uses this folder'))
      expect(screen.getByRole('button', { name: 'Delete /data/scratch/old' })).toBeEnabled()
    })
  })

  it('switches to remembered directory or Worker homeDir on Worker switch and restores in-session pick on return', () => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('launch-dir-user')
    rememberLastWorkerDirectory('w-remembered', '/srv/remembered-repo')
    using homeSpy = vi.spyOn(workerInfoStore, 'getHomeDir').mockImplementation((id: string) => {
      if (id === 'w-home')
        return '/home/worker-user'
      if (id === 'w-remembered')
        return '/home/remembered-user'
      return '/home/first-user'
    })
    const binding = testLaunch('agent', 'w-first', '')
    binding.edit({ directoryChoice: 'suggested' }, false)
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    let location!: ReturnType<typeof useLaunchLocation>
    function Harness() {
      const dialog = useWorkerDialog({
        worker: {
          exact: true,
          preselectedWorkerId: 'w-first',
          defaultWorkingDir: '',
          suggestDefaultDir: () => binding.form.directoryChoice === 'suggested' && !binding.draft.scratch,
        },
      })
      location = useLaunchLocation(binding, dialog)
      return null
    }
    try {
      render(() => (
        <WorkerRegistryProvider registry={registry}>
          <Harness />
        </WorkerRegistryProvider>
      ))
      // No remembered folder for w-first -> defaults to w-first's home directory.
      expect(binding.form.workingDir).toBe('/home/first-user')
      expect(homeSpy).toHaveBeenCalled()

      // Switch to w-remembered -> picks its remembered directory instead of w-first's path.
      location.setWorkerId('w-remembered', () => true)
      expect(binding.form.workerId).toBe('w-remembered')
      expect(binding.form.workingDir).toBe('/srv/remembered-repo')

      // Switch to w-home (no remembered directory) -> picks w-home's home directory.
      location.setWorkerId('w-home', () => true)
      expect(binding.form.workerId).toBe('w-home')
      expect(binding.form.workingDir).toBe('/home/worker-user')

      // Pick a custom folder on w-home, switch away, and switch back -> restores custom pick immediately.
      location.setLocation('/home/worker-user/project')
      location.setWorkerId('w-remembered', () => true)
      expect(binding.form.workerId).toBe('w-remembered')
      expect(binding.form.workingDir).toBe('/srv/remembered-repo')

      location.setWorkerId('w-home', () => true)
      expect(binding.form.workerId).toBe('w-home')
      expect(binding.form.workingDir).toBe('/home/worker-user/project')
    }
    finally {
      resetStorageAccountForTests()
    }
  })

  describe('fallback of a suggested folder', () => {
    const HOMES: Record<string, string> = { laptop: '/home/laptop', server: '/home/server' }

    function renderSuggested(options: {
      folders: readonly string[]
      online?: readonly string[]
      workingDir?: string
      patch?: Parameters<ReturnType<typeof testLaunch<'agent'>>['edit']>[0]
      isFolderPending?: () => boolean
      statFile?: (workerId: string, request: { path?: string }) => Promise<StatFileResponse>
    }) {
      const statFile = vi.spyOn(workerFile, 'statFile').mockImplementation(options.statFile ?? (async (_workerId, { path = '' }) => {
        if (options.folders.includes(path)) {
          return create(StatFileResponseSchema, {
            info: { isDir: true },
          })
        }
        throw new ChannelError('rpc', 'file not found', { code: Code.NotFound })
      }))
      vi.spyOn(workerInfoStore, 'getHomeDir').mockImplementation(id => HOMES[id] ?? '')
      vi.spyOn(workerInfoStore, 'fetchWorkerInfo').mockResolvedValue(null)
      vi.spyOn(workerGit, 'getGitInfo').mockResolvedValue(create(GetGitInfoResponseSchema))
      const workers = (options.online ?? ['laptop']).map(id => create(WorkerSchema, { id, online: true }))
      const registry = {
        workers: () => workers,
        sshGatewayWorkers: () => [],
        loaded: () => true,
        error: () => null,
        refetch: vi.fn(),
        openRegisterWorker: vi.fn(),
        openConnectSsh: vi.fn(),
      }
      const binding = {
        ...testLaunch('agent', 'laptop', options.workingDir ?? '/repo-worktrees/feature'),
        ...(options.isFolderPending
          ? { isFolderPending: options.isFolderPending }
          : {}),
      }
      if (options.patch)
        binding.edit(options.patch, false)
      function Harness() {
        const dialog = useWorkerDialog({
          worker: {
            exact: binding.form.directoryChoice !== 'suggested',
            preselectedWorkerId: binding.form.workerId,
            defaultWorkingDir: binding.form.workingDir,
            suggestDefaultDir: () => binding.form.directoryChoice === 'suggested',
            readSessionDir: id => binding.form.stateByWorker[id]?.workingDir,
          },
        })
        useLaunchLocation(binding, dialog)
        return null
      }
      render(() => (
        <WorkerRegistryProvider registry={registry}>
          <Harness />
        </WorkerRegistryProvider>
      ))
      return { binding, statFile }
    }

    beforeEach(() => {
      resetBrowserStorageForTests()
      setStorageAccountForTests('launch-fallback-user')
    })
    afterEach(() => {
      cleanup()
      vi.restoreAllMocks()
      resetStorageAccountForTests()
    })

    it('keeps a folder that exists', async () => {
      rememberLastWorkerDirectory('laptop', '/remembered')
      const { binding, statFile } = renderSuggested({
        folders: ['/repo-worktrees/feature', '/remembered'],
      })
      await settle()
      expect(statFile).toHaveBeenCalledExactlyOnceWith('laptop', { path: '/repo-worktrees/feature' }, {
        signal: expect.any(AbortSignal),
      })
      expect(binding.form).toMatchObject({
        workerId: 'laptop',
        workingDir: '/repo-worktrees/feature',
        directoryChoice: 'suggested',
        error: '',
      })
    })

    it('replaces a folder that is gone with the remembered folder', async () => {
      rememberLastWorkerDirectory('laptop', '/remembered')
      const { binding } = renderSuggested({
        folders: ['/remembered'],
      })
      await waitFor(() => expect(binding.form.workingDir).toBe('/remembered'))
      await settle()
      expect(binding.form).toMatchObject({
        workerId: 'laptop',
        workingDir: '/remembered',
        directoryChoice: 'suggested',
        error: '',
      })
      expect(isDraftDirty(binding.draft)).toBe(false)
    })

    it('uses the home folder when the remembered folder is gone too', async () => {
      rememberLastWorkerDirectory('laptop', '/repo-worktrees/feature')
      const { binding } = renderSuggested({
        folders: ['/home/laptop'],
      })
      await waitFor(() => expect(binding.form.workingDir).toBe('/home/laptop'))
    })

    it('stops at the home folder', async () => {
      const { binding, statFile } = renderSuggested({ folders: [] })
      await waitFor(() => expect(binding.form.workingDir).toBe('/home/laptop'))
      await settle()
      expect(binding.form.workingDir).toBe('/home/laptop')
      expect(statFile).toHaveBeenCalledTimes(2)
    })

    it('uses the remembered folder of an online machine when the machine of the tab is offline', async () => {
      rememberLastWorkerDirectory('laptop', '/repo')
      rememberLastWorkerDirectory('server', '/srv/app')
      const { binding } = renderSuggested({
        folders: ['/srv/app'],
        online: ['server'],
      })
      await settle()
      expect(binding.form).toMatchObject({
        workerId: 'server',
        workingDir: '/srv/app',
        directoryChoice: 'suggested',
        error: '',
      })
    })

    it('never replaces a folder that the user or a menu chose', async () => {
      rememberLastWorkerDirectory('laptop', '/remembered')
      const { binding, statFile } = renderSuggested({
        folders: ['/remembered'],
        patch: { directoryChoice: 'selected' },
      })
      await settle()
      expect(statFile).not.toHaveBeenCalled()
      expect(binding.form.workingDir).toBe('/repo-worktrees/feature')
    })

    it('waits for a worktree that a starting tab creates', async () => {
      rememberLastWorkerDirectory('laptop', '/remembered')
      const folders = ['/remembered']
      const [pending, setPending] = createSignal(true)
      const { binding, statFile } = renderSuggested({ folders, isFolderPending: pending })
      await settle()
      expect(statFile).not.toHaveBeenCalled()
      expect(binding.form.workingDir).toBe('/repo-worktrees/feature')
      folders.push('/repo-worktrees/feature')
      setPending(false)
      await settle()
      expect(statFile).toHaveBeenCalledOnce()
      expect(binding.form.workingDir).toBe('/repo-worktrees/feature')
    })

    it('ignores an answer that arrives after the user picked a folder', async () => {
      rememberLastWorkerDirectory('laptop', '/remembered')
      const held = deferred<StatFileResponse>()
      const { binding } = renderSuggested({
        folders: [],
        statFile: () => held.promise,
      })
      binding.edit({ workingDir: '/picked', directoryChoice: 'selected' })
      held.reject(new ChannelError('rpc', 'file not found', { code: Code.NotFound }))
      await settle()
      expect(binding.form.workingDir).toBe('/picked')
    })
  })

  it('switches to Scratch without an Undo toast when only a single folder is selected', () => {
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const launch = testLaunch('agent', 'host', '/home/worker-user')
    launch.edit({ directoryChoice: 'selected' }, false)
    render(() => (
      <LaunchDirectories
        binding={launch}
        location={{
          workerId: () => 'host',
          setLocation: (workingDir, patch) => launch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
          restoreLocation: vi.fn(),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        additionalDirectoryCapability="supported"
      />
    ))
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Scratch Folder', hidden: true }))
    expect(infoToast).not.toHaveBeenCalled()
    expect(launch.draft.scratch).toBe(true)
    expect(launch.form.workingDir).toBe('')
  })

  it('replaces a retained Scratch folder immediately via Scratch button or Worker switch and restores it on return', () => {
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(() => {})
    const launch = testLaunch('agent', 'host', '/scratch/retained-1')
    launch.edit({ directoryChoice: 'retained' }, false)

    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    let location!: ReturnType<typeof useLaunchLocation>
    function Harness() {
      const dialog = useWorkerDialog({
        worker: { exact: true, preselectedWorkerId: 'host', defaultWorkingDir: '/scratch/retained-1' },
      })
      location = useLaunchLocation(launch, dialog)
      return (
        <LaunchDirectories
          binding={launch}
          location={location}
          tree={createDirectoryTreeState()}
          repoGitStore={createRepoGitStore()}
          agent
          additionalDirectoryCapability="supported"
        />
      )
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <Harness />
      </WorkerRegistryProvider>
    ))

    // Switching Workers preserves the retained Scratch folder for the original Worker.
    location.setWorkerId('other-worker', () => true)
    expect(launch.form.workerId).toBe('other-worker')
    location.setWorkerId('host', () => true)
    expect(launch.form.workerId).toBe('host')
    expect(launch.form.workingDir).toBe('/scratch/retained-1')
    expect(launch.form.directoryChoice).toBe('retained')

    // Clicking "Use Scratch folder" switches immediately without a modal or toast (no extra dirs/custom git).
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Scratch Folder', hidden: true }))
    expect(launch.draft.scratch).toBe(true)
    expect(launch.form.workingDir).toBe('')
    expect(infoToast).not.toHaveBeenCalled()
  })

  // **+ Scratch** chooses Scratch before the user chooses the Worker.
  it.each(['agent', 'terminal'] as const)('keeps Scratch on for a new %s when the user chooses another Worker', (mode) => {
    const launch: CheckoutLaunchBinding = mode === 'agent'
      ? testLaunch('agent', 'host', '')
      : testLaunch('terminal', 'host', '')
    launch.setScratch(true)
    rememberLastWorkerDirectory('other-worker', '/work/last')
    let location!: ReturnType<typeof useLaunchLocation>
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    function Harness() {
      location = useLaunchLocation(launch, useWorkerDialog({ worker: { exact: true, preselectedWorkerId: 'host' } }))
      return null
    }
    render(() => <WorkerRegistryProvider registry={registry}><Harness /></WorkerRegistryProvider>)
    location.setWorkerId('other-worker', () => true)
    expect(launch.form).toMatchObject({ workerId: 'other-worker', workingDir: '' })
    expect(launch.draft.scratch).toBe(true)

    // The choice for a Worker returns with that Worker.
    launch.setScratch(false)
    launch.edit({ workingDir: '/work/chosen', directoryChoice: 'selected' })
    location.setWorkerId('host', () => true)
    expect(launch.draft.scratch).toBe(true)
    location.setWorkerId('other-worker', () => true)
    expect(launch.draft.scratch).toBe(false)
    expect(launch.form.workingDir).toBe('/work/chosen')
  })

  it('preserves Terminal per-Worker state across switches and offers Undo when Scratch clears custom Git options', () => {
    const dismissToast = vi.fn()
    using infoToast = vi.spyOn(toast, 'showInfoToast').mockReturnValue(dismissToast)
    const registry = {
      workers: () => [],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn(),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }

    // 1. Terminal per-Worker state round-trip.
    const termBinding = testLaunch('terminal', 'w-a', '/term-a')
    termBinding.edit({
      directoryChoice: 'selected',
      shell: '/bin/fish',
      shellStartDir: '/term-a/sub',
      git: {
        mode: GitMode.CreateBranch,
        createBranch: 'feat-term',
        createBranchError: null,
        createBranchBase: 'main',
      },
    }, false)
    let switchTermWorker!: (id: string) => void
    function TermHarness() {
      const dialog = useWorkerDialog({
        worker: { exact: true, preselectedWorkerId: 'w-a', defaultWorkingDir: '/term-a' },
        gitMode: { initialIntent: termBinding.form.git! },
      })
      const location = useLaunchLocation(termBinding, dialog)
      switchTermWorker = id => location.setWorkerId(id, () => true)
      return null
    }
    const termView = render(() => (
      <WorkerRegistryProvider registry={registry}>
        <TermHarness />
      </WorkerRegistryProvider>
    ))
    switchTermWorker('w-b')
    expect(termBinding.form).toMatchObject({ workerId: 'w-b', shell: '', shellStartDir: '' })
    switchTermWorker('w-a')
    expect(termBinding.form).toMatchObject({
      workerId: 'w-a',
      workingDir: '/term-a',
      shell: '/bin/fish',
      shellStartDir: '/term-a/sub',
      git: {
        mode: GitMode.CreateBranch,
        createBranch: 'feat-term',
        createBranchBase: 'main',
      },
    })
    termView.unmount()

    // 2. Agent Scratch switch with custom Git (no additionalDirs) offers Undo and dismisses toast on Worker switch.
    const agentBinding = testLaunch('agent', 'w-a', '/repo-a')
    agentBinding.edit({
      directoryChoice: 'selected',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'wt-custom',
        worktreeBranchError: null,
        worktreeBaseBranch: 'main',
      },
    }, false)
    let agentLocation!: ReturnType<typeof useLaunchLocation>
    function AgentHarness() {
      const dialog = useWorkerDialog({
        worker: { exact: true, preselectedWorkerId: 'w-a', defaultWorkingDir: '/repo-a' },
        gitMode: { initialIntent: agentBinding.form.git! },
      })
      agentLocation = useLaunchLocation(agentBinding, dialog)
      return (
        <LaunchDirectories
          binding={agentBinding}
          location={agentLocation}
          tree={createDirectoryTreeState()}
          repoGitStore={createRepoGitStore()}
          agent
          additionalDirectoryCapability="supported"
        />
      )
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <AgentHarness />
      </WorkerRegistryProvider>
    ))
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Scratch Folder', hidden: true }))
    expect(agentBinding.draft.scratch).toBe(true)
    expect(infoToast).toHaveBeenCalledWith('Switched to Scratch folder', expect.objectContaining({ label: 'Undo' }))

    // Undo restores custom Git mode and primary folder.
    infoToast.mock.calls[0]![1]!.run()
    expect(agentBinding.draft.scratch).toBe(false)
    expect(agentBinding.form).toMatchObject({
      workingDir: '/repo-a',
      git: {
        mode: GitMode.CreateWorktree,
        worktreeBranch: 'wt-custom',
        worktreeBaseBranch: 'main',
      },
    })

    // Switching Workers dismisses any active Scratch Undo toast and guards against stale Undo execution.
    fireEvent.click(screen.getByTestId('choose-primary'))
    fireEvent.click(within(screen.getByTestId('launcher-folder-popover')).getByRole('button', { name: 'Use Scratch Folder', hidden: true }))
    const staleUndo = infoToast.mock.calls[1]![1]!.run
    agentLocation.setWorkerId('w-b', () => true)
    expect(dismissToast).toHaveBeenCalled()
    staleUndo()
    expect(agentBinding.form.workerId).toBe('w-b')
    expect(agentBinding.form.workingDir).not.toBe('/repo-a')
  })

  it('closes the folder picker and discards an unconfirmed typed path when switching Workers', () => {
    const launch = testLaunch('terminal', 'w-a', '/home/a')
    launch.edit({ directoryChoice: 'suggested' }, false)
    const [activeWorkerId, setActiveWorkerId] = createSignal('w-a')
    render(() => (
      <LaunchDirectories
        binding={launch}
        location={{
          workerId: activeWorkerId,
          setLocation: (workingDir, patch) => launch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
      />
    ))

    fireEvent.click(screen.getByTestId('choose-primary'))
    const input = screen.getByLabelText('Folder path') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: '/unconfirmed/typed/path' },
    })
    expect(input.value).toBe('/unconfirmed/typed/path')

    // Switch Workers: picker closes and unconfirmed input is discarded.
    launch.edit({ workerId: 'w-b', workingDir: '/home/b', directoryChoice: 'suggested' }, false)
    setActiveWorkerId('w-b')
    expect(screen.queryByLabelText('Folder path')).toBeNull()

    // Reopening the picker shows the new Worker's path, not the old typed value.
    fireEvent.click(screen.getByTestId('choose-primary'))
    const reopened = screen.getByLabelText('Folder path') as HTMLInputElement
    expect(reopened.value).toBe('/home/b')
  })

  it('uses the wide two-pane desktop popover when quick folders exist and single-pane fill mode otherwise', () => {
    const launchWithQuick = {
      ...testLaunch('agent', 'host', '/work/primary'),
      pins: [
        {
          workerId: 'host',
          pinId: 'pin-1',
          path: '/work/primary',
          state: 'ready' as const,
        },
      ],
      recent: [
        '/work/extra',
      ],
    }
    launchWithQuick.edit({
      additionalDirs: ['/work/extra'],
    }, false)
    const { unmount } = render(() => (
      <LaunchDirectories
        binding={launchWithQuick}
        location={{
          workerId: () => 'host',
          setLocation: (workingDir, patch) => launchWithQuick.edit({ workingDir, directoryChoice: 'selected', ...patch }),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        additionalDirectoryCapability="supported"
      />
    ))

    const widePopover = screen.getByTestId('launcher-folder-popover')
    expect(widePopover).toHaveClass(contextCss.folderPopoverWide)
    fireEvent.click(screen.getByTestId('choose-primary'))
    const desktopInput = within(widePopover).getByLabelText('Folder path')
    expect(desktopInput).toHaveAttribute('data-fill', 'true')
    expect(desktopInput).toHaveAttribute('data-has-shortcut-active', 'true')

    // Picking a folder that is already in additionalDirs surfaces the alert inside the open popover.
    fireEvent.click(within(widePopover).getByRole('button', { name: /extra/, hidden: true }))
    expect(within(widePopover).getByRole('alert', { hidden: true })).toHaveTextContent('Choose each folder only once.')
    expect(screen.getAllByRole('alert', { hidden: true })).toHaveLength(1)

    // Opening Add Folder with quick folders uses the inline split (fill=true) and reports duplicates in attachedPanel.
    fireEvent.click(screen.getByRole('button', { name: 'Add Folder' }))
    const extraInputs = screen.getAllByLabelText('Folder path')
    expect(extraInputs[extraInputs.length - 1]).toHaveAttribute('data-fill', 'true')
    fireEvent.click(within(screen.getAllByTestId('launcher-pinned-folders').at(-1)!).getByRole('button', { name: /primary/ }))
    expect(screen.getByRole('alert')).toHaveTextContent('Choose each folder only once.')
    unmount()

    // Without Pinned or Recent folders, the desktop popover stays single-pane without the wide class.
    const launchEmpty = testLaunch('agent', 'host', '/work/solo')
    render(() => (
      <LaunchDirectories
        binding={launchEmpty}
        location={{
          workerId: () => 'host',
          setLocation: (workingDir, patch) => launchEmpty.edit({ workingDir, directoryChoice: 'selected', ...patch }),
        }}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        additionalDirectoryCapability="supported"
      />
    ))
    const narrowPopover = screen.getByTestId('launcher-folder-popover')
    expect(narrowPopover).not.toHaveClass(contextCss.folderPopoverWide)
    fireEvent.click(screen.getByTestId('choose-primary'))
    expect(within(narrowPopover).getByLabelText('Folder path')).toHaveAttribute('data-fill', 'true')
  })

  it('opens a full-height tabbed Dialog on phone viewports and switches cleanly across breakpoints', () => {
    const mm = stubMatchMedia()
    const query = `(max-width: ${breakpoints.sm - 1}px)`
    const originalMatchMedia = window.matchMedia
    const listeners = new Set<(e: { matches: boolean }) => void>()
    let matchesPhone = true
    window.matchMedia = ((q: string) => {
      if (q !== query)
        return originalMatchMedia(q)
      return {
        get matches() { return matchesPhone },
        addListener: (cb: (e: { matches: boolean }) => void) => listeners.add(cb),
        removeListener: (cb: (e: { matches: boolean }) => void) => listeners.delete(cb),
        addEventListener: (_type: string, cb: (e: { matches: boolean }) => void) => listeners.add(cb),
        removeEventListener: (_type: string, cb: (e: { matches: boolean }) => void) => listeners.delete(cb),
      } as unknown as MediaQueryList
    }) as typeof window.matchMedia
    try {
      const onClose = vi.fn()
      const launch = {
        ...testLaunch('agent', 'host', '/work/primary'),
        pins: [
          {
            workerId: 'host',
            pinId: 'pin-1',
            path: '/work/primary',
            state: 'ready' as const,
          },
        ],
        recent: [
          '/work/recent-a',
          '/work/extra',
        ],
      }
      launch.edit({
        additionalDirs: ['/work/extra'],
      }, false)

      const { unmount } = render(() => (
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
          onClose={onClose}
        />
      ))

      expect(screen.queryByTestId('launcher-folder-popover')).toBeNull()
      fireEvent.click(screen.getByTestId('choose-primary'))

      const dialog = screen.getByTestId('launcher-folder-dialog')
      expect(dialog).toBeInTheDocument()
      // Defaults to Quick tab when quick folders exist.
      expect(within(dialog).getByRole('radiogroup', { name: 'Folder picker view' })).toBeInTheDocument()
      expect(within(dialog).getByTestId('launcher-quick-folders')).toBeInTheDocument()
      expect(within(dialog).queryByLabelText('Folder path')).toBeNull()

      // Duplicate selection surfaces the alert inside the mobile dialog.
      fireEvent.click(within(dialog).getByRole('button', { name: /extra/ }))
      expect(within(dialog).getByRole('alert')).toHaveTextContent('Choose each folder only once.')

      // Switch to Browse tab: DirectorySelector fills the dialog and registers dialog-scoped shortcuts.
      fireEvent.click(within(dialog).getByRole('radio', { name: 'Browse' }))
      const input = within(dialog).getByLabelText('Folder path') as HTMLInputElement
      expect(input).toHaveAttribute('data-fill', 'true')
      expect(input).toHaveAttribute('data-has-shortcut-active', 'false')

      // Clicking Cancel discards unconfirmed input, closes the dialog, and notifies onClose.
      fireEvent.input(input, {
        target: { value: '/work/discarded' },
      })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
      expect(launch.form.workingDir).toBe('/work/primary')
      expect(screen.queryByTestId('launcher-folder-dialog')).toBeNull()
      expect(onClose).toHaveBeenCalledTimes(1)

      // Reopen, switch to Browse, and confirm with Use folder.
      fireEvent.click(screen.getByTestId('choose-primary'))
      const reopenedDialog = screen.getByTestId('launcher-folder-dialog')
      fireEvent.click(within(reopenedDialog).getByRole('radio', { name: 'Browse' }))
      const reopenedInput = within(reopenedDialog).getByLabelText('Folder path') as HTMLInputElement
      expect(reopenedInput.value).toBe('/work/primary')
      fireEvent.input(reopenedInput, {
        target: { value: '/work/browsed' },
      })
      fireEvent.click(within(reopenedDialog).getByRole('button', { name: 'Use Folder' }))

      expect(launch.form.workingDir).toBe('/work/browsed')
      expect(screen.queryByTestId('launcher-folder-dialog')).toBeNull()
      expect(onClose).toHaveBeenCalledTimes(2)

      // Resizing from phone to desktop while open closes the mobile dialog cleanly.
      fireEvent.click(screen.getByTestId('choose-primary'))
      expect(screen.getByTestId('launcher-folder-dialog')).toBeInTheDocument()
      matchesPhone = false
      for (const listener of listeners)
        listener({ matches: false })
      expect(screen.queryByTestId('launcher-folder-dialog')).toBeNull()
      expect(screen.getByTestId('launcher-folder-popover')).toBeInTheDocument()
      unmount()

      // Phone viewport with NO quick folders skips the Quick/Browse PillGroup and opens directly into Browse.
      matchesPhone = true
      const emptyLaunch = testLaunch('agent', 'host', '/work/only')
      render(() => (
        <LaunchDirectories
          binding={emptyLaunch}
          location={{
            workerId: () => 'host',
            setLocation: (workingDir, patch) => emptyLaunch.edit({ workingDir, directoryChoice: 'selected', ...patch }),
          }}
          tree={createDirectoryTreeState()}
          repoGitStore={createRepoGitStore()}
          agent
          additionalDirectoryCapability="supported"
        />
      ))
      fireEvent.click(screen.getByTestId('choose-primary'))
      const browseOnlyDialog = screen.getByTestId('launcher-folder-dialog')
      expect(within(browseOnlyDialog).queryByRole('radiogroup', { name: 'Folder picker view' })).toBeNull()
      expect(within(browseOnlyDialog).getByLabelText('Folder path')).toHaveAttribute('data-fill', 'true')
      expect(within(browseOnlyDialog).getByRole('button', { name: 'Use Scratch Folder' })).toBeInTheDocument()

      // Removing the primary folder from inside the mobile dialog closes it and opens the inline picker.
      fireEvent.click(within(browseOnlyDialog).getByRole('button', { name: 'Remove' }))
      expect(emptyLaunch.form.workingDir).toBe('')
      expect(screen.queryByTestId('launcher-folder-dialog')).toBeNull()
      expect(screen.getByLabelText('Folder path')).toHaveAttribute('data-fill', 'false')
    }
    finally {
      mm.restore()
    }
  })
})

describe('LaunchDirectories with a note about the scratch folder', () => {
  it('shows the note, and offers no previous folder', () => {
    const launch = testLaunch('agent', 'host')
    const location = { workerId: () => 'host', setLocation: vi.fn() }
    const view = (scratchNote?: string) => render(() => (
      <LaunchDirectories
        binding={launch}
        location={location}
        tree={createDirectoryTreeState()}
        repoGitStore={createRepoGitStore()}
        agent
        scratchNote={scratchNote}
      />
    ))
    const first = view('LeapMux deletes the folder together with the run.')
    expect(screen.queryByText('Previous Scratch Folders')).toBeNull()
    expect(screen.getByText('Use Scratch Folder')).toBeInTheDocument()
    launch.setScratch(true)
    expect(screen.getByText('LeapMux deletes the folder together with the run.')).toBeVisible()
    expect(screen.queryByText('Previous Scratch Folders')).toBeNull()
    first.unmount()
    view()
    expect(screen.getByText('Start in a new folder on this Worker. Files remain after you close the tab.')).toBeVisible()
    expect(screen.getAllByText('Previous Scratch Folders')).not.toHaveLength(0)
  })
})
