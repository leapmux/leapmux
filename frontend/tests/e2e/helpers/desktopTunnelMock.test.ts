import type { DesktopTunnelBackendOptions, DesktopTunnelWindow, NativeTunnelCreate } from './desktopTunnelMock'
import { describe, expect, it, vi } from 'vitest'
import { installDesktopTunnelBackend, MOCK_EPHEMERAL_PORT_BASE, WORKER_KEYS_HEX_LENGTH } from './desktopTunnelMock'

const USER = 'user-1'
const TUNNELS_CHANGED = 'tunnels-changed'

/** The options that `installDesktopTunnelMock` passes, for a shell whose local Worker is `localWorkerId`. */
function backendOptions(localWorkerId = ''): DesktopTunnelBackendOptions {
  return {
    expectedUserId: USER,
    localWorkerId,
    workerKeysHexLength: WORKER_KEYS_HEX_LENGTH,
    tunnelsChangedEvent: TUNNELS_CHANGED,
    ephemeralPortBase: MOCK_EPHEMERAL_PORT_BASE,
    seeThroughWindow: false,
  }
}

function install(localWorkerId = '') {
  const emitEvent = vi.fn()
  const target: DesktopTunnelWindow = {
    __TAURI_INTERNALS__: { emitEvent },
  }
  installDesktopTunnelBackend(backendOptions(localWorkerId), target)
  return { invoke: target.__TAURI_INVOKE__!, harness: target.__desktopTunnels!, emitEvent }
}

function admission(overrides: Partial<NativeTunnelCreate> = {}): NativeTunnelCreate {
  return {
    workerId: 'w-1',
    type: 'port_forward',
    targetAddr: '127.0.0.1',
    targetPort: 3000,
    bindAddr: '127.0.0.1',
    bindPort: 3000,
    expectedWorkerKeysHex: 'ab'.repeat(WORKER_KEYS_HEX_LENGTH / 2),
    expectedUserId: USER,
    channelEpoch: 'epoch-1',
    ...overrides,
  }
}

