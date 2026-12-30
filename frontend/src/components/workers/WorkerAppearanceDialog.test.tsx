import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { loadLucideCatalog, setLucideCatalogLoaderForTests } from '~/components/common/WorkerIcon'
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

  it('groups the built-in marks and searches by distribution and platform aliases', () => {
    const view = render(() => <WorkerAppearanceDialog workerId="w1" workerName="GPU Box" online onClose={vi.fn()} />)
    const option = (id: string) => view.queryByTestId(`worker-icon-option-${id}`)
    expect(option('os:ubuntu')).toBeVisible()
    expect(option('platform:docker')).toBeVisible()
    expect(option('os:red-hat')).toBeVisible()
    expect(option('platform:google-cloud')).toBeNull()
    expect(option('lucide:gpu')).toBeVisible()
    fireEvent.click(view.getByRole('radio', { name: 'OS & Devices' }))
    expect(option('os:nixos')).toBeVisible()
    expect(option('platform:docker')).toBeNull()
    fireEvent.click(view.getByRole('radio', { name: 'Server & Cloud' }))
    expect(option('os:nixos')).toBeNull()
    expect(option('platform:proxmox')).toBeVisible()
    expect(option('platform:google-cloud')).toBeVisible()
    fireEvent.click(view.getByRole('radio', { name: 'All Icons' }))
    expect(option('os:nixos')).toBeVisible()
    expect(option('platform:proxmox')).toBeVisible()
    const search = view.getByTestId('worker-icon-search')
    for (const [query, id] of [
      ['debian', 'os:debian'],
      ['RHEL', 'os:red-hat'],
      ['archlinux', 'os:arch-linux'],
      ['distro alpine', 'os:alpine-linux'],
      ['k8s', 'platform:kubernetes'],
      ['GCP', 'platform:google-cloud'],
      ['google cloud', 'platform:google-cloud'],
      ['Google Cloud Platform', 'platform:google-cloud'],
      ['gce', 'platform:google-cloud'],
      ['podman', 'lucide:container'],
      ['hetzner', 'lucide:square-letter-h'],
      ['truenas', 'lucide:server-nas'],
      ['ec2', 'platform:aws'],
      ['azure', 'platform:azure'],
      ['docker', 'platform:docker'],
    ] as const) {
      fireEvent.input(search, { target: { value: query } })
      expect(option(id), query).toBeVisible()
      expect(view.container.querySelectorAll('[data-testid^="worker-icon-option-"]'), query).toHaveLength(1)
    }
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

  it('includes valid house and building-complex icons, navigates by live grid column count, and supports retry after catalog load error', async () => {
    const { getByTestId, unmount } = render(() => (
      <WorkerAppearanceDialog
        workerId="w1"
        workerName="GPU Box"
        online
        onClose={vi.fn()}
      />
    ))

    // Suggested category includes real lucide-solid names (`house`, `building-complex`).
    expect(getByTestId('worker-icon-option-lucide:house')).toBeTruthy()
    expect(getByTestId('worker-icon-option-lucide:building-complex')).toBeTruthy()

    // ArrowDown uses the live computed grid column count (6 on narrow viewports).
    const grid = getByTestId('worker-icon-option-os:linux').closest('[role="radiogroup"]')!
    const origGetComputedStyle = window.getComputedStyle
    const styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation((el, pseudo) => {
      const base = origGetComputedStyle.call(window, el, pseudo)
      if (el === grid) {
        return new Proxy(base, {
          get(target, prop) {
            if (prop === 'gridTemplateColumns')
              return '40px 40px 40px 40px 40px 40px'
            return Reflect.get(target, prop)
          },
        })
      }
      return base
    })
    try {
      const tiles = Array.from(grid.querySelectorAll<HTMLButtonElement>('[role="radio"]'))
      fireEvent.keyDown(tiles[0]!, { key: 'ArrowDown' })
      expect(tiles[6]!.getAttribute('aria-checked')).toBe('true')
    }
    finally {
      styleSpy.mockRestore()
    }
    unmount()

    // Failed catalog load surfaces Retry button and recovers when clicked.
    const loader = vi.fn()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce([{ id: 'lucide:rocket', name: 'rocket', aliases: 'launch', load: () => import('lucide-solid/icons/rocket') }])
    setLucideCatalogLoaderForTests(loader)
    try {
      const view = render(() => (
        <WorkerAppearanceDialog
          workerId="w1"
          workerName="GPU Box"
          online
          onClose={vi.fn()}
        />
      ))
      fireEvent.input(view.getByTestId('worker-icon-search'), { target: { value: 'rocket' } })
      await waitFor(() => {
        expect(view.getByTestId('worker-icon-retry')).toBeTruthy()
      })
      fireEvent.input(view.getByTestId('worker-icon-search'), { target: { value: 'ubuntu' } })
      expect(view.getByTestId('worker-icon-option-os:ubuntu')).toBeVisible()
      fireEvent.input(view.getByTestId('worker-icon-search'), { target: { value: 'rocket' } })
      fireEvent.click(view.getByTestId('worker-icon-retry'))
      await waitFor(() => {
        expect(view.getByTestId('worker-icon-option-lucide:rocket')).toBeTruthy()
      })
      view.unmount()
    }
    finally {
      setLucideCatalogLoaderForTests()
    }
  })
})
