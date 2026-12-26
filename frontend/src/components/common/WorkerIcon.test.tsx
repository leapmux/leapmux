import { render } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { defaultIconForOs, loadLucideCatalog, resolveWorkerIconId, setLucideCatalogLoaderForTests, WorkerIcon } from './WorkerIcon'

describe('WorkerIcon', () => {
  beforeEach(() => {
    resetStorageAccountForTests()
    setStorageAccountForTests('worker-icon-test')
  })

  afterEach(() => {
    resetStorageAccountForTests()
  })

  it('resolves default OS icons and fallbacks', () => {
    expect(defaultIconForOs('linux')).toBe('os:linux')
    expect(defaultIconForOs('darwin')).toBe('os:macos')
    expect(defaultIconForOs('windows')).toBe('os:windows')
    expect(defaultIconForOs('freebsd')).toBe('lucide:server')
    expect(defaultIconForOs(undefined)).toBe('lucide:server')
    expect(resolveWorkerIconId('lucide:rocket', 'linux')).toBe('lucide:rocket')
    expect(resolveWorkerIconId('', 'darwin')).toBe('os:macos')
  })

  it('renders custom OS icons synchronously with aria-hidden by default and role="img" when labeled', () => {
    for (const [icon, color] of [
      ['os:linux', WorkerColor.ORANGE],
      ['os:macos', WorkerColor.TEAL],
      ['os:windows', WorkerColor.BLUE],
    ] as const) {
      const { container, unmount } = render(() => (
        <WorkerIcon icon={icon} color={color} size="sm" />
      ))
      const svg = container.querySelector('svg')!
      expect(svg).toBeTruthy()
      expect(svg.getAttribute('data-worker-icon')).toBe(icon)
      expect(svg.getAttribute('aria-hidden')).toBe('true')
      expect(svg.getAttribute('role')).toBeNull()
      expect(svg.querySelectorAll('path').length).toBeGreaterThanOrEqual(2)
      unmount()
    }

    const { container } = render(() => (
      <WorkerIcon icon="os:linux" color={WorkerColor.RED} size="md" label="GPU Box" />
    ))
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('role')).toBe('img')
    expect(svg.getAttribute('aria-label')).toBe('GPU Box')
    expect(svg.getAttribute('aria-hidden')).toBeNull()
  })

  it('reads appearance reactively from workerInfoStore and lazily renders Lucide catalog icons', async () => {
    await loadLucideCatalog()
    workerInfoStore.applyIdentity('w-reactive', { icon: 'lucide:rocket', color: WorkerColor.BLUE })

    const { container } = render(() => <WorkerIcon workerId="w-reactive" size="sm" />)
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('data-worker-icon')).toBe('lucide:rocket')
    expect(svg.getAttribute('data-worker-color')).toBe('blue')
    expect(svg.querySelectorAll('path').length).toBeGreaterThanOrEqual(3)

    // Unknown Lucide ID falls back to Server icon cleanly.
    const { container: fallbackContainer } = render(() => (
      <WorkerIcon icon="lucide:does-not-exist-anywhere" color={WorkerColor.AMBER} size="sm" />
    ))
    const fallbackSvg = fallbackContainer.querySelector('svg')!
    expect(fallbackSvg.getAttribute('data-worker-color')).toBe('amber')
    expect(fallbackSvg.querySelectorAll('rect, line, path').length).toBeGreaterThan(0)
  })

  it('clears a failed Lucide catalog import so a subsequent retry succeeds', async () => {
    const loader = vi.fn<() => Promise<{ catalog: readonly [], nodes: ReadonlyMap<string, readonly [['path', { d: string }]]> }>>()
      .mockRejectedValueOnce(new Error('chunk network error'))
      .mockResolvedValueOnce({
        catalog: [],
        nodes: new Map([['lucide:retry-ok', [['path', { d: 'M0 0h10v10z' }]]]]),
      })
    setLucideCatalogLoaderForTests(loader)
    try {
      await expect(loadLucideCatalog()).rejects.toThrow('chunk network error')
      const loaded = await loadLucideCatalog()
      expect(loaded.nodes.has('lucide:retry-ok')).toBe(true)
      expect(loader).toHaveBeenCalledTimes(2)

      const { container, unmount } = render(() => <WorkerIcon icon="lucide:retry-ok" color={WorkerColor.GREEN} size="sm" />)
      const svg = container.querySelector('svg')!
      expect(svg.querySelector('path')?.getAttribute('d')).toBe('M0 0h10v10z')
      unmount()
    }
    finally {
      setLucideCatalogLoaderForTests()
    }
  })
})
