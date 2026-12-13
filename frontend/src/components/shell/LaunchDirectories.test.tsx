import type { AdditionalDirectoryCapability } from './LaunchDirectories'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred } from '~/test-support/async'
import { testLaunch } from '~/test-support/launch'
import { changeDirectories, LaunchDirectories, useLaunchLocation } from './LaunchDirectories'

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
})