describe('installDesktopTunnelBackend', () => {
  it('creates a tunnel at the port that the config asks for, and records the call', async () => {
    const { invoke, harness } = install()

    const created = await invoke('create_tunnel', {
      config: admission(),
    })

    expect(created).toEqual({
      kind: 'created',
      info: {
        id: 'tunnel-1',
        workerId: 'w-1',
        type: 'port_forward',
        bindAddr: '127.0.0.1',
        bindPort: 3000,
        targetAddr: '127.0.0.1',
        targetPort: 3000,
      },
    })
    expect(harness.creates).toEqual([
      admission(),
    ])
    expect(harness.tunnels.map(tunnel => tunnel.id)).toEqual(['tunnel-1'])
  })

  it('binds a port of the dynamic range for each tunnel that asks for port 0', async () => {
    const { invoke, harness } = install()

    await invoke('create_tunnel', {
      config: admission({ bindPort: 0 }),
    })
    await invoke('create_tunnel', {
      config: admission({ bindPort: 0, targetPort: 4000 }),
    })

    expect(harness.tunnels.map(tunnel => tunnel.bindPort)).toEqual([MOCK_EPHEMERAL_PORT_BASE, MOCK_EPHEMERAL_PORT_BASE + 1])
  })

  it.each([
    [
      'another user',
      admission({ expectedUserId: 'user-2' }),
    ],
    [
      'a stale channel epoch',
      admission({ channelEpoch: 'epoch-0' }),
    ],
    [
      'Worker keys of the wrong length',
      admission({ expectedWorkerKeysHex: 'ab' }),
    ],
    [
      'Worker keys that are not lowercase hex',
      admission({
        expectedWorkerKeysHex: 'AB'.repeat(WORKER_KEYS_HEX_LENGTH / 2),
      }),
    ],
  ])('rejects an admission for %s, and records the call', async (_case, config) => {
    const { invoke, harness } = install()

    await expect(invoke('create_tunnel', { config })).rejects.toThrow('invalid tunnel admission')
    expect(harness.creates).toEqual([config])
    expect(harness.tunnels).toEqual([])
  })

  it('fails only the next create with the error that the spec sets', async () => {
    const { invoke, harness } = install()
    harness.failNextCreate('bind 127.0.0.1:3000: address already in use')

    await expect(invoke('create_tunnel', {
      config: admission(),
    })).rejects.toBe('bind 127.0.0.1:3000: address already in use')
    await expect(invoke('create_tunnel', {
      config: admission(),
    })).resolves.toMatchObject({ kind: 'created' })
    expect(harness.creates).toHaveLength(2)
    expect(harness.tunnels).toHaveLength(1)
  })

  it('keeps the failure that the spec sets for the next admitted create, past an admission that it rejects', async () => {
    const { invoke, harness } = install()
    harness.failNextCreate('bind 127.0.0.1:3000: address already in use')

    await expect(invoke('create_tunnel', {
      config: admission({ channelEpoch: 'epoch-0' }),
    })).rejects.toThrow('invalid tunnel admission')
    await expect(invoke('create_tunnel', {
      config: admission(),
    })).rejects.toBe('bind 127.0.0.1:3000: address already in use')
    expect(harness.tunnels).toEqual([])
  })

  it('binds no port of the dynamic range for a create that fails', async () => {
    const { invoke, harness } = install()
    harness.failNextCreate('bind failed')

    await expect(invoke('create_tunnel', {
      config: admission({ bindPort: 0 }),
    })).rejects.toBe('bind failed')
    await invoke('create_tunnel', {
      config: admission({ bindPort: 0 }),
    })

    expect(harness.tunnels.map(tunnel => tunnel.bindPort)).toEqual([MOCK_EPHEMERAL_PORT_BASE])
  })

  it('answers the next create with the Worker key mismatch that the spec sets, and creates nothing', async () => {
    const { invoke, harness } = install()
    const keyMismatch = {
      expectedPublicKeyHex: '10'.repeat(32),
      presentedPublicKeyHex: '11'.repeat(32),
    }
    harness.failNextCreate({ kind: 'workerKeyMismatch', keyMismatch })

    await expect(invoke('create_tunnel', {
      config: admission(),
    })).resolves.toEqual({ kind: 'workerKeyMismatch', keyMismatch })
    expect(harness.tunnels).toEqual([])
  })

  it('lists the tunnels of the user that asks, and requires a user', async () => {
    const { invoke } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })

    await expect(invoke('list_tunnels', { expectedUserId: USER })).resolves.toMatchObject({
      tunnels: [
        { id: 'tunnel-1' },
      ],
      channelEpoch: 'epoch-1',
    })
    await expect(invoke('list_tunnels', { expectedUserId: 'user-2' })).resolves.toMatchObject({ tunnels: [] })
    await expect(invoke('list_tunnels', {})).rejects.toThrow('missing tunnel account')
  })

  it('deletes a tunnel in the current epoch only', async () => {
    const { invoke, harness } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })

    await expect(invoke('delete_tunnel', { tunnelId: 'tunnel-1', channelEpoch: 'epoch-0', expectedUserId: USER })).rejects.toThrow('stale tunnel epoch')
    expect(harness.tunnels).toHaveLength(1)
    await invoke('delete_tunnel', { tunnelId: 'tunnel-1', channelEpoch: 'epoch-1', expectedUserId: USER })
    expect(harness.tunnels).toEqual([])
  })

  it('accepts the delete of a tunnel that does not run, and keeps the others', async () => {
    const { invoke, harness } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })

    await expect(invoke('delete_tunnel', { tunnelId: 'tunnel-9', channelEpoch: 'epoch-1', expectedUserId: USER })).resolves.toBeUndefined()
    expect(harness.tunnels.map(tunnel => tunnel.id)).toEqual(['tunnel-1'])
  })

  it('drops every tunnel on a reset of the current epoch, and refuses the old epoch after it', async () => {
    const { invoke, harness } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })

    await invoke('reset_tunnels', { channelEpoch: 'epoch-0' })
    expect(harness.tunnels).toHaveLength(1)
    await invoke('reset_tunnels', { channelEpoch: 'epoch-1' })
    expect(harness.tunnels).toEqual([])
    await expect(invoke('create_tunnel', {
      config: admission(),
    })).rejects.toThrow('invalid tunnel admission')
    await expect(invoke('create_tunnel', {
      config: admission({ channelEpoch: 'epoch-2' }),
    })).resolves.toMatchObject({ kind: 'created' })
  })

  it('stops a running tunnel with a key mismatch and announces the change', async () => {
    const { invoke, harness, emitEvent } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })
    const keyMismatch = {
      expectedPublicKeyHex: '10'.repeat(32),
      presentedPublicKeyHex: '11'.repeat(32),
    }

    harness.stopTunnel('tunnel-1', keyMismatch)

    expect(harness.tunnels[0]!.keyMismatch).toEqual(keyMismatch)
    expect(emitEvent).toHaveBeenCalledWith(TUNNELS_CHANGED, null)
    expect(() => harness.stopTunnel('tunnel-9', keyMismatch)).toThrow('Unknown tunnel tunnel-9')
  })

  it('lists a stopped tunnel with its key mismatch to its user', async () => {
    const { invoke, harness } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })
    const keyMismatch = {
      expectedPublicKeyHex: '10'.repeat(32),
      presentedPublicKeyHex: '11'.repeat(32),
    }

    harness.stopTunnel('tunnel-1', keyMismatch)

    await expect(invoke('list_tunnels', { expectedUserId: USER })).resolves.toMatchObject({
      tunnels: [
        { id: 'tunnel-1', keyMismatch },
      ],
    })
  })

  it('stops a tunnel on a page that has no event bridge, and announces nothing', async () => {
    const target: DesktopTunnelWindow = {}
    installDesktopTunnelBackend(backendOptions(), target)
    await target.__TAURI_INVOKE__!('create_tunnel', {
      config: admission(),
    })
    const keyMismatch = {
      expectedPublicKeyHex: '10'.repeat(32),
      presentedPublicKeyHex: '11'.repeat(32),
    }

    expect(() => target.__desktopTunnels!.stopTunnel('tunnel-1', keyMismatch)).not.toThrow()
    expect(target.__desktopTunnels!.tunnels[0]!.keyMismatch).toEqual(keyMismatch)
  })

  it('records each URL that the app opens in the system\'s browser, in order', async () => {
    const { invoke, harness } = install()

    await invoke('plugin:opener|open_url', { url: 'http://127.0.0.1:3000/a' })
    await invoke('plugin:opener|open_url', { url: 'http://127.0.0.1:3000/b' })

    expect(harness.openedUrls).toEqual(['http://127.0.0.1:3000/a', 'http://127.0.0.1:3000/b'])
  })

  it('reports no local Worker when the shell runs none', async () => {
    const { invoke } = install()

    await expect(invoke('get_runtime_state')).resolves.toMatchObject({ localWorkerRunning: false, localWorkerId: '' })
    await expect(invoke('get_local_worker_status', { expectedUserId: USER })).resolves.toMatchObject({
      enabled: false,
      state: 'disabled',
      workerId: '',
      instanceId: '',
    })
  })

  it('reports the local Worker that the spec states as running', async () => {
    const { invoke } = install('w-local')

    await expect(invoke('get_runtime_state')).resolves.toMatchObject({
      localWorkerRunning: true,
      localWorkerId: 'w-local',
      capabilities: { localWorker: true },
    })
    await expect(invoke('reconcile_local_worker', { expectedUserId: USER, resetEpoch: 1 })).resolves.toMatchObject({
      enabled: true,
      state: 'connected',
      workerId: 'w-local',
      instanceId: expect.stringMatching(/.+/),
    })
    await expect(invoke('get_local_worker_status', {})).rejects.toThrow('missing local worker account')
  })

  it('advances the local Worker\'s reset epoch only for a reset of the current epoch', async () => {
    const { invoke } = install('w-local')
    const account = { expectedUserId: USER }
    const initial = await invoke('get_local_worker_status', account) as { instanceId: string }

    await expect(invoke('reset_local_worker', { resetEpoch: 0 })).resolves.toEqual({ resetEpoch: 1 })
    await expect(invoke('reset_local_worker', { resetEpoch: 1 })).resolves.toEqual({ resetEpoch: 2 })
    await expect(invoke('get_runtime_state')).resolves.toMatchObject({ localWorkerRunning: false, localWorkerId: '' })
    expect(initial.instanceId).toBeTruthy()
    for (const [args, reason] of [
      [{}, 'missing local worker account'],
      [account, 'stale local worker reset epoch'],
      [
        { ...account, resetEpoch: 1 },
        'stale local worker reset epoch',
      ],
      [
        { expectedUserId: 'other', resetEpoch: 2 },
        'local worker account mismatch',
      ],
    ] as const) {
      await expect(invoke('reconcile_local_worker', args)).rejects.toThrow(reason)
      await expect(invoke('get_local_worker_status', account)).resolves.toMatchObject({ enabled: true, workerId: '', instanceId: '' })
    }
    const next = await invoke('reconcile_local_worker', { ...account, resetEpoch: 2 }) as { instanceId: string }
    expect(next).toMatchObject({ workerId: 'w-local', state: 'connected' })
    expect(next.instanceId).toBeTruthy()
    expect(next.instanceId).not.toBe(initial.instanceId)
    await expect(invoke('reset_local_worker', { resetEpoch: 1 })).resolves.toEqual({ resetEpoch: 2 })
    await expect(invoke('get_local_worker_status', account)).resolves.toEqual(next)
    await expect(invoke('set_local_worker_enabled', { expectedUserId: USER, resetEpoch: 2, enabled: false })).resolves.toMatchObject({ resetEpoch: 2 })
  })

  it('states the origin of the page as the Hub URL, and none for a target with no location', async () => {
    const { invoke } = install()
    const target = {
      location: { origin: 'http://127.0.0.1:4327' },
    } as unknown as DesktopTunnelWindow
    installDesktopTunnelBackend(backendOptions(), target)

    await expect(target.__TAURI_INVOKE__!('get_runtime_state')).resolves.toMatchObject({ hubUrl: 'http://127.0.0.1:4327' })
    await expect(invoke('get_runtime_state')).resolves.toMatchObject({ hubUrl: '' })
  })

  it('reports no busy work and full disk access', async () => {
    const { invoke } = install('w-local')

    await expect(invoke('inspect_local_busy_work')).resolves.toEqual({ agents: [], terminals: [], computers: [], sideChats: [] })
    await expect(invoke('check_full_disk_access')).resolves.toBe(true)
  })

  it('rejects a command that it does not answer', async () => {
    const { invoke } = install()

    await expect(invoke('open_browser_window')).rejects.toThrow('unhandled Tauri invoke: open_browser_window')
  })

  it('emits tunnelsChangedEvent on create_tunnel', async () => {
    const { invoke, emitEvent } = install()

    await invoke('create_tunnel', {
      config: admission(),
    })

    expect(emitEvent).toHaveBeenCalledWith(TUNNELS_CHANGED, null)
  })

  it('requires matching expectedUserId on delete_tunnel', async () => {
    const { invoke, harness } = install()
    await invoke('create_tunnel', {
      config: admission(),
    })

    await expect(invoke('delete_tunnel', { tunnelId: 'tunnel-1', channelEpoch: 'epoch-1' })).rejects.toThrow('missing tunnel account')
    await expect(invoke('delete_tunnel', { tunnelId: 'tunnel-1', channelEpoch: 'epoch-1', expectedUserId: 'user-2' })).rejects.toThrow('tunnel does not belong to the expected user')
    expect(harness.tunnels).toHaveLength(1)
  })

  it('validates expectedUserId and resetEpoch and applies enabled on set_local_worker_enabled', async () => {
    const { invoke } = install('w-local')

    await expect(invoke('set_local_worker_enabled', { resetEpoch: 1, enabled: false })).rejects.toThrow('missing local worker account')
    await expect(invoke('set_local_worker_enabled', { expectedUserId: 'user-2', resetEpoch: 1, enabled: false })).rejects.toThrow('local worker account mismatch')
    await expect(invoke('set_local_worker_enabled', { expectedUserId: USER, resetEpoch: 0, enabled: false })).rejects.toThrow('stale local worker reset epoch')
    await expect(invoke('set_local_worker_enabled', { expectedUserId: USER, resetEpoch: 1, enabled: false })).resolves.toMatchObject({
      enabled: false,
      state: 'disabled',
      workerId: '',
      resetEpoch: 1,
    })
    await expect(invoke('get_local_worker_status', { expectedUserId: USER })).resolves.toMatchObject({
      enabled: false,
      state: 'disabled',
      workerId: '',
    })
    await expect(invoke('set_local_worker_enabled', { expectedUserId: USER, resetEpoch: 1, enabled: true })).resolves.toMatchObject({
      enabled: true,
      state: 'connected',
      workerId: 'w-local',
      resetEpoch: 1,
    })
  })
})
