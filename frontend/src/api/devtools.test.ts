import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { assembleMachines } from '~/lib/devtoolsRepair'
import { setupHost } from '~/test-support/devtools'

const mocks = vi.hoisted(() => ({
  isTauri: false,
  mobile: false,
  localSolo: false,
  distributedLocalWorkerId: '',
  desktopGet: vi.fn(),
  desktopSet: vi.fn(),
  desktopDiff: vi.fn(),
  workerGet: vi.fn(),
  workerSet: vi.fn(),
  workerDiff: vi.fn(),
  workerInfo: vi.fn(),
  listAllWorkers: vi.fn(),
}))

vi.mock('./platformBridge', () => ({
  isTauriApp: () => mocks.isTauri,
  getCapabilities: () => ({
    mode: mocks.mobile
      ? 'tauri-mobile-distributed'
      : 'tauri-desktop-distributed',
    localSolo: mocks.localSolo,
    localWorkerId: mocks.distributedLocalWorkerId,
  }),
  localWorkerId: (caps?: { localWorkerId?: string }) =>
    mocks.distributedLocalWorkerId || caps?.localWorkerId || '',
  desktopSetup: {
    getDevtools: (...args: unknown[]) => mocks.desktopGet(...args),
    setDevtools: (...args: unknown[]) => mocks.desktopSet(...args),
    diffDeveloperSkills: (...args: unknown[]) => mocks.desktopDiff(...args),
  },
}))

vi.mock('./workerRpc', () => ({
  workerSystem: {
    getDevtools: (...args: unknown[]) => mocks.workerGet(...args),
    setDevtools: (...args: unknown[]) => mocks.workerSet(...args),
    diffWorkerSkills: (...args: unknown[]) => mocks.workerDiff(...args),
    getWorkerSystemInfo: (...args: unknown[]) => mocks.workerInfo(...args),
  },
}))

vi.mock('~/lib/listAllWorkers', () => ({
  listAllWorkers: (...args: unknown[]) => mocks.listAllWorkers(...args),
}))

