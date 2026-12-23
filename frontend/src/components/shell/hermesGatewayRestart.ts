import type { GatewayRestartReceipt } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { clone } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { workerSystem } from '~/api/workerRpc'
import { GatewayRestartReceiptSchema, GatewayRestartOutcome as Outcome, GatewayReviewRefusal as Refusal, GatewayRestartService as Service } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { ChannelError } from '~/lib/channelError'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { REQUEST_CONCURRENCY } from './agentInputRecoveryOperations'

export interface GatewayRoute {
  workerId: string
  workerName: string
  candidates: ReadonlyMap<string, string>
  originAgentId: string
  workerShortcut: boolean
  current: (members?: ReadonlySet<string>) => boolean
}

interface ReviewedRoute extends GatewayRoute {
  receipt: GatewayRestartReceipt
  channel: AbortSignal
  expires: number
}

export interface GatewayGroup {
  kind: 'gateway'
  key: string
  primary: ReviewedRoute
  routes: readonly ReviewedRoute[]
}

export interface GatewayCheck {
  route: GatewayRoute
  verified?: ReviewedRoute
  error?: string
  unsupported?: boolean
}

function reviewError(outcome: Refusal) {
  switch (outcome) {
    case Refusal.BUSY: return 'Gateway is busy.'
    case Refusal.UNSUPPORTED: return 'A verified Hermes user service is required.'
    case Refusal.UNMATCHED: return 'Could not match this tab to the verified service.'
    case Refusal.STALE: return 'Review expired or changed.'
    default: return 'Could not verify activity.'
  }
}

function validReceipt(route: GatewayRoute, receipt: GatewayRestartReceipt) {
  if (!receipt.reviewId.trim() || !/^[0-9a-f]{32}$/.test(receipt.instanceKey) || !receipt.profiles.length
    || (receipt.service !== Service.SYSTEMD_USER && receipt.service !== Service.LAUNCH_AGENT)
    || (receipt.service === Service.LAUNCH_AGENT && receipt.hasSharedCleanup)) {
    return false
  }
  const labels = new Set<string>()
  const members = new Set<string>()
  for (const { label, agentIds } of receipt.profiles) {
    if (!label.trim() || /[/\\\p{Cc}]/u.test(label) || labels.has(label))
      return false
    labels.add(label)
    for (const id of agentIds) {
      if (!route.candidates.has(id) || members.has(id))
        return false
      members.add(id)
    }
  }
  return route.workerShortcut || (route.originAgentId
    ? members.has(route.originAgentId)
    : members.size > 0)
}

// The token only authorizes a request on the channel that issued it. The
// account remains the same across reconnects, so its lifetime alone cannot do this.
export async function reviewGateways(routes: readonly GatewayRoute[], signal: AbortSignal, publish: (check: GatewayCheck) => void) {
  const ids = new Set<string>()
  await mapWithConcurrency(routes, REQUEST_CONCURRENCY, async (route) => {
    if (signal.aborted)
      return
    let channel: AbortSignal | undefined
    const expires = Date.now() + 60000
    const current = () => !signal.aborted && route.current() && Date.now() < expires
    const check = async (): Promise<GatewayCheck> => {
      if (!current()) {
        return {
          route,
          error: reviewError(Refusal.STALE),
        }
      }
      const { result } = await workerSystem.reviewHermesGatewayRestart(route.workerId, {
        candidateAgentIds: Array.from(route.candidates.keys()),
        originAgentId: route.originAgentId,
        workerShortcut: route.workerShortcut,
      }, {
        signal,
        retryUnavailable: false,
        assertBeforeSend(lifetime) {
          if (!current() || lifetime.aborted)
            throw new Error('Worker changed.')
          channel = lifetime
        },
      })
      if (!current() || !channel || channel.aborted) {
        return {
          route,
          error: reviewError(Refusal.STALE),
        }
      }
      if (result.case !== 'reviewed') {
        const reason = result.value ?? Refusal.UNVERIFIED
        return {
          route,
          error: reviewError(reason),
          unsupported: reason === Refusal.UNSUPPORTED,
        }
      }
      const receipt = result.value
      if (ids.has(receipt.reviewId) || !validReceipt(route, receipt)) {
        return {
          route,
          error: reviewError(Refusal.UNVERIFIED),
        }
      }
      ids.add(receipt.reviewId)
      const members = new Set(receipt.profiles.flatMap(profile => profile.agentIds))
      return {
        route,
        verified: {
          ...route,
          current: () => route.current(members),
          receipt: clone(GatewayRestartReceiptSchema, receipt),
          channel,
          expires,
        },
      }
    }
    const result = await check().catch(() => ({
      route,
      error: reviewError(Refusal.UNVERIFIED),
    }))
    if (!signal.aborted)
      publish(result)
  })
}

