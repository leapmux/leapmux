import type { TabTunnelActions } from './tabTunnelActions'
import type { WorkerSectionContentProps } from './WorkerSectionContent'
import type { TunnelInfo } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { TunnelKeyApproval } from '~/api/workerRpc'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { TabTunnelView } from '~/stores/tabTunnel.store'
import type { TunnelStore } from '~/stores/tunnel.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getCapabilities, isTauriApp, isTunnelAvailable, platformBridge } from '~/api/platformBridge'
import { compactControl } from '~/components/common/CompactControl.css'
import { createWorkerReconnect } from '~/components/shell/createWorkerReconnect'
import { openAgentDiagnostics, openDevtools } from '~/components/shell/UserMenuState'
import { actionSlot, actionSlotResting, sidebarActionsSlot } from '~/components/tree/sidebarActions.css'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { TabTunnelProvider } from '~/context/TabTunnelContext'
import { TunnelProvider } from '~/context/TunnelContext'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostConfigSchema,
  SshHostKeyInfoSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { KEY_COLLAPSED_WORKERS, localStorageGet, setStorageAccountForTests } from '~/lib/browserStorage'
import * as systemInfo from '~/lib/systemInfo'
import { createTunnelStore } from '~/stores/tunnel.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { clippedText } from '~/styles/shared.css'
import { deferred, settle } from '~/test-support/async'
import { hoverForTooltip, stubClipped, stubFitting } from '~/test-support/clipStub'
import { classSelector } from '~/test-support/composedClass'
import { testKeyPinHex } from '~/test-support/keyPins'
import { makeTabTunnel } from '~/test-support/tabTunnels'
import { testTunnelKeyApproval as approve } from '~/test-support/workerTrust'
import { resetCollapsedWorkersForTests } from './collapsedWorkers'
import { WorkerKeyPinMissingError } from './verifyWorkerKey'
import { WorkerSectionContent } from './WorkerSectionContent'

/** A port-forward tunnel, whose label is the one that carries the arrow. */
function portForward(): TunnelInfo {
  return {
    id: 't1',
    workerId: 'w1',
    type: 'port_forward',
    bindAddr: '127.0.0.1',
    bindPort: 3000,
    targetAddr: '10.0.0.1',
    targetPort: 8080,
  }
}

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    desktopHub: () => null,
    getCapabilities: vi.fn(() => actual.getCapabilities()),
    isTauriApp: vi.fn(() => false),
    isTunnelAvailable: vi.fn(() => false),
    platformBridge: {
      ...actual.platformBridge,
      localWorkerStatus: vi.fn(() => null),
      createTunnel: vi.fn(),
      deleteTunnel: vi.fn(),
      deleteTunnels: vi.fn(),
      listTunnels: vi.fn(),
    },
  }
})

// The verify button's one action: the browser channel path that resolves the
// Worker key pin. Mocked so a test sees the call without opening a channel.
const openDevtoolsSpy = vi.hoisted(() => vi.fn())
const openAgentDiagnosticsSpy = vi.hoisted(() => vi.fn())
vi.mock('~/components/shell/UserMenuState', () => ({
  openDevtools: openDevtoolsSpy,
  openAgentDiagnostics: openAgentDiagnosticsSpy,
}))

const verifyWorkerKey = vi.hoisted(() => vi.fn<(workerId: string, scope: WorkerTrustScope, signal?: AbortSignal) => Promise<TunnelKeyApproval>>())
vi.mock('./verifyWorkerKey', async importOriginal => ({
  ...await importOriginal<typeof import('./verifyWorkerKey')>(),
  verifyWorkerKey,
}))

const authState = vi.hoisted(() => ({
  setUserId: undefined as undefined | ((id: string | undefined) => void),
  scope: undefined as undefined | (() => WorkerTrustScope),
}))
vi.mock('~/context/AuthContext', async () => {
  const { createTestWorkerTrustState } = await import('~/test-support/workerTrust')
  const state = createTestWorkerTrustState()
  authState.scope = state.scope
  authState.setUserId = state.setUserId
  return {
    useAuth: () => ({ workerTrustScope: state.scope }),
  }
})

beforeEach(() => {
  authState.setUserId?.('user-1')
  setStorageAccountForTests('user-1')
  resetCollapsedWorkersForTests()
  vi.mocked(isTauriApp).mockReturnValue(false)
  vi.mocked(isTunnelAvailable).mockReturnValue(false)
})

function makeWorker(id: string, registeredBy = 'user-1'): Worker {
  return create(WorkerSchema, { id, registeredBy, online: true })
}

function giveMenuTriggerLayout(trigger: HTMLElement, left = 0) {
  vi.spyOn(trigger, 'getClientRects').mockReturnValue([
    new DOMRect(left, 0, 24, 24),
  ] as unknown as DOMRectList)
}

const defaultWorkerInfo: WorkerInfo = {
  name: 'test-worker',
  os: 'linux',
  arch: 'amd64',
  homeDir: '/home/test',
  version: '1.0.0',
  commitHash: '',
  buildTime: '',
  updatedAt: Date.now(),
}

/** The tab tunnel actions of a shell where no process in a tab holds a tunnel. */
const NO_TAB_TUNNELS: TabTunnelActions = {
  sessionsForTarget: () => [],
  label: () => '',
  stop: () => Promise.resolve(),
}

type TestSectionProps = Omit<WorkerSectionContentProps, 'workerReconnect'> & {
  refresh?: () => Promise<string | null>
  waiting?: () => boolean
  wakeWorkerStreams?: (workerId: string) => void
  refused?: () => boolean
  lost?: string
}

function makeWorkerReconnect(props: TestSectionProps) {
  const streams = {
    isWaiting: () => props.waiting?.() ?? false,
    reconnectNow: vi.fn(),
  }
  const gateways = () => (props.sshHosts ?? []).map(({ gatewayWorkerId: id }) => ({ id, name: id }))
  return createWorkerReconnect({
    section: {
      workers: () => [
        ...props.workers,
        ...gateways().filter(g => !props.workers.some(w => w.id === g.id)).map(g => makeWorker(g.id)),
      ],
      workerInfoFn: id => props.workerInfo(id),
      sshHosts: () => props.sshHosts ?? [],
      sshGatewayWorkers: gateways,
      offlineGatewayFor: () => props.lost,
      relayRefused: () => props.refused?.() ?? false,
      sshHostActions: {
        onReconnect: entry => props.sshHostActions?.onReconnect(entry) ?? Promise.resolve(),
      },
      refreshWorkerList: () => props.refresh?.() ?? Promise.resolve(null),
    },
    desktopCapabilities: getCapabilities,
    workerTrustScope: authState.scope!,
    workspaceConnection: streams,
    privateStreams: streams,
    wakeWorkerStreams: id => props.wakeWorkerStreams?.(id),
  })
}

function TestSection(props: TestSectionProps) {
  const workerReconnect = makeWorkerReconnect(props)
  return <WorkerSectionContent {...props} workerReconnect={workerReconnect} />
}

function renderSection(opts?: {
  streamOnline?: (id: string) => boolean
  workerLifecycle?: import('~/components/shell/workerLifecycle').WorkerLifecycleMenu
  onRestartHermesGateway?: (workerId: string) => void
  workers?: Worker[]
  tunnels?: TunnelInfo[]
  store?: TunnelStore
  remove?: TunnelStore['remove']
  removeAllForWorker?: TunnelStore['removeAllForWorker']
  /** The tab tunnel actions. `NO_TAB_TUNNELS` when absent. */
  tabTunnels?: TabTunnelActions
  /**
   * Mount the section as the shell does in the browser. The shell mounts the
   * desktop tunnel provider there too, but no desktop bridge exists, and so
   * nothing refreshes the store and it lists no tunnel.
   */
  browser?: boolean
}) {
  if (opts?.browser && (opts.tunnels || opts.store || opts.remove || opts.removeAllForWorker))
    throw new Error('renderSection: the browser has no desktop tunnels to set')
  if (opts?.browser)
    vi.mocked(isTunnelAvailable).mockReturnValue(false)
  const workers = opts?.workers ?? [
    makeWorker('w1'),
  ]
  const onAddTunnel = vi.fn()
  const onDeregister = vi.fn()

  // Create a tunnel store and pre-populate with test tunnels via the signal directly.
  const tunnelStore = opts?.store ?? createTunnelStore(authState.scope!)
  if (opts?.tunnels?.length) {
    // Access internal signal to set test data without calling the API.
    const tunnels = opts.tunnels
    Object.defineProperty(tunnelStore, 'tunnels', {
      value: () => tunnels,
    })
    Object.defineProperty(tunnelStore, 'tunnelsForWorker', {
      value: (workerId: string) => tunnels.filter(t => t.workerId === workerId),
    })
  }
  if (opts?.remove) {
    Object.defineProperty(tunnelStore, 'remove', { value: opts.remove })
  }
  if (opts?.removeAllForWorker) {
    Object.defineProperty(tunnelStore, 'removeAllForWorker', { value: opts.removeAllForWorker })
  }

  const { container, unmount } = render(() => (
    <TunnelProvider store={tunnelStore}>
      <TabTunnelProvider actions={opts?.tabTunnels ?? NO_TAB_TUNNELS}>
        <TestSection
          workers={workers}
          isWorkerStreamOnline={opts?.streamOnline}
          workerLifecycle={opts?.workerLifecycle}
          onRestartHermesGateway={opts?.onRestartHermesGateway}
          workerInfo={() => defaultWorkerInfo}
          onAddTunnel={onAddTunnel}
          onDeregister={onDeregister}
        />
      </TabTunnelProvider>
    </TunnelProvider>
  ))

  return {
    onAddTunnel,
    onDeregister,
    container,
    unmount,
  }
}

