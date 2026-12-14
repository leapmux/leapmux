import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { OpenChildArtifactDialog, OpenChildFileDialog } from './ChildTabDialogs'

const parent = {
  type: TabType.TERMINAL,
  id: 'parent',
  workspaceId: 'workspace',
  workerId: 'worker',
  parentTabId: '',
} as const

describe('OpenChildFileDialog', () => {
  it('keeps the seeded Worker through offline recovery after switching to top-level placement', () => {
    const online = create(WorkerSchema, { id: 'other', online: true })
    const offline = create(WorkerSchema, { id: 'worker', online: false })
    const [workers, setWorkers] = createSignal([online, offline])
    const open = vi.fn().mockResolvedValue(true)
    const registry: WorkerRegistry = {
      workers,
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: vi.fn().mockResolvedValue(undefined),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    using _fetchWorkerInfo = vi.spyOn(workerInfoStore, 'fetchWorkerInfo').mockResolvedValue(null)
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <OpenChildFileDialog
          path="README.md"
          workerId="worker"
          workingDir="/repo"
          tabs={() => [parent]}
          initialPlacement="top-level"
          exactWorker
          unresolved={() => false}
          onOpen={open}
          onRetry={vi.fn()}
          onCancel={vi.fn()}
        />
      </WorkerRegistryProvider>
    ))
    const submit = screen.getByRole('button', { name: 'Open file' })
    expect(screen.getByRole('radio', { name: 'Top-level' })).toHaveAttribute('aria-checked', 'true')
    expect(submit).toBeDisabled()
    fireEvent.click(submit)
    expect(open).not.toHaveBeenCalled()
    setWorkers([
      online,
      create(WorkerSchema, { id: 'worker', online: true }),
    ])
    expect(submit).toBeEnabled()
    fireEvent.click(submit)
    expect(open).toHaveBeenCalledExactlyOnceWith('/repo/README.md', 'all', 'worker', '/repo', expect.objectContaining({ parentTabId: undefined }))
  })

  function renderFileDialog() {
    const [workingDir, setWorkingDir] = createSignal('')
    const [workerError, setWorkerError] = createSignal<string | null>(null)
    const open = vi.fn().mockResolvedValue(true)
    const onlineWorker = create(WorkerSchema, { id: 'worker', online: true })
    const registry: WorkerRegistry = {
      workers: () => [onlineWorker],
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: workerError,
      refetch: vi.fn().mockResolvedValue(undefined),
      openRegisterWorker: vi.fn(),
      openConnectSsh: vi.fn(),
    }
    render(() => (
      <WorkerRegistryProvider registry={registry}>
        <OpenChildFileDialog
          path=""
          workerId="worker"
          workingDir={workingDir()}
          tabs={() => [parent]}
          defaultParentId={parent.id}
          unresolved={() => false}
          onOpen={open}
          onRetry={vi.fn()}
          onCancel={vi.fn()}
        />
      </WorkerRegistryProvider>
    ))

    return { open, setWorkingDir, setWorkerError }
  }

  it('waits for the live parent directory before opening a relative file path', () => {
    using _fetchWorkerInfo = vi.spyOn(workerInfoStore, 'fetchWorkerInfo').mockResolvedValue(null)
    const { open, setWorkingDir } = renderFileDialog()
    fireEvent.input(screen.getByRole('textbox', { name: 'File' }), {
      target: { value: 'README.md' },
    })
    const submit = screen.getByRole('button', { name: 'Open file' })
    expect(submit).toBeDisabled()

    setWorkingDir('/repo/subdirectory')
    expect(submit).toBeEnabled()
    fireEvent.click(screen.getByRole('radio', { name: 'Staged diff' }))
    fireEvent.click(submit)
    expect(open).toHaveBeenCalledExactlyOnceWith('/repo/subdirectory/README.md', 'staged', 'worker', '/repo/subdirectory', expect.objectContaining({ parentTabId: parent.id }))
  })

  it('replaces the Worker error with the file error and clears it on retry', async () => {
    using _fetchWorkerInfo = vi.spyOn(workerInfoStore, 'fetchWorkerInfo').mockResolvedValue(null)
    const { open, setWorkingDir, setWorkerError } = renderFileDialog()
    setWorkingDir('/repo')
    fireEvent.input(screen.getByRole('textbox', { name: 'File' }), {
      target: { value: 'notes.md' },
    })
    setWorkerError('Worker list unavailable')
    expect(screen.getByRole('alert')).toHaveTextContent('Worker list unavailable')

    open.mockRejectedValueOnce(new Error('File unavailable'))
    const submit = screen.getByRole('button', { name: 'Open file' })
    fireEvent.click(submit)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(await screen.findByRole('alert')).toHaveTextContent('File unavailable')
    fireEvent.click(submit)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(open).toHaveBeenCalledTimes(2)
  })
})

describe('OpenChildArtifactDialog', () => {
  it('submits the selected parent tab and surfaces rejection errors', async () => {
    const open = vi.fn()
      .mockRejectedValueOnce(new Error('parent closed'))
      .mockResolvedValueOnce(true)
    const cancel = vi.fn()
    render(() => (
      <OpenChildArtifactDialog
        title="Release Checklist"
        tabs={() => [parent]}
        defaultParentId={parent.id}
        onOpen={open}
        onCancel={cancel}
      />
    ))

    expect(screen.getByText('Release Checklist')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveClass('outline')
    const submit = screen.getByRole('button', { name: 'Open artifact' })
    expect(submit).toBeEnabled()
    expect(submit).not.toHaveClass('outline')

    fireEvent.click(submit)
    expect(await screen.findByRole('alert')).toHaveTextContent('parent closed')

    fireEvent.click(submit)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(open).toHaveBeenLastCalledWith(parent.id, expect.objectContaining({
      onParentInvalid: expect.any(Function),
      onError: expect.any(Function),
    }))
  })
})