describe('devtools API', () => {
  beforeEach(() => {
    mocks.isTauri = false
    mocks.mobile = false
    mocks.localSolo = false
    mocks.distributedLocalWorkerId = ''
    mocks.desktopGet.mockReset()
    mocks.desktopSet.mockReset()
    mocks.desktopDiff.mockReset()
    mocks.workerGet.mockReset()
    mocks.workerSet.mockReset()
    mocks.workerDiff.mockReset()
    mocks.workerInfo.mockReset().mockResolvedValue({ name: '' })
    mocks.listAllWorkers.mockReset().mockResolvedValue([])
  })

  it('routes devtoolsClient to desktopSetup or workerSystem', async () => {
    const { devtoolsClient } = await import('./devtools')
    expect(() => devtoolsClient()).toThrow(/LeapMux Desktop/)

    mocks.isTauri = true
    expect(() => devtoolsClient('')).toThrow(/verify this machine/i)
    mocks.desktopGet.mockResolvedValue({
      status: setupHost('local'),
    })
    await devtoolsClient().get()
    expect(mocks.desktopGet).toHaveBeenCalledOnce()

    mocks.workerSet.mockResolvedValue({})
    const signal = new AbortController().signal
    await devtoolsClient('w-1').set({ terminal: true }, { signal })
    expect(mocks.workerSet).toHaveBeenCalledWith('w-1', { terminal: true }, { signal, retryUnavailable: false, waitWhileConnected: true })

    mocks.workerDiff.mockResolvedValue({ results: [] })
    await devtoolsClient('w-1').diffSkills({
      skillNames: ['leapmux'],
    })
    expect(mocks.workerDiff).toHaveBeenCalledWith('w-1', {
      skillNames: ['leapmux'],
    }, undefined)
  })

  it('maps Solo and Distributed local Workers to desktop route through real isCurrentLocalWorker', async () => {
    const { canonicalRouteForWorker } = await import('./devtools')
    const soloWorkers: Worker[] = [
      create(WorkerSchema, { id: 'w-solo', online: true, autoRegistered: true }),
      create(WorkerSchema, { id: 'w-remote', online: true, autoRegistered: false }),
    ]

    // Browser mode never collapses to desktop.
    mocks.localSolo = true
    expect(canonicalRouteForWorker(soloWorkers, 'w-solo')).toBe('w-solo')

    // Desktop Solo mode collapses auto-registered local Solo Worker to 'desktop'.
    mocks.isTauri = true
    expect(canonicalRouteForWorker(soloWorkers, 'w-solo')).toBe('desktop')
    expect(canonicalRouteForWorker(soloWorkers, 'w-remote')).toBe('w-remote')

    // Desktop Distributed mode collapses the Worker matching localWorkerId to 'desktop'.
    mocks.localSolo = false
    mocks.distributedLocalWorkerId = 'w-dist-local'
    const distWorkers: Worker[] = [
      create(WorkerSchema, { id: 'w-dist-local', online: true, autoRegistered: false }),
      create(WorkerSchema, { id: 'w-remote', online: true, autoRegistered: false }),
    ]
    expect(canonicalRouteForWorker(distWorkers, 'w-dist-local')).toBe('desktop')
    expect(canonicalRouteForWorker(distWorkers, 'w-remote')).toBe('w-remote')
  })

  it('checks Workers on Tauri mobile without inspecting the phone as a Desktop machine', async () => {
    const { devtoolsClient, inspectMachines } = await import('./devtools')
    mocks.isTauri = true
    mocks.mobile = true
    mocks.desktopGet.mockResolvedValue({ status: setupHost('phone') })
    mocks.listAllWorkers.mockResolvedValue([create(WorkerSchema, { id: 'w', online: true })])
    mocks.workerGet.mockResolvedValue({ status: setupHost('w') })
    const result = await inspectMachines(new AbortController().signal, undefined, true)
    expect(result.machines.map(row => row.route)).toEqual(['w'])
    expect(mocks.desktopGet).not.toHaveBeenCalled()
    expect(() => devtoolsClient()).toThrow(/LeapMux Desktop/)
  })

  it('excludes known local Workers before RPC and keeps raw routes for active checks', async () => {
    const { inspectMachines } = await import('./devtools')
    mocks.isTauri = true
    mocks.localSolo = true
    mocks.desktopGet.mockResolvedValue({
      status: setupHost('local-dest', { workerId: 'w-solo', hostname: 'mbp', os: 'darwin' }),
    })
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-solo', online: true, autoRegistered: true }),
      create(WorkerSchema, { id: 'w-daemon', online: true, autoRegistered: false }),
      create(WorkerSchema, { id: 'w-remote', online: true, autoRegistered: false }),
      create(WorkerSchema, { id: 'w-offline', online: false, autoRegistered: false }),
    ])
    mocks.workerGet.mockImplementation(async (id: string) => {
      if (id === 'w-daemon') {
        return {
          status: setupHost('local-dest', { workerId: 'w-daemon', hostname: 'mbp', os: 'darwin' }),
        }
      }
      return {
        status: setupHost('remote-dest', { workerId: 'w-remote', hostname: 'gpu-box', os: 'linux' }),
      }
    })

    const result = await inspectMachines(new AbortController().signal)
    // Must never call getDevtools on w-solo (excluded pre-RPC via real isCurrentLocalWorker).
    expect(mocks.workerGet).not.toHaveBeenCalledWith('w-solo', expect.anything(), expect.anything())
    expect(result.machines.map(m => m.route)).toEqual([
      'desktop',
      'w-daemon',
      'w-remote',
      'w-offline',
    ])
    expect(result.machines[0]?.localWorkerAliasIds).toEqual(['w-solo'])
    expect(result.machines[1]?.status?.destinationId).toBe('local-dest')
    expect(result.machines[3]?.online).toBe(false)
    expect(result.machines[3]?.loading).toBe(false)

    const passive = await inspectMachines(new AbortController().signal, undefined, true)
    expect(passive.machines.map(m => m.route)).toEqual([
      'desktop',
      'w-daemon',
      'w-remote',
      'w-offline',
    ])
    const assembledPassive = assembleMachines(passive.machines)
    expect(assembledPassive.map(m => m.route)).toEqual(['desktop', 'w-remote', 'w-offline'])
    expect(assembledPassive[0]?.aliasWorkerIds).toEqual(expect.arrayContaining(['w-solo', 'w-daemon']))

    // Distributed mode excludes localWorkerId pre-RPC as well.
    mocks.workerGet.mockClear()
    mocks.localSolo = false
    mocks.distributedLocalWorkerId = 'w-dist-local'
    mocks.desktopGet.mockResolvedValue({
      status: setupHost('local-dest', { workerId: 'w-dist-local', hostname: 'mbp', os: 'darwin' }),
    })
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-dist-local', online: true, autoRegistered: false }),
      create(WorkerSchema, { id: 'w-remote', online: true, autoRegistered: false }),
    ])
    const distResult = await inspectMachines(new AbortController().signal)
    expect(mocks.workerGet).not.toHaveBeenCalledWith('w-dist-local', expect.anything(), expect.anything())
    expect(distResult.machines.map(m => m.route)).toEqual(['desktop', 'w-remote'])
    expect(distResult.machines[0]?.localWorkerAliasIds).toEqual(['w-dist-local'])
  })

  it('keeps This computer usable when listAllWorkers fails in Desktop', async () => {
    const { inspectMachines } = await import('./devtools')
    mocks.isTauri = true
    mocks.desktopGet.mockResolvedValue({
      status: setupHost('local-dest', { workerId: '', hostname: 'mbp', os: 'darwin' }),
    })
    mocks.listAllWorkers.mockRejectedValue(new Error('hub unreachable'))

    const result = await inspectMachines(new AbortController().signal)
    expect(result.listingError).toContain('hub unreachable')
    expect(result.machines).toHaveLength(1)
    expect(result.machines[0]?.route).toBe('desktop')
    expect(result.machines[0]?.status?.destinationId).toBe('local-dest')
  })

  it('rejects empty remote workerId and avoids duplicating This computer when account and hostname are empty', async () => {
    const { inspectMachines } = await import('./devtools')
    mocks.isTauri = true
    mocks.desktopGet.mockResolvedValue({
      status: setupHost('local-dest', {
        workerId: '',
        account: '',
        hostname: '',
        os: 'darwin',
      }),
    })
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w-bad', online: true, autoRegistered: false }),
    ])
    mocks.workerGet.mockResolvedValue({
      status: setupHost('remote-dest', { workerId: '', hostname: 'gpu-box', os: 'linux' }),
    })

    const result = await inspectMachines(new AbortController().signal)
    expect(result.machines[0]?.label).toBe('This computer')
    expect(result.machines[1]?.error).toMatch(/verify this machine/i)
  })
  it('uses metadata for offline and failed machines without exposing IDs', async () => {
    const { inspectMachines } = await import('./devtools')
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'private-offline' }),
      create(WorkerSchema, { id: 'private-online', online: true }),
    ])
    mocks.workerGet.mockRejectedValue(new Error('disconnected'))
    mocks.workerInfo.mockResolvedValue({ name: 'Studio', os: 'darwin' })
    const { machines } = await inspectMachines(new AbortController().signal)
    expect(machines[0]?.label).toBe('Worker 1')
    expect(machines[1]).toMatchObject({ label: 'Worker 2', workerName: 'Studio', os: 'darwin' })
  })
  it('checks only existing channels in a passive inspection', async () => {
    const { inspectMachines } = await import('./devtools')
    const signal = new AbortController().signal
    mocks.listAllWorkers.mockResolvedValue([
      create(WorkerSchema, { id: 'w', online: true }),
    ])
    mocks.workerGet.mockRejectedValueOnce(new Error('No channel')).mockResolvedValueOnce({
      status: setupHost('w'),
    })
    expect((await inspectMachines(signal, undefined, true)).machines[0]?.status).toBeUndefined()
    expect(mocks.workerGet).toHaveBeenCalledWith('w', {}, { signal, existingOnly: true, retryUnavailable: false })
    expect(mocks.workerInfo).not.toHaveBeenCalled()
    expect((await inspectMachines(signal)).machines[0]?.status?.workerId).toBe('w')
    expect(mocks.workerGet).toHaveBeenLastCalledWith('w', {}, { signal })
  })
})