describe('WorkerSectionContent', () => {
  describe('the deregister item of a bundled worker', () => {
    function openMenuOf(worker: Worker) {
      const { container } = renderSection({
        workers: [worker],
      })
      container.querySelector<HTMLElement>(`.${actionSlot} button`)!.click()
    }

    it('shows for a worker that the list reports offline', () => {
      openMenuOf(create(WorkerSchema, { id: 'w1', autoRegistered: true, online: false }))
      expect(screen.getByText('Deregister…')).toBeInTheDocument()
    })

    it('stays hidden for a worker that the list reports online', () => {
      openMenuOf(create(WorkerSchema, { id: 'w1', autoRegistered: true, online: true }))
      expect(screen.queryByText('Deregister…')).not.toBeInTheDocument()
    })
  })

  it('no tunnels shown when list empty', () => {
    renderSection()
    expect(screen.queryByText(/\u2192/)).not.toBeInTheDocument()
    expect(screen.queryByText(/SOCKS5/)).not.toBeInTheDocument()
  })

  it('tunnels shown under correct worker', () => {
    const workers = [
      makeWorker('w1'),
      makeWorker('w2'),
    ]
    const tunnels: TunnelInfo[] = [
      {
        id: 't1',
        workerId: 'w1',
        type: 'port_forward',
        bindAddr: '127.0.0.1',
        bindPort: 3000,
        targetAddr: '10.0.0.1',
        targetPort: 8080,
      },
      {
        id: 't2',
        workerId: 'w2',
        type: 'socks5',
        bindAddr: '127.0.0.1',
        bindPort: 1080,
        targetAddr: '',
        targetPort: 0,
      },
    ]
    renderSection({ workers, tunnels })
    expect(screen.getByText(/127\.0\.0\.1:3000 \u2192 10\.0\.0\.1:8080/)).toBeInTheDocument()
    expect(screen.getByText(/SOCKS5 127\.0\.0\.1:1080/)).toBeInTheDocument()
  })

  it('port forward tunnel shows target info', () => {
    const tunnels: TunnelInfo[] = [
      {
        id: 't1',
        workerId: 'w1',
        type: 'port_forward',
        bindAddr: '127.0.0.1',
        bindPort: 3000,
        targetAddr: '10.0.0.1',
        targetPort: 8080,
      },
    ]
    renderSection({ tunnels })
    expect(screen.getByText(/127\.0\.0\.1:3000 \u2192 10\.0\.0\.1:8080/)).toBeInTheDocument()
  })

  it('socks5 tunnel shows bind info only', () => {
    const tunnels: TunnelInfo[] = [
      {
        id: 't1',
        workerId: 'w1',
        type: 'socks5',
        bindAddr: '127.0.0.1',
        bindPort: 1080,
        targetAddr: '',
        targetPort: 0,
      },
    ]
    renderSection({ tunnels })
    expect(screen.getByText(/SOCKS5 127\.0\.0\.1:1080/)).toBeInTheDocument()
    const tunnelText = screen.getByText(/SOCKS5 127\.0\.0\.1:1080/).textContent
    expect(tunnelText).not.toContain('\u2192')
  })

  // The CLI prints an IPv6 address as `[::1]:3000`, and the row matches it.
  it('brackets the IPv6 addresses of a tunnel', () => {
    const tunnels: TunnelInfo[] = [
      {
        ...portForward(),
        bindAddr: '::1',
        targetAddr: 'fd00::5',
      },
      {
        id: 't2',
        workerId: 'w1',
        type: 'socks5',
        bindAddr: '::1',
        bindPort: 1080,
        targetAddr: '',
        targetPort: 0,
      },
    ]
    renderSection({ tunnels })
    expect(screen.getByText('[::1]:3000 \u2192 [fd00::5]:8080')).toBeInTheDocument()
    expect(screen.getByText('SOCKS5 [::1]:1080')).toBeInTheDocument()
  })

  it('renders worker name from workerInfo', () => {
    renderSection()
    expect(screen.getAllByText('test-worker').length).toBeGreaterThanOrEqual(1)
  })

  // The status dot rests where the three-dot trigger appears, so the row's
  // right edge stays put when the trigger fades in on hover. The swap itself is
  // a stylesheet rule (jsdom loads none), so what is asserted here is the
  // structure it depends on: both live in ONE actionSlot cell, and the dot
  // carries the resting class the rule keys off.
  it('rests the status dot in the same slot as the context-menu trigger', () => {
    const { container } = renderSection()

    const slot = container.querySelector(`.${actionSlot}`)
    expect(slot).toBeTruthy()
    expect(slot!.closest(`.${sidebarActionsSlot.split(' ')[0]!}`)).toBeTruthy()
    expect(slot!.parentElement!.className).toBe(sidebarActionsSlot)

    const dot = slot!.querySelector('[data-status]')
    expect(dot).toBeTruthy()
    expect(dot!.className).toContain(actionSlotResting)

    // Same cell, not side by side: a sibling pair is what keeps the row from
    // widening when the trigger appears.
    const trigger = slot!.querySelector('button[aria-expanded]')
    expect(trigger).toBeTruthy()
    expect(dot!.parentElement).toBe(trigger!.closest(`.${actionSlot}`))
  })

  // The dot shares a cell with the trigger, and an element at `opacity: 0` still
  // hit-tests -- so a faded dot in front of the trigger makes a visible
  // three-dot menu refuse to open. jsdom resolves no stylesheet, so this asserts
  // the class that carries `pointer-events: none` rather than the computed
  // value; the CSS rule lives with the class in sidebarActions.css.ts.
  it('keeps the status dot out of the trigger\'s hit area', () => {
    const { container } = renderSection()
    const dot = container.querySelector(`.${actionSlot} [data-status]`)!
    expect(dot.className).toContain(actionSlotResting)
  })

  /**
   * The list fills the section width so a row CLIPS its name.
   *
   * It used to render into `sectionItems`, which sizes to its widest row so the
   * workspace tree can scroll sideways to reveal a deep path. That width made
   * the ellipsis on a worker name unreachable and scrolled the sidebar instead.
   * jsdom loads no stylesheet, so the class is what a unit test can see.
   */
  it('renders into the workers list container, not the workspace one', () => {
    const { container } = renderSection()
    expect(container.firstElementChild!.className).toMatch(/workerItems/)
    expect(container.firstElementChild!.className).not.toMatch(/sectionItems/)
    // The E2E suite finds the container by this test id, not by its generated class name.
    expect(screen.getByTestId('worker-list')).toBe(container.firstElementChild)
  })

  it('clips the worker name and keeps its test id on the label', () => {
    renderSection()
    const name = screen.getByTestId('worker-name')
    expect(name.textContent).toBe('test-worker')
    // Token membership, not a substring: a future class whose own name merely
    // CONTAINS "clippedText" would satisfy a regex and prove nothing.
    expect(name.className.trim().split(/\s+/)).toContain(clippedText)
    expect(name.className).toMatch(/itemTitle/)
  })

  it('clips a tunnel label the same way', () => {
    const { container } = renderSection({
      tunnels: [
        portForward(),
      ],
    })
    const label = [
      ...container.querySelectorAll(classSelector(listStyles.itemTitle)),
    ]
      .find(el => el.textContent?.includes('→'))!
    expect(label.className.trim().split(/\s+/)).toContain(clippedText)
  })

  // The class alone does not prove the reader can recover the name. These pin
  // the other half of the pairing: once the label is clipped, the full string
  // is on the tooltip, and while it fits there is no tooltip to read.
  describe('clipped label tooltip', () => {
    beforeEach(() => {
      vi.useFakeTimers()
    })

    afterEach(() => {
      vi.useRealTimers()
      vi.restoreAllMocks()
    })

    it('gives the full worker name on hover once the label is clipped', () => {
      renderSection()
      const name = screen.getByTestId('worker-name')
      stubClipped(name)
      expect(hoverForTooltip(name)?.textContent).toBe('test-worker')
    })

    it('shows no tooltip while the worker name fits', () => {
      renderSection()
      const name = screen.getByTestId('worker-name')
      stubFitting(name)
      expect(hoverForTooltip(name)).toBeNull()
    })

    it('gives the full tunnel label on hover once it is clipped', () => {
      const { container } = renderSection({
        tunnels: [
          portForward(),
        ],
      })
      const label = [
        ...container.querySelectorAll<HTMLElement>(classSelector(listStyles.itemTitle)),
      ]
        .find(el => el.textContent?.includes('→'))!
      stubClipped(label)
      expect(hoverForTooltip(label)?.textContent).toBe('127.0.0.1:3000 → 10.0.0.1:8080')
    })
  })

  // The dot carries the presence of the Worker as COLOUR, so it needs a text
  // alternative; `aria-label` needs a role to attach to.
  it('gives the status dot an accessible name, not colour alone', () => {
    const { container } = renderSection()
    const dot = container.querySelector('[data-status]')!
    expect(dot.getAttribute('role')).toBe('img')
    expect(dot.getAttribute('aria-label')).toBe('Connected')
  })

  describe('the status dot', () => {
    it('shows a worker that the hub lists online as connected', () => {
      const { container } = renderSection({
        workers: [
          makeWorker('w1'),
        ],
      })
      const dot = container.querySelector('[data-status]')!
      expect(dot.getAttribute('data-status')).toBe('connected')
      expect(dot.getAttribute('aria-label')).toBe('Connected')
    })

    it('shows a worker that the hub lists offline as disconnected', () => {
      const { container } = renderSection({
        workers: [
          create(WorkerSchema, { id: 'w1', registeredBy: 'user-1', online: false }),
        ],
      })
      const dot = container.querySelector('[data-status]')!
      expect(dot.getAttribute('data-status')).toBe('disconnected')
      expect(dot.getAttribute('aria-label')).toBe('Disconnected')
    })

    it('turns connected when the hub reports the worker back online', () => {
      const [workers, setWorkers] = createSignal([
        create(WorkerSchema, { id: 'w1', registeredBy: 'user-1', online: false }),
      ])
      const tunnelStore = createTunnelStore(authState.scope!)
      const { container } = render(() => (
        <TunnelProvider store={tunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={workers()}
              workerInfo={() => defaultWorkerInfo}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))
      expect(container.querySelector('[data-status]')!.getAttribute('data-status')).toBe('disconnected')

      setWorkers([
        makeWorker('w1'),
      ])
      expect(container.querySelector('[data-status]')!.getAttribute('data-status')).toBe('connected')
    })
  })

  it('shows dash when workerInfo is null', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('w1'),
            ]}
            workerInfo={() => null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    expect(screen.getByText('\u2014')).toBeInTheDocument()
  })
})

/** A port-forward tunnel the Worker key mismatch stopped: the row keeps its place. */
function stoppedTunnel(): TunnelInfo {
  return {
    ...portForward(),
    keyMismatch: {
      expectedPublicKeyHex: testKeyPinHex('10'),
      presentedPublicKeyHex: testKeyPinHex('11'),
    },
  }
}

describe('WorkerSectionContent stopped tunnel rows', () => {
  beforeEach(() => {
    verifyWorkerKey.mockReset()
    verifyWorkerKey.mockImplementation(async (_id, scope) => approve(scope))
  })

  it('shows the reason and review action on a stopped row', () => {
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
    })
    expect(screen.getByTestId('tunnel-stopped')).toBeInTheDocument()
    expect(screen.getByTestId('tunnel-stopped-reason')).toHaveTextContent('Stopped. Worker key changed.')
    expect(screen.getByTestId('tunnel-verify-key')).toHaveClass(compactControl, 'outline')
    expect(screen.getByTestId('tunnel-remove')).toHaveClass(compactControl, 'outline')
  })

  it('keeps the row label so the tunnel is still identified', () => {
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
    })
    expect(screen.getByText(/127\.0\.0\.1:3000 \u2192 10\.0\.0\.1:8080/)).toBeInTheDocument()
  })

  it('shows no stopped block on a live row', () => {
    renderSection({
      tunnels: [
        portForward(),
      ],
    })
    expect(screen.queryByTestId('tunnel-stopped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('tunnel-verify-key')).not.toBeInTheDocument()
    expect(screen.queryByTestId('tunnel-remove')).not.toBeInTheDocument()
  })

  it('shows verify and remove buttons on a stopped row', () => {
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
    })
    expect(screen.getByTestId('tunnel-verify-key')).toBeInTheDocument()
    expect(screen.getByTestId('tunnel-remove')).toBeInTheDocument()
  })

  it('launches the replacement with the original config and exact approval', async () => {
    const worker = makeWorker('w1')
    const { onAddTunnel } = renderSection({
      workers: [worker],
      tunnels: [
        stoppedTunnel(),
      ],
    })
    fireEvent.click(screen.getByTestId('tunnel-verify-key'))

    const scope = authState.scope!()
    await vi.waitFor(() => expect(onAddTunnel).toHaveBeenCalledOnce())
    expect(verifyWorkerKey).toHaveBeenCalledExactlyOnceWith(
      'w1',
      scope,
      expect.any(AbortSignal),
      stoppedTunnel().keyMismatch!.expectedPublicKeyHex,
    )
    expect(onAddTunnel).toHaveBeenCalledExactlyOnceWith({
      worker,
      scope,
      replacement: {
        config: {
          workerId: 'w1',
          type: 'port_forward',
          bindAddr: '127.0.0.1',
          bindPort: 3000,
          replacesTunnelId: 't1',
          targetAddr: '10.0.0.1',
          targetPort: 8080,
        },
        approval: approve(scope),
      },
    })
  })

  it('preserves the stopped-row config when its pin was removed', async () => {
    const worker = makeWorker('w1')
    verifyWorkerKey.mockRejectedValueOnce(new WorkerKeyPinMissingError())
    const { onAddTunnel } = renderSection({
      workers: [worker],
      tunnels: [
        stoppedTunnel(),
      ],
    })
    fireEvent.click(screen.getByTestId('tunnel-verify-key'))

    const scope = authState.scope!()
    await vi.waitFor(() => expect(onAddTunnel).toHaveBeenCalledExactlyOnceWith({
      worker,
      scope,
      replacement: {
        config: {
          workerId: 'w1',
          type: 'port_forward',
          bindAddr: '127.0.0.1',
          bindPort: 3000,
          replacesTunnelId: 't1',
          targetAddr: '10.0.0.1',
          targetPort: 8080,
        },
        firstContactRequired: true,
        expectedPublicKeyHex: stoppedTunnel().keyMismatch!.expectedPublicKeyHex,
      },
    }))
  })

  it('ignores review completion after a new scope adopts the same Worker', async () => {
    const review = deferred<TunnelKeyApproval>()
    verifyWorkerKey.mockReturnValueOnce(review.promise)
    const { onAddTunnel } = renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
    })
    const outgoing = authState.scope!()
    fireEvent.click(screen.getByTestId('tunnel-verify-key'))
    authState.setUserId?.('user-2')
    review.resolve(approve(outgoing))
    await settle()

    expect(onAddTunnel).not.toHaveBeenCalled()
    expect(screen.getByTestId('tunnel-verify-key')).toBeEnabled()
  })

  it.each([
    { event: 'disappears', nextRows: [] },
    {
      event: 'reports a different announcement',
      nextRows: [
        {
          ...stoppedTunnel(),
          keyMismatch: {
            ...stoppedTunnel().keyMismatch!,
            presentedPublicKeyHex: testKeyPinHex('12'),
          },
        },
      ],
    },
  ])('aborts review when the stopped row $event', async ({ nextRows }) => {
    const [rows, setRows] = createSignal<TunnelInfo[]>([
      stoppedTunnel(),
    ])
    const store = createTunnelStore(authState.scope!)
    Object.defineProperty(store, 'tunnels', { value: rows })
    Object.defineProperty(store, 'tunnelsForWorker', {
      value: (workerId: string) => rows().filter(tunnel => tunnel.workerId === workerId),
    })
    const review = deferred<TunnelKeyApproval>()
    let signal: AbortSignal | undefined
    verifyWorkerKey.mockImplementationOnce((_workerId, _scope, operationSignal) => {
      signal = operationSignal
      return review.promise
    })
    const { onAddTunnel } = renderSection({ store })
    fireEvent.click(screen.getByTestId('tunnel-verify-key'))
    expect(signal?.aborted).toBe(false)

    setRows(nextRows)
    await settle()
    expect(signal?.aborted).toBe(true)

    setRows([
      stoppedTunnel(),
    ])
    await settle()
    review.resolve(approve(authState.scope!()))
    await settle()
    expect(onAddTunnel).not.toHaveBeenCalled()
  })

  it('shows the verification failure beside the row that asked for it', async () => {
    verifyWorkerKey.mockRejectedValueOnce(new Error('The changed Worker key was rejected.'))
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
    })
    fireEvent.click(screen.getByTestId('tunnel-verify-key'))

    await vi.waitFor(() => {
      expect(screen.getByTestId('tunnel-verify-error')).toHaveTextContent('The changed Worker key was rejected.')
    })
  })

  // Two stopped rows show their own blocks at once. A failure of one must not
  // appear in the other's block.
  it('keeps a verification failure off a sibling stopped row', async () => {
    const other: TunnelInfo = {
      ...stoppedTunnel(),
      id: 't2',
      bindPort: 4000,
    }
    verifyWorkerKey.mockRejectedValueOnce(new Error('the channel did not open'))
    const { container } = renderSection({
      tunnels: [
        stoppedTunnel(),
        other,
      ],
    })

    const blocks = [
      ...container.querySelectorAll('[data-testid="tunnel-stopped"]'),
    ]
    expect(blocks).toHaveLength(2)
    const firstVerify = blocks[0]!.querySelector<HTMLButtonElement>('[data-testid="tunnel-verify-key"]')!
    fireEvent.click(firstVerify)

    await vi.waitFor(() => {
      expect(blocks[0]!.querySelector('[data-testid="tunnel-verify-error"]')).toBeTruthy()
    })
    expect(blocks[1]!.querySelector('[data-testid="tunnel-verify-error"]')).toBeNull()
  })

  it('opens the delete confirmation from the remove button', async () => {
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
    })
    fireEvent.click(screen.getByTestId('tunnel-remove'))
    expect(screen.getByText('Delete Tunnel')).toBeInTheDocument()
  })
})

