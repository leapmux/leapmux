import type { SshHost, SshHostConfig, SshHostStatus } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createSignal } from 'solid-js'
import { listSshHosts, sshHostsBackend } from '~/api/sshHosts'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'

function sameStringArray(a: readonly string[] | undefined, b: readonly string[] | undefined): boolean {
  const lhs = a ?? []
  const rhs = b ?? []
  if (lhs.length !== rhs.length)
    return false
  for (let i = 0; i < lhs.length; i++) {
    if (lhs[i] !== rhs[i])
      return false
  }
  return true
}

function sameSshHostConfig(a: SshHostConfig | undefined, b: SshHostConfig | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b)
    return false
  return a.target === b.target
    && a.displayName === b.displayName
    && a.user === b.user
    && a.port === b.port
    && a.identityFile === b.identityFile
    && a.proxyJump === b.proxyJump
    && a.remoteDataDir === b.remoteDataDir
    && a.binarySource === b.binarySource
    && a.transportMode === b.transportMode
    && a.autoConnect === b.autoConnect
    && a.forwardAgent === b.forwardAgent
    && sameStringArray(a.extraSshOptions, b.extraSshOptions)
}

function sameSshHostStatus(a: SshHostStatus | undefined, b: SshHostStatus | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b)
    return false
  return a.state === b.state
    && a.stage === b.stage
    && a.stageDetail === b.stageDetail
    && a.progressPercent === b.progressPercent
    && a.errorCode === b.errorCode
    && a.errorMessage === b.errorMessage
    && a.hostKeyType === b.hostKeyType
    && a.hostKeyFingerprint === b.hostKeyFingerprint
    && a.remoteOs === b.remoteOs
    && a.remoteArch === b.remoteArch
    && a.remoteHostname === b.remoteHostname
    && a.remoteWorkerVersion === b.remoteWorkerVersion
    && a.reconnectAttempt === b.reconnectAttempt
    && a.nextRetryAtMs === b.nextRetryAtMs
}

export function sshHostEquals(a: SshHost, b: SshHost): boolean {
  return a.id === b.id
    && a.workerId === b.workerId
    && a.createdAtMs === b.createdAtMs
    && a.updatedAtMs === b.updatedAtMs
    && a.lastConnectedAtMs === b.lastConnectedAtMs
    && sameSshHostConfig(a.config, b.config)
    && sameSshHostStatus(a.status, b.status)
}

export function createSshHostsStore() {
  const [hosts, setHosts] = createSignal<SshHost[]>([])
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)

  const identityCache = createIdentityCache<SshHost>({
    keyOf: host => host.id,
    equals: sshHostEquals,
  })

  let generation = 0
  let inFlight: Promise<void> | null = null
  let pendingFollowUp = false

  const applyHosts = (list: SshHost[]) => {
    setHosts(identityCache.stabilize(list))
  }

  const runFetch = async (gen: number): Promise<void> => {
    if (sshHostsBackend() === 'unavailable') {
      if (gen === generation) {
        identityCache.clear()
        setHosts([])
        setError(null)
        setLoading(false)
      }
      return
    }
    setLoading(true)
    try {
      const next = await listSshHosts()
      if (gen !== generation)
        return
      applyHosts(next)
      setError(null)
    }
    catch (err) {
      if (gen !== generation)
        return
      setError(formatErrorMessage(err))
    }
    finally {
      if (gen === generation)
        setLoading(false)
    }
  }

  const refetch = async (): Promise<void> => {
    if (inFlight) {
      pendingFollowUp = true
      await inFlight
      return
    }
    const gen = generation
    const task = (async () => {
      await runFetch(gen)
      while (pendingFollowUp) {
        if (gen !== generation)
          break
        pendingFollowUp = false
        await runFetch(gen)
      }
    })()
    inFlight = task
    try {
      await task
    }
    finally {
      if (inFlight === task)
        inFlight = null
    }
  }

  const hostById = (id: string): SshHost | undefined => {
    if (!id)
      return undefined
    return hosts().find(h => h.id === id)
  }

  const hostByWorkerId = (workerId: string): SshHost | undefined => {
    if (!workerId)
      return undefined
    return hosts().find(h => h.workerId === workerId)
  }

  const upsertHost = (host: SshHost): void => {
    const prev = hosts()
    const idx = prev.findIndex(h => h.id === host.id)
    const next = idx >= 0
      ? prev.map((h, i) => (i === idx
          ? host
          : h))
      : [...prev, host]
    applyHosts(next)
  }

  const removeHostLocal = (id: string): void => {
    applyHosts(hosts().filter(h => h.id !== id))
  }

  const reset = (): void => {
    generation++
    pendingFollowUp = false
    inFlight = null
    identityCache.clear()
    setHosts([])
    setLoading(false)
    setError(null)
  }

  return {
    hosts,
    loading,
    error,
    refetch,
    hostById,
    hostByWorkerId,
    upsertHost,
    removeHostLocal,
    reset,
  }
}

export type SshHostsStore = ReturnType<typeof createSshHostsStore>

export const sshHostsStore = createSshHostsStore()
