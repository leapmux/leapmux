import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { equals } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { listSshHosts, sshHostsBackend } from '~/api/sshHosts'
import { SshHostSchema } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'

export function sshHostEquals(a: SshHost, b: SshHost): boolean {
  return equals(SshHostSchema, a, b)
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
    upsertHost,
    removeHostLocal,
    reset,
  }
}

export const sshHostsStore = createSshHostsStore()