describe('WorkerSectionContent delete confirmation', () => {
  // The confirmation stays mounted across the removal: closing it on the click
  // and swallowing the outcome is what this asserts against.
  it('stays mounted and shows the error inline when the removal fails', async () => {
    const remove = vi.fn().mockRejectedValue(new Error('tunnel not found'))
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
      remove,
    })

    fireEvent.click(screen.getByTestId('tunnel-remove'))
    const confirm = screen.getByTestId('confirm-delete-tunnel')
    fireEvent.click(confirm) // arm
    fireEvent.click(confirm) // confirm

    await vi.waitFor(() => {
      expect(screen.getByTestId('tunnel-delete-error')).toHaveTextContent('tunnel not found')
    })
    // Still there, so the reason is readable and the removal can be retried.
    expect(screen.getByText('Delete Tunnel')).toBeInTheDocument()
    expect(remove).toHaveBeenCalledTimes(1)
  })

  it('closes once the removal succeeds', async () => {
    const remove = vi.fn().mockResolvedValue(undefined)
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
      remove,
    })

    fireEvent.click(screen.getByTestId('tunnel-remove'))
    const confirm = screen.getByTestId('confirm-delete-tunnel')
    fireEvent.click(confirm)
    fireEvent.click(confirm)

    await vi.waitFor(() => {
      expect(screen.queryByText('Delete Tunnel')).not.toBeInTheDocument()
    })
    expect(remove).toHaveBeenCalledWith('t1', authState.scope!())
    expect(screen.queryByTestId('tunnel-delete-error')).not.toBeInTheDocument()
  })

  it('drops the error when the confirmation is cancelled', async () => {
    const remove = vi.fn().mockRejectedValue(new Error('tunnel not found'))
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
      remove,
    })

    fireEvent.click(screen.getByTestId('tunnel-remove'))
    const confirm = screen.getByTestId('confirm-delete-tunnel')
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    await vi.waitFor(() => {
      expect(screen.getByTestId('tunnel-delete-error')).toBeInTheDocument()
    })

    fireEvent.click(screen.getByText('Cancel'))
    expect(screen.queryByText('Delete Tunnel')).not.toBeInTheDocument()
    expect(screen.queryByTestId('tunnel-delete-error')).not.toBeInTheDocument()
  })

  it('dismisses an outgoing bulk confirmation without deleting the successor rows for the same Worker', async () => {
    vi.mocked(isTunnelAvailable).mockReturnValue(true)
    vi.mocked(platformBridge.listTunnels)
      .mockResolvedValueOnce({
        tunnels: [
          stoppedTunnel(),
        ],
        channelEpoch: 'outgoing',
      })
      .mockResolvedValueOnce({
        tunnels: [
          {
            ...portForward(),
            id: 'successor',
            bindPort: 8000,
          },
        ],
        channelEpoch: 'successor',
      })
    const store = createTunnelStore(authState.scope!)
    await store.refresh(authState.scope!())
    const { container } = renderSection({ store })
    container.querySelector<HTMLElement>(`.${actionSlot} button`)!.click()
    fireEvent.click(screen.getByText('Delete All Desktop Tunnels…'))
    const outgoingConfirm = screen.getByTestId('confirm-delete-all-tunnels')
    fireEvent.click(outgoingConfirm)

    authState.setUserId?.('user-2')
    await store.refresh(authState.scope!())
    expect(screen.getByText(/127\.0\.0\.1:8000/)).toBeInTheDocument()
    expect(screen.queryByTestId('confirm-delete-all-tunnels')).not.toBeInTheDocument()
    fireEvent.click(outgoingConfirm)
    expect(platformBridge.deleteTunnels).not.toHaveBeenCalled()
    expect(platformBridge.deleteTunnel).not.toHaveBeenCalled()
  })

  it('keeps the bulk confirmation open after a partial deletion', async () => {
    vi.mocked(isTunnelAvailable).mockReturnValue(true)
    const removeAllForWorker = vi.fn().mockRejectedValue(new Error('One tunnel could not be deleted. Try again to delete it.'))
    const { container } = renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
      removeAllForWorker,
    })
    container.querySelector<HTMLElement>(`.${actionSlot} button`)!.click()
    fireEvent.click(screen.getByText('Delete All Desktop Tunnels…'))
    const confirm = screen.getByTestId('confirm-delete-all-tunnels')
    fireEvent.click(confirm)
    fireEvent.click(confirm)

    expect(await screen.findByTestId('tunnel-delete-error')).toHaveTextContent('One tunnel could not be deleted')
    expect(confirm).toBeEnabled()
    expect(removeAllForWorker).toHaveBeenCalledExactlyOnceWith('w1', authState.scope!())
  })

  // The section lists tab tunnels under the same Worker, and the bulk action
  // deletes none of them.
  it('says that the bulk deletion reaches the desktop tunnels only', () => {
    vi.mocked(isTunnelAvailable).mockReturnValue(true)
    const { container } = renderSection({
      tunnels: [
        portForward(),
      ],
    })
    container.querySelector<HTMLElement>(`.${actionSlot} button`)!.click()
    fireEvent.click(screen.getByText('Delete All Desktop Tunnels…'))

    expect(screen.getByText('Delete All Desktop Tunnels')).toBeInTheDocument()
    expect(screen.getByText((_, element) => element?.tagName === 'P'
      && element.textContent === 'Delete all desktop tunnels for Worker test-worker?')).toBeInTheDocument()
  })

  it('refuses a second confirm while the removal is in flight', async () => {
    let resolveRemove: (value: unknown) => void = () => {}
    const remove = vi.fn().mockImplementation(() => new Promise((resolve) => {
      resolveRemove = resolve
    }))
    renderSection({
      tunnels: [
        stoppedTunnel(),
      ],
      remove,
    })

    fireEvent.click(screen.getByTestId('tunnel-remove'))
    const confirm = screen.getByTestId('confirm-delete-tunnel')
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    await vi.waitFor(() => {
      expect(remove).toHaveBeenCalledTimes(1)
    })

    fireEvent.click(confirm)
    fireEvent.click(confirm)
    expect(remove).toHaveBeenCalledTimes(1)

    resolveRemove(undefined)
    await vi.waitFor(() => {
      expect(screen.queryByText('Delete Tunnel')).not.toBeInTheDocument()
    })
  })
})

describe('WorkerSectionContent tab tunnel rows', () => {
  function actionsFor(tunnels: TabTunnelView[]): TabTunnelActions {
    return {
      sessionsForTarget: targetWorkerId => tunnels.filter(t => t.targetWorkerId === targetWorkerId),
      label: () => 'Fix dataloader',
      stop: vi.fn().mockResolvedValue(undefined),
    }
  }

  /** The children wrapper of the worker row at `index`. */
  function childrenOf(container: HTMLElement, index: number): HTMLElement {
    return container.querySelectorAll<HTMLElement>('[data-testid="worker-row"]')[index]!.nextElementSibling as HTMLElement
  }

  // The view answers "what holds a path into this machine's network", so a
  // tunnel shows under the Worker that it reaches, not under the Worker that
  // hosts the tab. The browser has no desktop tunnel, and still shows the row.
  it('lists a tab tunnel under the worker that it reaches', () => {
    const { container } = renderSection({
      workers: [
        makeWorker('w1'),
        makeWorker('w2'),
      ],
      tabTunnels: actionsFor([
        makeTabTunnel({ sessionId: 's1', targetWorkerId: 'w2' }),
      ]),
      browser: true,
    })

    expect(screen.getAllByTestId('tab-tunnel-row')).toHaveLength(1)
    expect(childrenOf(container, 0).querySelector('[data-testid="tab-tunnel-row"]')).toBeNull()
    const row = childrenOf(container, 1).querySelector('[data-testid="tab-tunnel-row"]')
    expect(row).toHaveTextContent('Fix dataloader \u2192 127.0.0.1:5432')
  })

  it('lists desktop tunnels before tab tunnels', () => {
    const { container } = renderSection({
      tunnels: [
        portForward(),
      ],
      tabTunnels: actionsFor([
        makeTabTunnel({ sessionId: 's1', targetWorkerId: 'w1' }),
      ]),
    })

    // The wrapper holds one inner element, and the rows are its children.
    const rows = [
      ...childrenOf(container, 0).firstElementChild!.children,
    ] as HTMLElement[]
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('127.0.0.1:3000 \u2192 10.0.0.1:8080')
    expect(rows[0]).not.toHaveAttribute('data-testid', 'tab-tunnel-row')
    expect(rows[1]).toHaveAttribute('data-testid', 'tab-tunnel-row')
  })

  it('hides the tab tunnels of a collapsed worker', () => {
    const { container } = renderSection({
      workers: [
        makeWorker('w1'),
        makeWorker('w2'),
      ],
      tabTunnels: actionsFor([
        makeTabTunnel({ sessionId: 's1', targetWorkerId: 'w2' }),
      ]),
      browser: true,
    })
    const expanded = (index: number) => childrenOf(container, index).className
    const whenExpanded = expanded(1)

    fireEvent.click(container.querySelectorAll<HTMLElement>('[data-testid="worker-row"]')[1]!)

    expect(expanded(1)).not.toBe(whenExpanded)
    expect(expanded(0)).toBe(whenExpanded)
    // A second click expands the worker again.
    fireEvent.click(container.querySelectorAll<HTMLElement>('[data-testid="worker-row"]')[1]!)
    expect(expanded(1)).toBe(whenExpanded)
  })

  it('persists collapsed worker state in IndexedDB across remounts and isolates per account', () => {
    const first = renderSection({
      workers: [
        makeWorker('w1'),
        makeWorker('w2'),
      ],
      tabTunnels: actionsFor([
        makeTabTunnel({ sessionId: 's1', targetWorkerId: 'w2' }),
      ]),
      browser: true,
    })

    const secondRow = first.container.querySelectorAll<HTMLElement>('[data-testid="worker-row"]')[1]!
    expect(secondRow).toHaveAttribute('data-expanded', 'true')
    fireEvent.click(secondRow)
    expect(secondRow).toHaveAttribute('data-expanded', 'false')
    expect(localStorageGet<string[]>(KEY_COLLAPSED_WORKERS)).toEqual(['w2'])
    first.unmount()

    // Simulate a fresh mount/reload reading from the persisted IndexedDB mirror.
    resetCollapsedWorkersForTests()
    const second = renderSection({
      workers: [
        makeWorker('w1'),
        makeWorker('w2'),
      ],
      tabTunnels: actionsFor([
        makeTabTunnel({ sessionId: 's1', targetWorkerId: 'w2' }),
      ]),
      browser: true,
    })
    const rows = second.container.querySelectorAll<HTMLElement>('[data-testid="worker-row"]')
    expect(rows[0]).toHaveAttribute('data-expanded', 'true')
    expect(rows[1]).toHaveAttribute('data-expanded', 'false')

    // Another account must not inherit user-1's collapsed worker state.
    setStorageAccountForTests('user-2')
    expect(rows[1]).toHaveAttribute('data-expanded', 'true')
  })

  it('renders no tab tunnel row when no session reaches the worker', () => {
    renderSection({
      workers: [
        makeWorker('w1'),
      ],
      tabTunnels: actionsFor([
        makeTabTunnel({ sessionId: 's1', targetWorkerId: 'w2' }),
      ]),
      browser: true,
    })

    expect(screen.getByTestId('worker-row')).toBeInTheDocument()
    expect(screen.queryByTestId('tab-tunnel-row')).not.toBeInTheDocument()
  })
})

