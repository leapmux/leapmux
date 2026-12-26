import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { loadLucideCatalog } from '~/components/common/WorkerIcon'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { workerInfoStore } from '~/stores/workerInfo.store'

const mockSyncAppearance = vi.fn()

vi.mock('~/lib/workerAppearance', () => ({
  syncRemoteWorkerAppearance: (...args: unknown[]) => mockSyncAppearance(...args),
}))

const { WorkerAppearanceDialog } = await import('./WorkerAppearanceDialog')

describe('WorkerAppearanceDialog', () => {
  beforeEach(async () => {
    resetStorageAccountForTests()
    setStorageAccountForTests('appearance-dialog-test')
    mockSyncAppearance.mockReset()
    await loadLucideCatalog()
    workerInfoStore.applyIdentity('w1', {
      name: 'GPU Box',
      icon: 'os:linux',
      color: WorkerColor.ORANGE,
    })
  })

  afterEach(() => {
    resetStorageAccountForTests()
  })

  it('searches across OS and Lucide icons by synonym, selects color & icon, and saves', async () => {
    mockSyncAppearance.mockResolvedValueOnce({ icon: 'lucide:cpu', color: WorkerColor.BLUE })
    const onClose = vi.fn()

    const { getByTestId } = render(() => (
      <WorkerAppearanceDialog
        workerId="w1"
        workerName="GPU Box"
        online
        onClose={onClose}
      />
    ))

    // Search by Worker synonym ("gpu" matches lucide:cpu).
    const search = getByTestId('worker-icon-search') as HTMLInputElement
    fireEvent.input(search, { target: { value: 'gpu' } })
    const cpuTile = getByTestId('worker-icon-option-lucide:cpu')
    fireEvent.click(cpuTile)

    // Pick Blue swatch.
    fireEvent.click(getByTestId('worker-color-swatch-blue'))

    // Live preview reflects updated icon and color.
    const preview = getByTestId('worker-appearance-preview')
    const previewIcon = preview.querySelector('[data-testid="worker-icon"]')!
    expect(previewIcon.getAttribute('data-worker-icon')).toBe('lucide:cpu')
    expect(previewIcon.getAttribute('data-worker-color')).toBe('blue')

    // Submit Save.
    fireEvent.click(getByTestId('worker-appearance-save'))
    await waitFor(() => {
      expect(mockSyncAppearance).toHaveBeenCalledWith({
        workerId: 'w1',
        icon: 'lucide:cpu',
        color: WorkerColor.BLUE,
        online: true,
      })
      expect(onClose).toHaveBeenCalledOnce()
    })
  })

  it('shows empty state on unmatched search, picks a different chromatic color on Random, and surfaces save errors', async () => {
    mockSyncAppearance.mockRejectedValueOnce(new Error('network down'))
    const onClose = vi.fn()

    const { getByTestId } = render(() => (
      <WorkerAppearanceDialog
        workerId="w1"
        workerName="GPU Box"
        online
        onClose={onClose}
      />
    ))

    const search = getByTestId('worker-icon-search') as HTMLInputElement
    fireEvent.input(search, { target: { value: 'zzzz-no-such-icon-xyz' } })
    expect(getByTestId('worker-icon-empty').textContent).toContain('No icons match')

    fireEvent.click(getByTestId('worker-appearance-random-color'))
    const previewIcon = getByTestId('worker-appearance-preview').querySelector('[data-testid="worker-icon"]')!
    expect(previewIcon.getAttribute('data-worker-color')).not.toBe('orange')
    expect(previewIcon.getAttribute('data-worker-color')).not.toBe('neutral')

    fireEvent.click(getByTestId('worker-appearance-save'))
    await waitFor(() => {
      expect(getByTestId('worker-appearance-error').textContent).toContain('network down')
    })
    expect(onClose).not.toHaveBeenCalled()
  })
})
