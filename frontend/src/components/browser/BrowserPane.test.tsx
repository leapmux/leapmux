import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ParentComponent } from 'solid-js'
import type { BrowserAgentDirectory } from './BrowserBindMenu'
import type { BrowserPaneProps } from './BrowserPane'
import type { ToastAction } from '~/components/common/Toast'
import type { BrowserEvent, BrowserInputEvent, BrowserPickSchema, SetBrowserPickerRequestSchema, WatchBrowserRequest, WatchBrowserRequestSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import type { AgentTab, Tab } from '~/stores/tab.types'
import type { FakeStreamChannel } from '~/test-support/channelStreamFake'
import type { FakeMediaRuntimeOptions, OffscreenDecoderFixture } from '~/test-support/mediaMocks'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { __resetProviderRegistryForTest, registerProvider } from '~/components/chat/providers/registry'
import { createBrowserAgentDirectory } from '~/components/shell/browserAgentDirectory'
import { AgentActivityState, AgentInputKind, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { BrowserController, BrowserDialogKind, BrowserEventSchema, BrowserHistoryStep, BrowserReadField, BrowserRecordOperation, BrowserRectSchema, BrowserSessionStatus, BrowserStateSchema, BrowserWindowOperation, WorkerBrowserService } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { MediaCodec, MediaPacketSchema, MediaRecordingFormat, MediaRecordingPageSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { setStorageAccount, setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { WORKER_STREAM_RECONNECT_BACKOFF } from '~/lib/workerPrivateEvents'
import { focusBrowserPane, getBrowserPaneForElement, getFocusedBrowserPane } from '~/stores/focusedBrowserPane.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { fakeAgentDirectory } from '~/test-support/agentDirectory'
import { deferred, flush, settle } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'
import { ANNEX_B_START_CODE, inProcessDecoderClientModule, installOffscreenDecoder } from '~/test-support/mediaMocks'
import { sideChatsFixture } from '~/test-support/sideChats'

type WatchBrowserChannel = FakeStreamChannel<typeof WatchBrowserRequestSchema, typeof BrowserEventSchema>
type BrowserStateInit = Extract<MessageInitShape<typeof BrowserStateSchema>, { $typeName?: never }>

// The E2EE channel: each stream that the pane opens is one that the test drives.
const streamFixture = vi.hoisted(() => ({ current: undefined as WatchBrowserChannel | undefined }))

function testChannel(): WatchBrowserChannel {
  if (!streamFixture.current)
    throw new Error('The test requires its channel fixture.')
  return streamFixture.current
}

// The answer of InspectBrowser to each query, by its case. The pane lists the
// downloads when the state's downloads_seq changes, so an answer keyed by the
// query keeps a test's answer for its own query.
const inspectAnswers = vi.hoisted(() => new Map<string, unknown>())
const rpc = vi.hoisted(() => ({
  openMedia: vi.fn(),
  actOnBrowser: vi.fn(async () => ({})),
  setBrowserControl: vi.fn(async () => ({})),
  sendBrowserInput: vi.fn(async () => ({})),
  inspectBrowser: vi.fn(async (_workerId: string, request: { query: { case: string } }): Promise<unknown> =>
    inspectAnswers.get(request.query.case) ?? {
      result: { case: undefined },
    }),
  readBrowserRecording: vi.fn(async () => create(MediaRecordingPageSchema, { format: MediaRecordingFormat.MJPEG, stillsEnd: true })),
  getWorkerSystemInfo: vi.fn(async () => ({
    name: 'w',
    os: 'linux',
    arch: 'x64',
    homeDir: '/h',
  })),
  getBrowserAvailability: vi.fn(async () => ({
    available: false,
    enabled: true,
    reason: '',
    installCommand: '',
  })),
  setBrowserPicker: vi.fn<(workerId: string, request: MessageInitShape<typeof SetBrowserPickerRequestSchema>) => Promise<unknown>>(),
  bindBrowserTab: vi.fn(),
  listBrowserDevServers: vi.fn(),
  enqueueAgentInput: vi.fn(),
  steerQueuedAgentInput: vi.fn(),
  publishArtifact: vi.fn(),
  listArtifacts: vi.fn(async () => ({ entries: [], nextCursor: '' })),
  registerMediaStream: vi.fn<(channelId: string, correlationId: number, kind: string, streamEpoch: number, port: MessagePort) => void>(),
  unregisterMediaStream: vi.fn(),
}))

vi.mock('~/lib/media/mediaDecoderClient', async importOriginal => inProcessDecoderClientModule(await importOriginal()))

vi.mock('~/lib/media/codecProbe', () => ({
  probeMediaCodecs: async () => ({ videoCodecs: [MediaCodec.H264, MediaCodec.JPEG], audioCodecs: [] }),
}))

vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    getOrOpenChannel: (workerId: string) => testChannel().channel.getOrOpenChannel(workerId),
    getOrOpenMediaChannel: (workerId: string) => {
      rpc.openMedia(workerId)
      return testChannel().channel.getOrOpenChannel(workerId)
    },
    stream: (...args: Parameters<WatchBrowserChannel['channel']['stream']>) => testChannel().channel.stream(...args),
    fatalCloseInfo: () => null,
    registerMediaStream: rpc.registerMediaStream,
    unregisterMediaStream: rpc.unregisterMediaStream,
  },
  workerArtifact: {
    publishArtifact: rpc.publishArtifact,
    listArtifacts: rpc.listArtifacts,
  },
  workerBrowser: {
    actOnBrowser: rpc.actOnBrowser,
    setBrowserControl: rpc.setBrowserControl,
    sendBrowserInput: rpc.sendBrowserInput,
    inspectBrowser: rpc.inspectBrowser,
    readBrowserRecording: rpc.readBrowserRecording,
    setBrowserPicker: rpc.setBrowserPicker,
    bindBrowserTab: rpc.bindBrowserTab,
    listBrowserDevServers: rpc.listBrowserDevServers,
  },
  workerAgentInput: {
    enqueueAgentInput: rpc.enqueueAgentInput,
    steerQueuedAgentInput: rpc.steerQueuedAgentInput,
  },
  workerSystem: {
    getWorkerSystemInfo: rpc.getWorkerSystemInfo,
    getBrowserAvailability: rpc.getBrowserAvailability,
  },
}))

const clipboard = vi.hoisted(() => ({
  copyTextToClipboard: vi.fn(async () => true),
}))
vi.mock('~/lib/clipboard', () => clipboard)

const toasts = vi.hoisted(() => ({
  showWarnToast: vi.fn(),
  showInfoToast: vi.fn<(message: string, action?: ToastAction) => void>(),
}))
vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  ...toasts,
}))

// The Downloads menu reads the preference that shows a saved file; the pane
// renders here without the app's providers.
vi.mock('~/context/PreferencesContext', async importOriginal => ({
  ...await importOriginal<typeof import('~/context/PreferencesContext')>(),
  usePreferences: () => ({
    revealAfterDownload: () => true,
  }),
}))

const { browserStore } = await import('~/stores/browser.store')
const { BrowserPane } = await import('./BrowserPane')

let bitmaps: Array<{ close: ReturnType<typeof vi.fn> }>

let channel: WatchBrowserChannel

beforeEach(() => {
  channel = fakeStreamChannel(WorkerBrowserService.method.watchBrowser)
  streamFixture.current = channel
  inspectAnswers.clear()
  browserStore.reset()
  rpc.setBrowserPicker.mockResolvedValue({})
  rpc.bindBrowserTab.mockResolvedValue({})
  rpc.listBrowserDevServers.mockResolvedValue({ servers: [] })
  rpc.enqueueAgentInput.mockResolvedValue({ snapshot: undefined })
  rpc.steerQueuedAgentInput.mockResolvedValue({ snapshot: undefined })
  ;({ bitmaps } = installBrowserCanvasStubs())
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    x: 0,
    y: 0,
    left: 0,
    top: 0,
    right: 640,
    bottom: 800,
    width: 640,
    height: 800,
    toJSON: () => ({}),
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  // A reset, not a clear: a clear keeps a `mockRejectedValueOnce` that a
  // failed test never reached, and the next test then fails for it. A reset
  // drops it and restores each mock's own implementation.
  vi.resetAllMocks()
})

const OWNER: AgentTab = {
  type: TabType.AGENT,
  id: 'agent-1',
  workspaceId: 'ws',
  workerId: 'w-1',
  agentProvider: AgentProvider.CLAUDE_CODE,
  title: 'fix-auth',
}

/** A second agent on the Worker, whose provider registers no plugin here. */
const OTHER: AgentTab = {
  type: TabType.AGENT,
  id: 'agent-2',
  workspaceId: 'ws',
  workerId: 'w-1',
  agentProvider: AgentProvider.CODEX,
  title: 'api',
}

const TERMINAL: Tab = {
  type: TabType.TERMINAL,
  id: 'terminal-1',
  workspaceId: 'ws',
  title: 'zsh',
}

function directory(overrides: Partial<BrowserAgentDirectory> = {}): BrowserAgentDirectory {
  return fakeAgentDirectory({ agents: () => [OWNER, OTHER], ...overrides })
}

function stateEvent(state: BrowserStateInit): BrowserEvent {
  return create(BrowserEventSchema, {
    event: {
      case: 'state',
      value: {
        tabId: 'b1',
        status: BrowserSessionStatus.READY,
        // Matches the pane's default test dimensions. The Fit fixtures start
        // with a different viewport so they can observe the resize request.
        viewport: { width: 640, height: 800, deviceScaleFactor: 1 },
        activePageId: 'p1',
        pages: [
          { pageId: 'p1', url: 'http://localhost:5173/settings', title: 'Settings' },
        ],
        ...state,
      },
    },
  })
}

function frameEvent(seq: bigint): BrowserEvent {
  return create(BrowserEventSchema, {
    event: {
      case: 'frame',
      value: {
        pageId: 'p1',
        packet: {
          packet: {
            case: 'video',
            value: {
              seq,
              codec: MediaCodec.JPEG,
              keyframe: true,
              data: new Uint8Array([0xFF, 0xD8]),
            },
          },
        },
        deviceWidth: 1280,
        deviceHeight: 800,
        pageScaleFactor: 1,
      },
    },
  })
}

function renderPane(overrides: Partial<BrowserPaneProps> = {}, wrapper?: ParentComponent) {
  const [onScreen, setOnScreen] = createSignal(overrides.onScreen ?? true)
  const [networkWorkerId, setNetworkWorkerId] = createSignal(overrides.networkWorkerId ?? overrides.workerId ?? 'w-1')
  const props: BrowserPaneProps = {
    tabId: 'b1',
    workspaceId: 'ws-1',
    workerId: 'w-1',
    networkWorkerId: 'w-1',
    ownerTabId: 'agent-1',
    boundAgentId: '',
    onScreen: true,
    archived: false,
    resolveTab: id => [OWNER, OTHER, TERMINAL].find(tab => tab.id === id),
    agents: directory(),
    onShowAgent: vi.fn(),
    ...overrides,
  }
  const { unmount } = render(() => <BrowserPane {...props} onScreen={onScreen()} networkWorkerId={networkWorkerId()} />, wrapper ? { wrapper } : undefined)
  return { setOnScreen, setNetworkWorkerId, unmount }
}

/**
 * A ResizeObserver that the test fires by hand. `createRafResizeObserver`
 * runs its callback in the next animation frame, which the test setup runs
 * at once.
 */
class FakeResizeObserver {
  static instances: FakeResizeObserver[] = []
  readonly callback: ResizeObserverCallback
  target: Element | undefined

  constructor(callback: ResizeObserverCallback) {
    this.callback = callback
    FakeResizeObserver.instances.push(this)
  }

  observe(target: Element) {
    this.target = target
  }

  unobserve() {}

  disconnect() {}

  fire() {
    this.callback([
      { target: this.target } as ResizeObserverEntry,
    ], this as unknown as ResizeObserver)
  }
}

/** Make every element's bounding box `width` x `height` from now on. */
function paneOfSize(width: number, height: number) {
  vi.mocked(HTMLElement.prototype.getBoundingClientRect).mockReturnValue({
    x: 0,
    y: 0,
    left: 0,
    top: 0,
    right: width,
    bottom: height,
    width,
    height,
    toJSON: () => ({}),
  })
}

/** Resize the viewport of the pane to `width` x `height`, as its ResizeObserver reports it. */
function resizeViewport(width: number, height: number) {
  paneOfSize(width, height)
  const viewport = screen.getByTestId('browser-viewport')
  const observer = FakeResizeObserver.instances.find(candidate => candidate.target === viewport)
  if (!observer)
    throw new Error('the viewport observes no resize')
  observer.fire()
}

/** The `viewport` actions that the pane sent to the Worker. */
function viewportActs() {
  return rpc.actOnBrowser.mock.calls
    .map(call => (call as unknown as [string, { action: { case: string, value: unknown } }])[1].action)
    .filter(action => action.case === 'viewport')
    .map(action => action.value)
}

async function openedPane(state: BrowserStateInit, overrides: Partial<BrowserPaneProps> = {}, wrapper?: ParentComponent) {
  const pane = renderPane(overrides, wrapper)
  await flush()
  await flush()
  channel.last().message(stateEvent(state))
  await flush()
  return pane
}

