import type { SystemBrowserDeps, SystemBrowserTarget } from './openInSystemBrowser'
import type { CreateTunnelResult, TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { once } from 'node:events'
import { createConnection, createServer } from 'node:net'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { tunnelKeyMismatchMessage } from '~/components/workers/tunnelKeyMismatch'
import { TunnelBindFailureReason } from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import { movedPortMessage, openInSystemBrowser } from './openInSystemBrowser'

const bridge = vi.hoisted(() => ({
  openExternalUrl: vi.fn<(url: string) => Promise<void>>(),
}))
const toasts = vi.hoisted(() => ({
  showInfoToast: vi.fn<(message: string) => void>(),
  showWarnToast: vi.fn<(message: string, err?: unknown) => void>(),
  showStickyWarnToast: vi.fn<(message: string, err?: unknown) => void>(),
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    openExternalUrl: (url: string) => bridge.openExternalUrl(url),
  }
})

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: (...args: [string]) => toasts.showInfoToast(...args),
  showWarnToast: (...args: [string, unknown?]) => toasts.showWarnToast(...args),
  showStickyWarnToast: (...args: [string, unknown?]) => toasts.showStickyWarnToast(...args),
}))

const SCOPE: WorkerTrustScope = {
  userId: 'user-1',
  storageAccount: null,
  generation: 1,
  signal: new AbortController().signal,
}

/** A tunnel store with the given running tunnels, whose adds answer in order. */
function fakeTunnels(running: TunnelInfo[], ...answers: Array<CreateTunnelResult | Error>) {
  const add = vi.fn<(config: TunnelConfig, scope: WorkerTrustScope) => Promise<CreateTunnelResult>>(async () => {
    const answer = answers.shift()
    if (answer === undefined)
      throw new Error('the test expected no further add')
    if (answer instanceof Error)
      throw answer
    return answer
  })
  return {
    tunnelsForWorker: vi.fn((workerId: string) => running.filter(tunnel => tunnel.workerId === workerId)),
    refresh: vi.fn(async () => {}),
    add,
  } satisfies SystemBrowserDeps['tunnels']
}

function deps(tunnels: SystemBrowserDeps['tunnels'], local = false): SystemBrowserDeps {
  return {
    isLocalWorker: () => local,
    tunnels,
    scope: () => SCOPE,
  }
}

function created(bindPort: number, config: Partial<TunnelInfo> = {}): CreateTunnelResult {
  return {
    kind: 'created',
    info: {
      id: `tunnel-${bindPort}`,
      workerId: 'w-remote',
      type: 'port_forward',
      targetAddr: '127.0.0.1',
      targetPort: 5173,
      bindAddr: 'localhost',
      bindPort,
      ...config,
    },
  }
}

function bindFailure(reason: TunnelBindFailureReason, message: string): CreateTunnelResult {
  return {
    kind: 'bindFailure',
    bindFailure: { reason, message },
  }
}

const PAGE = 'http://localhost:5173/settings?tab=a#top'
const REMOTE_PAGE: SystemBrowserTarget = { workerId: 'w-remote', url: PAGE, loopbackAddress: '127.0.0.1' }