describe('WorkerSectionContent ssh hosts unification', () => {
  function renderSshMenuRow(linked: boolean) {
    const [gatewayOnline, setGatewayOnline] = createSignal(true)
    const [refused, setRefused] = createSignal(false)
    const [hostState, setHostState] = createSignal(SshHostState.CONNECTED)
    const hosts = () => [
      {
        gatewayWorkerId: 'gateway',
        host: create(SshHostSchema, {
          id: 'ssh-host',
          workerId: linked ? 'worker' : '',
          config: { target: 'server', displayName: 'Build host' },
          status: {
            state: hostState(),
          },
        }),
      },
    ]
    const pending = deferred<void>()
    const sshHostActions = {
      onConnect: vi.fn(),
      onReconnect: vi.fn(() => pending.promise),
      onDisconnect: vi.fn(),
      onEdit: vi.fn(),
      onRemove: vi.fn(),
      onOpenConnect: vi.fn(),
      onVerifyKey: vi.fn(),
    }
    render(() => (
      <TunnelProvider store={createTunnelStore(authState.scope!)}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              create(WorkerSchema, {
                id: 'gateway',
                online: gatewayOnline(),
              }),
              ...(linked
                ? [
                    makeWorker('worker'),
                  ]
                : []),
            ]}
            workerInfo={id => ({ ...defaultWorkerInfo, name: id })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            sshHosts={hosts()}
            refused={refused}
            sshHostActions={sshHostActions}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    const title = screen.getAllByTestId(linked ? 'worker-name' : 'ssh-host-name')
      .find(node => node.textContent === 'Build host')!
    const row = title.closest<HTMLElement>('[data-ssh-host-id]')!
    within(row).getByRole('button').click()
    const menu = within(row).getByRole('list')
    return {
      menu,
      row,
      pending,
      setGatewayOnline,
      setHostState,
      setRefused,
      sshHostActions,
    }
  }

  it.each([true, false])('announces a pending menu-only SSH reconnect on the row (linked: %s)', async (linked) => {
    const { menu, pending, row, setHostState, sshHostActions } = renderSshMenuRow(linked)
    expect(screen.queryByTestId('worker-retry')).not.toBeInTheDocument()
    within(menu).getByRole('menuitem', { name: 'Reconnect SSH' }).click()
    expect(menu).not.toBeVisible()
    expect(sshHostActions.onReconnect).toHaveBeenCalledOnce()

    const pendingStatus = screen.getByRole('status')
    expect(pendingStatus).toHaveTextContent('Reconnecting SSH for Build host')
    expect(row.parentElement).toContainElement(pendingStatus)
    setHostState(SshHostState.CONNECTING)
    expect(screen.getByRole('status')).toBe(pendingStatus)
    expect(pendingStatus).toHaveTextContent('Reconnecting SSH for Build host')
    setHostState(SshHostState.RECONNECTING)
    expect(screen.getByRole('button', { name: 'Retry Now for Build host' })).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByRole('status')).toBe(pendingStatus)
    expect(pendingStatus).toHaveTextContent('Reconnecting SSH for Build host')

    setHostState(SshHostState.CONNECTED)
    pending.resolve()
    await settle()
    expect(pendingStatus.textContent).toBe('')
    expect(within(row).getByRole('img', { name: 'Connected' })).toBeInTheDocument()
  })

  it.each([true, false])('updates an open SSH menu when its gateway goes offline or is refused (linked: %s)', (linked) => {
    const { menu, row, setGatewayOnline, setRefused, sshHostActions } = renderSshMenuRow(linked)
    const connect = within(menu).getByRole('menuitem', { name: 'Reconnect SSH' })
    const disconnect = within(menu).getByRole('menuitem', { name: 'Disconnect SSH' })
    const edit = within(menu).getByRole('menuitem', { name: 'Edit SSH Host…' })
    expect(connect).toBeEnabled()
    expect(disconnect).toBeEnabled()

    setGatewayOnline(false)
    expect(menu).toBeVisible()
    expect(within(menu).queryByText('Gateway offline')).not.toBeInTheDocument()
    expect(connect).toBeDisabled()
    expect(disconnect).toBeDisabled()
    expect(connect).toHaveAccessibleDescription('The SSH gateway is offline.')
    expect(disconnect).toHaveAccessibleDescription('The SSH gateway is offline.')

    setRefused(true)
    setGatewayOnline(true)
    expect(menu).toBeVisible()
    expect(connect).toBeDisabled()
    expect(disconnect).toBeDisabled()
    expect(connect).toHaveAccessibleDescription('The connection to the Hub is unavailable.')
    expect(disconnect).toHaveAccessibleDescription('The connection to the Hub is unavailable.')
    connect.click()
    disconnect.click()
    row.click()
    expect(sshHostActions.onConnect).not.toHaveBeenCalled()
    expect(sshHostActions.onReconnect).not.toHaveBeenCalled()
    expect(sshHostActions.onDisconnect).not.toHaveBeenCalled()

    expect(edit).toBeEnabled()
    edit.click()
    expect(sshHostActions.onEdit).toHaveBeenCalledOnce()
  })

  it.each(['complete', 'refuse'] as const)('retains the focused stream retry until the refresh can %s', async (end) => {
    const [waiting, setWaiting] = createSignal(true)
    const [refused, setRefused] = createSignal(false)
    const response = deferred<string | null>()
    const refresh = vi.fn(() => response.promise)
    const workers = [
      makeWorker('build'),
    ]
    const wakeWorkerStreams = vi.fn(() => setWaiting(false))
    render(() => (
      <TunnelProvider store={createTunnelStore(authState.scope!)}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={workers}
            workerInfo={id => ({ ...defaultWorkerInfo, name: id })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            waiting={waiting}
            wakeWorkerStreams={wakeWorkerStreams}
            refused={refused}
            refresh={refresh}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    const retry = screen.getByRole('button', { name: 'Retry Connection for build' })
    const menuTrigger = within(screen.getByTestId('worker-row')).getByRole('button')
    giveMenuTriggerLayout(menuTrigger)
    retry.focus()
    retry.click()

    expect(wakeWorkerStreams).toHaveBeenCalledExactlyOnceWith('build')
    expect(untrack(waiting)).toBe(false)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    const status = screen.getByRole('status')
    expect(status).toHaveAttribute('aria-live', 'polite')
    expect(status).toHaveTextContent('Retrying build')
    retry.click()
    expect(refresh).toHaveBeenCalledOnce()

    if (end === 'refuse') {
      setRefused(true)
      expect(retry).not.toBeInTheDocument()
      expect(screen.queryByRole('status')).not.toBeInTheDocument()
      await settle()
      expect(menuTrigger).toHaveFocus()
    }
    response.resolve(null)
    await settle()
    expect(retry).not.toBeInTheDocument()
    expect(menuTrigger).toHaveFocus()
  })

  it.each([
    'retry',
    'menu',
    'popover',
    'menu item',
    'elsewhere',
    'offscreen',
  ] as const)('handles focus when an SSH host gets a Worker row (%s)', async (focused) => {
    const existingWorker = makeWorker('existing')
    const newWorker = makeWorker('new')
    const [workers, setWorkers] = createSignal([existingWorker])
    const hosts = [existingWorker, newWorker].map(worker => ({
      gatewayWorkerId: `gateway-${worker.id}`,
      host: create(SshHostSchema, {
        id: 'shared',
        workerId: worker.id,
        config: { displayName: worker.id },
        status: { state: SshHostState.RECONNECTING },
      }),
    }))
    const sshHostActions = {
      onConnect: vi.fn(),
      onReconnect: vi.fn(),
      onDisconnect: vi.fn(),
      onEdit: vi.fn(),
      onRemove: vi.fn(),
      onOpenConnect: vi.fn(),
      onVerifyKey: vi.fn(),
    }
    render(() => (
      <TunnelProvider store={createTunnelStore(authState.scope!)}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <button type="button">Outside the Workers section</button>
          <TestSection
            workers={workers()}
            workerInfo={id => ({ ...defaultWorkerInfo, name: id })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            sshHosts={hosts}
            sshHostActions={sshHostActions}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    const outside = screen.getByRole('button', { name: 'Outside the Workers section' })
    const before = focused === 'retry'
      ? screen.getByRole('button', { name: 'Retry Now for new' })
      : within(screen.getByTestId('ssh-host-row')).getByRole('button')
    if (focused === 'popover' || focused === 'menu item') {
      before.click()
      const menu = within(screen.getByTestId('ssh-host-row')).getByRole('list')
      const control = focused === 'popover'
        ? menu
        : within(menu).getByRole('menuitem', { name: 'Reconnect SSH' })
      control.focus()
      expect(control).toHaveFocus()
    }
    else {
      before.focus()
      expect(before).toHaveFocus()
    }

    setWorkers([existingWorker, newWorker])
    expect(before).not.toBeInTheDocument()
    const [existingMenu, linkedMenu] = screen.getAllByTestId('worker-row').map(
      row => within(row).getByRole('button'),
    )
    giveMenuTriggerLayout(existingMenu!)
    giveMenuTriggerLayout(linkedMenu!, focused === 'offscreen'
      ? -240
      : 0)
    if (focused === 'elsewhere')
      outside.focus()
    await settle()
    if (focused === 'offscreen')
      expect(document.body).toHaveFocus()
    else if (focused === 'elsewhere')
      expect(outside).toHaveFocus()
    else
      expect(linkedMenu).toHaveFocus()
    expect(existingMenu).not.toHaveFocus()

    if (focused === 'retry' || focused === 'menu' || focused === 'menu item') {
      const linked = screen.getAllByTestId('worker-row')[1]!
      if (focused === 'retry')
        screen.getByRole('button', { name: 'Retry Now for new' }).focus()
      if (focused === 'menu item') {
        linkedMenu!.click()
        within(linked).getByRole('menuitem', { name: 'Reconnect SSH' }).focus()
      }
      setWorkers([existingWorker])
      const unlinked = within(screen.getByTestId('ssh-host-row')).getByRole('button')
      giveMenuTriggerLayout(unlinked)
      await settle()
      expect(unlinked).toHaveFocus()
    }
  })

  it.each([
    { stage: SshHostStage.WORKER_DELETED, restore: true },
    { stage: SshHostStage.UNSPECIFIED, restore: false },
  ])('restores focus only for deregistration when the gateway clears the link first (stage $stage)', async ({ stage, restore }) => {
    const [workers, setWorkers] = createSignal([
      makeWorker('build'),
    ])
    const [linked, setLinked] = createSignal(true)
    render(() => (
      <TunnelProvider store={createTunnelStore(authState.scope!)}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={workers()}
            workerInfo={() => defaultWorkerInfo}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            sshHosts={[
              {
                gatewayWorkerId: 'gateway',
                host: create(SshHostSchema, {
                  id: 'host',
                  workerId: linked()
                    ? 'build'
                    : '',
                  status: linked()
                    ? { state: SshHostState.CONNECTED }
                    : { state: SshHostState.DISCONNECTED, stage },
                }),
              },
            ]}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    const trigger = within(screen.getByTestId('worker-row')).getByRole('button')
    trigger.focus()
    setLinked(false)
    const saved = within(screen.getByTestId('ssh-host-row')).getByRole('button')
    giveMenuTriggerLayout(saved)
    await settle()
    expect(trigger).toHaveFocus()
    setWorkers([])
    await settle()
    expect(restore ? saved : document.body).toHaveFocus()
  })

  it('shows distinct retries for interrupted, offline and SSH rows without toggling the row', async () => {
    const [waiting, setWaiting] = createSignal(true)
    const [refused, setRefused] = createSignal(false)
    const refresh = vi.fn(async () => null)
    const pending = deferred<void>()
    const onReconnect = vi.fn(() => pending.promise)
    const onConnect = vi.fn()
    const [hosts, setHosts] = createSignal(['gw1', 'gw2'].map((gatewayWorkerId, index) => ({
      gatewayWorkerId,
      host: create(SshHostSchema, {
        id: 'same',
        workerId: index ? '' : 'ssh',
        config: { target: gatewayWorkerId },
        status: {
          state: index ? SshHostState.RECONNECTING : SshHostState.CONNECTED,
          stageDetail: 'Reconnect attempt 3',
        },
      }),
    })))
    const workers = [
      makeWorker('live'),
      ...['ssh', 'offline'].map(id => create(WorkerSchema, { id })),
    ]
    render(() => (
      <TunnelProvider store={createTunnelStore(authState.scope!)}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={workers}
            workerInfo={id => ({ ...defaultWorkerInfo, name: id })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            sshHosts={hosts()}
            waiting={waiting}
            refused={refused}
            lost="Bastion"
            refresh={refresh}
            sshHostActions={{
              onConnect,
              onReconnect,
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onOpenConnect: vi.fn(),
              onVerifyKey: vi.fn(),
            }}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    expect(screen.getByText('Gateway Bastion is offline')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Refresh Status for offline' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Reconnect for gw1' })).toBeInTheDocument()
    screen.getByRole('button', { name: 'Retry Connection for live' }).click()
    expect(refresh).toHaveBeenCalledOnce()
    setWaiting(false)
    await settle()
    expect(screen.queryByText('Connection interrupted')).toBeNull()
    screen.getByTestId('ssh-host-row').click()
    expect(onConnect).not.toHaveBeenCalled()
    const retry = screen.getByRole('button', { name: 'Retry Now for gw2' })
    retry.focus()
    retry.click()
    retry.click()
    expect(onReconnect).toHaveBeenCalledExactlyOnceWith(untrack(hosts)[1])
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    expect(retry).toHaveFocus()
    pending.resolve()
    await settle()
    expect(retry).toHaveAttribute('aria-disabled', 'false')
    setRefused(true)
    expect(screen.queryByText('Retry Now')).toBeNull()
    for (const button of screen.getAllByTestId('worker-menu-connect-ssh'))
      expect(button).toBeDisabled()
    setRefused(false)
    setHosts([untrack(hosts)[0]!])
    expect(screen.queryByTestId('ssh-host-row')).toBeNull()
  })

  it('merges a linked ssh host onto its worker row without creating a duplicate row and hides gateway label at 1 gateway', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const linkedHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-1',
        workerId: 'w1',
        config: create(SshHostConfigSchema, {
          target: '10.0.0.42',
          displayName: 'gpu-box',
          user: 'alice',
          port: 22,
        }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.CONNECTED,
        }),
      }),
    }
    const connectingHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-2',
        workerId: '',
        config: create(SshHostConfigSchema, {
          target: 'staging-ml',
        }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.CONNECTING,
          stage: SshHostStage.UPLOADING_BINARY,
          stageDetail: 'Uploading LeapMux…',
          progressPercent: 62,
        }),
      }),
    }
    const errorHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-3',
        workerId: '',
        config: create(SshHostConfigSchema, {
          target: 'prod-bastion',
        }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          errorCode: SshErrorCode.HOST_KEY_UNKNOWN,
          hostKey: create(SshHostKeyInfoSchema, {
            keyType: 'ssh-ed25519',
            fingerprint: 'SHA256:verifyme',
          }),
        }),
      }),
    }
    const onVerifySshHostKey = vi.fn()

    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('w1'),
            ]}
            sshHosts={[
              linkedHost,
              connectingHost,
              errorHost,
            ]}
            workerInfo={() => ({ ...defaultWorkerInfo, name: 'gpu-box' })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            sshHostActions={{
              onOpenConnect: vi.fn(),
              onReconnect: async () => {},
              onConnect: vi.fn(),
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onVerifyKey: onVerifySshHostKey,
            }}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    // Linked SSH host merges onto w1: 1 worker-row + 2 unlinked ssh-host-rows (zero duplicates).
    expect(screen.getAllByTestId('worker-row')).toHaveLength(1)
    expect(screen.getAllByTestId('ssh-host-row')).toHaveLength(2)
    expect(screen.getAllByTestId('worker-ssh-badge')).toHaveLength(3)
    expect(screen.queryByTestId('ssh-host-gateway')).not.toBeInTheDocument()

    const stages = screen.getAllByTestId('ssh-host-stage').map(el => el.textContent)
    expect(stages).toEqual([
      'alice@10.0.0.42:22',
      'Uploading LeapMux… (62%)',
      'Unknown host key',
    ])

    const verifyBtn = screen.getByTestId('ssh-verify-key')
    fireEvent.click(verifyBtn)
    expect(onVerifySshHostKey).toHaveBeenCalledExactlyOnceWith(errorHost)
  })

  it('shows via <gateway> sublabels on linked and unlinked ssh hosts when >1 gateway exists', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const infoById: Record<string, WorkerInfo> = {
      'gw-mac': { ...defaultWorkerInfo, name: 'Work MacBook', sshHostsEnabled: true },
      'gw-bastion': { ...defaultWorkerInfo, name: 'VPC Bastion', sshHostsEnabled: true },
      'w-gpu': { ...defaultWorkerInfo, name: 'gpu-host', sshHostsEnabled: false },
    }
    const linked = {
      gatewayWorkerId: 'gw-bastion',
      host: create(SshHostSchema, {
        id: 'ssh-gpu',
        workerId: 'w-gpu',
        config: create(SshHostConfigSchema, { target: '10.0.0.42', displayName: 'GPU Box' }),
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
      }),
    }
    const unlinked = {
      gatewayWorkerId: 'gw-mac',
      host: create(SshHostSchema, {
        id: 'ssh-staging',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'staging-ml' }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
      }),
    }

    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('gw-mac'),
              makeWorker('gw-bastion'),
              makeWorker('w-gpu'),
            ]}
            sshHosts={[linked, unlinked]}
            workerInfo={id => infoById[id] ?? null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    const gateways = screen.getAllByTestId('ssh-host-gateway').map(el => el.textContent)
    expect(gateways).toEqual(['via VPC Bastion', 'via Work MacBook'])
  })

  it('prefers the linked ssh host display name over the cached remote worker hostname', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const renamedHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-renamed',
        workerId: 'w1',
        config: create(SshHostConfigSchema, {
          target: 'gpu-box',
          displayName: 'GPU Devbox Renamed',
        }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.CONNECTED,
        }),
      }),
    }

    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('w1'),
            ]}
            sshHosts={[
              renamedHost,
            ]}
            workerInfo={() => ({ ...defaultWorkerInfo, name: 'remote-hostname' })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    expect(screen.getByTestId('worker-name')).toHaveTextContent('GPU Devbox Renamed')
  })

  it.each([false, true])('updates the linked host subtitle and restricts Verify Key with management permission %s', async (canManage) => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const [hosts, setHosts] = createSignal([
      {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-live-1',
          workerId: 'w1',
          config: create(SshHostConfigSchema, {
            target: 'gpu-box',
            displayName: 'GPU Live',
          }),
          status: create(SshHostStatusSchema, {
            state: SshHostState.DISCONNECTED,
          }),
        }),
      },
    ])

    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('w1'),
            ]}
            sshHosts={hosts()}
            sshHostActions={canManage
              ? {
                  onOpenConnect: vi.fn(),
                  onConnect: vi.fn(),
                  onReconnect: vi.fn(),
                  onDisconnect: vi.fn(),
                  onEdit: vi.fn(),
                  onRemove: vi.fn(),
                  onVerifyKey: vi.fn(),
                }
              : undefined}
            workerInfo={() => ({ ...defaultWorkerInfo, name: 'remote-box' })}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    expect(screen.getByTestId('ssh-host-stage')).toHaveTextContent('SSH disconnected')
    expect(screen.queryByTestId('ssh-verify-key')).not.toBeInTheDocument()

    setHosts([
      {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-live-1',
          workerId: 'w1',
          config: create(SshHostConfigSchema, {
            target: 'gpu-box',
            displayName: 'GPU Live',
          }),
          status: create(SshHostStatusSchema, {
            state: SshHostState.ERROR,
            errorCode: SshErrorCode.HOST_KEY_CHANGED,
            hostKey: create(SshHostKeyInfoSchema, {
              keyType: 'ssh-ed25519',
              fingerprint: 'SHA256:changed',
            }),
          }),
        }),
      },
    ])

    await waitFor(() => {
      expect(screen.getByTestId('ssh-host-stage')).toHaveTextContent('Host key changed')
      expect(Boolean(screen.queryByTestId('ssh-verify-key'))).toBe(canManage)
    })
  })

  it('keeps a second gateway ssh host visible when two gateways point at the same workerId', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const infoById: Record<string, WorkerInfo> = {
      'gw-1': { ...defaultWorkerInfo, name: 'Work MacBook', sshHostsEnabled: true },
      'gw-2': { ...defaultWorkerInfo, name: 'VPC Bastion', sshHostsEnabled: true },
      'w1': { ...defaultWorkerInfo, name: 'gpu-box', sshHostsEnabled: false },
    }
    const primaryHost = {
      gatewayWorkerId: 'gw-1',
      host: create(SshHostSchema, {
        id: 'ssh-primary',
        workerId: 'w1',
        config: create(SshHostConfigSchema, { target: '10.0.0.42', displayName: 'GPU Primary' }),
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
      }),
    }
    const secondaryHost = {
      gatewayWorkerId: 'gw-2',
      host: create(SshHostSchema, {
        id: 'ssh-secondary',
        workerId: 'w1',
        config: create(SshHostConfigSchema, { target: '10.0.0.42', displayName: 'GPU Secondary' }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
      }),
    }

    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('w1'),
            ]}
            sshHosts={[primaryHost, secondaryHost]}
            workerInfo={id => infoById[id] ?? null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    // Primary attaches to the Worker row; secondary stays visible as an unlinked SSH row.
    const workerRow = screen.getByTestId('worker-row')
    expect(workerRow).toHaveAttribute('data-ssh-host-id', 'ssh-primary')
    const sshRows = screen.getAllByTestId('ssh-host-row')
    expect(sshRows).toHaveLength(1)
    expect(sshRows[0]).toHaveAttribute('data-ssh-host-id', 'ssh-secondary')
    expect(sshRows[0]).toHaveTextContent('GPU Secondary')
  })

  it('updates unlinked ssh host rows in place across progress ticks without remounting the row or context menu', async () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const [hosts, setHosts] = createSignal([
      {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-progress-1',
          workerId: '',
          config: create(SshHostConfigSchema, { target: 'gpu-box', displayName: 'GPU Progress' }),
          status: create(SshHostStatusSchema, {
            state: SshHostState.CONNECTING,
            stage: SshHostStage.UPLOADING_BINARY,
            progressPercent: 15,
          }),
        }),
      },
    ])

    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[]}
            sshHosts={hosts()}
            workerInfo={() => defaultWorkerInfo}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            sshHostActions={{
              onOpenConnect: vi.fn(),
              onReconnect: async () => {},
              onConnect: vi.fn(),
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onVerifyKey: vi.fn(),
            }}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    const rowBefore = screen.getByTestId('ssh-host-row')
    const menuBefore = rowBefore.querySelector('menu[popover]')
    expect(menuBefore).not.toBeNull()
    expect(screen.getByTestId('ssh-host-stage')).toHaveTextContent('Uploading LeapMux… (15%)')

    // Emit a fresh ManagedSshHost reference with updated progressPercent.
    setHosts([
      {
        gatewayWorkerId: 'gw-1',
        host: create(SshHostSchema, {
          id: 'ssh-progress-1',
          workerId: '',
          config: create(SshHostConfigSchema, { target: 'gpu-box', displayName: 'GPU Progress' }),
          status: create(SshHostStatusSchema, {
            state: SshHostState.CONNECTING,
            stage: SshHostStage.UPLOADING_BINARY,
            progressPercent: 60,
          }),
        }),
      },
    ])

    await waitFor(() => {
      expect(screen.getByTestId('ssh-host-stage')).toHaveTextContent('Uploading LeapMux… (60%)')
    })
    expect(screen.getByTestId('ssh-host-row')).toBe(rowBefore)
    expect(screen.getByTestId('ssh-host-row').querySelector('menu[popover]')).toBe(menuBefore)

    // Removing the row afterwards tears it down cleanly without throwing.
    setHosts([])
    await waitFor(() => {
      expect(screen.queryByTestId('ssh-host-row')).not.toBeInTheDocument()
    })
  })

  it('shows compact empty-state actions and starting local-worker indicator when no workers exist', () => {
    const onRegisterWorker = vi.fn()
    const onOpenConnect = vi.fn()
    const tunnelStore = createTunnelStore(authState.scope!)
    const [loaded, setLoaded] = createSignal(false)

    const first = render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[]}
            workersLoaded={loaded()}
            workerInfo={() => null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            onRegisterWorker={onRegisterWorker}
            sshHostActions={{
              onOpenConnect,
              onReconnect: async () => {},
              onConnect: vi.fn(),
              onDisconnect: vi.fn(),
              onEdit: vi.fn(),
              onRemove: vi.fn(),
              onVerifyKey: vi.fn(),
            }}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    expect(screen.getByTestId('worker-list-empty')).toHaveTextContent('Loading Workers…')
    expect(screen.queryByTestId('worker-empty-register')).not.toBeInTheDocument()

    setLoaded(true)
    expect(screen.getByTestId('worker-list-empty')).toHaveTextContent('No Workers')
    fireEvent.click(screen.getByTestId('worker-empty-register'))
    fireEvent.click(screen.getByTestId('worker-empty-connect-ssh'))
    expect(onRegisterWorker).toHaveBeenCalledOnce()
    expect(onOpenConnect).toHaveBeenCalledOnce()
    first.unmount()

    // Desktop distributed starting state shows a spinner instead of "No Workers".
    const previousCapabilities = getCapabilities()
    vi.mocked(getCapabilities).mockReturnValue({
      mode: 'tauri-desktop-distributed',
      tunnels: true,
      localWorker: true,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: false,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })
    const [status, setStatus] = createSignal<ReturnType<typeof platformBridge.localWorkerStatus>>({
      enabled: true,
      state: 'starting',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })

    untrack(() => vi.mocked(platformBridge.localWorkerStatus).mockImplementation(status))
    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[]}
            workersLoaded={true}
            onRegisterWorker={onRegisterWorker}
            workerInfo={() => null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    try {
      expect(screen.getByTestId('worker-list-local-starting')).toHaveTextContent('Starting local Worker…')
      setStatus({
        ...untrack(status)!,
        state: 'error',
      })
      expect(screen.getByRole('button', { name: 'Retry Local Worker for this device' })).toBeEnabled()
      expect(screen.queryByText('No Workers')).toBeNull()
      expect(screen.getByTestId('worker-empty-register')).toBeEnabled()
      setStatus({
        ...untrack(status)!,
        state: 'reconnecting',
        workerId: 'missing',
        instanceId: 'run-1',
      })
      expect(screen.getByRole('button', { name: 'Reconnect for this device' })).toBeEnabled()
      setStatus({
        ...untrack(status)!,
        state: 'connected',
      })
      expect(screen.queryByTestId('worker-retry')).toBeNull()
    }
    finally {
      vi.mocked(getCapabilities).mockReturnValue(previousCapabilities)
      vi.mocked(platformBridge.localWorkerStatus).mockReturnValue(null)
    }
  })

  it('reserves a leading chevron spacer on unlinked ssh-host-row so labels align with worker rows', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('w-1', 'Local'),
            ]}
            sshHosts={[
              {
                gatewayWorkerId: 'w-1',
                host: create(SshHostSchema, {
                  id: 'ssh-unlinked',
                  workerId: '',
                  config: create(SshHostConfigSchema, { target: 'staging-box' }),
                  status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
                }),
              },
            ]}
            workerInfo={() => defaultWorkerInfo}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    const sshRow = screen.getByTestId('ssh-host-row')
    const spacer = sshRow.querySelector('[data-testid="ssh-host-chevron-spacer"]')
    const nameEl = screen.getByTestId('ssh-host-name')
    expect(spacer).not.toBeNull()
    expect(spacer).toHaveAttribute('aria-hidden', 'true')
    const iconEl = spacer!.nextElementSibling
    expect(iconEl?.getAttribute('data-testid')).toBe('worker-icon')
    expect(iconEl?.nextElementSibling?.contains(nameEl)).toBe(true)
  })

  it('renders inline Sign in button for AUTH_REQUIRED only on local Desktop gateways and hides it for remote gateways or browsers', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const onConnect = vi.fn()
    const localGateway = create(WorkerSchema, { id: 'gw-local', online: true, autoRegistered: true })
    const remoteGateway = create(WorkerSchema, { id: 'gw-remote', online: true, autoRegistered: false })
    const linkedAuthRequired = {
      gatewayWorkerId: 'gw-local',
      host: create(SshHostSchema, {
        id: 'ssh-linked-auth',
        workerId: 'w-linked',
        config: create(SshHostConfigSchema, { target: 'prod-api', displayName: 'Prod API' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          errorCode: SshErrorCode.AUTH_REQUIRED,
          stage: SshHostStage.AWAITING_AUTH,
        }),
      }),
    }
    const unlinkedAwaitingAuth = {
      gatewayWorkerId: 'gw-local',
      host: create(SshHostSchema, {
        id: 'ssh-unlinked-auth',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'staging', displayName: 'Staging' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          stage: SshHostStage.AWAITING_AUTH,
        }),
      }),
    }
    const remoteAuthRequired = {
      gatewayWorkerId: 'gw-remote',
      host: create(SshHostSchema, {
        id: 'ssh-remote-auth',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'remote-box', displayName: 'Remote Box' }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.ERROR,
          errorCode: SshErrorCode.AUTH_REQUIRED,
          errorMessage: 'SSH authentication required on remote gateway.',
        }),
      }),
    }

    vi.mocked(getCapabilities).mockReturnValue({
      mode: 'tauri-desktop-solo',
      tunnels: true,
      localWorker: false,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: true,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })

    try {
      const desktopRender = render(() => (
        <TunnelProvider store={tunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[
                localGateway,
                remoteGateway,
                makeWorker('w-linked'),
              ]}
              sshHosts={[linkedAuthRequired, unlinkedAwaitingAuth, remoteAuthRequired]}
              workerInfo={() => defaultWorkerInfo}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              sshHostActions={{
                onOpenConnect: vi.fn(),
                onReconnect: async () => {},
                onConnect,
                onDisconnect: vi.fn(),
                onEdit: vi.fn(),
                onRemove: vi.fn(),
                onVerifyKey: vi.fn(),
              }}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      // Local Desktop gateway rows get inline Sign in; remote gateway row does not.
      const signInButtons = screen.getAllByTestId('ssh-sign-in')
      expect(signInButtons).toHaveLength(2)
      expect(screen.getAllByTestId('ssh-host-stage').map(el => el.textContent)).toEqual([
        'Sign-in required',
        'Sign-in required',
        'SSH authentication required on remote gateway.',
      ])
      expect(screen.queryByTestId('ssh-verify-key')).not.toBeInTheDocument()

      fireEvent.click(signInButtons[0]!)
      fireEvent.click(signInButtons[1]!)
      expect(onConnect).toHaveBeenNthCalledWith(1, linkedAuthRequired)
      expect(onConnect).toHaveBeenNthCalledWith(2, unlinkedAwaitingAuth)
      desktopRender.unmount()

      // Browser mode (sshInteractiveAuth: false) hides inline Sign in for every gateway.
      vi.mocked(getCapabilities).mockReturnValue({
        mode: 'web',
        tunnels: false,
        localWorker: false,
        appControl: false,
        windowControl: false,
        systemPermissions: false,
        localSolo: false,
        sshInteractiveAuth: false,
        seeThroughWindow: false,
      })
      render(() => (
        <TunnelProvider store={tunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[
                localGateway,
                makeWorker('w-linked'),
              ]}
              sshHosts={[linkedAuthRequired, unlinkedAwaitingAuth]}
              workerInfo={() => defaultWorkerInfo}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              sshHostActions={{
                onOpenConnect: vi.fn(),
                onReconnect: async () => {},
                onConnect,
                onDisconnect: vi.fn(),
                onEdit: vi.fn(),
                onRemove: vi.fn(),
                onVerifyKey: vi.fn(),
              }}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))
      expect(screen.queryByTestId('ssh-sign-in')).not.toBeInTheDocument()
    }
    finally {
      vi.mocked(getCapabilities).mockReset()
      vi.mocked(getCapabilities).mockImplementation(() => ({
        mode: 'web',
        tunnels: false,
        localWorker: false,
        appControl: false,
        windowControl: false,
        systemPermissions: false,
        localSolo: false,
        sshInteractiveAuth: false,
        seeThroughWindow: false,
      }))
    }
  })

  it('passes computed isLocalGateway to both linked and unlinked WorkerContextMenu sites', () => {
    const tunnelStore = createTunnelStore(authState.scope!)
    const onForgetPassword = vi.fn()
    vi.mocked(getCapabilities).mockReturnValue({
      mode: 'tauri-desktop-solo',
      tunnels: true,
      localWorker: false,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: true,
      sshInteractiveAuth: true,
      seeThroughWindow: false,
    })

    const localGateway = create(WorkerSchema, { id: 'gw-local', online: true, autoRegistered: true })
    const remoteGateway = create(WorkerSchema, { id: 'gw-remote', online: true, autoRegistered: false })
    const linkedLocalHost = {
      gatewayWorkerId: 'gw-local',
      host: create(SshHostSchema, {
        id: 'ssh-linked-local',
        workerId: 'w-linked-local',
        config: create(SshHostConfigSchema, { target: 'local-target', displayName: 'Linked Local' }),
        status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
      }),
    }
    const unlinkedLocalHost = {
      gatewayWorkerId: 'gw-local',
      host: create(SshHostSchema, {
        id: 'ssh-unlinked-local',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'unlinked-local', displayName: 'Unlinked Local' }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
      }),
    }
    const unlinkedRemoteHost = {
      gatewayWorkerId: 'gw-remote',
      host: create(SshHostSchema, {
        id: 'ssh-unlinked-remote',
        workerId: '',
        config: create(SshHostConfigSchema, { target: 'unlinked-remote', displayName: 'Unlinked Remote' }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
      }),
    }

    try {
      render(() => (
        <TunnelProvider store={tunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[
                localGateway,
                remoteGateway,
                makeWorker('w-linked-local'),
              ]}
              sshHosts={[linkedLocalHost, unlinkedLocalHost, unlinkedRemoteHost]}
              workerInfo={() => defaultWorkerInfo}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              sshHostActions={{
                onOpenConnect: vi.fn(),
                onReconnect: async () => {},
                onConnect: vi.fn(),
                onDisconnect: vi.fn(),
                onEdit: vi.fn(),
                onRemove: vi.fn(),
                onVerifyKey: vi.fn(),
                onForgetPassword,
              }}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      // Linked local SSH row and unlinked local SSH row both render Forget saved password;
      // unlinked remote SSH row must not.
      const forgetItems = screen.getAllByTestId('worker-menu-forget-ssh-password')
      expect(forgetItems).toHaveLength(2)

      fireEvent.click(forgetItems[0]!)
      fireEvent.click(forgetItems[1]!)
      expect(onForgetPassword).toHaveBeenNthCalledWith(1, linkedLocalHost)
      expect(onForgetPassword).toHaveBeenNthCalledWith(2, unlinkedLocalHost)
    }
    finally {
      vi.mocked(getCapabilities).mockReset()
      vi.mocked(getCapabilities).mockImplementation(() => ({
        mode: 'web',
        tunnels: false,
        localWorker: false,
        appControl: false,
        windowControl: false,
        systemPermissions: false,
        localSolo: false,
        sshInteractiveAuth: false,
        seeThroughWindow: false,
      }))
    }
  })

  it('keeps device recovery guidance visible beside the disabled restart', () => {
    const open = vi.fn()
    renderSection({
      workers: [
        makeWorker('local'),
      ],
      workerLifecycle: {
        row: () => ({
          open,
          observe: vi.fn(),
          availability: () => ({ restart: 'Restart LeapMux Desktop to replace this Worker.', stop: '' }),
        }),
      },
    })
    const restart = screen.getByRole('menuitem', { name: 'Restart Worker…', hidden: true })
    expect(restart).toBeDisabled()
    expect(restart).toHaveAccessibleDescription('Restart LeapMux Desktop to replace this Worker.')
    expect(screen.queryByRole('status', { hidden: true })).toBeNull()
    screen.getByText('Stop Worker…').click()
    expect(open).toHaveBeenCalledExactlyOnceWith('stop')
  })

  it('uses only the direct registered route owned by this user while online', () => {
    const restart = vi.fn()
    renderSection({
      streamOnline: id => id !== 'lost',
      onRestartHermesGateway: restart,

      workers: [
        makeWorker('direct'),
        makeWorker('lost'),
        makeWorker('other', 'user-2'),
        {
          ...makeWorker('offline'),
          online: false,
        },
      ],
    })
    const item = screen.getByText('Restart Hermes Gateway…')
    item.click()
    expect(restart).toHaveBeenCalledExactlyOnceWith('direct')
    authState.setUserId?.('user-3')
    expect(screen.queryByText('Restart Hermes Gateway…')).toBeNull()
  })

  it('routes the linked SSH restart to the owned registered Worker', () => {
    const restart = vi.fn()
    const sshHost = (id: string, workerId: string): ManagedSshHost => ({
      gatewayWorkerId: 'ssh-route',
      host: create(SshHostSchema, {
        id,
        workerId,
        config: create(SshHostConfigSchema, { target: id, displayName: id }),
        status: create(SshHostStatusSchema, {
          state: workerId ? SshHostState.CONNECTED : SshHostState.DISCONNECTED,
        }),
      }),
    })
    const tunnelStore = createTunnelStore(authState.scope!)
    render(() => (
      <TunnelProvider store={tunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[
              makeWorker('registered-ssh-worker'),
              makeWorker('other-ssh-worker', 'user-2'),
            ]}
            sshHosts={[
              sshHost('owned-host', 'registered-ssh-worker'),
              sshHost('other-host', 'other-ssh-worker'),
              sshHost('unlinked-host', ''),
            ]}
            workerInfo={() => defaultWorkerInfo}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
            onRestartHermesGateway={restart}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))

    const rows = screen.getAllByTestId('worker-row')
    const linked = rows.find(row => row.dataset.workerId === 'registered-ssh-worker')!
    const other = rows.find(row => row.dataset.workerId === 'other-ssh-worker')!
    expect(within(linked).getByTestId('worker-ssh-badge')).toBeInTheDocument()
    expect(within(other).getByTestId('worker-ssh-badge')).toBeInTheDocument()
    const label = 'Restart Hermes Gateway…'
    expect(within(other).queryByText(label)).toBeNull()
    expect(within(screen.getByTestId('ssh-host-row')).queryByText(label)).toBeNull()
    const item = within(linked).getByText(label)
    expect(screen.getAllByText(label)).toEqual([item])

    fireEvent.click(item)
    expect(restart).toHaveBeenCalledExactlyOnceWith('registered-ssh-worker')
  })

  it('opens developer tools targeting the clicked Worker route from the Worker context menu', () => {
    openDevtoolsSpy.mockReset()
    const w = create(WorkerSchema, { id: 'w-remote-1', online: true })
    const localTunnelStore = createTunnelStore(authState.scope!)
    render(() => (
      <TunnelProvider store={localTunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[w]}
            workerInfo={() => null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    const item = screen.getByTestId('worker-menu-devtools')
    fireEvent.click(item)
    expect(openDevtools).toHaveBeenCalledExactlyOnceWith('w-remote-1')
  })

  it('opens agent diagnostics with the plain Worker ID even for the local Desktop Worker', () => {
    openAgentDiagnosticsSpy.mockReset()
    openDevtoolsSpy.mockReset()
    vi.mocked(isTauriApp).mockReturnValue(true)
    vi.mocked(getCapabilities).mockReturnValue({
      ...getCapabilities(),
      localSolo: true,
      localWorker: true,
    })
    const w = create(WorkerSchema, { id: 'w-local-desktop', online: true, autoRegistered: true })
    const localTunnelStore = createTunnelStore(authState.scope!)
    render(() => (
      <TunnelProvider store={localTunnelStore}>
        <TabTunnelProvider actions={NO_TAB_TUNNELS}>
          <TestSection
            workers={[w]}
            workerInfo={() => null}
            onAddTunnel={vi.fn()}
            onDeregister={vi.fn()}
          />
        </TabTunnelProvider>
      </TunnelProvider>
    ))
    fireEvent.click(screen.getByTestId('worker-menu-check-agents'))
    expect(openAgentDiagnostics).toHaveBeenCalledExactlyOnceWith('w-local-desktop')
    fireEvent.click(screen.getByTestId('worker-menu-devtools'))
    expect(openDevtools).toHaveBeenCalledExactlyOnceWith('desktop')
  })

  describe('inline worker rename', () => {
    it('renames an online worker from its context menu and hides Rename when offline', () => {
      const onRename = vi.fn().mockResolvedValue(undefined)
      const online = create(WorkerSchema, { id: 'w-on', online: true })
      const offline = create(WorkerSchema, { id: 'w-off', online: false })
      const localTunnelStore = createTunnelStore(authState.scope!)

      render(() => (
        <TunnelProvider store={localTunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[online, offline]}
              workerInfo={id => ({
                ...defaultWorkerInfo,
                name: id === 'w-on'
                  ? 'Old Box'
                  : 'Offline Box',
              })}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              onRename={onRename}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      const renameItems = screen.getAllByTestId('worker-menu-rename')
      expect(renameItems).toHaveLength(1)

      fireEvent.click(renameItems[0]!)
      const input = screen.getByTestId('worker-rename-input') as HTMLInputElement
      expect(input.value).toBe('Old Box')

      fireEvent.input(input, {
        target: { value: '  New   Box  ' },
      })
      fireEvent.keyDown(input, { key: 'Enter' })

      expect(onRename).toHaveBeenCalledExactlyOnceWith({
        kind: 'worker',
        worker: online,
        name: 'New Box',
        sshHost: undefined,
      })
      expect(screen.queryByTestId('worker-rename-input')).not.toBeInTheDocument()
    })

    it('cancels inline rename on Escape without invoking onRename', () => {
      const onRename = vi.fn().mockResolvedValue(undefined)
      const online = create(WorkerSchema, { id: 'w-esc', online: true })
      const localTunnelStore = createTunnelStore(authState.scope!)

      render(() => (
        <TunnelProvider store={localTunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[online]}
              workerInfo={() => ({ ...defaultWorkerInfo, name: 'Keep Me' })}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              onRename={onRename}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      fireEvent.dblClick(screen.getByTestId('worker-row'))
      const input = screen.getByTestId('worker-rename-input') as HTMLInputElement
      fireEvent.input(input, {
        target: { value: 'Discarded' },
      })
      fireEvent.keyDown(input, { key: 'Escape' })

      expect(onRename).not.toHaveBeenCalled()
      expect(screen.queryByTestId('worker-rename-input')).not.toBeInTheDocument()
    })

    it('cancels inline rename when submitted with blank whitespace', () => {
      const onRename = vi.fn().mockResolvedValue(undefined)
      const online = create(WorkerSchema, { id: 'w-blank', online: true })
      const localTunnelStore = createTunnelStore(authState.scope!)

      render(() => (
        <TunnelProvider store={localTunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[online]}
              workerInfo={() => ({ ...defaultWorkerInfo, name: 'Keep Name' })}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              onRename={onRename}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      fireEvent.dblClick(screen.getByTestId('worker-row'))
      const input = screen.getByTestId('worker-rename-input') as HTMLInputElement
      fireEvent.input(input, {
        target: { value: '   ' },
      })
      fireEvent.keyDown(input, { key: 'Enter' })

      expect(onRename).not.toHaveBeenCalled()
      expect(screen.queryByTestId('worker-rename-input')).not.toBeInTheDocument()
    })

    it('renames an unlinked SSH host row from its context menu', () => {
      const onRename = vi.fn().mockResolvedValue(undefined)
      const gateway = create(WorkerSchema, { id: 'gw-1', online: true })
      const sshHost = create(SshHostSchema, {
        id: 'ssh-unlinked',
        workerId: '',
        config: create(SshHostConfigSchema, {
          target: 'carol@staging',
          displayName: 'Old Staging',
        }),
        status: create(SshHostStatusSchema, { state: SshHostState.DISCONNECTED }),
      })
      const entry = { gatewayWorkerId: 'gw-1', host: sshHost }
      const sshHostActions = {
        onConnect: vi.fn(),
        onReconnect: vi.fn(),
        onDisconnect: vi.fn(),
        onEdit: vi.fn(),
        onRemove: vi.fn(),
        onOpenConnect: vi.fn(),
        onVerifyKey: vi.fn(),
      }
      const localTunnelStore = createTunnelStore(authState.scope!)

      render(() => (
        <TunnelProvider store={localTunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[gateway]}
              workerInfo={() => ({
                ...defaultWorkerInfo,
                name: 'Local GW',
                sshHostsEnabled: true,
                sshAvailable: true,
              })}
              sshHosts={[entry]}
              sshHostActions={sshHostActions}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              onRename={onRename}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      const renameItems = screen.getAllByTestId('worker-menu-rename')
      expect(renameItems).toHaveLength(2)
      fireEvent.click(renameItems[1]!)
      const input = screen.getByTestId('worker-rename-input') as HTMLInputElement
      expect(input.value).toBe('Old Staging')

      fireEvent.input(input, {
        target: { value: 'New Staging' },
      })
      fireEvent.keyDown(input, { key: 'Enter' })

      expect(onRename).toHaveBeenCalledExactlyOnceWith({
        kind: 'sshHost',
        sshHost: entry,
        name: 'New Staging',
      })
    })

    it('ignores Enter and Escape while an IME composition is active', () => {
      const onRename = vi.fn().mockResolvedValue(undefined)
      const online = create(WorkerSchema, { id: 'w-ime', online: true })
      const localTunnelStore = createTunnelStore(authState.scope!)

      render(() => (
        <TunnelProvider store={localTunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[online]}
              workerInfo={() => ({ ...defaultWorkerInfo, name: 'Before IME' })}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              onRename={onRename}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      fireEvent.dblClick(screen.getByTestId('worker-row'))
      const input = screen.getByTestId('worker-rename-input') as HTMLInputElement
      fireEvent.input(input, {
        target: { value: 'Composing' },
      })
      fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
      fireEvent.keyDown(input, { key: 'Escape', isComposing: true })

      expect(onRename).not.toHaveBeenCalled()
      expect(screen.getByTestId('worker-rename-input')).toBeInTheDocument()
    })

    it('registers editing, ignores bare blur, supports touch double-tap, and cancels on mobile drawer close', () => {
      const onRename = vi.fn().mockResolvedValue(undefined)
      const online = create(WorkerSchema, { id: 'w-touch', online: true })
      const localTunnelStore = createTunnelStore(authState.scope!)
      const [drawerOpen, setDrawerOpen] = createSignal(true)
      let isEditingCheck: (() => boolean) | undefined

      render(() => (
        <TunnelProvider store={localTunnelStore}>
          <TabTunnelProvider actions={NO_TAB_TUNNELS}>
            <TestSection
              workers={[online]}
              workerInfo={() => ({ ...defaultWorkerInfo, name: 'Touch Box' })}
              onAddTunnel={vi.fn()}
              onDeregister={vi.fn()}
              onRename={onRename}
              registerEditing={(fn) => {
                isEditingCheck = fn
                return () => {
                  if (isEditingCheck === fn)
                    isEditingCheck = undefined
                }
              }}
              mobileDrawerOpen={drawerOpen()}
            />
          </TabTunnelProvider>
        </TunnelProvider>
      ))

      const row = screen.getByTestId('worker-row')
      expect(isEditingCheck?.()).toBe(false)

      const touchTap = () => {
        row.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 1, pointerType: 'touch', clientX: 20, clientY: 20, isPrimary: true }))
        row.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 1, pointerType: 'touch', clientX: 20, clientY: 20, isPrimary: true }))
        fireEvent.click(row, { detail: 1, clientX: 20, clientY: 20 })
      }

      touchTap()
      touchTap()
      const input = screen.getByTestId('worker-rename-input') as HTMLInputElement
      expect(isEditingCheck?.()).toBe(true)

      fireEvent.input(input, { target: { value: 'Edited Box' } })
      // Bare blur must not commit prematurely.
      fireEvent.blur(input)
      expect(onRename).not.toHaveBeenCalled()
      expect(screen.getByTestId('worker-rename-input')).toBe(input)

      // Closing the mobile drawer cancels inline rename without committing.
      setDrawerOpen(false)
      expect(screen.queryByTestId('worker-rename-input')).not.toBeInTheDocument()
      expect(onRename).not.toHaveBeenCalled()
      expect(isEditingCheck?.()).toBe(false)
    })
  })

  describe('version mismatch indicators', () => {
    it('offers Update only for a newer SSH target and never masks SSH errors', () => {
      const hubSpy = vi.spyOn(systemInfo, 'getBackendBuildInfo').mockReturnValue({
        version: '0.0.1-dev',
        commitHash: 'fad9377',
        commitTime: '2026-12-17T00:00:00Z',
        buildTime: '',
        branch: 'main',
      })
      try {
        const onUpdateWorker = vi.fn()
        const onOpenVersionMismatch = vi.fn()
        const gateway = create(WorkerSchema, { id: 'gw-1', online: true, registeredBy: 'user-1' })
        const sshWorker = create(WorkerSchema, { id: 'w-ssh', online: true, registeredBy: 'user-1' })
        const standaloneWorker = create(WorkerSchema, { id: 'w-standalone', online: true })
        const errorSshWorker = create(WorkerSchema, { id: 'w-err', online: true })

        const sshEntry = {
          gatewayWorkerId: 'gw-1',
          host: create(SshHostSchema, {
            id: 'h-1',
            workerId: 'w-ssh',
            config: create(SshHostConfigSchema, { target: 'devbox', displayName: 'devbox' }),
            status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
          }),
        }
        const [entry, setEntry] = createSignal(sshEntry)
        const errorEntry = {
          gatewayWorkerId: 'gw-1',
          host: create(SshHostSchema, {
            id: 'h-2',
            workerId: 'w-err',
            config: create(SshHostConfigSchema, { target: 'badhost', displayName: 'badhost' }),
            status: create(SshHostStatusSchema, {
              state: SshHostState.ERROR,
              errorCode: SshErrorCode.HOST_KEY_CHANGED,
            }),
          }),
        }
        const localTunnelStore = createTunnelStore(authState.scope!)
        render(() => (
          <TunnelProvider store={localTunnelStore}>
            <TabTunnelProvider actions={NO_TAB_TUNNELS}>
              <TestSection
                workers={[
                  gateway,
                  sshWorker,
                  standaloneWorker,
                  errorSshWorker,
                ]}
                workerInfo={(id) => {
                  if (id === 'gw-1') {
                    return {
                      ...defaultWorkerInfo,
                      name: 'Local GW',
                      version: '0.0.1-dev',
                      commitHash: 'fad9377',
                      sshHostsEnabled: true,
                      sshAvailable: true,
                    }
                  }
                  return {
                    ...defaultWorkerInfo,
                    name: id,
                    version: '0.0.1-dev',
                    commitHash: 'f9a8603',
                    commitTime: id === 'w-ssh'
                      ? '2026-12-18T00:00:00Z'
                      : '',
                  }
                }}
                sshHosts={[
                  entry(),
                  errorEntry,
                ]}
                sshHostActions={{
                  onConnect: vi.fn(),
                  onReconnect: vi.fn(),
                  onDisconnect: vi.fn(),
                  onEdit: vi.fn(),
                  onRemove: vi.fn(),
                  onOpenConnect: vi.fn(),
                  onVerifyKey: vi.fn(),
                  onUpdateWorker,
                }}
                onOpenVersionMismatch={onOpenVersionMismatch}
                onAddTunnel={vi.fn()}
                onDeregister={vi.fn()}
              />
            </TabTunnelProvider>
          </TunnelProvider>
        ))

        expect(screen.queryByTestId('worker-update-ssh')).not.toBeInTheDocument()
        expect(screen.getByText(/Newer than Hub/)).toBeInTheDocument()
        expect(screen.getByText(/Build mismatch/)).toBeInTheDocument()
        expect(screen.getAllByTestId('worker-mismatch-details')).toHaveLength(2)
        setEntry({
          ...sshEntry,
          host: create(SshHostSchema, {
            ...sshEntry.host,
            status: create(SshHostStatusSchema, {
              state: SshHostState.CONNECTED,
              runtimeId: 'runtime',
              generation: 1n,
              refreshBuild: { version: '0.0.1-dev', commitHash: '1111111', commitTime: '2026-12-19T00:00:00Z' },
            }),
          }),
        })
        expect(screen.getByText(/Update available/)).toBeInTheDocument()
        const updateBtn = screen.getByTestId('worker-update-ssh')
        expect(updateBtn).toHaveTextContent('Update')
        fireEvent.click(updateBtn)
        expect(onUpdateWorker).toHaveBeenCalledExactlyOnceWith(untrack(entry))

        const detailsBtn = screen.getByTestId('worker-mismatch-details')
        expect(detailsBtn).toHaveTextContent('Details')
        fireEvent.click(detailsBtn)
        expect(onOpenVersionMismatch).toHaveBeenCalledExactlyOnceWith('w-standalone')

        setEntry({
          ...sshEntry,
          host: create(SshHostSchema, {
            ...sshEntry.host,
            config: create(SshHostConfigSchema, { target: 'devbox', binarySource: SshBinarySource.EXISTING }),
            status: untrack(entry).host.status!,
          }),
        })
        expect(screen.queryByTestId('worker-update-ssh')).toBeNull()

        // Higher-priority SSH error (HOST_KEY_CHANGED) must stay visible and not be replaced by mismatch text.
        expect(screen.getByText('Host key changed')).toBeInTheDocument()
        expect(screen.getAllByTestId('worker-version-mismatch')).toHaveLength(2)
      }
      finally {
        hubSpy.mockRestore()
      }
    })

    it('hides mismatch subtitle and preserves aria-live reconnecting status while SSH action is busy', () => {
      const hubSpy = vi.spyOn(systemInfo, 'getBackendBuildInfo').mockReturnValue({
        version: '0.0.1-dev',
        commitHash: 'fad9377',
        commitTime: '',
        buildTime: '',
        branch: '',
      })
      try {
        const gateway = makeWorker('gw-1')
        const sshWorker = makeWorker('w-ssh')
        const sshEntry: ManagedSshHost = {
          gatewayWorkerId: 'gw-1',
          host: create(SshHostSchema, {
            id: 'ssh-busy',
            workerId: 'w-ssh',
            config: create(SshHostConfigSchema, { target: 'devbox.internal', displayName: 'Devbox' }),
            status: create(SshHostStatusSchema, { state: SshHostState.CONNECTED }),
          }),
        }
        const localTunnelStore = createTunnelStore(authState.scope!)
        const sectionProps = {
          workers: [gateway, sshWorker],
          workerInfo: (id: string) => ({
            ...defaultWorkerInfo,
            name: id === 'gw-1'
              ? 'Local GW'
              : 'Devbox',
            version: '0.0.1-dev',
            commitHash: id === 'gw-1'
              ? 'fad9377'
              : 'f9a8603',
            sshHostsEnabled: id === 'gw-1',
            sshAvailable: id === 'gw-1',
          }),
          sshHosts: [sshEntry],
          sshHostActions: {
            onConnect: vi.fn(),
            onReconnect: vi.fn(),
            onDisconnect: vi.fn(),
            onEdit: vi.fn(),
            onRemove: vi.fn(),
            onOpenConnect: vi.fn(),
            onVerifyKey: vi.fn(),
            onUpdateWorker: vi.fn(),
          },
          onAddTunnel: vi.fn(),
          onDeregister: vi.fn(),
        }
        const baseReconnect = makeWorkerReconnect(sectionProps)
        const busyReconnect = {
          ...baseReconnect,
          sshAction: (e: ManagedSshHost) => e.host.id === 'ssh-busy'
            ? {
                kind: 'ssh' as const,
                menuLabel: 'Reconnect SSH',
                statusText: 'Reconnecting SSH for Devbox',
                busy: true,
                run: vi.fn(async () => {}),
              }
            : baseReconnect.sshAction(e),
        }
        render(() => (
          <TunnelProvider store={localTunnelStore}>
            <TabTunnelProvider actions={NO_TAB_TUNNELS}>
              <WorkerSectionContent {...sectionProps} workerReconnect={busyReconnect} />
            </TabTunnelProvider>
          </TunnelProvider>
        ))

        expect(screen.queryByTestId('worker-update-ssh')).not.toBeInTheDocument()
        expect(screen.getByRole('status')).toHaveTextContent('Reconnecting SSH for Devbox')
      }
      finally {
        hubSpy.mockRestore()
      }
    })

    it('renders cached Worker appearance on an offline SSH host row that has a linked workerId', () => {
      workerInfoStore.applyIdentity('w-ssh-offline', {
        name: 'Offline GPU',
        icon: 'lucide:cpu',
        color: WorkerColor.INDIGO,
      })
      const gateway = create(WorkerSchema, { id: 'gw-1', online: true })
      const sshHost = create(SshHostSchema, {
        id: 'ssh-linked-offline',
        workerId: 'w-ssh-offline',
        config: create(SshHostConfigSchema, {
          target: 'dev@gpu-offline',
          displayName: 'Offline GPU',
        }),
        status: create(SshHostStatusSchema, {
          state: SshHostState.DISCONNECTED,
          remoteOs: 'linux',
        }),
      })
      const localTunnelStore = createTunnelStore(authState.scope!)
      try {
        render(() => (
          <TunnelProvider store={localTunnelStore}>
            <TabTunnelProvider actions={NO_TAB_TUNNELS}>
              <TestSection
                workers={[gateway]}
                workerInfo={() => ({
                  ...defaultWorkerInfo,
                  name: 'Local GW',
                  sshHostsEnabled: true,
                  sshAvailable: true,
                })}
                sshHosts={[{ gatewayWorkerId: 'gw-1', host: sshHost }]}
                onAddTunnel={vi.fn()}
                onDeregister={vi.fn()}
              />
            </TabTunnelProvider>
          </TunnelProvider>
        ))
        const sshRow = screen.getByTestId('ssh-host-row')
        const icon = sshRow.querySelector('[data-testid="worker-icon"]')
        expect(icon).toBeTruthy()
        expect(icon!.getAttribute('data-worker-icon')).toBe('lucide:cpu')
        expect(icon!.getAttribute('data-worker-color')).toBe('indigo')
      }
      finally {
        workerInfoStore.removeName('w-ssh-offline')
      }
    })
  })
})
