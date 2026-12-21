import type { FileDisplayMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal, onCleanup } from 'solid-js'
import { afterEach, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { sessionStorageClearForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { parseTransform } from '~/test-support/panZoom'
import { stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { FileViewer } from './FileViewer'
import * as styles from './FileViewer.css'

vi.mock('~/api/workerRpc', () => ({
  workerFile: {
    readFile: vi.fn(),
    statFile: vi.fn(),
  },
  workerArtifact: {
    listArtifacts: vi.fn().mockResolvedValue({ artifacts: [] }),
  },
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
  }),
}))

vi.mock('~/components/chat/results/ReadResultView', () => ({
  ReadResultView: () => {
    let content!: HTMLPreElement
    onCleanup(() => {
      // Removing Pierre's content collapses the scroll range in Chromium.
      const pane = content.closest<HTMLElement>(`.${styles.textViewContainer}`)
      if (pane) {
        pane.scrollTop = 0
        pane.scrollLeft = 0
      }
    })
    return <pre ref={content}>SVG source</pre>
  },
}))

const originalResizeObserver = globalThis.ResizeObserver

afterEach(() => {
  globalThis.ResizeObserver = originalResizeObserver
  vi.useRealTimers()
  vi.restoreAllMocks()
  sessionStorageClearForTests()
})

it('restores SVG transforms and each source layout after a failed read, and fits a different path', async () => {
  vi.useFakeTimers()
  installControllableResizeObserver()
  let sequence = 0
  vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:svg-${++sequence}`)
  vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  const bytes = new TextEncoder().encode('<svg width="800" height="800"/>')
  const read = vi.mocked(workerFile.readFile)
  read.mockImplementation(async (_, request) => create(ReadFileResponseSchema, {
    content: request.limit === 1n
      ? bytes.subarray(0, 1)
      : bytes,
    previewSha256: sha256(bytes),
    totalSize: BigInt(bytes.length),
    modTime: '2026-01-01T00:00:00Z',
  }))
  vi.mocked(workerFile.statFile).mockResolvedValue(create(StatFileResponseSchema, {
    info: {
      size: BigInt(bytes.length),
    },
  }))
  const [path, changePath] = createSignal('/image-one.svg')
  const [mode, changeMode] = createSignal<FileDisplayMode>('render')
  const { container } = render(() => <FileViewer workerId="worker" filePath={path()} displayMode={mode()} />)
  const tick = (ms = 50) => vi.advanceTimersByTimeAsync(ms)
  const source = () => {
    const el = container.querySelector<HTMLElement>(`.${styles.textViewContainer}`)
    expect(el).toBeVisible()
    return el!
  }
  const decode = async () => {
    const stage = container.querySelector<HTMLElement>('[data-panzoom-stage]')!
    const viewport = stage.parentElement!
    const surface = stage.querySelector<HTMLElement>('[data-panzoom-surface]')!
    stubBoundingRect(viewport, 432, 460)
    triggerResizeObserverForSync(viewport)
    fireEvent.load(surface.querySelector('img')!)
    await tick()
    return { surface, viewport }
  }

  await tick()
  const rendered = await decode()
  fireEvent.click(screen.getByRole('button', { name: 'Actual size (100%)' }))
  fireEvent.click(screen.getByRole('button', { name: 'Zoom in' }))
  fireEvent.wheel(rendered.viewport, { deltaX: 75, deltaY: -40 })
  await tick()
  const transform = { scale: 1.25, x: -60, y: 32 }
  expect(parseTransform(rendered.surface)).toEqual(transform)

  changeMode('split')
  expect(parseTransform((await decode()).surface)).toEqual(transform)
  const splitPane = source()
  splitPane.scrollTop = 206
  splitPane.scrollLeft = 49

  changeMode('source')
  await tick()
  const sourcePane = source()
  expect(sourcePane).not.toBe(splitPane)
  expect(sourcePane.scrollTop).toBe(0)
  expect(sourcePane.scrollLeft).toBe(0)
  sourcePane.scrollTop = 411
  sourcePane.scrollLeft = 89

  changeMode('split')
  expect(parseTransform((await decode()).surface)).toEqual(transform)
  expect(source()).toMatchObject({ scrollTop: 206, scrollLeft: 49 })

  read.mockRejectedValueOnce(new ChannelError('rpc', 'missing', { code: Code.NotFound }))
  await tick(2000)
  expect(screen.getByText('missing')).toBeVisible()
  expect(container.querySelector('[data-panzoom-surface]')).toBeNull()
  await tick(2000)
  expect(parseTransform((await decode()).surface)).toEqual(transform)
  expect(source()).toMatchObject({ scrollTop: 206, scrollLeft: 49 })

  changeMode('source')
  await tick()
  expect(source()).toMatchObject({ scrollTop: 411, scrollLeft: 89 })
  changeMode('render')
  expect(parseTransform((await decode()).surface)).toEqual(transform)

  changePath('/image-two.svg')
  await tick()
  const next = await decode()
  expect(next.surface.querySelector('img')).toHaveAttribute('alt', 'image-two.svg')
  expect(parseTransform(next.surface)).toEqual({ scale: 0.5, x: 0, y: 0 })
  changeMode('source')
  await tick()
  expect(source()).toMatchObject({ scrollTop: 0, scrollLeft: 0 })
})