describe('openInSystemBrowser', () => {
  beforeEach(() => {
    bridge.openExternalUrl.mockReset()
    bridge.openExternalUrl.mockResolvedValue(undefined)
    for (const toast of Object.values(toasts))
      toast.mockReset()
  })

  it('opens a tunnel to the browser peer while preserving the URL hostname', async () => {
    const target = { workerId: 'w-remote', url: 'http://app.localhost:5173/settings', loopbackAddress: '::1' }
    const tunnels = fakeTunnels([], created(5173, { targetAddr: '::1' }))
    await openInSystemBrowser(target, deps(tunnels))

    expect(tunnels.add).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      targetAddr: '::1',
      targetPort: 5173,
      bindAddr: 'localhost',
    }), SCOPE)
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith(target.url)
  })

  it.each(['', '192.0.2.12', 'example.test'])('refuses an unverified localhost peer %j for a remote Worker', async (loopbackAddress) => {
    const target = { ...REMOTE_PAGE, loopbackAddress }
    const tunnels = fakeTunnels([], created(5173))
    await openInSystemBrowser(target, deps(tunnels))

    expect(tunnels.add).not.toHaveBeenCalled()
    expect(bridge.openExternalUrl).not.toHaveBeenCalled()
    expect(toasts.showWarnToast).toHaveBeenCalledOnce()
  })

  it('opens a page of another host directly', async () => {
    const tunnels = fakeTunnels([])
    await openInSystemBrowser({ workerId: 'w-remote', url: 'https://example.com/docs' }, deps(tunnels))
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('https://example.com/docs')
    expect(tunnels.refresh).not.toHaveBeenCalled()
    expect(tunnels.add).not.toHaveBeenCalled()
  })

  // `notlocalhost` and `localhost.example.com` only contain the word; neither
  // is a name that RFC 6761 reserves for loopback.
  it.each([
    ['http://notlocalhost:5173/'],
    ['http://localhost.example.com:5173/'],
    ['http://10.0.0.5:5173/'],
  ])('opens %s directly, because its host is not loopback', async (url) => {
    const tunnels = fakeTunnels([])
    await openInSystemBrowser({ workerId: 'w-remote', url }, deps(tunnels))
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith(url)
    expect(tunnels.add).not.toHaveBeenCalled()
  })

  it('opens a local Worker\'s page directly', async () => {
    const tunnels = fakeTunnels([])
    await openInSystemBrowser({ workerId: 'w-local', url: PAGE }, deps(tunnels, true))
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith(PAGE)
    expect(tunnels.add).not.toHaveBeenCalled()
  })

  // Step 1.
  it('reuses a running tunnel to the page\'s host and port', async () => {
    const tunnels = fakeTunnels([
      {
        id: 'stopped',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 5173,
        bindAddr: 'localhost',
        bindPort: 4000,
        keyMismatch: {
          expectedPublicKeyHex: 'aa'.repeat(32),
          presentedPublicKeyHex: 'bb'.repeat(32),
        },
      },
      {
        id: 'other-port',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 3000,
        bindAddr: 'localhost',
        bindPort: 3000,
      },
      {
        id: 'socks',
        workerId: 'w-remote',
        type: 'socks5',
        targetAddr: '',
        targetPort: 0,
        bindAddr: '127.0.0.1',
        bindPort: 1080,
      },
      {
        id: 'running',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 5173,
        bindAddr: 'localhost',
        bindPort: 6100,
      },
    ])
    await openInSystemBrowser(REMOTE_PAGE, deps(tunnels))
    expect(tunnels.refresh).toHaveBeenCalledExactlyOnceWith(SCOPE)
    expect(tunnels.add).not.toHaveBeenCalled()
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://localhost:6100/settings?tab=a#top')
  })

  // Steps 2 and 5.
  it('adds a tunnel that keeps the page\'s port, and opens the page there', async () => {
    const tunnels = fakeTunnels([], created(5173))
    await openInSystemBrowser(REMOTE_PAGE, deps(tunnels))
    expect(tunnels.add).toHaveBeenCalledExactlyOnceWith(
      {
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 5173,
        bindAddr: 'localhost',
        bindPort: 5173,
      },
      SCOPE,
    )
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith(PAGE)
    expect(toasts.showInfoToast).not.toHaveBeenCalled()
  })

  // Step 3.
  it('asks for a free port when the page\'s own port does not bind, and says so', async () => {
    const tunnels = fakeTunnels([], bindFailure(TunnelBindFailureReason.ADDRESS_IN_USE, 'The port is busy.'), created(53211))
    await openInSystemBrowser(REMOTE_PAGE, deps(tunnels))
    expect(tunnels.add).toHaveBeenCalledTimes(2)
    expect(tunnels.add.mock.calls[1]?.[0]).toEqual({
      workerId: 'w-remote',
      type: 'port_forward',
      targetAddr: '127.0.0.1',
      targetPort: 5173,
      bindAddr: 'localhost',
      bindPort: 0,
    })
    expect(toasts.showInfoToast).toHaveBeenCalledExactlyOnceWith('The tunnel opens this page at port 53211 on this computer. Sign-ins and CORS rules that require port 5173 may fail.')
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://localhost:53211/settings?tab=a#top')
  })

  it('shows the free-port bind failure after two attempts', async () => {
    const message = 'The OS could not bind a free port.'
    const tunnels = fakeTunnels([], bindFailure(TunnelBindFailureReason.ADDRESS_IN_USE, 'The port is busy.'), bindFailure(TunnelBindFailureReason.ADDRESS_IN_USE, message))
    await openInSystemBrowser(REMOTE_PAGE, deps(tunnels))
    expect(tunnels.add.mock.calls.map(([config]) => config.bindPort)).toEqual([5173, 0])
    expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not open the page in your browser.', expect.objectContaining({ message }))
    expect(bridge.openExternalUrl).not.toHaveBeenCalled()
  })

  it.each([
    new Error('open channel to worker: address already in use'),
    new Error('stale channel epoch: the tunnel listing has been reset'),
    Object.assign(new Error('The account changed.'), { name: 'AbortError' }),
  ])('shows the original rejection once for a literal with a fallback address: %s', async (failure) => {
    const tunnels = fakeTunnels([], failure, created(62100, { bindAddr: '127.0.0.1' }))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://127.0.0.2:5173/' }, deps(tunnels))
    expect(tunnels.add).toHaveBeenCalledOnce()
    expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not open the page in your browser.', failure)
    expect(bridge.openExternalUrl).not.toHaveBeenCalled()
  })

  // Step 4.
  it.each([
    ['the first add', []],
    [
      'the add with a free port',
      [
        bindFailure(TunnelBindFailureReason.ADDRESS_IN_USE, 'The port is busy.'),
      ],
    ],
  ])('shows a key mismatch of %s as the Add tunnel dialog does, and opens nothing', async (_, failures) => {
    const mismatch = {
      expectedPublicKeyHex: '10'.repeat(32),
      presentedPublicKeyHex: '11'.repeat(32),
    }
    const tunnels = fakeTunnels([], ...failures, { kind: 'workerKeyMismatch', keyMismatch: mismatch })
    await openInSystemBrowser(REMOTE_PAGE, deps(tunnels))
    expect(toasts.showStickyWarnToast).toHaveBeenCalledExactlyOnceWith(tunnelKeyMismatchMessage(mismatch))
    expect(tunnelKeyMismatchMessage(mismatch)).toContain('The Hub reported a different Worker key.')
    expect(tunnels.add).toHaveBeenCalledTimes(failures.length + 1)
    expect(bridge.openExternalUrl).not.toHaveBeenCalled()
  })

  it('reaches a *.localhost page through localhost on the Worker, and keeps its host here', async () => {
    const tunnels = fakeTunnels([], created(5173))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://app.localhost:5173/', loopbackAddress: '127.0.0.1' }, deps(tunnels))
    expect(tunnels.add.mock.calls[0]?.[0]).toMatchObject({ targetAddr: '127.0.0.1', targetPort: 5173, bindAddr: 'localhost' })
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://app.localhost:5173/')
  })

  it.each(['localhost.', 'app.localhost.'])('tunnels the fully qualified loopback name %s', async (host) => {
    const url = `http://${host}:5173/settings?tab=a#top`
    const tunnels = fakeTunnels([], created(5173))

    await openInSystemBrowser({ workerId: 'w-remote', url, loopbackAddress: '127.0.0.1' }, deps(tunnels))

    expect(tunnels.add).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      targetAddr: '127.0.0.1',
      targetPort: 5173,
      bindAddr: 'localhost',
    }), SCOPE)
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith(url)
  })

  it('binds IPv6 loopback for an IPv6 loopback page, and the scheme\'s default port', async () => {
    const tunnels = fakeTunnels([], created(80, { targetAddr: '::1', targetPort: 80, bindAddr: '::1' }))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://[::1]/a' }, deps(tunnels))
    expect(tunnels.add.mock.calls[0]?.[0]).toMatchObject({
      targetAddr: '::1',
      targetPort: 80,
      bindAddr: '::1',
      bindPort: 80,
    })
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://[::1]/a')
  })

  it('keeps an https page\'s scheme', async () => {
    const tunnels = fakeTunnels([], bindFailure(TunnelBindFailureReason.ADDRESS_IN_USE, 'The port is busy.'), created(61000, { targetAddr: '127.0.0.1', targetPort: 443, bindAddr: '127.0.0.1' }))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'https://127.0.0.1/login' }, deps(tunnels))
    expect(tunnels.add.mock.calls[0]?.[0]).toMatchObject({ targetAddr: '127.0.0.1', targetPort: 443, bindPort: 443 })
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('https://127.0.0.1:61000/login')
  })

  // The whole 127.0.0.0/8 block is loopback, and the tunnel dials the address
  // that the page states.
  it('tunnels a page on another address of the IPv4 loopback block', async () => {
    const tunnels = fakeTunnels([], created(8000, { targetAddr: '127.0.0.2', targetPort: 8000, bindAddr: '127.0.0.2' }))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://127.0.0.2:8000/' }, deps(tunnels))
    expect(tunnels.add.mock.calls[0]?.[0]).toMatchObject({
      targetAddr: '127.0.0.2',
      targetPort: 8000,
      bindAddr: '127.0.0.2',
      bindPort: 8000,
    })
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://127.0.0.2:8000/')
  })

  it('creates a matching loopback listener when a tunnel has a different bind address', async () => {
    const tunnels = fakeTunnels([
      {
        id: 'different-bind',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.2',
        targetPort: 8000,
        bindAddr: '::1',
        bindPort: 6100,
      },
    ], created(8000, { targetAddr: '127.0.0.2', targetPort: 8000, bindAddr: '127.0.0.2' }))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'https://127.0.0.2:8000/settings' }, deps(tunnels))
    expect(tunnels.add).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ bindAddr: '127.0.0.2' }), SCOPE)
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('https://127.0.0.2:8000/settings')
  })

  it('opens a reachable local listener when the requested literal cannot bind', async () => {
    const listener = createServer(socket => socket.end())
    try {
      const tunnels = fakeTunnels([])
      tunnels.add.mockImplementation(async (config) => {
        if (config.bindAddr !== '127.0.0.1')
          return bindFailure(TunnelBindFailureReason.ADDRESS_UNAVAILABLE, 'The address is unavailable.')
        listener.listen(0, config.bindAddr)
        await once(listener, 'listening')
        const address = listener.address()
        if (!address || typeof address === 'string')
          throw new Error('the listener has no TCP address')
        return created(address.port, { bindAddr: address.address })
      })
      const desktop = deps(tunnels)
      desktop.isLocalWorker = id => id === 'w-local'
      await openInSystemBrowser({ workerId: 'w-remote', url: 'https://127.0.0.2:8000/settings?q=1#top' }, desktop)
      expect(tunnels.add.mock.calls.map(([config]) => [config.bindAddr, config.bindPort])).toEqual([
        ['127.0.0.2', 8000],
        ['127.0.0.1', 8000],
      ])
      expect(tunnels.add).toHaveBeenLastCalledWith(expect.objectContaining({
        workerId: 'w-remote',
        bindAddr: '127.0.0.1',
        targetAddr: '127.0.0.2',
      }), SCOPE)
      expect(toasts.showWarnToast).not.toHaveBeenCalled()
      expect(bridge.openExternalUrl).toHaveBeenCalledOnce()
      const opened = new URL(bridge.openExternalUrl.mock.calls[0]![0])
      expect(opened.protocol).toBe('https:')
      expect(opened.hostname).toBe('127.0.0.1')
      expect(opened.pathname + opened.search + opened.hash).toBe('/settings?q=1#top')
      const socket = createConnection({
        host: opened.hostname,
        port: Number(opened.port),
      })
      try {
        await once(socket, 'connect')
      }
      finally {
        socket.destroy()
      }
    }
    finally {
      listener.close()
    }
  })

  it('asks for a free port on the fallback address when its requested port is busy', async () => {
    const tunnels = fakeTunnels([], bindFailure(TunnelBindFailureReason.ADDRESS_UNAVAILABLE, 'The address is unavailable.'), bindFailure(TunnelBindFailureReason.ADDRESS_IN_USE, 'The port is busy.'), created(62100, { bindAddr: '127.0.0.1', targetAddr: '127.0.0.2' }))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'https://127.0.0.2:5173/settings?q=1#top' }, deps(tunnels))

    expect(tunnels.add.mock.calls.map(([config]) => [config.bindAddr, config.bindPort, config.targetAddr])).toEqual([
      ['127.0.0.2', 5173, '127.0.0.2'],
      ['127.0.0.1', 5173, '127.0.0.2'],
      ['127.0.0.1', 0, '127.0.0.2'],
    ])
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('https://127.0.0.1:62100/settings?q=1#top')
    expect(toasts.showInfoToast.mock.calls).toEqual([
      ['This computer could not listen on 127.0.0.2. The page opens at 127.0.0.1.'],
      [
        movedPortMessage(5173, 62100),
      ],
    ])
  })

  it('shows the address failure once when the fallback uses the same address', async () => {
    const message = 'The local address family is unavailable.'
    const tunnels = fakeTunnels([], bindFailure(TunnelBindFailureReason.ADDRESS_UNAVAILABLE, message))
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://[::1]:5173/' }, deps(tunnels))

    expect(tunnels.add).toHaveBeenCalledOnce()
    expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not open the page in your browser.', expect.objectContaining({ message }))
    expect(bridge.openExternalUrl).not.toHaveBeenCalled()
  })

  // The native side may report an IPv6 target with its brackets.
  it('reuses a running tunnel whose IPv6 target carries brackets', async () => {
    const tunnels = fakeTunnels([
      {
        id: 'v6',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '[::1]',
        targetPort: 5173,
        bindAddr: '::1',
        bindPort: 6200,
      },
    ])
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://[::1]:5173/a' }, deps(tunnels))
    expect(tunnels.add).not.toHaveBeenCalled()
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://[::1]:6200/a')
  })

  it('reuses a tunnel for an IPv4-mapped loopback address and preserves the URL hostname', async () => {
    const tunnels = fakeTunnels([
      {
        id: 'ipv4-loopback',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 5173,
        bindAddr: '127.0.0.1',
        bindPort: 6200,
      },
    ])

    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://[::ffff:7f00:1]:5173/a' }, deps(tunnels))

    expect(tunnels.add).not.toHaveBeenCalled()
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://[::ffff:7f00:1]:6200/a')
    expect(toasts.showInfoToast).toHaveBeenCalledExactlyOnceWith(movedPortMessage(5173, 6200))
  })

  // A *.localhost page reaches the Worker as localhost, so a running tunnel to
  // localhost at that port carries it.
  it('reuses a running localhost tunnel for a *.localhost page', async () => {
    const tunnels = fakeTunnels([
      {
        id: 'running',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 5173,
        bindAddr: 'localhost',
        bindPort: 6100,
      },
    ])
    await openInSystemBrowser({ workerId: 'w-remote', url: 'http://app.localhost:5173/x', loopbackAddress: '127.0.0.1' }, deps(tunnels))
    expect(tunnels.add).not.toHaveBeenCalled()
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith('http://app.localhost:6100/x')
  })

  it('passes on a failure of the system browser', async () => {
    const refusal = new Error('no handler for http URLs')
    bridge.openExternalUrl.mockRejectedValue(refusal)
    const tunnels = fakeTunnels([], created(5173))
    await expect(openInSystemBrowser(REMOTE_PAGE, deps(tunnels))).rejects.toBe(refusal)
  })

  it('creates a verified listener when refreshing the cached tunnel list fails', async () => {
    const tunnels = fakeTunnels([
      {
        id: 'stale',
        workerId: 'w-remote',
        type: 'port_forward',
        targetAddr: '127.0.0.1',
        targetPort: 5173,
        bindAddr: 'localhost',
        bindPort: 6100,
      },
    ], created(5173))
    tunnels.refresh.mockRejectedValueOnce(new Error('the desktop is resetting'))
    await openInSystemBrowser(REMOTE_PAGE, deps(tunnels))
    expect(tunnels.add).toHaveBeenCalledOnce()
    expect(bridge.openExternalUrl).toHaveBeenCalledExactlyOnceWith(PAGE)
  })

  it.each([
    ['about:blank'],
    ['not a url'],
    ['file:///etc/passwd'],
    ['https://abc.doc.leapmux.invalid/index.html'],
    ['https://abc.doc.leapmux.internal/index.html'],
    ['https://abc.doc.leapmux.invalid.../index.html'],
    ['https://abc.doc.leapmux.internal.../index.html'],
    [''],
  ])('opens nothing for %j', async (url) => {
    const tunnels = fakeTunnels([])
    await openInSystemBrowser({ workerId: 'w-remote', url }, deps(tunnels))
    expect(bridge.openExternalUrl).not.toHaveBeenCalled()
    expect(tunnels.refresh).not.toHaveBeenCalled()
    expect(tunnels.add).not.toHaveBeenCalled()
    expect(toasts.showWarnToast).toHaveBeenCalledExactlyOnceWith('This page has no address that a browser can open.')
  })
})