describe('BrowserPane', () => {
  describe('with a decoder worker', () => {
    let decoder: OffscreenDecoderFixture | undefined

    afterEach(() => {
      for (const call of rpc.registerMediaStream.mock.calls)
        call[4].close()
      decoder?.restore()
      decoder = undefined
    })

    /** Open the pane with a page that takes typing, and give the media port of the open stream. */
    async function openedOffscreenPane(options: FakeMediaRuntimeOptions = {}) {
      decoder = installOffscreenDecoder(options)
      await openedPane({ controller: BrowserController.USER })
      return decoder
    }

    function postVideo(seq: bigint, codec: MediaCodec) {
      const [, , , streamEpoch, port] = rpc.registerMediaStream.mock.lastCall!
      port.postMessage({
        type: 'packet',
        streamEpoch,
        packetBytes: toBinary(MediaPacketSchema, create(MediaPacketSchema, {
          packet: { case: 'video', value: { seq, codec, keyframe: true, data: Uint8Array.of(...ANNEX_B_START_CODE, 0x65) } },
        })),
      })
    }

    /** Type two keys, of which the second one waits for the answer to the first. */
    function typeWithAPendingBatch() {
      const first = deferred<unknown>()
      rpc.sendBrowserInput.mockReturnValueOnce(first.promise as never)
      const keyboard = screen.getByTestId('browser-keyboard')
      return {
        type: async () => {
          fireEvent.keyDown(keyboard, { key: 'a', code: 'KeyA' })
          await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledOnce())
          fireEvent.keyDown(keyboard, { key: 'b', code: 'KeyB' })
        },
        answer: () => first.resolve({}),
      }
    }

    it('recovers from a stream that it cannot decode without a new stream or the loss of typed input', async () => {
      await openedOffscreenPane({ failsCodec: codec => codec.startsWith('avc1') })
      const stream = channel.last()
      const requests = () => (stream.send.mock.calls as unknown as Array<[WatchBrowserRequest]>)
        .map(([request]) => request)
        .filter(request => request.feedback?.requestKeyframe)
      expect(stream.request.config?.supportedCodecs).toEqual([MediaCodec.H264, MediaCodec.JPEG])
      const typing = typeWithAPendingBatch()
      await typing.type()

      postVideo(1n, MediaCodec.H264)
      await waitFor(() => expect(requests()).toHaveLength(1))
      expect(requests()[0]!.config).toBeUndefined()
      postVideo(2n, MediaCodec.H264)
      await waitFor(() => expect(requests()).toHaveLength(2))
      expect(requests()[1]!.config?.supportedCodecs).toEqual([MediaCodec.JPEG])

      typing.answer()
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2))
      expect(channel.streams).toHaveLength(1)
      expect(stream.cancel).not.toHaveBeenCalled()
    })

    it('keeps the first picture of a restarted browser that the worker drew before the page learned of the restart', async () => {
      decoder = installOffscreenDecoder()
      await openedPane({ restartId: 'first' })
      const { ctx } = decoder.canvases[0]!
      const viewport = screen.getByTestId('browser-viewport')
      postVideo(1n, MediaCodec.JPEG)
      channel.last().message(frameEvent(1n))
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))

      postVideo(2n, MediaCodec.JPEG)
      await waitFor(() => expect(ctx.drawCalls).toHaveLength(2))
      const cleared = ctx.clearCalls.length
      channel.last().message(stateEvent({ restartId: 'second' }))
      expect(viewport).not.toHaveAttribute('data-frame-seq')
      channel.last().message(frameEvent(2n))
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '2'))
      // The worker answers a later frame after it took the clear.
      postVideo(3n, MediaCodec.JPEG)
      await waitFor(() => expect(ctx.drawCalls).toHaveLength(3))
      expect(ctx.clearCalls).toHaveLength(cleared)
    })

    it('removes the picture of a browser that restarted, until the new one arrives', async () => {
      decoder = installOffscreenDecoder()
      await openedPane({ restartId: 'first' })
      const { ctx } = decoder.canvases[0]!
      postVideo(1n, MediaCodec.JPEG)
      channel.last().message(frameEvent(1n))
      await waitFor(() => expect(ctx.showsPicture).toBe(true))
      channel.last().message(stateEvent({ restartId: 'second' }))
      await waitFor(() => expect(ctx.showsPicture).toBe(false))
      expect(screen.getByTestId('browser-viewport')).not.toHaveAttribute('data-frame-seq')
    })

    it('opens the stream again after the decoder worker fails, and keeps typed input', async () => {
      const { worker, canvases } = await openedOffscreenPane()
      const typing = typeWithAPendingBatch()
      await typing.type()
      worker.simulateCrash('The GPU process ended.')
      await waitFor(() => expect(channel.streams).toHaveLength(2))
      expect(rpc.registerMediaStream).toHaveBeenCalledTimes(2)
      typing.answer()
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2))
      postVideo(1n, MediaCodec.JPEG)
      await waitFor(() => expect(canvases[1]?.ctx.drawCalls).toHaveLength(1))
    })
  })

  it('watches its tab on its Worker while on screen', async () => {
    renderPane()
    await waitFor(() => expect(channel.streams).toHaveLength(1))
    expect(channel.last().request).toMatchObject({ tabId: 'b1' })
  })

  it('holds no stream while it starts hidden', async () => {
    renderPane({ onScreen: false })
    await flush()
    await flush()
    expect(channel.streams).toHaveLength(0)
  })

  // Hiding pauses screencast frames via 0x0 view while retaining the preview and
  // keeping the stream warm for a 30 s grace window before closing.
  it('pauses its stream with a 30 s grace window, retains its preview frame, and reopens after grace expiry', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    try {
      const { setOnScreen } = await openedPane({ controller: BrowserController.AGENT })
      resizeViewport(800, 600)
      await flush()
      channel.last().message(frameEvent(1n))
      await waitFor(() => expect(screen.getByTestId('browser-viewport')).toHaveAttribute('data-frame-seq', '1'))
      const first = channel.last()

      // Hiding pauses via 0x0 without closing immediately and retains the preview frame.
      setOnScreen(false)
      await flush()
      expect(first.cancel).not.toHaveBeenCalled()
      expect(first.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 0, height: 0 }),
      }))
      expect(screen.getByTestId('browser-viewport')).toHaveAttribute('data-frame-seq', '1')
      for (const bitmap of bitmaps)
        expect(bitmap.close).toHaveBeenCalledOnce()

      // Resizing while off-screen during the grace window must NOT unpause the stream.
      const sendCountWhileHidden = first.send.mock.calls.length
      resizeViewport(900, 700)
      await flush()
      expect(first.send).toHaveBeenCalledTimes(sendCountWhileHidden)

      // Returning within 30 s cancels the grace timer and resumes the same stream.
      vi.advanceTimersByTime(15_000)
      setOnScreen(true)
      await flush()
      expect(channel.streams).toHaveLength(1)
      expect(first.cancel).not.toHaveBeenCalled()
      expect(first.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 900, height: 700 }),
      }))

      // Hiding for the full 30 s grace window closes the stream; showing reopens a fresh one.
      setOnScreen(false)
      await flush()
      vi.advanceTimersByTime(29_999)
      expect(first.cancel).not.toHaveBeenCalled()
      vi.advanceTimersByTime(1)
      expect(first.cancel).toHaveBeenCalledOnce()

      setOnScreen(true)
      await waitFor(() => expect(channel.streams).toHaveLength(2))
      expect(channel.at(1)).not.toBe(first)
    }
    finally {
      vi.unstubAllGlobals()
      vi.useRealTimers()
    }
  })

  it('pauses screencast frames with a 0x0 view when the document hides and restores on visible without closing the stream', async () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const descriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState')
    const setVisibility = (state: DocumentVisibilityState) => {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => state,
      })
      document.dispatchEvent(new Event('visibilitychange'))
    }
    try {
      await openedPane({ controller: BrowserController.USER })
      const active = channel.last()
      resizeViewport(800, 600)
      await flush()
      expect(active.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 800, height: 600 }),
      }))

      setVisibility('hidden')
      await flush()
      expect(active.cancel).not.toHaveBeenCalled()
      expect(active.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 0, height: 0 }),
      }))

      // A viewport resize while hidden must not resume screencast frames.
      const sendCountWhileHidden = active.send.mock.calls.length
      resizeViewport(900, 700)
      await flush()
      expect(active.send).toHaveBeenCalledTimes(sendCountWhileHidden)

      // Returning to visible restores the latest viewport size on the same stream.
      setVisibility('visible')
      await flush()
      expect(channel.streams).toHaveLength(1)
      expect(active.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 900, height: 700 }),
      }))
    }
    finally {
      vi.unstubAllGlobals()
      if (descriptor)
        Object.defineProperty(document, 'visibilityState', descriptor)
      else
        delete (document as { visibilityState?: DocumentVisibilityState }).visibilityState
      document.dispatchEvent(new Event('visibilitychange'))
    }
  })

  it('keeps the paused 0x0 view when document visibility toggles while off-screen during the grace window', async () => {
    FakeResizeObserver.instances = []
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    const descriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState')
    const setVisibility = (state: DocumentVisibilityState) => {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => state,
      })
      document.dispatchEvent(new Event('visibilitychange'))
    }
    try {
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER })
      const first = channel.last()
      resizeViewport(800, 600)
      await flush()
      expect(first.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 800, height: 600 }),
      }))

      // Hide the pane so the stream pauses at 0x0 within the 30 s grace window.
      setOnScreen(false)
      await flush()
      expect(first.cancel).not.toHaveBeenCalled()
      expect(first.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 0, height: 0 }),
      }))
      const sendCountWhileHidden = first.send.mock.calls.length

      // Toggling outer document visibility while off-screen must never unpause the stream.
      setVisibility('hidden')
      await flush()
      setVisibility('visible')
      await flush()
      expect(first.cancel).not.toHaveBeenCalled()
      expect(first.send).toHaveBeenCalledTimes(sendCountWhileHidden)
      expect(first.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 0, height: 0 }),
      }))

      // Returning the pane to the screen restores the real view size on the same stream.
      setOnScreen(true)
      await flush()
      expect(channel.streams).toHaveLength(1)
      expect(first.send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: expect.objectContaining({ width: 800, height: 600 }),
      }))
    }
    finally {
      vi.unstubAllGlobals()
      if (descriptor)
        Object.defineProperty(document, 'visibilityState', descriptor)
      else
        delete (document as { visibilityState?: DocumentVisibilityState }).visibilityState
      document.dispatchEvent(new Event('visibilitychange'))
    }
  })

  it('clears the retained preview and closes the stream on same-account newSession and account switch', async () => {
    const initialAccount = storageAccountId()!
    const { setOnScreen } = await openedPane({ controller: BrowserController.USER })
    const first = channel.last()
    first.message(frameEvent(1n))
    const viewport = screen.getByTestId('browser-viewport')
    const canvas = viewport.querySelector('canvas')!
    await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
    expect(canvas.width).toBeGreaterThan(0)

    // Hide the pane so the preview is retained and the stream stays open in the grace window.
    setOnScreen(false)
    await flush()
    expect(first.cancel).not.toHaveBeenCalled()
    expect(viewport).toHaveAttribute('data-frame-seq', '1')

    // Same-account newSession must clear the retained preview and close the paused stream.
    setStorageAccount(initialAccount, { newSession: true })
    await flush()
    expect(first.cancel).toHaveBeenCalledOnce()
    expect(viewport).not.toHaveAttribute('data-frame-seq')
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)
    expect(channel.streams).toHaveLength(1)

    // Re-show to open a fresh stream, paint a new frame, then hide again.
    setOnScreen(true)
    await waitFor(() => expect(channel.streams).toHaveLength(2))
    const second = channel.last()
    second.message(stateEvent({ controller: BrowserController.USER }))
    second.message(frameEvent(2n))
    await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '2'))
    expect(canvas.width).toBeGreaterThan(0)

    setOnScreen(false)
    await flush()
    expect(second.cancel).not.toHaveBeenCalled()
    expect(viewport).toHaveAttribute('data-frame-seq', '2')

    // Switching to another storage account must clear the retained preview and close the stream.
    setStorageAccountForTests('other-browser-pane-user')
    await flush()
    expect(second.cancel).toHaveBeenCalledOnce()
    expect(viewport).not.toHaveAttribute('data-frame-seq')
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)
    expect(channel.streams).toHaveLength(2)
  })

  // The shell passes props that read the tab's metadata, which a new page URL
  // or a binding replaces. Only a new Worker, a new tab, or a change of
  // visibility may open the stream again: a reopened stream restarts the
  // screencast and draws the page again.
  it('keeps its stream when the tab\'s metadata changes but its Worker and visibility do not', async () => {
    const [tab, setTab] = createSignal({ workerId: 'w-1', url: 'http://127.0.0.1:5173/a' })
    render(() => (
      <BrowserPane
        tabId="b1"
        workspaceId="ws-1"
        workerId={tab().workerId}
        networkWorkerId={tab().workerId}
        ownerTabId="agent-1"
        boundAgentId=""
        onScreen={tab().workerId !== ''}
        archived={false}
        resolveTab={id => [OWNER, OTHER, TERMINAL].find(t => t.id === id)}
        agents={directory()}
        onShowAgent={vi.fn()}
      />
    ))
    await waitFor(() => expect(channel.streams).toHaveLength(1))
    const first = channel.last()

    setTab({ workerId: 'w-1', url: 'http://127.0.0.1:5173/b' })
    await flush()
    await flush()
    expect(first.cancel).not.toHaveBeenCalled()
    expect(channel.streams).toHaveLength(1)

    setTab({ workerId: 'w-2', url: 'http://127.0.0.1:5173/b' })
    await waitFor(() => expect(channel.streams).toHaveLength(2))
    expect(first.cancel).toHaveBeenCalledOnce()
  })

  it('acknowledges each frame it paints', async () => {
    await openedPane({ controller: BrowserController.AGENT })
    channel.last().message(frameEvent(1n))
    await waitFor(() => expect(channel.last().send).toHaveBeenCalledWith({ tabId: 'b1', feedback: { lastDecodedSeq: 1n, decodeQueueDepth: 0 } }))
    expect(screen.getByTestId('browser-viewport')).toHaveAttribute('data-frame-seq', '1')
  })

  // Not painted, but answered: the Worker sends no more frames than two that
  // wait for an answer, and the store records only what the pane shows.
  it('discards a pending paint when the stream reconnects and reuses the sequence', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })
    try {
      const previous = deferred<ImageBitmap>()
      const current = deferred<ImageBitmap>()
      const staleBitmap = {
        width: 800,
        height: 800,
        close: vi.fn(),
      } as unknown as ImageBitmap
      const newBitmap = {
        width: 1280,
        height: 800,
        close: vi.fn(),
      } as unknown as ImageBitmap
      const decode = vi.mocked(createImageBitmap)
      decode.mockReturnValueOnce(previous.promise).mockReturnValueOnce(current.promise)
      await openedPane({ controller: BrowserController.USER })
      const oldStream = channel.last()
      oldStream.message(frameEvent(1n))
      await vi.advanceTimersByTimeAsync(0)
      expect(decode).toHaveBeenCalledTimes(1)

      oldStream.error(new Error('The channel closed.'))
      await vi.advanceTimersByTimeAsync(WORKER_STREAM_RECONNECT_BACKOFF.maxMs)
      expect(channel.streams).toHaveLength(2)
      const newStream = channel.last()
      newStream.message(frameEvent(1n))
      await vi.advanceTimersByTimeAsync(0)

      previous.resolve(staleBitmap)
      await vi.advanceTimersByTimeAsync(0)
      expect(staleBitmap.close).toHaveBeenCalledOnce()
      expect(newStream.send).not.toHaveBeenCalled()
      expect(screen.getByTestId('browser-viewport')).not.toHaveAttribute('data-frame-seq')

      expect(decode).toHaveBeenCalledTimes(2)
      current.resolve(newBitmap)
      await vi.advanceTimersByTimeAsync(0)
      expect(newStream.send).toHaveBeenCalledExactlyOnceWith({ tabId: 'b1', feedback: { lastDecodedSeq: 1n, decodeQueueDepth: 0 } })
      expect(screen.getByTestId('browser-viewport')).toHaveAttribute('data-frame-seq', '1')
      expect(screen.getByTestId('browser-viewport')).toHaveAttribute('data-frame-aspect', '1.6')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('acknowledges a frame that does not decode, and records no frame', async () => {
    vi.mocked(createImageBitmap).mockRejectedValueOnce(new Error('bad jpeg'))
    await openedPane({ controller: BrowserController.AGENT })
    channel.last().message(frameEvent(1n))
    await waitFor(() => expect(channel.last().send).toHaveBeenCalledWith({ tabId: 'b1', feedback: { lastDecodedSeq: 1n, decodeQueueDepth: 0 } }))
    expect(screen.getByTestId('browser-viewport')).not.toHaveAttribute('data-frame-seq')
  })

  it('closes its stream for good when it unmounts', async () => {
    const { unmount } = await openedPane({ controller: BrowserController.AGENT })
    const stream = channel.last()
    unmount()
    expect(stream.cancel).toHaveBeenCalledOnce()
    expect(browserStore.connection('b1')).toBe('idle')
    await flush()
    await flush()
    expect(channel.streams).toHaveLength(1)
  })

  it.each(['before release', 'after release'])('discards a touch target when the page navigates %s', async (when) => {
    const answer = deferred<unknown>()
    inspectAnswers.set('textInputAt', answer.promise)
    await openedPane({ controller: BrowserController.USER })
    const stream = channel.last()
    stream.message(frameEvent(1n))
    const viewport = screen.getByTestId('browser-viewport')
    await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
    const finger = {
      pointerType: 'touch',
      pointerId: 7,
      clientX: 320,
      clientY: 400,
    }
    fireEvent.pointerDown(viewport, finger)
    expect(rpc.inspectBrowser).toHaveBeenCalledWith('w-1', {
      target: { tabId: 'b1', pageId: 'p1' },
      query: {
        case: 'textInputAt',
        value: { x: 640, y: 400 },
      },
    })
    const field = {
      result: { case: 'textInputAt', value: true },
    }
    const beforeRelease = when === 'before release'
    if (beforeRelease) {
      answer.resolve(field)
      await settle()
    }
    else {
      fireEvent.pointerUp(viewport, finger)
    }
    stream.message(stateEvent({
      controller: BrowserController.USER,
      pages: [
        { pageId: 'p1', url: 'http://localhost:5173/other', title: 'Other' },
      ],
    }))
    if (beforeRelease)
      fireEvent.pointerUp(viewport, finger)
    else
      answer.resolve(field)
    await settle()
    expect(screen.getByTestId('browser-keyboard')).not.toHaveFocus()
    expect(screen.queryByTestId('browser-show-keyboard')).toBeNull()
    if (beforeRelease)
      expect(rpc.sendBrowserInput).not.toHaveBeenCalled()
  })

  it('sends the user\'s input to SendBrowserInput for its tab, numbered under one viewer', async () => {
    await openedPane({ controller: BrowserController.USER })
    channel.last().message(frameEvent(1n))
    const viewport = screen.getByTestId('browser-viewport')
    await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
    fireEvent.pointerDown(viewport, {
      pointerType: 'mouse',
      pointerId: 1,
      button: 0,
      buttons: 1,
      clientX: 320,
      clientY: 400,
    })
    fireEvent.pointerUp(viewport, {
      pointerType: 'mouse',
      pointerId: 1,
      button: 0,
      buttons: 0,
      clientX: 320,
      clientY: 400,
    })
    await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2))
    const batches = rpc.sendBrowserInput.mock.calls.map(call => call as unknown as [string, { tabId: string, viewerId: string, seq: bigint, events: BrowserInputEvent[] }])
    expect(batches.map(([workerId]) => workerId)).toEqual(['w-1', 'w-1'])
    expect(batches[0]![1]).toMatchObject({ tabId: 'b1', seq: 1n })
    expect(batches[1]![1]).toMatchObject({ tabId: 'b1', viewerId: batches[0]![1].viewerId, seq: 2n })
    expect(batches.flatMap(([, batch]) => batch.events).map(event => event.event.case === 'mouse' && [event.event.value.x, event.event.value.y]))
      .toEqual([
        [640, 400],
        [640, 400],
      ])
  })

  // The control channel carries the input, and the media channel the stream. The control channel can
  // fail alone, and the page then stays live.
  it('sends an input batch again, and the later input, when only the input fails', async () => {
    rpc.sendBrowserInput.mockRejectedValueOnce(new ChannelError('transport', 'channel disconnected'))
    await openedPane({ controller: BrowserController.USER })
    fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'a', code: 'KeyA' })
    await settle()
    expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2)
    expect(rpc.sendBrowserInput.mock.calls[1]).toEqual(rpc.sendBrowserInput.mock.calls[0])
    fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'b', code: 'KeyB' })
    await settle()
    expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(3)
    expect(channel.streams).toHaveLength(1)
  })

  // The input queue lives as long as the stream: a batch that failed on the
  // way goes again, with its own seq, once the stream answers again.
  it('sends an input batch that failed on the way again when its stream answers again', async () => {
    // Only the reconnect's backoff runs on a fake clock; the input queue's
    // animation frame stays the setup's synchronous one.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })
    try {
      const failed = deferred<never>()
      rpc.sendBrowserInput.mockReturnValueOnce(failed.promise)
      await openedPane({ controller: BrowserController.USER })
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'a', code: 'KeyA' })
      await vi.advanceTimersByTimeAsync(0)
      channel.last().error(new Error('The channel closed.'))
      failed.reject(new ChannelError('transport', 'The channel closed.'))
      await vi.advanceTimersByTimeAsync(WORKER_STREAM_RECONNECT_BACKOFF.maxMs)
      expect(channel.streams).toHaveLength(2)
      expect(rpc.sendBrowserInput, 'a stream that has not answered resends nothing').toHaveBeenCalledOnce()

      channel.last().message(stateEvent({ controller: BrowserController.USER }))
      await vi.advanceTimersByTimeAsync(0)
      expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2)
      expect(rpc.sendBrowserInput.mock.calls[1]).toEqual(rpc.sendBrowserInput.mock.calls[0])
    }
    finally {
      vi.useRealTimers()
    }
  })

  // The tab's state stays in the store while the tab waits for a Worker, but
  // nothing that needs the Worker may act.
  it('watches nothing and acts on nothing before the tab has a Worker', async () => {
    browserStore.applyState('b1', create(BrowserStateSchema, {
      tabId: 'b1',
      status: BrowserSessionStatus.READY,
      controller: BrowserController.USER,
      windowSupported: true,
      activePageId: 'p1',
      pages: [
        { pageId: 'p1', url: 'http://localhost:5173/settings', title: 'Settings' },
      ],
    }))
    renderPane({ workerId: '' })
    await flush()
    await flush()
    expect(channel.channel.getOrOpenChannel).not.toHaveBeenCalled()
    expect(screen.getByTestId('browser-record')).toBeDisabled()
    expect(screen.getByTestId('browser-window')).toBeDisabled()
    expect(screen.getByTestId('browser-pick')).toBeDisabled()
    fireEvent.click(screen.getByTestId('browser-activity-toggle'))
    expect(screen.queryByTestId('browser-activity-panel')).toBeNull()
    screen.getByTestId('browser-keyboard').focus()
    getFocusedBrowserPane()?.toggleElementPicker()
    expect(rpc.setBrowserPicker).not.toHaveBeenCalled()
  })

  it.each([
    { ownerTabId: 'agent-1', boundAgentId: '' },
    { ownerTabId: '', boundAgentId: 'agent-1' },
  ])('shows agent control with association $ownerTabId and $boundAgentId', async (association) => {
    await openedPane({ controller: BrowserController.AGENT }, association)
    const banner = screen.getByTestId('browser-control-banner')
    expect(banner).toHaveAttribute('data-controller', 'agent')
    expect(banner).toHaveTextContent('Agents control this browser')
  })

  it('takes control for the user, and hands it back', async () => {
    await openedPane({ controller: BrowserController.AGENT })
    fireEvent.click(screen.getByTestId('browser-take-control'))
    await flush()
    expect(rpc.setBrowserControl).toHaveBeenCalledWith('w-1', { tabId: 'b1', controller: BrowserController.USER })

    channel.last().message(stateEvent({ controller: BrowserController.USER }))
    await flush()
    fireEvent.click(screen.getByTestId('browser-hand-back'))
    await flush()
    expect(rpc.setBrowserControl).toHaveBeenLastCalledWith('w-1', { tabId: 'b1', controller: BrowserController.AGENT })
  })

  it('warns when it cannot take control, and when it cannot hand control back', async () => {
    const refusal = new Error('the Worker refused')
    rpc.setBrowserControl.mockRejectedValueOnce(refusal)
    await openedPane({ controller: BrowserController.AGENT })
    fireEvent.click(screen.getByTestId('browser-take-control'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot take control of the browser', refusal))
    await waitFor(() => expect(screen.getByTestId('browser-take-control')).toBeEnabled())

    channel.last().message(stateEvent({ controller: BrowserController.USER }))
    await flush()
    rpc.setBrowserControl.mockRejectedValueOnce(refusal)
    fireEvent.click(screen.getByTestId('browser-hand-back'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenLastCalledWith('Cannot hand the browser back', refusal))
    await waitFor(() => expect(screen.getByTestId('browser-hand-back')).toBeEnabled())
  })

  it('warns when the browser does not do an action of the toolbar', async () => {
    const refusal = new Error('the page is gone')
    rpc.actOnBrowser.mockRejectedValueOnce(refusal)
    await openedPane({ controller: BrowserController.USER })
    const field = screen.getByTestId('browser-url')
    fireEvent.input(field, {
      target: { value: 'localhost:3000' },
    })
    fireEvent.submit(field.closest('form')!)
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('The browser did not do that', refusal))
  })

  it('opens the stream again on Start again', async () => {
    await openedPane({ status: BrowserSessionStatus.SUSPENDED, controller: BrowserController.AGENT })
    const first = channel.last()
    fireEvent.click(screen.getByTestId('browser-start-again'))
    await waitFor(() => expect(channel.streams).toHaveLength(2))
    expect(first.cancel).toHaveBeenCalledOnce()
  })

  // The status message states the network Worker by its id; the pane identifies
  // it as this client knows it, or by its id when it knows no name.
  it('identifies the network Worker that the status reports offline', async () => {
    await openedPane({
      controller: BrowserController.AGENT,
      statusMessage: 'network worker w-net is offline',
      unreachableNetworkWorkerId: 'w-net',
    })
    expect(screen.getByTestId('browser-status-notice')).toHaveTextContent('The network Worker w-net is offline or unreachable.')
  })

  it('offers the setup command from a sandbox failure even when the initial probe passed', async () => {
    const installCommand = 'leapmux daemon worker browser setup'
    await openedPane({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: 'AppArmor refused the browser.', installCommand }, { workerId: 'w-sandbox' })
    expect(screen.getByTestId('browser-install-command')).toHaveTextContent(installCommand)
    expect(screen.getByTestId('browser-install-command-copy')).toHaveTextContent('Copy')
    channel.last().message(stateEvent({ status: BrowserSessionStatus.READY }))
    expect(screen.queryByTestId('browser-install-command')).toBeNull()
  })

  it('shows the install command that the Worker reports after Check again', async () => {
    rpc.getBrowserAvailability
      .mockResolvedValueOnce({
        available: false,
        enabled: true,
        reason: '',
        installCommand: '',
      })
      .mockResolvedValueOnce({
        available: false,
        enabled: true,
        reason: '',
        installCommand: 'leapmux browser install',
      })
    await openedPane({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: 'No browser here.' }, { workerId: 'w-install' })
    expect(screen.queryByTestId('browser-install-command')).toBeNull()
    await waitFor(() => expect(rpc.getBrowserAvailability).toHaveBeenCalledWith('w-install'))
    fireEvent.click(screen.getByTestId('browser-check-again'))
    await waitFor(() => expect(channel.streams).toHaveLength(2))
    channel.last().message(stateEvent({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: 'No browser here.' }))
    expect(await screen.findByTestId('browser-install-command')).toHaveTextContent('leapmux browser install')
    expect(rpc.getBrowserAvailability).toHaveBeenCalledTimes(2)
  })

  it('disables the page controls while an agent controls, and enables them for the user', async () => {
    await openedPane({ controller: BrowserController.AGENT })
    expect(screen.getByTestId('browser-url')).toBeDisabled()
    channel.last().message(stateEvent({ controller: BrowserController.USER }))
    await flush()
    expect(screen.getByTestId('browser-url')).toBeEnabled()
  })

  it('points a press on the page at Take control while an agent controls', async () => {
    await openedPane({ controller: BrowserController.AGENT })
    fireEvent.pointerDown(screen.getByTestId('browser-viewport'), {
      pointerType: 'mouse',
      pointerId: 1,
      button: 0,
      buttons: 1,
      clientX: 320,
      clientY: 400,
    })
    expect(document.activeElement).toBe(screen.getByTestId('browser-take-control'))
  })

  it('takes nothing in an archived workspace', async () => {
    await openedPane({ controller: BrowserController.USER }, { archived: true })
    expect(screen.getByTestId('browser-hand-back')).toBeDisabled()
    expect(screen.getByTestId('browser-url')).toBeDisabled()
  })

  it('navigates from the URL field', async () => {
    await openedPane({ controller: BrowserController.USER })
    const field = screen.getByTestId('browser-url')
    fireEvent.input(field, {
      target: { value: 'localhost:3000' },
    })
    fireEvent.submit(field.closest('form')!)
    expect(rpc.actOnBrowser).toHaveBeenCalledWith('w-1', {
      target: { tabId: 'b1' },
      action: { case: 'navigateUrl', value: 'http://localhost:3000' },
    })
  })

  describe('the more menu', () => {
    it('opens the active page in the system browser when the shell can', async () => {
      const onOpenInSystemBrowser = vi.fn()
      await openedPane({
        controller: BrowserController.AGENT,
        activePageId: 'p1',
        pages: [
          { pageId: 'p1', url: 'http://localhost:5173/settings', loopbackAddress: '::1' },
        ],
      }, { onOpenInSystemBrowser })
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-open-in-system-browser'))
      expect(onOpenInSystemBrowser).toHaveBeenCalledExactlyOnceWith({ url: 'http://localhost:5173/settings', loopbackAddress: '::1' })
    })

    it('offers no system browser when the shell cannot open one', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      expect(screen.queryByTestId('browser-open-in-system-browser')).toBeNull()
    })

    it('copies the URL of the active page, and says so', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-copy-url'))
      await waitFor(() => expect(toasts.showInfoToast).toHaveBeenCalledExactlyOnceWith('Copied the URL'))
      expect(clipboard.copyTextToClipboard).toHaveBeenCalledExactlyOnceWith('http://localhost:5173/settings')
    })

    // The clipboard helper announces its own failure.
    it('says nothing more when the URL does not copy', async () => {
      clipboard.copyTextToClipboard.mockResolvedValueOnce(false)
      await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-copy-url'))
      await waitFor(() => expect(clipboard.copyTextToClipboard).toHaveBeenCalledOnce())
      await flush()
      expect(toasts.showInfoToast).not.toHaveBeenCalled()
    })

    it('opens the stream again on Reload Session', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      const first = channel.last()
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-reload-session'))
      await waitFor(() => expect(channel.streams).toHaveLength(2))
      expect(first.cancel).toHaveBeenCalledOnce()
      expect(channel.last().request).toMatchObject({ tabId: 'b1' })
    })
  })

  describe('fit to pane', () => {
    beforeEach(() => {
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout'],
      })
      FakeResizeObserver.instances = []
      vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    })

    afterEach(() => {
      vi.useRealTimers()
    })

    async function openFitPane(state: BrowserStateInit = {}) {
      const pane = await openedPane({
        controller: BrowserController.USER,
        viewport: { width: 1280, height: 800, deviceScaleFactor: 1 },
        ...state,
      })
      await vi.advanceTimersByTimeAsync(0)
      return pane
    }

    function chooseViewport(testId: string) {
      fireEvent.click(screen.getByTestId('browser-viewport-menu-trigger'))
      fireEvent.click(screen.getByTestId(testId))
    }

    it('selects Fit to Pane by default and fits a ready pane', async () => {
      await openFitPane()
      fireEvent.click(screen.getByTestId('browser-viewport-menu-trigger'))
      expect(screen.getByTestId('browser-viewport-fit')).toHaveAttribute('aria-checked', 'true')
      expect(viewportActs()).toEqual([
        { width: 640, height: 800, deviceScaleFactor: 1 },
      ])
    })

    it('fits the measured size when the Worker becomes ready under user control', async () => {
      await openFitPane({ status: BrowserSessionStatus.STARTING })
      resizeViewport(1050, 690)
      expect(viewportActs()).toEqual([])

      channel.last().message(stateEvent({ controller: BrowserController.USER }))
      await vi.advanceTimersByTimeAsync(0)
      expect(viewportActs()).toEqual([
        { width: 1050, height: 690, deviceScaleFactor: 1 },
      ])
    })

    it('waits for a nonempty viewport before fitting', async () => {
      paneOfSize(0, 0)
      await openFitPane()
      expect(viewportActs()).toEqual([])
      resizeViewport(850, 555)
      await vi.advanceTimersByTimeAsync(0)
      expect(viewportActs()).toEqual([
        { width: 850, height: 555, deviceScaleFactor: 1 },
      ])
    })

    it('keeps dimensions in CSS pixels and applies the client device pixel ratio', async () => {
      vi.stubGlobal('devicePixelRatio', 2)
      paneOfSize(980, 715)
      await openFitPane()
      expect(viewportActs()).toEqual([
        { width: 980, height: 715, deviceScaleFactor: 2 },
      ])
      expect(channel.last().request.view).toEqual({ width: 980, height: 715, devicePixelRatio: 2 })
    })

    it('does not fit until the user takes control', async () => {
      await openFitPane({ controller: BrowserController.AGENT })
      resizeViewport(880, 675)
      expect(viewportActs()).toEqual([])
      channel.last().message(stateEvent({ controller: BrowserController.USER }))
      await vi.advanceTimersByTimeAsync(0)
      expect(viewportActs()).toEqual([
        { width: 880, height: 675, deviceScaleFactor: 1 },
      ])
    })

    it('keeps the page viewport within the Worker\'s limits, in whole px', async () => {
      vi.stubGlobal('devicePixelRatio', 6)
      paneOfSize(120.4, 5000)
      await openFitPane()
      expect(viewportActs()).toEqual([
        { width: 200, height: 3840, deviceScaleFactor: 4 },
      ])
    })

    // A drag of the pane's edge resizes it many times; the page resizes once,
    // after the last one.
    it('follows the pane once a resize settles, and tells the stream each new size at once', async () => {
      await openFitPane()
      resizeViewport(1000, 600)
      vi.advanceTimersByTime(200)
      resizeViewport(1002.4, 601)
      expect(channel.last().send).toHaveBeenLastCalledWith(expect.objectContaining({
        view: { width: 1002, height: 601, devicePixelRatio: 1 },
      }))
      vi.advanceTimersByTime(299)
      expect(viewportActs()).toHaveLength(1)
      vi.advanceTimersByTime(1)
      expect(viewportActs()).toEqual([
        { width: 640, height: 800, deviceScaleFactor: 1 },
        { width: 1002, height: 601, deviceScaleFactor: 1 },
      ])
    })

    it('stops following the pane once a fixed size is chosen, and drops a fit that waited', async () => {
      await openFitPane()
      resizeViewport(1000, 600)
      chooseViewport('browser-viewport-1280x800')
      vi.advanceTimersByTime(300)
      resizeViewport(900, 500)
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        viewport: { width: 1280, height: 800, deviceScaleFactor: 1 },
      }))
      vi.advanceTimersByTime(300)
      fireEvent.click(screen.getByTestId('browser-viewport-menu-trigger'))
      expect(screen.getByTestId('browser-viewport-fit')).toHaveAttribute('aria-checked', 'false')
      expect(screen.getByTestId('browser-viewport-1280x800')).toHaveAttribute('aria-checked', 'true')
      expect(viewportActs()).toEqual([
        { width: 640, height: 800, deviceScaleFactor: 1 },
        { width: 1280, height: 800 },
      ])
    })

    it('does not follow the pane while an agent controls', async () => {
      await openFitPane()
      channel.last().message(stateEvent({ controller: BrowserController.AGENT }))
      await flush()
      resizeViewport(1000, 600)
      vi.advanceTimersByTime(300)
      expect(viewportActs()).toEqual([
        { width: 640, height: 800, deviceScaleFactor: 1 },
      ])
    })

    it.each(['hands control back', 'hides the pane', 'collapses the viewport'])('drops a pending fit when the user %s', async (transition) => {
      const { setOnScreen } = await openFitPane()
      resizeViewport(1000, 600)
      if (transition === 'hands control back')
        channel.last().message(stateEvent({ controller: BrowserController.AGENT }))
      else if (transition === 'hides the pane')
        setOnScreen(false)
      else
        resizeViewport(0, 0)
      await vi.advanceTimersByTimeAsync(300)
      expect(viewportActs()).toEqual([
        { width: 640, height: 800, deviceScaleFactor: 1 },
      ])
    })

    it('can select Fit to Pane after using a fixed preset', async () => {
      await openFitPane()
      chooseViewport('browser-viewport-1280x800')
      resizeViewport(1000, 600)
      chooseViewport('browser-viewport-fit')
      await vi.advanceTimersByTimeAsync(0)
      expect(viewportActs()).toEqual([
        { width: 640, height: 800, deviceScaleFactor: 1 },
        { width: 1280, height: 800 },
        { width: 1000, height: 600, deviceScaleFactor: 1 },
      ])
    })
  })

  describe('copy', () => {
    function pressCopy() {
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), {
        key: 'c',
        code: 'KeyC',
        ctrlKey: true,
        metaKey: true,
      })
    }

    it('writes the page\'s selection to the clipboard while the user controls', async () => {
      inspectAnswers.set('read', {
        result: {
          case: 'read',
          value: { value: 'selected text' },
        },
      })
      await openedPane({ controller: BrowserController.USER })
      pressCopy()
      await waitFor(() => expect(clipboard.copyTextToClipboard).toHaveBeenCalledWith('selected text', { announceFailure: false }))
      expect(rpc.inspectBrowser).toHaveBeenCalledWith('w-1', {
        target: { tabId: 'b1' },
        query: {
          case: 'read',
          value: { field: BrowserReadField.SELECTION },
        },
      })
      expect(toasts.showInfoToast).not.toHaveBeenCalled()
    })

    // The read is a round trip, and a browser may then refuse the write for
    // want of a fresh click; the toast's button is that click.
    it('offers a Copy button when the browser refuses the write', async () => {
      inspectAnswers.set('read', {
        result: {
          case: 'read',
          value: { value: 'selected text' },
        },
      })
      clipboard.copyTextToClipboard.mockResolvedValueOnce(false)
      await openedPane({ controller: BrowserController.USER })
      pressCopy()
      await waitFor(() => expect(toasts.showInfoToast).toHaveBeenCalledOnce())
      const [message, action] = toasts.showInfoToast.mock.calls[0]!
      expect(message).toBe('The browser refused to copy the selection without a click.')
      expect(action?.label).toBe('Copy')
      action?.run()
      expect(clipboard.copyTextToClipboard).toHaveBeenLastCalledWith('selected text')
    })

    it('warns when it cannot read the page\'s selection', async () => {
      const refusal = new Error('the page is gone')
      rpc.inspectBrowser.mockRejectedValueOnce(refusal)
      await openedPane({ controller: BrowserController.USER })
      pressCopy()
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot read the selection of the page', refusal))
      expect(clipboard.copyTextToClipboard).not.toHaveBeenCalled()
    })

    it('copies nothing for an answer that is not a read', async () => {
      await openedPane({ controller: BrowserController.USER })
      pressCopy()
      await waitFor(() => expect(rpc.inspectBrowser).toHaveBeenCalledOnce())
      await flush()
      expect(clipboard.copyTextToClipboard).not.toHaveBeenCalled()
      expect(toasts.showWarnToast).not.toHaveBeenCalled()
    })

    it('copies nothing for an empty selection', async () => {
      inspectAnswers.set('read', {
        result: {
          case: 'read',
          value: { value: '' },
        },
      })
      await openedPane({ controller: BrowserController.USER })
      pressCopy()
      await flush()
      await flush()
      expect(clipboard.copyTextToClipboard).not.toHaveBeenCalled()
    })
  })

  it('answers a <select> popup through the select_popup action', async () => {
    await openedPane({
      controller: BrowserController.USER,
      selectPopup: {
        popupId: 'pop-1',
        anchor: {
          x: 400,
          y: 300,
          width: 160,
          height: 32,
        },
        options: [
          {
            index: 0,
            value: 'dark',
            label: 'Dark',
            selected: true,
          },
          { index: 1, value: 'light', label: 'Light' },
        ],
      },
    })
    fireEvent.click(screen.getAllByTestId('browser-select-option')[1]!)
    expect(rpc.actOnBrowser).toHaveBeenCalledWith('w-1', {
      target: { tabId: 'b1' },
      action: {
        case: 'selectPopup',
        value: {
          popupId: 'pop-1',
          indices: [1],
          dismissed: false,
        },
      },
    })
  })

  it('forwards dismissed=true on Escape and dismissed=false when clearing the last option of a multiple select', async () => {
    await openedPane({
      controller: BrowserController.USER,
      selectPopup: {
        popupId: 'pop-dismiss',
        options: [
          {
            index: 0,
            value: 'dark',
            label: 'Dark',
            selected: true,
          },
        ],
      },
    })
    fireEvent.keyDown(screen.getByTestId('browser-select-popup'), { key: 'Escape' })
    expect(rpc.actOnBrowser).toHaveBeenLastCalledWith('w-1', {
      target: { tabId: 'b1' },
      action: {
        case: 'selectPopup',
        value: {
          popupId: 'pop-dismiss',
          indices: [],
          dismissed: true,
        },
      },
    })

    channel.last().message(stateEvent({
      controller: BrowserController.USER,
      selectPopup: {
        popupId: 'pop-clear',
        multiple: true,
        options: [
          {
            index: 0,
            value: 'a',
            label: 'A',
            selected: true,
          },
        ],
      },
    }))
    await flush()
    fireEvent.click(screen.getAllByTestId('browser-select-option')[0]!)
    expect(rpc.actOnBrowser).toHaveBeenLastCalledWith('w-1', {
      target: { tabId: 'b1' },
      action: {
        case: 'selectPopup',
        value: {
          popupId: 'pop-clear',
          indices: [],
          dismissed: false,
        },
      },
    })
  })

  it('shows no <select> popup while an agent controls', async () => {
    await openedPane({
      controller: BrowserController.AGENT,
      selectPopup: {
        popupId: 'pop-1',
        options: [
          { value: 'dark', label: 'Dark' },
        ],
      },
    })
    expect(screen.queryByTestId('browser-select-popup')).toBeNull()
  })

  it('closes a <select> popup without an answer when the agent takes control', async () => {
    const popup = {
      popupId: 'pop-1',
      options: [
        { value: 'dark', label: 'Dark', selected: true },
        { value: 'light', label: 'Light' },
      ],
    }
    await openedPane({ controller: BrowserController.USER, selectPopup: popup })
    expect(screen.getByTestId('browser-select-popup')).toBeTruthy()

    channel.last().message(stateEvent({ controller: BrowserController.AGENT, selectPopup: popup }))
    await flush()

    expect(screen.queryByTestId('browser-select-popup')).toBeNull()
    // The Worker refuses an answer from a viewer that does not control, so
    // the closed popup must not send its dismissal.
    expect(rpc.actOnBrowser).not.toHaveBeenCalled()
  })

  it('answers a JavaScript dialog while the user controls', async () => {
    await openedPane({
      controller: BrowserController.USER,
      dialog: { kind: BrowserDialogKind.CONFIRM, message: 'Discard?' },
    })
    expect(screen.getByText('localhost:5173 says')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(rpc.actOnBrowser).toHaveBeenCalledWith('w-1', {
      target: { tabId: 'b1' },
      action: {
        case: 'dialog',
        value: { accept: true, promptText: '' },
      },
    })
  })

  it('states a JavaScript dialog in one line while an agent controls', async () => {
    await openedPane({
      controller: BrowserController.AGENT,
      dialog: { kind: BrowserDialogKind.ALERT, message: 'Saved.' },
    })
    expect(screen.getByTestId('browser-dialog-line')).toHaveTextContent('A dialog waits for the agent: "Saved."')
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
  })

  // The Worker sends its state again for every change of the tab; a state
  // that repeats the dialog must not reset what the user typed.
  it('keeps the typed answer of a prompt through a state that repeats the dialog', async () => {
    const prompt = { kind: BrowserDialogKind.PROMPT, message: 'Name?', defaultPrompt: 'draft' }
    await openedPane({ controller: BrowserController.USER, dialog: prompt })
    expect(screen.getByTestId('browser-dialog-prompt')).toHaveValue('draft')
    fireEvent.input(screen.getByTestId('browser-dialog-prompt'), {
      target: { value: 'final name' },
    })
    channel.last().message(stateEvent({
      controller: BrowserController.USER,
      dialog: prompt,
      pages: [
        { pageId: 'p1', url: 'http://localhost:5173/settings', title: 'Settings (1)' },
      ],
    }))
    await flush()
    expect(screen.getByTestId('browser-dialog-prompt')).toHaveValue('final name')
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
      target: { tabId: 'b1' },
      action: {
        case: 'dialog',
        value: { accept: true, promptText: 'final name' },
      },
    })
  })

  it('shows a new prompt with its own default answer', async () => {
    await openedPane({
      controller: BrowserController.USER,
      dialog: { kind: BrowserDialogKind.PROMPT, message: 'Name?', defaultPrompt: 'first' },
    })
    fireEvent.input(screen.getByTestId('browser-dialog-prompt'), {
      target: { value: 'typed' },
    })
    channel.last().message(stateEvent({
      controller: BrowserController.USER,
      dialog: { kind: BrowserDialogKind.PROMPT, message: 'Name again?', defaultPrompt: 'second' },
    }))
    await flush()
    expect(screen.getByTestId('browser-dialog-prompt')).toHaveValue('second')
  })

  it('titles the dialog of a page with no host as the page\'s', async () => {
    await openedPane({
      controller: BrowserController.USER,
      pages: [
        { pageId: 'p1', url: 'data:text/html,<p>hi</p>', title: '' },
      ],
      dialog: { kind: BrowserDialogKind.ALERT, message: 'Hi.' },
    })
    expect(screen.getByText('The page says')).toBeInTheDocument()
  })

  // Only a tab on screen shows a modal; the dialog waits in the state.
  it('shows the user no dialog while the pane is hidden, and shows it again on return', async () => {
    const { setOnScreen } = await openedPane({
      controller: BrowserController.USER,
      dialog: { kind: BrowserDialogKind.CONFIRM, message: 'Discard?' },
    })
    expect(screen.getByTestId('browser-dialog')).toBeInTheDocument()
    setOnScreen(false)
    await flush()
    expect(screen.queryByTestId('browser-dialog')).toBeNull()
    setOnScreen(true)
    await flush()
    expect(screen.getByTestId('browser-dialog')).toBeInTheDocument()
  })

  // The dialog still blocks the page when the answer did not reach the
  // Worker, so the user must be able to answer it again.
  it('offers the dialog again when its answer fails', async () => {
    const refusal = new Error('the Worker did not answer')
    rpc.actOnBrowser.mockRejectedValueOnce(refusal)
    const confirm = { kind: BrowserDialogKind.CONFIRM, message: 'Discard?' }
    await openedPane({ controller: BrowserController.USER, dialog: confirm })
    fireEvent.click(screen.getByTestId('browser-dialog-ok'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('The browser did not do that', refusal))
    // The state still lists the dialog: the page still waits for an answer.
    expect(browserStore.state('b1')?.dialog?.message).toBe('Discard?')
    expect(screen.getByTestId('browser-dialog')).toBeInTheDocument()
  })

  it('probes browser availability and watches again on Check again', async () => {
    await openedPane({ status: BrowserSessionStatus.UNAVAILABLE, statusMessage: 'No browser here.', controller: BrowserController.USER })
    expect(screen.getByTestId('browser-status-unavailable')).toHaveTextContent('No browser here.')
    fireEvent.click(screen.getByTestId('browser-check-again'))
    await waitFor(() => expect(channel.streams).toHaveLength(2))
    expect(rpc.getBrowserAvailability).toHaveBeenCalledWith('w-1')
  })

  it('shows the restart notice once a suspended session is ready again', async () => {
    const restartId = 'first-restart'
    await openedPane({ status: BrowserSessionStatus.SUSPENDED, controller: BrowserController.AGENT, restartId })
    channel.last().message(stateEvent({ status: BrowserSessionStatus.STARTING, controller: BrowserController.AGENT, restartId }))
    channel.last().message(stateEvent({ status: BrowserSessionStatus.READY, controller: BrowserController.AGENT, restartId }))
    await flush()
    expect(screen.getByTestId('browser-restart-notice')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('browser-restart-notice-dismiss'))
    expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
  })
  it('keeps a later restart notice for its own eight seconds', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'performance'],
    })
    try {
      await openedPane({
        restartId: 'first',
      })
      await vi.advanceTimersByTimeAsync(4_000)
      channel.last().message(stateEvent({
        restartId: 'second',
      }))
      await vi.advanceTimersByTimeAsync(4_000)
      expect(screen.getByTestId('browser-restart-notice')).toBeInTheDocument()
      await vi.advanceTimersByTimeAsync(4_000)
      expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('pauses a restart notice while the pane is hidden', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'performance'],
    })
    try {
      const { setOnScreen } = await openedPane({
        restartId: 'first',
      })
      await vi.advanceTimersByTimeAsync(3_000)
      setOnScreen(false)
      await vi.advanceTimersByTimeAsync(8_000)
      expect(screen.queryByTestId('browser-restart-notice')).toBeNull()

      setOnScreen(true)
      await vi.advanceTimersByTimeAsync(4_999)
      expect(screen.getByTestId('browser-restart-notice')).toBeInTheDocument()
      await vi.advanceTimersByTimeAsync(1)
      expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('preserves the painted canvas when dismissing a restart notice by click or timeout, and clears it on a new restartId', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'performance'],
    })
    try {
      await openedPane({
        controller: BrowserController.USER,
        restartId: 'first-restart',
      })
      const viewport = screen.getByTestId('browser-viewport')
      const canvas = viewport.querySelector('canvas')!

      channel.last().message(frameEvent(1n))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByTestId('browser-restart-notice')).toBeInTheDocument()
      expect(viewport).toHaveAttribute('data-frame-seq', '1')
      expect(canvas.width).toBeGreaterThan(0)

      // Dismissing the transient restart notice by click preserves the painted canvas.
      fireEvent.click(screen.getByTestId('browser-restart-notice-dismiss'))
      expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
      expect(viewport).toHaveAttribute('data-frame-seq', '1')
      expect(canvas.width).toBeGreaterThan(0)

      // A new persistent state.restartId clears the canvas immediately.
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        restartId: 'second-restart',
      }))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByTestId('browser-restart-notice')).toBeInTheDocument()
      expect(viewport).not.toHaveAttribute('data-frame-seq')
      expect(canvas.width).toBe(0)
      expect(canvas.height).toBe(0)

      // Paint a frame for the new session, then let the 8 s auto-dismiss fire: canvas stays intact.
      channel.last().message(frameEvent(2n))
      await vi.advanceTimersByTimeAsync(0)
      expect(viewport).toHaveAttribute('data-frame-seq', '2')
      expect(canvas.width).toBeGreaterThan(0)

      await vi.advanceTimersByTimeAsync(8_000)
      expect(screen.queryByTestId('browser-restart-notice')).toBeNull()
      expect(viewport).toHaveAttribute('data-frame-seq', '2')
      expect(canvas.width).toBeGreaterThan(0)
    }
    finally {
      vi.useRealTimers()
    }
  })

  describe('the element picker', () => {
    const otherActivationId = 'another-viewer-activation'
    const startId = () => {
      const call = rpc.setBrowserPicker.mock.calls.find(([, request]) => request.active)
      if (!call?.[1].activationId)
        throw new Error('The pane sent no picker activation ID.')
      return call[1].activationId
    }

    it('starts the picker from Select Element, even while an agent controls', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-pick'))
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenCalledExactlyOnceWith('w-1', {
        tabId: 'b1',
        active: true,
        activationId: expect.any(String),
      })
    })

    it('shows the picker running: Select element pressed, and the banner says how to pick', async () => {
      await openedPane({ controller: BrowserController.USER, pickerActivationId: otherActivationId })
      expect(screen.getByTestId('browser-pick')).toHaveAttribute('aria-pressed', 'true')
      expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('Click an element to select it. Esc cancels.')
      fireEvent.click(screen.getByTestId('browser-pick'))
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenCalledExactlyOnceWith('w-1', { tabId: 'b1', active: false, activationId: otherActivationId })
    })

    it('disables Select Element in an archived workspace and before the browser is ready', async () => {
      await openedPane({ controller: BrowserController.USER }, { archived: true })
      expect(screen.getByTestId('browser-pick')).toBeDisabled()
      channel.last().message(stateEvent({ status: BrowserSessionStatus.STARTING }))
      await flush()
      expect(screen.getByTestId('browser-pick')).toBeDisabled()
    })

    it('stops the picker on Esc, and the page never sees the key', async () => {
      await openedPane({ controller: BrowserController.USER, pickerActivationId: otherActivationId })
      const keyboard = screen.getByTestId('browser-keyboard')
      keyboard.focus()
      fireEvent.keyDown(keyboard, { key: 'Escape', code: 'Escape' })
      fireEvent.keyUp(keyboard, { key: 'Escape', code: 'Escape' })
      expect(rpc.setBrowserPicker).toHaveBeenCalledExactlyOnceWith('w-1', { tabId: 'b1', active: false, activationId: otherActivationId })
      // A key after it reaches the page, and nothing of the Esc came before it.
      fireEvent.keyDown(keyboard, { key: 'a', code: 'KeyA' })
      fireEvent.keyUp(keyboard, { key: 'a', code: 'KeyA' })
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalled())
      const keys = rpc.sendBrowserInput.mock.calls
        .flatMap(call => (call as unknown as [string, { events: BrowserInputEvent[] }])[1].events)
        .map(event => event.event.case === 'key' && event.event.value.key)
      expect(keys).toEqual(['a', 'a'])
    })

    // The Worker's state can say that the picker runs before the reply to the
    // start arrives, and a user can press Esc in between.
    it('stops the picker on an Esc that arrives while the start is still on its way', async () => {
      let answerStart!: () => void
      rpc.setBrowserPicker.mockImplementationOnce(() => new Promise<unknown>((resolve) => {
        answerStart = () => resolve({})
      }))
      await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-pick'))
      expect(rpc.setBrowserPicker).toHaveBeenCalledExactlyOnceWith('w-1', {
        tabId: 'b1',
        active: true,
        activationId: expect.any(String),
      })
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pickerActivationId: startId(),
      }))
      await flush()

      const keyboard = screen.getByTestId('browser-keyboard')
      keyboard.focus()
      fireEvent.keyDown(keyboard, { key: 'Escape', code: 'Escape' })
      expect(rpc.setBrowserPicker).toHaveBeenCalledOnce()

      answerStart()
      await waitFor(() => expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(2))
      expect(rpc.setBrowserPicker).toHaveBeenLastCalledWith('w-1', {
        tabId: 'b1',
        active: false,
        activationId: startId(),
      })
    })

    // A focused button that turns disabled loses the focus to the document,
    // and an Esc then never reaches the pane.
    it('keeps Select Element enabled, and focused, while the start is on its way', async () => {
      rpc.setBrowserPicker.mockImplementationOnce(() => new Promise<unknown>(() => {}))
      await openedPane({ controller: BrowserController.USER })
      const pick = screen.getByTestId('browser-pick')
      pick.focus()
      fireEvent.click(pick)
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenCalledOnce()
      expect(pick).toBeEnabled()
      expect(pick).toHaveFocus()
    })

    it('stops the picker on a second click that comes before the start\'s reply', async () => {
      let answerStart!: () => void
      rpc.setBrowserPicker.mockImplementationOnce(() => new Promise<unknown>((resolve) => {
        answerStart = () => resolve({})
      }))
      await openedPane({ controller: BrowserController.USER })
      const pick = screen.getByTestId('browser-pick')
      fireEvent.click(pick)
      fireEvent.click(pick)
      expect(rpc.setBrowserPicker).toHaveBeenCalledOnce()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pickerActivationId: startId(),
      }))
      await flush()
      answerStart()
      await waitFor(() => expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(2))
      expect(rpc.setBrowserPicker).toHaveBeenLastCalledWith('w-1', {
        tabId: 'b1',
        active: false,
        activationId: startId(),
      })
    })

    it('leaves Esc to a menu inside the pane while the picker runs', async () => {
      await openedPane({ controller: BrowserController.USER, pickerActivationId: otherActivationId })
      fireEvent.click(screen.getByTestId('browser-bind-trigger'))
      fireEvent.keyDown(screen.getByTestId('browser-bind-new-agent'), { key: 'Escape', code: 'Escape' })
      expect(rpc.setBrowserPicker).not.toHaveBeenCalled()
    })

    it('answers the Select Element command while it holds focus', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      screen.getByTestId('browser-more-menu-trigger').focus()
      getFocusedBrowserPane()?.toggleElementPicker()
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenCalledExactlyOnceWith('w-1', {
        tabId: 'b1',
        active: true,
        activationId: expect.any(String),
      })
    })

    it('stops a picker that it started when it leaves the screen', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-pick'))
      await flush()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pickerActivationId: startId(),
      }))
      await flush()
      setOnScreen(false)
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenLastCalledWith('w-1', {
        tabId: 'b1',
        active: false,
        activationId: startId(),
      })
    })

    it.each(['hide before the active event', 'hide after the active event', 'unmount'] as const)('releases a pending start on %s', async (leave) => {
      let answerStart!: () => void
      rpc.setBrowserPicker.mockImplementationOnce(() => new Promise<unknown>((resolve) => {
        answerStart = () => resolve({})
      }))
      const { setOnScreen, unmount } = await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-pick'))
      expect(rpc.setBrowserPicker).toHaveBeenCalledOnce()
      if (leave === 'hide after the active event') {
        channel.last().message(stateEvent({
          controller: BrowserController.USER,
          pickerActivationId: startId(),
        }))
        await flush()
      }
      if (leave === 'unmount')
        unmount()
      else
        setOnScreen(false)
      await flush()
      answerStart()
      await waitFor(() => expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(2))
      expect(rpc.setBrowserPicker).toHaveBeenLastCalledWith('w-1', {
        tabId: 'b1',
        active: false,
        activationId: startId(),
      })
    })

    it('releases only its pending activation after another viewer starts a picker', async () => {
      const start = deferred<unknown>()
      rpc.setBrowserPicker.mockReturnValueOnce(start.promise)
      const { setOnScreen } = await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-pick'))
      const ownId = startId()
      channel.last().message(stateEvent({ controller: BrowserController.USER, pickerActivationId: otherActivationId }))
      await flush()
      setOnScreen(false)
      await flush()
      start.resolve({})
      await waitFor(() => expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(2))
      expect(rpc.setBrowserPicker).toHaveBeenLastCalledWith('w-1', { tabId: 'b1', active: false, activationId: ownId })
    })

    it('leaves a picker that another viewer started when it leaves the screen', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER, pickerActivationId: otherActivationId })
      setOnScreen(false)
      await flush()
      expect(rpc.setBrowserPicker).not.toHaveBeenCalled()
    })

    // The Worker turns the picker off after a pick; whoever started it no
    // longer holds a picker that a later viewer starts.
    it('leaves a picker running when it leaves the screen, once the Worker turned its own picker off', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-pick'))
      await flush()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pickerActivationId: startId(),
      }))
      await flush()
      channel.last().message(stateEvent({ controller: BrowserController.USER, pickerActivationId: '' }))
      await flush()
      // Another viewer starts the picker now.
      channel.last().message(stateEvent({ controller: BrowserController.USER, pickerActivationId: otherActivationId }))
      await flush()
      setOnScreen(false)
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenCalledExactlyOnceWith('w-1', {
        tabId: 'b1',
        active: true,
        activationId: expect.any(String),
      })
    })

    it('warns when the picker does not start, and when it does not stop', async () => {
      const refusal = new Error('the browser is gone')
      rpc.setBrowserPicker.mockRejectedValueOnce(refusal)
      await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-pick'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot start selecting an element', refusal))

      channel.last().message(stateEvent({ controller: BrowserController.USER, pickerActivationId: otherActivationId }))
      await flush()
      rpc.setBrowserPicker.mockRejectedValueOnce(refusal)
      fireEvent.click(screen.getByTestId('browser-pick'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenLastCalledWith('Cannot stop selecting an element', refusal))
    })

    // An Esc that only the input method sees ends a composition, not the picker.
    it('leaves an Esc that an input method takes to the input method', async () => {
      await openedPane({ controller: BrowserController.USER, pickerActivationId: otherActivationId })
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'Escape', code: 'Escape', isComposing: true })
      expect(rpc.setBrowserPicker).not.toHaveBeenCalled()
    })

    it('sends Esc to the page while no picker runs', async () => {
      await openedPane({ controller: BrowserController.USER })
      const keyboard = screen.getByTestId('browser-keyboard')
      fireEvent.keyDown(keyboard, { key: 'Escape', code: 'Escape' })
      fireEvent.keyUp(keyboard, { key: 'Escape', code: 'Escape' })
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2))
      const keys = rpc.sendBrowserInput.mock.calls
        .flatMap(call => (call as unknown as [string, { events: BrowserInputEvent[] }])[1].events)
        .map(event => event.event.case === 'key' && event.event.value.key)
      expect(keys).toEqual(['Escape', 'Escape'])
      expect(rpc.setBrowserPicker).not.toHaveBeenCalled()
    })
  })

  describe('picks', () => {
    const CROP = new Uint8Array([0x89, 0x50, 0x4E, 0x47])
    const BLOCK = '```leapmux-browser-pick\ntab: b1 page: p1\nelement: button "Save changes" ref=e42\n```'

    function pickEvent(init: MessageInitShape<typeof BrowserPickSchema> = {}): BrowserEvent {
      return create(BrowserEventSchema, {
        event: {
          case: 'pick',
          value: {
            pickId: 'k1',
            pageId: 'p1',
            url: 'http://localhost:5173/settings',
            ref: 'e42',
            role: 'button',
            name: 'Save changes',
            // A message, not an init: the spread below may replace it with either.
            box: create(BrowserRectSchema, {
              x: 100,
              y: 100,
              width: 96,
              height: 32,
            }),
            cropPng: CROP,
            block: BLOCK,
            ...init,
          },
        },
      })
    }

    async function pickedPane(overrides: Partial<BrowserPaneProps> = {}, wrapper?: ParentComponent) {
      const pane = await openedPane({ controller: BrowserController.USER }, overrides, wrapper)
      channel.last().message(pickEvent())
      await flush()
      return pane
    }

    function chooseAgent(agentId: string) {
      fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
      fireEvent.click(screen.getByTestId(`browser-pick-to-agent-${agentId}`))
    }

    const original = {
      createObjectURL: URL.createObjectURL,
      revokeObjectURL: URL.revokeObjectURL,
    }

    beforeEach(() => {
      URL.createObjectURL = vi.fn(() => 'blob:crop')
      URL.revokeObjectURL = vi.fn()
      __resetProviderRegistryForTest()
      registerProvider(AgentProvider.CLAUDE_CODE, {
        transcript: {
          classify: () => ({} as never),
          spanRole: () => 'other',
          extractRow: () => null,
          extractDivider: () => null,
        },
        configuration: {
          attachments: {
            text: true,
            image: true,
            pdf: false,
            audio: false,
            binary: false,
          },
        },
      })
      rpc.enqueueAgentInput.mockImplementation(async (_workerId: string, req: { inputId: string }) => ({
        snapshot: {
          items: [
            { id: req.inputId, canSteer: true },
          ],
        },
      }))
    })

    afterEach(() => {
      URL.createObjectURL = original.createObjectURL
      URL.revokeObjectURL = original.revokeObjectURL
    })

    it('opens the pick popover at the element', async () => {
      await pickedPane()
      expect(screen.getByTestId('browser-pick-popover')).toHaveAttribute('data-pick-id', 'k1')
      expect(screen.getByTestId('browser-pick-element')).toHaveTextContent('button "Save changes"@e42')
      expect(screen.getByTestId('browser-pick-crop')).toHaveAttribute('src', 'blob:crop')
    })

    it.each([
      ['its folder while no agent is bound', { boundAgentId: '', workingDir: '/repo' }, { workerId: 'w-1', workingDir: '/repo' }],
      ['the bound agent and its folder', { boundAgentId: 'agent-1', workingDir: '/repo' }, { workerId: 'w-1', agentId: 'agent-1', workingDir: '/repo' }],
      ['the bound agent alone without a folder', { boundAgentId: 'agent-1' }, { workerId: 'w-1', agentId: 'agent-1' }],
    ])('chooses the agent of a side chat about an element by %s', async (_name, overrides, source) => {
      const f = sideChatsFixture()
      onTestFinished(f.dispose)
      onTestFinished(cleanup)
      await pickedPane(overrides, props => <SideChatsContext.Provider value={f.store}>{props.children}</SideChatsContext.Provider>)
      fireEvent.click(screen.getByTestId('browser-pick-side-chat'))
      expect(f.store.get(f.store.floating()[0]!.id)?.origin).toEqual(source)
      expect(f.resolve).toHaveBeenLastCalledWith(expect.objectContaining({ source }))
    })

    it('replaces the open pick with a newer one', async () => {
      await pickedPane()
      channel.last().message(pickEvent({ pickId: 'k2', ref: 'e43' }))
      await flush()
      expect(screen.getAllByTestId('browser-pick-popover')).toHaveLength(1)
      expect(screen.getByTestId('browser-pick-popover')).toHaveAttribute('data-pick-id', 'k2')
    })

    it('binds the tab to the chosen agent, then queues the note and the block with the crop', async () => {
      await pickedPane({ boundAgentId: '' })
      chooseAgent('agent-1')
      fireEvent.input(screen.getByTestId('browser-pick-note'), {
        target: { value: 'Why is this grey?' },
      })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())

      expect(rpc.bindBrowserTab).toHaveBeenCalledExactlyOnceWith('w-1', { tabId: 'b1', agentId: 'agent-1' })
      expect(rpc.enqueueAgentInput).toHaveBeenCalledExactlyOnceWith('w-1', expect.objectContaining({
        agentId: 'agent-1',
        kind: AgentInputKind.USER_MESSAGE,
        text: `Why is this grey?\n\n${BLOCK}`,
        attachments: [
          { filename: 'pick-e42.png', mimeType: 'image/png', data: CROP },
        ],
      }))
      // The binding comes first, so the agent may act on the tab when it reads the pick.
      expect(rpc.bindBrowserTab.mock.invocationCallOrder[0]).toBeLessThan(rpc.enqueueAgentInput.mock.invocationCallOrder[0]!)
      expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
    })

    it('sends to the bound agent without binding it again', async () => {
      await pickedPane({ boundAgentId: 'agent-1' })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledOnce())
      expect(rpc.bindBrowserTab).not.toHaveBeenCalled()
    })

    it('attaches no crop for an agent whose provider reads no image', async () => {
      await pickedPane({ boundAgentId: 'agent-2' })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledOnce())
      expect(rpc.enqueueAgentInput).toHaveBeenCalledWith('w-1', expect.objectContaining({ agentId: 'agent-2', attachments: [] }))
    })

    it('steers the pick into the running turn', async () => {
      await pickedPane({
        boundAgentId: 'agent-1',
        agents: directory({
          isWorking: () => true,
          canSteer: () => true,
        }),
      })
      fireEvent.click(screen.getByTestId('browser-pick-steer'))
      await waitFor(() => expect(rpc.steerQueuedAgentInput).toHaveBeenCalledOnce())
      const inputId = (rpc.enqueueAgentInput.mock.calls[0] as unknown as [string, { inputId: string }])[1].inputId
      expect(rpc.steerQueuedAgentInput).toHaveBeenCalledWith('w-1', { agentId: 'agent-1', inputId })
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())
    })

    it('keeps the popover and the input id when a send fails, so a retry delivers once', async () => {
      rpc.enqueueAgentInput.mockRejectedValueOnce(new Error('the answer was lost'))
      await pickedPane({ boundAgentId: 'agent-1' })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot send the element to the agent', expect.any(Error)))
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()

      await waitFor(() => expect(screen.getByTestId('browser-pick-send')).toBeEnabled())
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())
      const ids = rpc.enqueueAgentInput.mock.calls.map(call => (call as unknown as [string, { inputId: string }])[1].inputId)
      expect(ids).toHaveLength(2)
      expect(ids[1]).toBe(ids[0])
    })

    it('mints a new input id when the note changes after a failure', async () => {
      rpc.enqueueAgentInput.mockRejectedValueOnce(new Error('the answer was lost'))
      await pickedPane({ boundAgentId: 'agent-1' })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(screen.getByTestId('browser-pick-send')).toBeEnabled())
      fireEvent.input(screen.getByTestId('browser-pick-note'), {
        target: { value: 'another question' },
      })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledTimes(2))
      const ids = rpc.enqueueAgentInput.mock.calls.map(call => (call as unknown as [string, { inputId: string }])[1].inputId)
      expect(ids[1]).not.toBe(ids[0])
    })

    it('drops cached sendAttempt state when the pick popover is dismissed', async () => {
      rpc.enqueueAgentInput.mockRejectedValueOnce(new Error('the answer was lost'))
      await openedPane({ controller: BrowserController.USER }, { boundAgentId: 'agent-1' })
      const ev = pickEvent({ pickId: 'k-dismiss', ref: 'e42' })
      channel.last().message(ev)
      await flush()

      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(screen.getByTestId('browser-pick-send')).toBeEnabled())

      // Dismissing the popover must drop the cached sendAttempt (releasing the BrowserPick cropPng reference).
      fireEvent.click(screen.getByTestId('browser-pick-close'))
      expect(screen.queryByTestId('browser-pick-popover')).toBeNull()

      // Re-delivering the exact same pick object must mint a fresh inputId rather than reusing the dismissed attempt.
      channel.last().message(ev)
      await flush()
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledTimes(2))
      const ids = rpc.enqueueAgentInput.mock.calls.map(call => (call as unknown as [string, { inputId: string }])[1].inputId)
      expect(ids[1]).not.toBe(ids[0])
    })

    it('closes the popover on a navigation of the page', async () => {
      await pickedPane()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [
          { pageId: 'p1', url: 'http://localhost:5173/other', title: 'Other' },
        ],
      }))
      await flush()
      expect(screen.queryByTestId('browser-pick-popover')).toBeNull()
    })

    it('closes the popover when the page loads again, as a reload does', async () => {
      await pickedPane()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [
          {
            pageId: 'p1',
            url: 'http://localhost:5173/settings',
            title: 'Settings',
            loading: true,
          },
        ],
      }))
      await flush()
      expect(screen.queryByTestId('browser-pick-popover')).toBeNull()
    })

    it('keeps a pick made while its page still loads, until the page loads again', async () => {
      const loading = (value: boolean) => stateEvent({
        controller: BrowserController.USER,
        pages: [
          {
            pageId: 'p1',
            url: 'http://localhost:5173/settings',
            title: 'Settings',
            loading: value,
          },
        ],
      })
      await openedPane({ controller: BrowserController.USER })
      channel.last().message(loading(true))
      channel.last().message(pickEvent())
      await flush()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
      channel.last().message(loading(false))
      await flush()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
      channel.last().message(loading(true))
      await flush()
      expect(screen.queryByTestId('browser-pick-popover')).toBeNull()
    })

    it('keeps the popover through a state that changes nothing of its page, and while the pane is hidden', async () => {
      const { setOnScreen } = await pickedPane()
      channel.last().message(stateEvent({ controller: BrowserController.AGENT }))
      await flush()
      setOnScreen(false)
      await flush()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
    })

    it('closes the popover on Esc', async () => {
      await pickedPane()
      fireEvent.keyDown(screen.getByTestId('browser-pick-note'), { key: 'Escape' })
      expect(screen.queryByTestId('browser-pick-popover')).toBeNull()
      expect(rpc.enqueueAgentInput).not.toHaveBeenCalled()
    })

    // The tab is bound on its own Worker; the pick goes to the input queue of
    // the agent, which may run on another Worker.
    it('binds the tab on its Worker and queues the pick on the agent\'s Worker', async () => {
      const remote: AgentTab = { ...OTHER, workerId: 'w-2' }
      await pickedPane({
        boundAgentId: '',
        agents: createBrowserAgentDirectory({
          view: {
            mruOrder: () => [OWNER, remote],
            getAgentTab: id => [OWNER, remote].find(agent => agent.id === id),
          },
          repoGitStore: createRepoGitStore(),
          agentActivityStore: {
            publishedState: () => AgentActivityState.IDLE,
          },
          openAgent: async () => undefined,
        }, () => ({
          type: TabType.BROWSER,
          id: 'b1',
          workspaceId: 'ws',
          workerId: 'w-1',
          url: '',
          ownerTabId: OWNER.id,
          boundAgentId: '',
          networkWorkerId: '',
        })),
      })
      chooseAgent('agent-2')
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledOnce())
      expect(rpc.bindBrowserTab).toHaveBeenCalledExactlyOnceWith('w-1', { tabId: 'b1', agentId: 'agent-2' })
      expect(rpc.enqueueAgentInput).toHaveBeenCalledWith('w-2', expect.objectContaining({ agentId: 'agent-2' }))
    })

    it('queues the pick on the tab\'s Worker for an agent with no Worker of its own', async () => {
      const local: AgentTab = { ...OWNER, workerId: '' }
      await pickedPane({
        boundAgentId: 'agent-1',
        agents: directory({
          agents: () => [local, OTHER],
        }),
      })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledOnce())
      expect(rpc.enqueueAgentInput).toHaveBeenCalledWith('w-1', expect.objectContaining({ agentId: 'agent-1' }))
    })

    // The binding comes first; a pick whose binding failed must not reach an
    // agent that cannot act on the tab.
    it('queues nothing and keeps the popover when the binding fails', async () => {
      const refusal = new Error('the agent is gone')
      rpc.bindBrowserTab.mockRejectedValueOnce(refusal)
      await pickedPane({ boundAgentId: '' })
      chooseAgent('agent-1')
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot send the element to the agent', refusal))
      expect(rpc.enqueueAgentInput).not.toHaveBeenCalled()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
    })

    it('disables Send and sends nothing when a chosen agent leaves the directory', async () => {
      const [agents, setAgents] = createSignal<readonly AgentTab[]>([OWNER, OTHER])
      await pickedPane({
        boundAgentId: '',
        agents: directory({
          agents: () => [
            ...agents(),
          ],
        }),
      })
      chooseAgent('agent-1')
      setAgents([OTHER])
      const sendBtn = screen.getByTestId('browser-pick-send')
      expect(sendBtn).toBeDisabled()
      fireEvent.click(sendBtn)
      await flush()
      expect(rpc.bindBrowserTab).not.toHaveBeenCalled()
      expect(rpc.enqueueAgentInput).not.toHaveBeenCalled()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
    })

    it('warns and sends nothing if an agent disappears right as Send runs', async () => {
      let dropped = false
      await pickedPane({
        boundAgentId: '',
        agents: directory({
          agents: () => dropped ? [OTHER] : [OWNER, OTHER],
        }),
      })
      chooseAgent('agent-1')
      // The popover keeps the chosen agent in a memo, and `dropped` is no signal. So the popover still
      // sends to OWNER, and only the check in sendOpenPick reads the list without it.
      dropped = true
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot send the element to the agent', expect.objectContaining({
        message: 'That agent can no longer receive a pick.',
      })))
      expect(rpc.bindBrowserTab).not.toHaveBeenCalled()
      expect(rpc.enqueueAgentInput).not.toHaveBeenCalled()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()
    })

    // The pick already waits in the queue, so it is not lost: the popover
    // closes, and the user learns why it did not join the turn.
    it('closes the popover and warns when the Worker refuses the steer', async () => {
      const refusal = new Error('the turn ended')
      rpc.steerQueuedAgentInput.mockRejectedValueOnce(refusal)
      await pickedPane({
        boundAgentId: 'agent-1',
        agents: directory({
          isWorking: () => true,
          canSteer: () => true,
        }),
      })
      fireEvent.click(screen.getByTestId('browser-pick-steer'))
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())
      expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('The element waits in the agent\'s queue, because the steer failed', refusal)
      expect(toasts.showInfoToast).not.toHaveBeenCalled()
    })

    it('closes the popover and says so when the queued pick cannot steer now', async () => {
      rpc.enqueueAgentInput.mockResolvedValueOnce({ snapshot: undefined })
      await pickedPane({
        boundAgentId: 'agent-1',
        agents: directory({
          isWorking: () => true,
          canSteer: () => true,
        }),
      })
      fireEvent.click(screen.getByTestId('browser-pick-steer'))
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())
      expect(rpc.steerQueuedAgentInput).not.toHaveBeenCalled()
      expect(toasts.showInfoToast).toHaveBeenCalledExactlyOnceWith('The element waits in the agent\'s queue: the agent cannot take a steer now.')
    })

    it('says nothing more after a plain send', async () => {
      await pickedPane({ boundAgentId: 'agent-1' })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())
      expect(toasts.showInfoToast).not.toHaveBeenCalled()
      expect(toasts.showWarnToast).not.toHaveBeenCalled()
    })

    // A send that lands after a newer pick replaced the one it sent must not
    // close the newer pick's popover.
    it('keeps a newer pick open when the send of an older one lands', async () => {
      const enqueued = deferred<{ snapshot: undefined }>()
      rpc.enqueueAgentInput.mockReturnValueOnce(enqueued.promise)
      await pickedPane({ boundAgentId: 'agent-1' })
      fireEvent.click(screen.getByTestId('browser-pick-send'))
      await waitFor(() => expect(rpc.enqueueAgentInput).toHaveBeenCalledOnce())
      channel.last().message(pickEvent({ pickId: 'k2', ref: 'e43' }))
      await flush()
      enqueued.resolve({ snapshot: undefined })
      await flush()
      await flush()
      expect(screen.getByTestId('browser-pick-popover')).toHaveAttribute('data-pick-id', 'k2')
    })

    it('closes the popover when its page closes', async () => {
      await pickedPane()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        activePageId: 'p2',
        pages: [
          { pageId: 'p2', url: 'http://localhost:5173/settings', title: 'Settings' },
        ],
      }))
      await flush()
      expect(screen.queryByTestId('browser-pick-popover')).toBeNull()
    })

    it('suggests the owner and the agent that serves the page with no binding', async () => {
      rpc.listBrowserDevServers.mockResolvedValue({
        servers: [
          { port: 5173, agentId: 'agent-2', url: 'http://localhost:5173' },
        ],
      })
      await pickedPane({ boundAgentId: '' })
      fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
      await waitFor(() => expect(screen.getByTestId('browser-pick-to-suggestion-agent-2')).toBeInTheDocument())
      expect(rpc.listBrowserDevServers).toHaveBeenCalledWith('w-1', {})
      expect(screen.getByTestId('browser-pick-to-suggestion-agent-1')).toHaveTextContent('owner')
      expect(screen.getByTestId('browser-pick-to-suggestion-agent-2')).toHaveTextContent('serves :5173')
    })

    it('suggests no owner when a terminal opened the tab', async () => {
      await pickedPane({ boundAgentId: '', ownerTabId: 'terminal-1' })
      fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
      await flush()
      expect(screen.queryByText('owner')).toBeNull()
      // The most recent agent is still a suggestion.
      expect(screen.getByTestId('browser-pick-to-suggestion-agent-1')).toHaveTextContent('most recent')
    })

    it('suggests nothing and asks for no dev server once the tab has a binding', async () => {
      await pickedPane({ boundAgentId: 'agent-2' })
      fireEvent.click(screen.getByTestId('browser-pick-to-trigger'))
      await flush()
      expect(screen.queryByTestId('browser-pick-to-suggestion-agent-1')).toBeNull()
      expect(rpc.listBrowserDevServers).not.toHaveBeenCalled()
    })
  })

  it('binds the tab from the toolbar\'s To: menu', async () => {
    await openedPane({ controller: BrowserController.AGENT }, { boundAgentId: '' })
    expect(screen.getByTestId('browser-bind-trigger')).toHaveTextContent('To: Choose Agent')
    fireEvent.click(screen.getByTestId('browser-bind-trigger'))
    fireEvent.click(screen.getByTestId('browser-bind-agent-agent-2'))
    await flush()
    expect(rpc.bindBrowserTab).toHaveBeenCalledExactlyOnceWith('w-1', { tabId: 'b1', agentId: 'agent-2' })
  })

  it('binds nothing when the To: menu chooses the agent that the tab is bound to', async () => {
    await openedPane({ controller: BrowserController.AGENT }, { boundAgentId: 'agent-2' })
    fireEvent.click(screen.getByTestId('browser-bind-trigger'))
    fireEvent.click(screen.getByTestId('browser-bind-agent-agent-2'))
    await flush()
    expect(rpc.bindBrowserTab).not.toHaveBeenCalled()
  })

  it('warns when the To: menu cannot bind the tab', async () => {
    const refusal = new Error('the agent is gone')
    rpc.bindBrowserTab.mockRejectedValueOnce(refusal)
    await openedPane({ controller: BrowserController.AGENT }, { boundAgentId: '' })
    fireEvent.click(screen.getByTestId('browser-bind-trigger'))
    fireEvent.click(screen.getByTestId('browser-bind-agent-agent-2'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot send the picks of this browser to that agent', refusal))
  })

  it('opens a new agent on the branch from the To: menu', async () => {
    const agents = directory()
    await openedPane({ controller: BrowserController.AGENT }, { agents })
    fireEvent.click(screen.getByTestId('browser-bind-trigger'))
    fireEvent.click(screen.getByTestId('browser-bind-new-agent'))
    expect(agents.openAgentOnBranch).toHaveBeenCalledOnce()
  })

  describe('the start page', () => {
    const BLANK = [
      { pageId: 'p1', url: 'about:blank', title: '' },
    ]

    beforeEach(() => {
      rpc.listBrowserDevServers.mockResolvedValue({
        servers: [
          {
            port: 5173,
            agentId: 'agent-1',
            url: 'http://localhost:5173',
            processName: 'node',
          },
        ],
      })
    })

    it('lists the dev servers on about:blank, and opens one on click', async () => {
      await openedPane({ controller: BrowserController.USER, pages: BLANK })
      const server = await screen.findByTestId('browser-dev-server-5173')
      expect(server).toHaveTextContent('served by Claude Code · fix-auth')
      fireEvent.click(server)
      expect(rpc.actOnBrowser).toHaveBeenCalledWith('w-1', {
        target: { tabId: 'b1' },
        action: { case: 'navigateUrl', value: 'http://localhost:5173' },
      })
    })

    it('discards servers from the previous network Worker', async () => {
      const initial = deferred<{ servers: Array<{ port: number, url: string }> }>()
      rpc.listBrowserDevServers
        .mockImplementationOnce(() => initial.promise)
        .mockResolvedValueOnce({
          servers: [
            { port: 8000, url: 'http://localhost:8000' },
          ],
        })
      const { setNetworkWorkerId } = await openedPane(
        { controller: BrowserController.USER, pages: BLANK },
        { networkWorkerId: 'w-2' },
      )
      expect(rpc.listBrowserDevServers).toHaveBeenCalledExactlyOnceWith('w-2', {})
      setNetworkWorkerId('w-3')
      const server = await screen.findByTestId('browser-dev-server-8000')
      expect(rpc.listBrowserDevServers).toHaveBeenLastCalledWith('w-3', {})
      initial.resolve({
        servers: [
          { port: 9000, url: 'http://localhost:9000' },
        ],
      })
      await flush()
      expect(screen.queryByTestId('browser-dev-server-9000')).toBeNull()
      fireEvent.click(server)
      expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
        target: { tabId: 'b1' },
        action: { case: 'navigateUrl', value: 'http://localhost:8000' },
      })
    })

    it('disables the servers while an agent controls', async () => {
      await openedPane({ controller: BrowserController.AGENT, pages: BLANK })
      expect(await screen.findByTestId('browser-dev-server-5173')).toBeDisabled()
    })

    it('gives way to the page at once when it navigates', async () => {
      await openedPane({ controller: BrowserController.AGENT, pages: BLANK })
      expect(screen.getByTestId('browser-start-page')).toBeInTheDocument()
      channel.last().message(stateEvent({ controller: BrowserController.AGENT }))
      await flush()
      expect(screen.queryByTestId('browser-start-page')).toBeNull()
    })

    it('shows no start page for a real page, nor while the browser starts', async () => {
      await openedPane({ controller: BrowserController.USER })
      expect(screen.queryByTestId('browser-start-page')).toBeNull()
      channel.last().message(stateEvent({ status: BrowserSessionStatus.STARTING, pages: BLANK }))
      await flush()
      expect(screen.queryByTestId('browser-start-page')).toBeNull()
    })

    it('asks nothing while the pane is hidden', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER, pages: BLANK })
      await screen.findByTestId('browser-dev-server-5173')
      setOnScreen(false)
      await flush()
      expect(screen.queryByTestId('browser-start-page')).toBeNull()
    })
  })

  describe('the handoff', () => {
    it('shows the agent\'s hand-off request while the user controls', async () => {
      await openedPane({
        controller: BrowserController.USER,
        handoff: { agentId: 'agent-1', message: 'Sign in to the staging dashboard, then hand back.' },
      })
      expect(screen.getByTestId('browser-handoff')).toHaveTextContent('Claude Code · fix-auth asks: "Sign in to the staging dashboard, then hand back."')
      fireEvent.click(screen.getByTestId('browser-hand-back'))
      await flush()
      expect(rpc.setBrowserControl).toHaveBeenCalledWith('w-1', { tabId: 'b1', controller: BrowserController.AGENT })
    })
  })

  describe('the activity drawer and recordings', () => {
    /** The InspectBrowser calls of one query. */
    function readsOf(kind: string) {
      return rpc.inspectBrowser.mock.calls.filter(call => call[1].query.case === kind)
    }

    const RECORDING = {
      recordingId: 'rec1',
      startUnixMs: 1_000n,
      endUnixMs: 3_000n,
      frameCount: 3,
    }

    async function openPlayer() {
      inspectAnswers.set('recordings', {
        result: {
          case: 'recordings',
          value: {
            recordings: [RECORDING],
          },
        },
      })
      fireEvent.click(screen.getByTestId('browser-activity-toggle'))
      fireEvent.click(await screen.findByTestId('browser-recording-play'))
    }

    /** The acknowledgements that the pane sent on the stream. */
    function acks(): bigint[] {
      return channel.last().send.mock.calls.map(([request]) => request.feedback?.lastDecodedSeq ?? 0n)
    }

    it('opens and closes the drawer from the toolbar', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-activity-toggle'))
      expect(screen.getByTestId('browser-activity-panel')).toBeInTheDocument()
      expect(screen.getByTestId('browser-activity-toggle')).toHaveAttribute('aria-pressed', 'true')
      fireEvent.click(screen.getByTestId('browser-activity-close'))
      expect(screen.queryByTestId('browser-activity-panel')).toBeNull()
    })

    it('reads the log again when activity_seq grows, with no change of the pages or the controller', async () => {
      await openedPane({ controller: BrowserController.AGENT, activitySeq: 1n })
      fireEvent.click(screen.getByTestId('browser-activity-toggle'))
      await waitFor(() => expect(readsOf('activity')).toHaveLength(1))

      channel.last().message(stateEvent({ controller: BrowserController.AGENT, activitySeq: 2n }))
      await waitFor(() => expect(readsOf('activity')).toHaveLength(2))

      // A state with the same seq, such as a new page title, reads nothing more.
      channel.last().message(stateEvent({ controller: BrowserController.AGENT, activitySeq: 2n }))
      await flush()
      await flush()
      expect(readsOf('activity')).toHaveLength(2)
    })

    // A user may record an agent's work.
    it('starts a recording while an agent controls, and stops it', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      fireEvent.click(screen.getByTestId('browser-record'))
      expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
        target: { tabId: 'b1' },
        action: {
          case: 'record',
          value: { operation: BrowserRecordOperation.START },
        },
      })
      await waitFor(() => expect(screen.getByTestId('browser-record')).toBeEnabled())

      channel.last().message(stateEvent({ controller: BrowserController.AGENT, recordingId: 'rec1' }))
      await flush()
      fireEvent.click(screen.getByTestId('browser-record'))
      expect(rpc.actOnBrowser).toHaveBeenLastCalledWith('w-1', {
        target: { tabId: 'b1' },
        action: {
          case: 'record',
          value: { operation: BrowserRecordOperation.STOP },
        },
      })
    })

    it('warns when a recording does not start', async () => {
      rpc.actOnBrowser.mockRejectedValueOnce(new Error('the recordings are full'))
      await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-record'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot start recording', expect.any(Error)))
    })

    it('records nothing in an archived workspace, nor before the browser is ready', async () => {
      await openedPane({ controller: BrowserController.USER }, { archived: true })
      expect(screen.getByTestId('browser-record')).toBeDisabled()
      channel.last().message(stateEvent({ controller: BrowserController.USER, status: BrowserSessionStatus.STARTING }))
      await flush()
      expect(screen.getByTestId('browser-record')).toBeDisabled()
    })

    // The user watches an agent work in the window: Open in window acts
    // while an agent controls, and the banner says where input goes.
    it('opens the window while an agent controls, and hides it', async () => {
      await openedPane({ controller: BrowserController.AGENT, windowSupported: true })
      fireEvent.click(screen.getByTestId('browser-window'))
      expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
        target: { tabId: 'b1' },
        action: {
          case: 'window',
          value: { operation: BrowserWindowOperation.SHOW },
        },
      })
      await waitFor(() => expect(screen.getByTestId('browser-window')).toBeEnabled())

      channel.last().message(stateEvent({ controller: BrowserController.AGENT, windowSupported: true, windowShown: true }))
      await flush()
      expect(screen.getByTestId('browser-control-banner')).toHaveTextContent('The window ignores input.')
      fireEvent.click(screen.getByTestId('browser-window'))
      expect(rpc.actOnBrowser).toHaveBeenLastCalledWith('w-1', {
        target: { tabId: 'b1' },
        action: {
          case: 'window',
          value: { operation: BrowserWindowOperation.HIDE },
        },
      })
    })

    // A recording holds the session, so the user can always stop it.
    it('stops a recording whatever the browser\'s status, and warns when it does not stop', async () => {
      const refusal = new Error('the recording is gone')
      rpc.actOnBrowser.mockRejectedValueOnce(refusal)
      await openedPane({ controller: BrowserController.AGENT, status: BrowserSessionStatus.SUSPENDED, recordingId: 'rec1' })
      expect(screen.getByTestId('browser-record')).toBeEnabled()
      fireEvent.click(screen.getByTestId('browser-record'))
      expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
        target: { tabId: 'b1' },
        action: {
          case: 'record',
          value: { operation: BrowserRecordOperation.STOP },
        },
      })
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot stop the recording', refusal))
      await waitFor(() => expect(screen.getByTestId('browser-record')).toBeEnabled())
    })

    it('hides a shown window whatever the browser\'s status, and warns when it does not hide', async () => {
      const refusal = new Error('the display is gone')
      rpc.actOnBrowser.mockRejectedValueOnce(refusal)
      await openedPane({
        controller: BrowserController.AGENT,
        status: BrowserSessionStatus.STARTING,
        windowSupported: true,
        windowShown: true,
      })
      expect(screen.getByTestId('browser-window')).toBeEnabled()
      fireEvent.click(screen.getByTestId('browser-window'))
      expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
        target: { tabId: 'b1' },
        action: {
          case: 'window',
          value: { operation: BrowserWindowOperation.HIDE },
        },
      })
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot hide the window', refusal))
    })

    // A second click before the Worker answers would start a second
    // recording; the button waits for the answer.
    it('sends one record action at a time', async () => {
      const recording = deferred<object>()
      rpc.actOnBrowser.mockReturnValueOnce(recording.promise)
      await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-record'))
      expect(screen.getByTestId('browser-record')).toBeDisabled()
      fireEvent.click(screen.getByTestId('browser-record'))
      expect(rpc.actOnBrowser).toHaveBeenCalledOnce()
      recording.resolve({})
      await waitFor(() => expect(screen.getByTestId('browser-record')).toBeEnabled())
    })

    it('shows no window button on a Worker whose browser has no windows', async () => {
      await openedPane({ controller: BrowserController.USER })
      expect(screen.queryByTestId('browser-window')).toBeNull()
    })

    it('warns when the window does not open', async () => {
      rpc.actOnBrowser.mockRejectedValueOnce(new Error('only the user can show the browser window'))
      await openedPane({ controller: BrowserController.USER, windowSupported: true })
      fireEvent.click(screen.getByTestId('browser-window'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot open the window', expect.any(Error)))
    })

    it('opens no window in an archived workspace, nor before the browser is ready', async () => {
      await openedPane({ controller: BrowserController.USER, windowSupported: true }, { archived: true })
      expect(screen.getByTestId('browser-window')).toBeDisabled()
      channel.last().message(stateEvent({ controller: BrowserController.USER, windowSupported: true, status: BrowserSessionStatus.STARTING }))
      await flush()
      expect(screen.getByTestId('browser-window')).toBeDisabled()
    })

    it('plays a recording over the page, and closes the drawer', async () => {
      await openedPane({ controller: BrowserController.AGENT })
      await openPlayer()
      expect(screen.getByTestId('browser-recording-player')).toHaveAttribute('data-recording-id', 'rec1')
      expect(screen.queryByTestId('browser-activity-panel')).toBeNull()
      await waitFor(() => expect(rpc.readBrowserRecording).toHaveBeenCalledWith('w-1', {
        tabId: 'b1',
        read: { recordingId: 'rec1', includeTimeline: true, range: { case: 'stills', value: { fromIndex: 0, limit: 30 } } },
      }))
      fireEvent.click(screen.getByTestId('browser-recording-close'))
      expect(screen.queryByTestId('browser-recording-player')).toBeNull()
    })

    // The live page costs no capture, no traffic and no decode behind the
    // player: its view has no size, so the Worker sends no frame.
    it('stops the live frames while the player shows, and asks for them again when it closes', async () => {
      FakeResizeObserver.instances = []
      vi.stubGlobal('ResizeObserver', FakeResizeObserver)
      await openedPane({ controller: BrowserController.USER })
      const viewport = screen.getByTestId('browser-viewport')
      const stream = channel.last()
      const lastView = () => (stream.send.mock.lastCall as unknown as [{ view: { width: number, height: number } }])[0].view
      stream.message(frameEvent(1n))
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      await openPlayer()
      await flush()
      expect(lastView()).toMatchObject({ width: 0, height: 0 })
      const decoded = bitmaps.length

      // A new size behind the player starts nothing.
      const sent = stream.send.mock.calls.length
      resizeViewport(500, 700)
      await flush()
      expect(stream.send).toHaveBeenCalledTimes(sent)

      // A frame that was on its way returns its credit and is not drawn.
      stream.message(frameEvent(2n))
      await flush()
      await flush()
      expect(acks()).toContain(2n)
      expect(bitmaps).toHaveLength(decoded)
      expect(viewport).toHaveAttribute('data-frame-seq', '1')

      fireEvent.click(screen.getByTestId('browser-recording-close'))
      await flush()
      expect(lastView()).toMatchObject({ width: 500, height: 700 })
      expect(channel.streams).toHaveLength(1)
      stream.message(frameEvent(3n))
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '3'))
    })

    it('keeps the live frames stopped when the page of LeapMux shows again behind the player', async () => {
      const descriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState')
      const setVisibility = (state: DocumentVisibilityState) => {
        Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state })
        document.dispatchEvent(new Event('visibilitychange'))
      }
      try {
        await openedPane({ controller: BrowserController.AGENT })
        await openPlayer()
        await flush()
        const { send } = channel.last()
        const sent = send.mock.calls.length
        setVisibility('hidden')
        setVisibility('visible')
        await flush()
        expect(send).toHaveBeenCalledTimes(sent)
      }
      finally {
        if (descriptor)
          Object.defineProperty(document, 'visibilityState', descriptor)
        else
          Reflect.deleteProperty(document, 'visibilityState')
      }
    })

    /** Play a recording of three pictures, one each second, and save the one that shows at 1.5 s. */
    async function saveSecondFrame(format: MediaRecordingFormat) {
      const stills = [0n, 1_000n, 2_000n].map((offsetMs, index) => ({
        index,
        offsetMs,
        timeUnixMs: RECORDING.startUnixMs + offsetMs,
        mediaType: 'image/jpeg',
        image: Uint8Array.of(index),
      }))
      rpc.readBrowserRecording.mockResolvedValue(create(MediaRecordingPageSchema, {
        format,
        durationMs: 2_000n,
        stillOffsetsMs: stills.map(still => still.offsetMs),
        stills,
        stillsEnd: true,
      }))
      rpc.publishArtifact.mockResolvedValue({})
      await openedPane({ controller: BrowserController.USER })
      await openPlayer()
      const player = screen.getByTestId('browser-recording-player')
      await waitFor(() => expect(player).toHaveAttribute('data-frame-index', '0'))
      fireEvent.input(screen.getByTestId('browser-recording-scrubber'), { target: { value: '1500' } })
      await waitFor(() => expect(player).toHaveAttribute('data-frame-index', '1'))
      fireEvent.click(screen.getByTestId('browser-recording-save-frame'))
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledOnce())
    }

    it('states the time of the recorded picture as the capture time of a saved frame', async () => {
      await saveSecondFrame(MediaRecordingFormat.FMP4)
      expect(rpc.publishArtifact).toHaveBeenCalledWith('w-1', expect.objectContaining({
        source: Uint8Array.of(1),
        browserProvenance: expect.objectContaining({ capturedAtUnixMs: 2_000n }),
      }))
    })

    it('lets the Worker save the picture that shows, by its index, from a recording of single pictures', async () => {
      await saveSecondFrame(MediaRecordingFormat.MJPEG)
      expect(rpc.publishArtifact).toHaveBeenCalledWith('w-1', expect.objectContaining({
        browserCapture: expect.objectContaining({
          capture: { case: 'recordingFrame', value: { recordingId: 'rec1', frame: { case: 'stillIndex', value: 1 } } },
        }),
      }))
    })

    it('sends no input to the page while the player shows', async () => {
      await openedPane({ controller: BrowserController.USER })
      channel.last().message(frameEvent(1n))
      const viewport = screen.getByTestId('browser-viewport')
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))
      await openPlayer()
      expect(screen.getByTestId('browser-keyboard')).toHaveAttribute('tabindex', '-1')
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'a', code: 'KeyA' })
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      viewport.dispatchEvent(new WheelEvent('wheel', {
        bubbles: true,
        cancelable: true,
        deltaY: 10,
        clientX: 320,
        clientY: 400,
      }))
      await flush()
      expect(rpc.sendBrowserInput).not.toHaveBeenCalled()

      // The page takes input again once the player closes.
      fireEvent.click(screen.getByTestId('browser-recording-close'))
      fireEvent.keyDown(screen.getByTestId('browser-keyboard'), { key: 'b', code: 'KeyB' })
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledOnce())
    })

    it('closes the player when the pane is hidden', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.AGENT })
      await openPlayer()
      setOnScreen(false)
      await flush()
      expect(screen.queryByTestId('browser-recording-player')).toBeNull()
    })
  })

  describe('downloads and the file chooser', () => {
    const DOWNLOADS = {
      result: {
        case: 'downloads',
        value: {
          downloads: [
            {
              downloadId: 'd1',
              fileName: 'report.pdf',
              bytes: 5n,
              complete: true,
            },
          ],
        },
      },
    }

    function downloadReads() {
      return rpc.inspectBrowser.mock.calls.filter(call => call[1].query.case === 'downloads')
    }

    it('shows the Downloads menu once the tab has a download', async () => {
      inspectAnswers.set('downloads', DOWNLOADS)
      await openedPane({ controller: BrowserController.AGENT, downloadsSeq: 1n })
      expect(downloadReads()[0]![1]).toEqual({
        target: { tabId: 'b1' },
        query: { case: 'downloads', value: {} },
      })
      await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument())
      fireEvent.click(screen.getByTestId('browser-downloads-trigger'))
      expect(screen.getByTestId('browser-download')).toHaveTextContent('report.pdf')
    })

    it('reads no downloads and shows no Downloads menu while the tab had none', async () => {
      await openedPane({ controller: BrowserController.USER })
      await flush()
      expect(downloadReads()).toHaveLength(0)
      expect(screen.queryByTestId('browser-downloads-trigger')).toBeNull()
    })

    // The state's downloads_seq grows with each change of the downloads, so
    // the pane lists them again when it changes, and only then.
    it('lists the downloads again when downloads_seq changes, and on no other state', async () => {
      await openedPane({ controller: BrowserController.USER, downloadsSeq: 1n })
      await flush()
      expect(downloadReads()).toHaveLength(1)
      channel.last().message(stateEvent({ controller: BrowserController.AGENT, downloadsSeq: 1n }))
      channel.last().message(stateEvent({ controller: BrowserController.USER, downloadsSeq: 1n }))
      await flush()
      expect(downloadReads()).toHaveLength(1)

      inspectAnswers.set('downloads', DOWNLOADS)
      channel.last().message(stateEvent({ controller: BrowserController.USER, downloadsSeq: 2n }))
      await flush()
      expect(downloadReads()).toHaveLength(2)
      await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument())
    })

    // Two changes in a row ask twice; the answer to the older ask may arrive
    // last, and it must not replace the newer list.
    it('keeps the newest listing when an older one answers after it', async () => {
      const older = deferred<unknown>()
      const newer = deferred<unknown>()
      rpc.inspectBrowser
        .mockImplementationOnce(() => older.promise)
        .mockImplementationOnce(() => newer.promise)
      await openedPane({ controller: BrowserController.USER, downloadsSeq: 1n })
      channel.last().message(stateEvent({ controller: BrowserController.USER, downloadsSeq: 2n }))
      await flush()
      expect(downloadReads()).toHaveLength(2)

      newer.resolve(DOWNLOADS)
      await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument())
      older.resolve({
        result: {
          case: 'downloads',
          value: {
            downloads: [
              {
                downloadId: 'd0',
                fileName: 'stale.zip',
                bytes: 1n,
                complete: true,
              },
            ],
          },
        },
      })
      await flush()
      await flush()
      fireEvent.click(screen.getByTestId('browser-downloads-trigger'))
      expect(screen.getAllByTestId('browser-download').map(row => row.textContent)).toEqual([
        expect.stringContaining('report.pdf'),
      ])
    })

    it('keeps the last list when a listing fails', async () => {
      inspectAnswers.set('downloads', DOWNLOADS)
      await openedPane({ controller: BrowserController.USER, downloadsSeq: 1n })
      await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument())
      rpc.inspectBrowser.mockRejectedValueOnce(new Error('the Worker is offline'))
      channel.last().message(stateEvent({ controller: BrowserController.USER, downloadsSeq: 2n }))
      await flush()
      await flush()
      expect(downloadReads()).toHaveLength(2)
      expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument()
      expect(toasts.showWarnToast).not.toHaveBeenCalled()
    })

    // A hidden pane receives no state, so it lists the downloads again when
    // it shows: they may have changed meanwhile.
    it('lists the downloads again when the pane shows again, and not while it is hidden', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER, downloadsSeq: 1n })
      await flush()
      expect(downloadReads()).toHaveLength(1)
      setOnScreen(false)
      await flush()
      expect(downloadReads()).toHaveLength(1)
      setOnScreen(true)
      await flush()
      expect(downloadReads()).toHaveLength(2)
    })

    it('asks for no file and shows no file chooser while the pane is hidden', async () => {
      const { setOnScreen } = await openedPane({
        controller: BrowserController.USER,
        fileChooser: { chooserId: 'chooser-1', multiple: false, accept: '' },
      })
      expect(screen.getByTestId('browser-file-chooser')).toBeInTheDocument()
      setOnScreen(false)
      await flush()
      expect(screen.queryByTestId('browser-file-chooser')).toBeNull()
    })

    it('asks the user for files when the page opens a file chooser', async () => {
      await openedPane({
        controller: BrowserController.USER,
        fileChooser: { chooserId: 'chooser-1', multiple: false, accept: '.pdf' },
      })
      expect(screen.getByTestId('browser-file-chooser')).toHaveTextContent('Upload to the Page')
      expect(screen.getByTestId('browser-file-chooser-request')).toHaveTextContent('The page asks for a file (.pdf).')
    })

    it('asks for no file while an agent controls', async () => {
      await openedPane({
        controller: BrowserController.AGENT,
        fileChooser: { chooserId: 'chooser-1', multiple: false, accept: '' },
      })
      expect(screen.queryByTestId('browser-file-chooser')).toBeNull()
    })
  })

  describe('save to artifacts', () => {
    it('publishes a screenshot via BrowserCapture, shows an Open artifact toast, and offers 1-click v2', async () => {
      const onOpenArtifact = vi.fn()
      rpc.publishArtifact
        .mockResolvedValueOnce({
          source: {
            reference: { case: 'library', value: true },
          },
          revision: {
            ref: { artifactId: 'art-shot', revisionId: 'rev-1' },
            ordinal: 1n,
            title: 'Settings',
          },
        })
        .mockResolvedValueOnce({
          source: {
            reference: { case: 'library', value: true },
          },
          revision: {
            ref: { artifactId: 'art-shot', revisionId: 'rev-2' },
            ordinal: 2n,
            title: 'Settings',
          },
        })
      await openedPane({ controller: BrowserController.AGENT }, { onOpenArtifact, workingDir: '/repo' })

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-save-screenshot-artifact'))
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledOnce())
      expect(rpc.publishArtifact).toHaveBeenCalledWith('w-1', expect.objectContaining({
        workingDir: '/repo',
        browserCapture: expect.objectContaining({
          target: expect.objectContaining({ tabId: 'b1' }),
          capture: expect.objectContaining({ case: 'screenshot' }),
        }),
      }))
      expect(toasts.showInfoToast).toHaveBeenCalledWith('Saved to Artifacts', expect.objectContaining({ label: 'Open Artifact' }))
      const toastAction = toasts.showInfoToast.mock.calls.at(-1)?.[1]
      toastAction?.run()
      expect(onOpenArtifact).toHaveBeenCalledWith('w-1', expect.anything(), 'Settings')

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      const nextBtn = await screen.findByTestId('browser-save-screenshot-next-version')
      expect(nextBtn).toHaveTextContent('Save as v2 of "Settings"')
      await waitFor(() => expect(nextBtn).toBeEnabled())
      fireEvent.click(nextBtn)
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledTimes(2))
      expect(rpc.publishArtifact).toHaveBeenLastCalledWith('w-1', expect.objectContaining({
        base: expect.objectContaining({
          $typeName: 'leapmux.v1.ArtifactAddress',
          ref: expect.objectContaining({ artifactId: 'art-shot', revisionId: 'rev-1' }),
          source: expect.objectContaining({
            reference: { case: 'library', value: true },
          }),
        }),
      }))
    })

    it('preserves fullPage and uses a schema ArtifactAddress when saving v2 of a full-page screenshot', async () => {
      rpc.publishArtifact
        .mockResolvedValueOnce({
          source: {
            reference: { case: 'library', value: true },
          },
          revision: {
            ref: { artifactId: 'art-full', revisionId: 'rev-1' },
            ordinal: 1n,
            title: 'Long page',
          },
        })
        .mockResolvedValueOnce({
          source: {
            reference: { case: 'library', value: true },
          },
          revision: {
            ref: { artifactId: 'art-full', revisionId: 'rev-2' },
            ordinal: 2n,
            title: 'Long page',
          },
        })
      await openedPane({ controller: BrowserController.AGENT }, { workingDir: '/repo' })

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-save-full-page-screenshot-artifact'))
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledOnce())

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      const nextBtn = await screen.findByTestId('browser-save-screenshot-next-version')
      await waitFor(() => expect(nextBtn).toBeEnabled())
      fireEvent.click(nextBtn)
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledTimes(2))
      expect(rpc.publishArtifact).toHaveBeenLastCalledWith('w-1', expect.objectContaining({
        base: expect.objectContaining({
          $typeName: 'leapmux.v1.ArtifactAddress',
          ref: expect.objectContaining({ artifactId: 'art-full', revisionId: 'rev-1' }),
        }),
        browserCapture: expect.objectContaining({
          capture: {
            case: 'screenshot',
            value: expect.objectContaining({ fullPage: true }),
          },
        }),
      }))
    })

    it('publishes a diagnostic report and a responsive viewport matrix from the pane', async () => {
      rpc.publishArtifact.mockResolvedValue({
        source: {
          reference: { case: 'library', value: true },
        },
        revision: {
          ref: { artifactId: 'art-rep', revisionId: 'rev-1' },
          ordinal: 1n,
          title: 'Report',
        },
      })
      await openedPane({ controller: BrowserController.USER })

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-save-diagnostic-report-artifact'))
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledWith('w-1', expect.objectContaining({
        browserCapture: expect.objectContaining({
          capture: expect.objectContaining({ case: 'diagnosticReport' }),
        }),
      })))

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      const matrixBtn = screen.getByTestId('browser-save-viewport-matrix-artifact')
      await waitFor(() => expect(matrixBtn).toBeEnabled())
      fireEvent.click(matrixBtn)
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledWith('w-1', expect.objectContaining({
        browserCapture: expect.objectContaining({
          capture: expect.objectContaining({ case: 'viewportMatrix' }),
        }),
      })))
    })

    it('disables all save-to-artifact actions when the workspace is archived', async () => {
      await openedPane({ controller: BrowserController.USER }, { archived: true })
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      for (const testId of [
        'browser-save-screenshot-artifact',
        'browser-save-full-page-screenshot-artifact',
        'browser-add-screenshot-version',
        'browser-save-diagnostic-report-artifact',
        'browser-save-viewport-matrix-artifact',
      ])
        expect(screen.getByTestId(testId), testId).toBeDisabled()
    })

    it('opens the ArtifactRevisionPicker dialog querying IMAGE artifacts when clicking Add screenshot as version', async () => {
      await openedPane({ controller: BrowserController.USER })
      rpc.listArtifacts.mockClear()
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-add-screenshot-version'))

      expect(await screen.findByRole('heading', { name: 'Save as Version' })).toBeVisible()
      await waitFor(() => expect(rpc.listArtifacts).toHaveBeenCalledWith(
        'w-1',
        expect.objectContaining({
          kinds: [ArtifactKind.IMAGE],
        }),
        expect.anything(),
      ))
    })

    it('keeps save actions busy until every overlapping artifact publish finishes', async () => {
      const firstSave = deferred<unknown>()
      const secondSave = deferred<unknown>()
      rpc.publishArtifact
        .mockReturnValueOnce(firstSave.promise)
        .mockReturnValueOnce(secondSave.promise)

      await openedPane({ controller: BrowserController.USER })
      channel.last().message(create(BrowserEventSchema, {
        event: {
          case: 'pick',
          value: {
            pickId: 'k-overlap',
            pageId: 'p1',
            url: 'http://localhost:5173/settings',
            ref: 'e42',
            role: 'button',
            name: 'Save changes',
            box: create(BrowserRectSchema, {
              x: 100,
              y: 100,
              width: 96,
              height: 32,
            }),
            cropPng: new Uint8Array([137, 80, 78, 71]),
            block: '```leapmux-browser-pick\ntab: b1 page: p1\n```',
          },
        },
      }))
      await flush()

      // Start save #1 (toolbar screenshot) and save #2 (pick crop) concurrently.
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-save-screenshot-artifact'))
      fireEvent.click(screen.getByTestId('browser-pick-save-artifact'))
      await waitFor(() => expect(rpc.publishArtifact).toHaveBeenCalledTimes(2))

      // Resolve save #1 while save #2 is still in flight: toolbar save must stay disabled.
      firstSave.resolve({
        source: {
          reference: { case: 'library', value: true },
        },
        revision: {
          ref: { artifactId: 'a1', revisionId: 'r1' },
          ordinal: 1n,
          title: 'Shot',
        },
      })
      await flush()
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      expect(screen.getByTestId('browser-save-screenshot-artifact')).toBeDisabled()

      // Once save #2 settles, toolbar save becomes enabled again.
      secondSave.resolve({
        source: {
          reference: { case: 'library', value: true },
        },
        revision: {
          ref: { artifactId: 'a2', revisionId: 'r1' },
          ordinal: 1n,
          title: 'Crop',
        },
      })
      await waitFor(() => expect(screen.getByTestId('browser-save-screenshot-artifact')).toBeEnabled())
    })
  })

  describe('review regressions', () => {
    it('does not claim a USER-controlled dialog waits for an agent in an archived workspace', async () => {
      await openedPane({
        controller: BrowserController.USER,
        dialog: { kind: BrowserDialogKind.CONFIRM, message: 'Discard?' },
      }, { archived: true })
      const line = screen.getByTestId('browser-dialog-line')
      expect(line).toHaveTextContent('Discard?')
      expect(line).not.toHaveTextContent('waits for the agent')
      expect(screen.queryByTestId('browser-dialog')).toBeNull()
    })

    it('renders BrowserStartPage before BrowserStatusView notices so notices paint on top on about:blank', async () => {
      await openedPane({
        controller: BrowserController.USER,
        pages: [
          { pageId: 'p1', url: 'about:blank', title: '' },
        ],
        statusMessage: 'reloaded after route recovery',
      })
      const startPage = screen.getByTestId('browser-start-page')
      const notice = screen.getByTestId('browser-status-notice')
      expect(startPage.compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    })

    it('remounts BrowserStartPage when host workerId changes even if networkWorkerId stays the same', async () => {
      const [workerId, setWorkerId] = createSignal('w-1')
      const onOpenOfflineArtifact = vi.fn()
      render(() => (
        <BrowserPane
          tabId="b1"
          workspaceId="ws-1"
          workerId={workerId()}
          networkWorkerId="w-net"
          ownerTabId="agent-1"
          boundAgentId=""
          onScreen
          archived={false}
          resolveTab={id => [OWNER, OTHER, TERMINAL].find(tab => tab.id === id)}
          agents={directory()}
          onShowAgent={vi.fn()}
          onOpenOfflineArtifact={onOpenOfflineArtifact}
        />
      ))
      await waitFor(() => expect(channel.streams).toHaveLength(1))
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [
          { pageId: 'p1', url: 'about:blank', title: '' },
        ],
      }))
      await flush()
      const startPageBefore = screen.getByTestId('browser-start-page')
      setWorkerId('w-2')
      await waitFor(() => expect(channel.streams).toHaveLength(2))
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [
          { pageId: 'p1', url: 'about:blank', title: '' },
        ],
      }))
      await flush()
      expect(screen.getByTestId('browser-start-page')).not.toBe(startPageBefore)
    })

    it('hides ArtifactRevisionPicker when the tab leaves the screen', async () => {
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-add-screenshot-version'))
      await waitFor(() => expect(screen.getByRole('dialog')).toBeInTheDocument())

      setOnScreen(false)
      await flush()
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    it('shows consecutive identical JavaScript dialogs after answering the first', async () => {
      const alertDialog = { kind: BrowserDialogKind.ALERT, message: 'Repeat alert' }
      rpc.actOnBrowser.mockResolvedValueOnce({
        effects: { dialog: alertDialog },
      })
      await openedPane({
        controller: BrowserController.USER,
        dialog: alertDialog,
      })
      fireEvent.click(screen.getByTestId('browser-dialog-ok'))
      await waitFor(() => expect(screen.getByTestId('browser-dialog')).toBeInTheDocument())
      expect(screen.getByTestId('browser-dialog-message')).toHaveTextContent('Repeat alert')

      // Also handle a coalesced follow-up state event with the identical dialog after answering.
      rpc.actOnBrowser.mockResolvedValueOnce({})
      fireEvent.click(screen.getByTestId('browser-dialog-ok'))
      await flush()
      expect(screen.queryByTestId('browser-dialog')).toBeNull()
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        dialog: alertDialog,
      }))
      await waitFor(() => expect(screen.getByTestId('browser-dialog')).toBeInTheDocument())
    })

    it('clears downloads and lastScreenshotFamily on tabId change and clears downloads when downloadsSeq resets to 0', async () => {
      const [tabId, setTabId] = createSignal('b1')
      inspectAnswers.set('downloads', {
        result: {
          case: 'downloads',
          value: {
            downloads: [
              {
                downloadId: 'd1',
                fileName: 'a.txt',
                bytes: 10n,
                complete: true,
                url: '',
                path: '/a.txt',
              },
            ],
          },
        },
      })
      rpc.publishArtifact.mockResolvedValueOnce({
        source: {
          reference: { case: 'library', value: true },
        },
        revision: {
          ref: { artifactId: 'art-1', revisionId: 'rev-1' },
          ordinal: 1n,
          title: 'First Shot',
        },
      })
      render(() => (
        <BrowserPane
          tabId={tabId()}
          workspaceId="ws-1"
          workerId="w-1"
          networkWorkerId="w-1"
          ownerTabId="agent-1"
          boundAgentId=""
          onScreen
          archived={false}
          resolveTab={id => [OWNER, OTHER, TERMINAL].find(tab => tab.id === id)}
          agents={directory()}
          onShowAgent={vi.fn()}
        />
      ))
      await waitFor(() => expect(channel.streams).toHaveLength(1))
      channel.last().message(stateEvent({
        tabId: 'b1',
        controller: BrowserController.USER,
        downloadsSeq: 1n,
      }))
      await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument())

      fireEvent.click(screen.getByTestId('browser-more-menu-trigger'))
      fireEvent.click(screen.getByTestId('browser-save-screenshot-artifact'))
      await waitFor(() => expect(screen.getByTestId('browser-save-screenshot-next-version')).toBeInTheDocument())

      // Reset downloadsSeq to 0n on same tab: downloads menu clears.
      channel.last().message(stateEvent({
        tabId: 'b1',
        controller: BrowserController.USER,
        downloadsSeq: 0n,
      }))
      await waitFor(() => expect(screen.queryByTestId('browser-downloads-trigger')).toBeNull())

      // Reload a download, then switch tabId: both downloads and lastScreenshotFamily clear.
      channel.last().message(stateEvent({
        tabId: 'b1',
        controller: BrowserController.USER,
        downloadsSeq: 2n,
      }))
      await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeInTheDocument())

      setTabId('b2')
      await waitFor(() => expect(screen.queryByTestId('browser-downloads-trigger')).toBeNull())
      expect(screen.queryByTestId('browser-save-screenshot-next-version')).toBeNull()
    })

    it('clears ownedPicker when start rejects and honors a queued restart after stop resolves before stream updates', async () => {
      // Part 1: start rejection clears ownedPicker so hiding tab does not send spurious stop.
      rpc.setBrowserPicker.mockRejectedValueOnce(new Error('start refused'))
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER })
      fireEvent.click(screen.getByTestId('browser-pick'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot start selecting an element', expect.any(Error)))
      toasts.showWarnToast.mockClear()
      setOnScreen(false)
      await flush()
      expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(1)
      expect(toasts.showWarnToast).not.toHaveBeenCalled()

      // Part 2: stop RPC resolves before stream clears pickerActivationId while a restart was queued.
      // Returning within the 30 s grace window reuses the existing stream.
      setOnScreen(true)
      await flush()
      expect(channel.streams).toHaveLength(1)
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pickerActivationId: 'act-1',
      }))
      await flush()

      const stopDeferred = deferred<unknown>()
      rpc.setBrowserPicker
        .mockReturnValueOnce(stopDeferred.promise)
        .mockResolvedValueOnce({})
      const pickBtn = screen.getByTestId('browser-pick')
      fireEvent.click(pickBtn) // starts stop('act-1')
      fireEvent.click(pickBtn) // queues restart(true) while stop is in flight
      expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(2)
      stopDeferred.resolve({})
      await waitFor(() => expect(rpc.setBrowserPicker).toHaveBeenCalledTimes(3))
      expect(rpc.setBrowserPicker).toHaveBeenLastCalledWith('w-1', {
        tabId: 'b1',
        active: true,
        activationId: expect.any(String),
      })
    })

    it('resets swallowedEscape on window blur so a later Escape keyup is not swallowed', async () => {
      await openedPane({
        controller: BrowserController.USER,
        pickerActivationId: 'act-esc',
      })
      const pane = screen.getByTestId('browser-pane')
      const keyboard = screen.getByTestId('browser-keyboard')
      fireEvent.keyDown(keyboard, { key: 'Escape', code: 'Escape' })
      // Focus/window blurs before Escape keyup arrives.
      window.dispatchEvent(new Event('blur'))

      const keyUpListener = vi.fn()
      keyboard.addEventListener('keyup', keyUpListener)
      fireEvent.keyUp(keyboard, { key: 'Escape', code: 'Escape' })
      expect(keyUpListener).toHaveBeenCalledOnce()
      expect(pane).toBeInTheDocument()
    })

    it('closes the open pick popover when activePageId switches to another open page in the same tab', async () => {
      await openedPane({
        controller: BrowserController.USER,
        activePageId: 'p1',
        pages: [
          { pageId: 'p1', url: 'http://localhost:5173/one', title: 'One' },
          { pageId: 'p2', url: 'http://localhost:5173/two', title: 'Two' },
        ],
      })
      channel.last().message(create(BrowserEventSchema, {
        event: {
          case: 'pick',
          value: {
            pickId: 'k-switch',
            pageId: 'p1',
            url: 'http://localhost:5173/one',
            ref: 'e1',
            role: 'button',
            name: 'Go',
            box: create(BrowserRectSchema, { x: 10, y: 10, width: 50, height: 20 }),
            block: '```leapmux-browser-pick\n```',
          },
        },
      }))
      await flush()
      expect(screen.getByTestId('browser-pick-popover')).toBeInTheDocument()

      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        activePageId: 'p2',
        pages: [
          { pageId: 'p1', url: 'http://localhost:5173/one', title: 'One' },
          { pageId: 'p2', url: 'http://localhost:5173/two', title: 'Two' },
        ],
      }))
      await waitFor(() => expect(screen.queryByTestId('browser-pick-popover')).toBeNull())
    })

    it('surfaces a non-archived Worker error toast if a capture runs after workerId becomes empty', async () => {
      const [workerId, setWorkerId] = createSignal('w-1')
      render(() => (
        <BrowserPane
          tabId="b1"
          workspaceId="ws-1"
          workerId={workerId()}
          networkWorkerId="w-1"
          ownerTabId="agent-1"
          boundAgentId=""
          onScreen
          archived={false}
          resolveTab={id => [OWNER, OTHER, TERMINAL].find(tab => tab.id === id)}
          agents={directory()}
          onShowAgent={vi.fn()}
        />
      ))
      await waitFor(() => expect(channel.streams).toHaveLength(1))
      channel.last().message(stateEvent({ controller: BrowserController.USER }))
      await flush()
      channel.last().message(create(BrowserEventSchema, {
        event: {
          case: 'pick',
          value: {
            pickId: 'k-no-worker',
            pageId: 'p1',
            url: 'http://localhost:5173/settings',
            ref: 'e1',
            role: 'button',
            name: 'Save',
            box: create(BrowserRectSchema, { x: 10, y: 10, width: 50, height: 20 }),
            cropPng: new Uint8Array([137, 80, 78, 71]),
            block: '```leapmux-browser-pick\n```',
          },
        },
      }))
      await flush()

      setWorkerId('')
      await flush()
      fireEvent.click(screen.getByTestId('browser-pick-save-artifact'))
      await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledOnce())
      const err = toasts.showWarnToast.mock.calls[0]![1] as Error
      expect(err.message).not.toContain('archived')
    })

    it('disposes BrowserInputQueue immediately when hiding during the stream grace window', async () => {
      const firstSend = deferred<Record<string, never>>()
      rpc.sendBrowserInput.mockReturnValueOnce(firstSend.promise)
      const { setOnScreen } = await openedPane({ controller: BrowserController.USER })
      channel.last().message(frameEvent(1n))
      const viewport = screen.getByTestId('browser-viewport')
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '1'))

      // First batch enters flight; second event queues behind it in BrowserInputQueue.
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      fireEvent.pointerUp(viewport, {
        pointerType: 'mouse',
        pointerId: 1,
        button: 0,
        buttons: 0,
        clientX: 320,
        clientY: 400,
      })
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(1))

      // Hiding the pane must dispose the input queue immediately (not wait for the 30s stream grace timer).
      setOnScreen(false)
      firstSend.resolve({})
      await flush()
      await flush()
      expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(1)

      // Returning during the grace window recreates the input queue and accepts input after a live frame.
      setOnScreen(true)
      channel.last().message(frameEvent(2n))
      await waitFor(() => expect(viewport).toHaveAttribute('data-frame-seq', '2'))
      fireEvent.pointerDown(viewport, {
        pointerType: 'mouse',
        pointerId: 2,
        button: 0,
        buttons: 1,
        clientX: 320,
        clientY: 400,
      })
      await waitFor(() => expect(rpc.sendBrowserInput).toHaveBeenCalledTimes(2))
    })

    it('serializes page-first tryStepHistory using historyRevision, handles same-URL bumps, middle-to-edge holds, rejections, timeout, and boundary states', async () => {
      const firstStep = deferred<Record<string, never>>()
      rpc.actOnBrowser.mockReturnValueOnce(firstStep.promise)

      const { setOnScreen, unmount } = await openedPane({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page2',
          title: 'Page 2',
          canGoBack: true,
          canGoForward: true,
          loading: false,
          historyRevision: 1n,
        }],
      })
      const paneEl = document.querySelector<HTMLElement>('[data-browser-pane]')!
      expect(paneEl).not.toBeNull()
      const handle = getBrowserPaneForElement(paneEl)!
      expect(handle).toBeDefined()

      // First step enters flight; rapid second step returns 'in-flight' without issuing a duplicate RPC.
      expect(handle.tryStepHistory?.(-1)).toBe('stepped')
      expect(handle.tryStepHistory?.(-1)).toBe('in-flight')
      expect(rpc.actOnBrowser).toHaveBeenCalledExactlyOnceWith('w-1', {
        target: { tabId: 'b1' },
        action: { case: 'history', value: BrowserHistoryStep.BACK },
      })

      firstStep.resolve({})
      await flush()

      // Middle-to-edge SPA step: intermediate URL change with loading:false before historyRevision updates
      // must keep the lock held so stale canGoBack:true cannot swallow the next Back press.
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page1',
          title: 'Page 1',
          canGoBack: true,
          canGoForward: true,
          loading: false,
          historyRevision: 1n,
        }],
      }))
      await flush()
      expect(handle.tryStepHistory?.(-1)).toBe('in-flight')

      // Once historyRevision increments atomically with refreshed flags, the lock clears.
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page1',
          title: 'Page 1',
          canGoBack: true,
          canGoForward: true,
          loading: false,
          historyRevision: 2n,
        }],
      }))
      await flush()

      // Same-URL pushState/popstate step (identical url, canGoBack, canGoForward) unlocks immediately
      // when historyRevision increments without waiting for the 1500 ms fallback timer.
      const sameUrlStep = deferred<Record<string, never>>()
      rpc.actOnBrowser.mockReturnValueOnce(sameUrlStep.promise)
      expect(handle.tryStepHistory?.(-1)).toBe('stepped')
      expect(rpc.openMedia).toHaveBeenCalledWith('w-1')
      sameUrlStep.resolve({})
      await flush()
      channel.last().message(frameEvent(1n))
      await waitFor(() => expect(screen.getByTestId('browser-viewport')).toHaveAttribute('data-frame-seq', '1'))
      expect(handle.tryStepHistory?.(-1)).toBe('in-flight')
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page1',
          title: 'Page 1',
          canGoBack: true,
          canGoForward: true,
          loading: false,
          historyRevision: 3n,
        }],
      }))
      await flush()
      expect(handle.tryStepHistory?.(-1)).toBe('stepped')
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page1',
          title: 'Page 1',
          canGoBack: false,
          canGoForward: true,
          historyRevision: 4n,
        }],
      }))
      await flush()
      expect(handle.tryStepHistory?.(-1)).toBe('boundary')

      // Boundary Code.Aborted rejection clears lock silently without popping showWarnToast.
      toasts.showWarnToast.mockClear()
      rpc.actOnBrowser.mockRejectedValueOnce(new ConnectError('no forward entry', Code.Aborted))
      expect(handle.tryStepHistory?.(1)).toBe('stepped')
      await flush()
      await flush()
      expect(toasts.showWarnToast).not.toHaveBeenCalled()

      // Non-boundary rejection proves the previous lock cleared, pops showWarnToast, and clears its own lock.
      const failure = new ConnectError('browser crashed', Code.Internal)
      rpc.actOnBrowser.mockRejectedValueOnce(failure)
      expect(handle.tryStepHistory?.(1)).toBe('stepped')
      await flush()
      await flush()
      expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('The browser did not do that', failure)

      // Fallback 1500 ms timer clears a stuck lock when BrowserState never reflects a change.
      vi.useFakeTimers()
      try {
        rpc.actOnBrowser.mockResolvedValueOnce({})
        expect(handle.tryStepHistory?.(1)).toBe('stepped')
        await flush()
        expect(handle.tryStepHistory?.(1)).toBe('in-flight')
        vi.advanceTimersByTime(1499)
        expect(handle.tryStepHistory?.(1)).toBe('in-flight')
        vi.advanceTimersByTime(1)
        rpc.actOnBrowser.mockResolvedValueOnce({})
        expect(handle.tryStepHistory?.(1)).toBe('stepped')
        await flush()
        vi.advanceTimersByTime(1500)
      }
      finally {
        vi.useRealTimers()
      }

      // focusBrowserPane focuses [data-browser-pane] without focusing the remote keyboard textarea.
      focusBrowserPane('b1')
      expect(document.activeElement).toBe(paneEl)

      // Hidden pane returns 'boundary'.
      setOnScreen(false)
      await flush()
      expect(handle.tryStepHistory?.(1)).toBe('boundary')
      setOnScreen(true)
      await flush()

      // Agent-controlled pane returns 'boundary'.
      channel.last().message(stateEvent({
        controller: BrowserController.AGENT,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page2',
          title: 'Page 2',
          canGoBack: true,
          canGoForward: true,
          loading: false,
        }],
      }))
      await flush()
      expect(handle.tryStepHistory?.(-1)).toBe('boundary')

      // Playing a recording returns 'boundary' even when user controls.
      channel.last().message(stateEvent({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page2',
          title: 'Page 2',
          canGoBack: true,
          canGoForward: true,
          loading: false,
        }],
      }))
      await flush()
      inspectAnswers.set('recordings', {
        result: {
          case: 'recordings',
          value: {
            recordings: [{
              recordingId: 'rec-history',
              startUnixMs: 1_000n,
              endUnixMs: 2_000n,
              frameCount: 1,
            }],
          },
        },
      })
      fireEvent.click(screen.getByTestId('browser-activity-toggle'))
      fireEvent.click(await screen.findByTestId('browser-recording-play'))
      await flush()
      expect(handle.tryStepHistory?.(-1)).toBe('boundary')
      unmount()

      // Paused pane (empty workerId) returns 'boundary'.
      browserStore.reset()
      const paused = renderPane({ workerId: '', networkWorkerId: '' })
      browserStore.applyState('b1', create(BrowserStateSchema, {
        controller: BrowserController.USER,
        status: BrowserSessionStatus.READY,
        activePageId: 'p1',
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page2',
          title: 'Page 2',
          canGoBack: true,
          canGoForward: true,
          loading: false,
        }],
      }))
      await flush()
      const pausedHandle = getBrowserPaneForElement(document.querySelector<HTMLElement>('[data-browser-pane]')!)!
      expect(pausedHandle.tryStepHistory?.(-1)).toBe('boundary')
      paused.unmount()

      // Archived workspace pane returns 'boundary'.
      browserStore.reset()
      const archived = await openedPane({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page2',
          title: 'Page 2',
          canGoBack: true,
          canGoForward: true,
          loading: false,
        }],
      }, { archived: true })
      const archivedHandle = getBrowserPaneForElement(document.querySelector<HTMLElement>('[data-browser-pane]')!)!
      expect(archivedHandle.tryStepHistory?.(-1)).toBe('boundary')
      archived.unmount()
    })

    it('serializes BrowserToolbar Back/Forward clicks through tryStepHistory so they do not overlap an in-flight step', async () => {
      const pendingStep = deferred<Record<string, never>>()
      rpc.actOnBrowser.mockReturnValueOnce(pendingStep.promise)

      const { unmount } = await openedPane({
        controller: BrowserController.USER,
        pages: [{
          pageId: 'p1',
          url: 'http://localhost:5173/page2',
          title: 'Page 2',
          canGoBack: true,
          canGoForward: true,
          loading: false,
        }],
      })
      const backBtn = document.querySelector<HTMLButtonElement>('button[aria-label="Back"]')!
      expect(backBtn).not.toBeNull()

      fireEvent.click(backBtn)
      fireEvent.click(backBtn)
      expect(rpc.actOnBrowser).toHaveBeenCalledTimes(1)

      pendingStep.resolve({})
      await flush()
      unmount()
    })
  })
})