export function groupGatewayReviews(checks: readonly GatewayCheck[], origin: string, all: boolean) {
  const ordered = checks.filter(check => all || check.route.workerId === origin)
    .sort((a, b) => Number(b.route.workerId === origin) - Number(a.route.workerId === origin)
      || a.route.workerId.localeCompare(b.route.workerId))
  const instances = new Map<string, ReviewedRoute[]>()
  const errors: string[] = []
  for (const { route, verified, error } of ordered) {
    if (!verified) {
      errors.push(`${route.workerName} · ${error}`)
      continue
    }
    if (all && !verified.receipt.profiles.some(profile => profile.agentIds.length)) {
      errors.push(`All Workers excludes ${route.workerName}. No live tab was verified.`)
      continue
    }
    const key = verified.receipt.instanceKey
    const group = instances.get(key) ?? []
    group.push(verified)
    instances.set(key, group)
  }
  const groups: GatewayGroup[] = []
  for (const [key, routes] of instances) {
    const signature = ({ receipt }: ReviewedRoute) => JSON.stringify([
      receipt.service,
      receipt.hasSharedCleanup,
      receipt.profiles.map(profile => profile.label).sort(),
    ])
    const primary = routes[0]!
    const expected = signature(primary)
    if (routes.some(route => signature(route) !== expected)) {
      errors.push(`Conflicting gateway checks on ${routes.map(route => route.workerName).join(', ')}.`)
      continue
    }
    groups.push({
      kind: 'gateway',
      key,
      primary,
      routes,
    })
  }
  return { groups, errors }
}

export function gatewayCurrent(group: GatewayGroup) {
  return group.routes.every(route => Date.now() < route.expires && !route.channel.aborted && route.current())
}

export interface GatewayResult {
  status: 'ready' | 'busy' | 'skipped' | 'refused' | 'unconfirmed' | 'not attempted'
  message: string
}

export async function restartGateway(group: GatewayGroup, signal: AbortSignal): Promise<GatewayResult> {
  const { workerId, workerName, channel, receipt } = group.primary
  const current = () => !signal.aborted && gatewayCurrent(group)
  if (!current()) {
    return {
      status: 'not attempted',
      message: reviewError(Refusal.STALE),
    }
  }
  let sent = false
  try {
    const { outcome } = await workerSystem.restartHermesGateway(workerId, { reviewId: receipt.reviewId }, {
      signal,
      existingOnly: true,
      retryUnavailable: false,
      waitWhileConnected: true,
      assertBeforeSend(selected) {
        if (sent || !current() || selected !== channel)
          throw new Error('The connection to the verified Worker changed.')
        sent = true
      },
    })
    if (!sent) {
      return {
        status: 'refused',
        message: reviewError(Refusal.STALE),
      }
    }
    switch (outcome) {
      case Outcome.READY: return { status: 'ready', message: `Replacement serves ${receipt.profiles.map(profile => profile.label).join(', ')}.` }
      case Outcome.BUSY: return { status: 'busy', message: 'Active work started. No signal sent.' }
      case Outcome.STALE: return {
        status: 'skipped',
        message: reviewError(Refusal.STALE),
      }
      case Outcome.UNSUPPORTED:
      case Outcome.UNVERIFIED: return {
        status: 'refused',
        message: reviewError(outcome === Outcome.UNSUPPORTED
          ? Refusal.UNSUPPORTED
          : Refusal.UNVERIFIED),
      }
      case Outcome.UNCONFIRMED:
      case Outcome.UNSPECIFIED:
        break
    }
  }
  catch (error) {
    if (!sent)
      return { status: 'refused', message: 'The verified Worker is unavailable.' }
    if (error instanceof ChannelError && error.source === 'rpc' && error.code === Code.PermissionDenied)
      return { status: 'refused', message: 'Only the connected Worker owner can restart the gateway.' }
  }
  return { status: 'unconfirmed', message: `Check ${workerName}. Restart may still happen.` }
}
