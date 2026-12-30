import { render, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred, settle } from '~/test-support/async'
import { workerBrands } from './workerBrands'
import { defaultIconForOs, loadLucideCatalog, preloadWorkerIcon, resolveWorkerIconId, setLucideCatalogLoaderForTests, WorkerIcon } from './WorkerIcon'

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

  it('renders every brand in the Worker color without loading Lucide', async () => {
    const loader = vi.fn()
    setLucideCatalogLoaderForTests(loader)
    try {
      for (const [icon, { label, load }] of Object.entries(workerBrands)) {
        const { getByRole, unmount } = render(() => <WorkerIcon icon={icon} label={label} color={WorkerColor.MINT} size="sm" />)
        const { default: path } = await load()
        await waitFor(() => expect(getByRole('img', { name: label })).toHaveAttribute('data-worker-icon-ready', 'true'))
        const svg = getByRole('img', { name: label })
        expect(svg).toHaveAttribute('data-worker-color', 'mint')
        expect(svg).toHaveAttribute('viewBox', '0 0 24 24')
        expect(svg).toHaveAttribute('stroke', 'currentColor')
        expect(svg).toHaveAttribute('stroke-width', '2')
        expect(svg).toHaveAttribute('stroke-linecap', 'round')
        expect(svg).toHaveAttribute('stroke-linejoin', 'round')
        expect(svg).toHaveAttribute('fill', 'none')
        expect(svg.querySelector('path')).toHaveAttribute('d', path)
        expect(svg.querySelector('[stroke], [fill]')).toBeNull()
        unmount()
      }
      expect(loader).not.toHaveBeenCalled()
    }
    finally {
      setLucideCatalogLoaderForTests()
    }
  })

  it('keeps unique brand marks and excludes icons already in Lucide', async () => {
    const catalog = await loadLucideCatalog()
    const key = (name: string) => name.toLowerCase().replaceAll(/[^a-z0-9]/g, '')
    const lucide = new Set(catalog.map(item => key(item.name)))
    const paths = new Set<string>()
    for (const [id, { label, load }] of Object.entries(workerBrands)) {
      const { default: path } = await load()
      expect(lucide.has(key(id.split(':')[1]!)), id).toBe(false)
      expect(lucide.has(key(label)), label).toBe(false)
      expect(paths.has(path), label).toBe(false)
      paths.add(path)
    }
  })

  it('reads appearance reactively from workerInfoStore and lazily renders Lucide catalog icons', async () => {
    await loadLucideCatalog()
    workerInfoStore.applyIdentity('w-reactive', { icon: 'lucide:rocket', color: WorkerColor.BLUE })

    const { container } = render(() => <WorkerIcon workerId="w-reactive" size="sm" />)
    await waitFor(() => expect(container.querySelectorAll('svg path').length).toBeGreaterThanOrEqual(3))
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('data-worker-icon')).toBe('lucide:rocket')
    expect(svg.getAttribute('data-worker-color')).toBe('blue')
    workerInfoStore.applyIdentity('w-reactive', { icon: 'os:linux', color: WorkerColor.RED })
    expect(container.querySelector('svg')).toHaveAttribute('data-worker-icon', 'os:linux')

    // Unknown Lucide ID falls back to Server icon cleanly.
    const { container: fallbackContainer } = render(() => (
      <WorkerIcon icon="lucide:does-not-exist-anywhere" color={WorkerColor.AMBER} size="sm" />
    ))
    const fallbackSvg = fallbackContainer.querySelector('svg')!
    expect(fallbackSvg.getAttribute('data-worker-color')).toBe('amber')
    expect(fallbackSvg.querySelectorAll('rect, line, path').length).toBeGreaterThan(0)
  })

  it('shares a preload with mounted icons, skips unused icons and ignores a late result after reselection', async () => {
    const slow = deferred<typeof import('lucide-solid/icons/rocket')>()
    const rocket = vi.fn(() => slow.promise)
    const unused = vi.fn()
    const loader = vi.fn().mockRejectedValueOnce(new Error('chunk network error')).mockResolvedValueOnce([
      { id: 'lucide:rocket', name: 'rocket', aliases: '', load: rocket },
      { id: 'lucide:cpu', name: 'cpu', aliases: '', load: unused },
    ])
    setLucideCatalogLoaderForTests(loader)
    try {
      await expect(loadLucideCatalog()).rejects.toThrow('chunk network error')
      preloadWorkerIcon('lucide:rocket')
      await waitFor(() => expect(rocket).toHaveBeenCalledOnce())
      expect(loader).toHaveBeenCalledTimes(2)
      workerInfoStore.applyIdentity('w-slow', { icon: 'lucide:rocket', color: WorkerColor.GREEN })
      const { container } = render(() => (
        <>
          <WorkerIcon workerId="w-slow" size="sm" />
          <WorkerIcon icon="lucide:rocket" size="sm" />
        </>
      ))
      workerInfoStore.applyIdentity('w-slow', { icon: 'os:windows', color: WorkerColor.BLUE })
      slow.resolve(await import('lucide-solid/icons/rocket'))
      await waitFor(() => expect(container.querySelectorAll('[data-worker-icon="lucide:rocket"] path')).not.toHaveLength(0))
      expect(container.querySelector('svg')).toHaveAttribute('data-worker-icon', 'os:windows')
      expect(rocket).toHaveBeenCalledOnce()
      expect(unused).not.toHaveBeenCalled()
    }
    finally {
      setLucideCatalogLoaderForTests()
    }
  })

  it('uses the fallback after a failed icon import and retries on the next request', async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error('offline')).mockImplementation(() => import('lucide-solid/icons/rocket'))
    setLucideCatalogLoaderForTests(async () => [{ id: 'lucide:rocket', name: 'rocket', aliases: '', load }])
    try {
      await loadLucideCatalog()
      const first = render(() => <WorkerIcon icon="lucide:rocket" size="sm" />)
      await settle()
      expect(first.container.querySelector('svg rect')).toBeTruthy()
      first.unmount()
      const second = render(() => <WorkerIcon icon="lucide:rocket" size="sm" />)
      await waitFor(() => expect(second.container.querySelectorAll('svg path')).not.toHaveLength(0))
      expect(load).toHaveBeenCalledTimes(2)
    }
    finally {
      setLucideCatalogLoaderForTests()
    }
  })
})
