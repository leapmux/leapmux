import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { NewChildTabDialog, OpenChildArtifactDialog, OpenChildFileDialog } from './ChildTabDialogs'

const parent = {
  type: TabType.TERMINAL,
  id: 'parent',
  workspaceId: 'workspace',
  workerId: 'worker',
  parentTabId: '',
} as const

describe('NewChildTabDialog', () => {
  it('continues to the file form when the user chooses File', () => {
    const open = vi.fn()
    render(() => <NewChildTabDialog parent={parent} onOpen={open} onCancel={vi.fn()} />)

    fireEvent.click(screen.getByRole('radio', { name: 'File' }))
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(open).toHaveBeenCalledExactlyOnceWith('file')
  })
})

describe('OpenChildFileDialog', () => {
  it('waits for the live parent directory before opening a relative file path', () => {
    const [workingDir, setWorkingDir] = createSignal('')
    const open = vi.fn().mockResolvedValue(true)
    const onlineWorker = create(WorkerSchema, { id: 'worker', online: true })
    const registry: WorkerRegistry = {
      workers: () => [onlineWorker],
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
    expect(open).toHaveBeenLastCalledWith(parent.id, expect.objectContaining({
      onParentInvalid: expect.any(Function),
      onError: expect.any(Function),
    }))
  })
})
