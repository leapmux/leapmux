import type { WorkerInfo } from '~/lib/workerInfoCache'

export type BuildComparisonStatus = 'match' | 'mismatch' | 'unknown'

export interface BuildComparisonResult {
  status: BuildComparisonStatus
  workerLabel: string
  hubLabel: string
}

type BuildVersionLike = Pick<WorkerInfo, 'version' | 'commitHash' | 'commitTime' | 'branch'>
export type BuildOrder = 'older' | 'same' | 'newer' | 'unknown'

/** Trims surrounding whitespace and any leading `v` prefix. */
export function normalizeVersion(version: string): string {
  const trimmed = version.trim()
  return trimmed.startsWith('v')
    ? trimmed.slice(1)
    : trimmed
}

/** Reports whether a version string represents an unreleased dev build. */
export function isDevVersion(version: string): boolean {
  const norm = normalizeVersion(version)
  return norm === 'dev' || norm.endsWith('-dev')
}

const HEX_COMMIT_RE = /^[0-9a-f]{7,40}$/

function splitCommitDirty(commit: string): { hash: string, dirty: boolean } {
  const norm = commit.trim().toLowerCase()
  if (norm.endsWith('-dirty')) {
    return {
      hash: norm.slice(0, -6),
      dirty: true,
    }
  }
  return { hash: norm, dirty: false }
}

function commitsMatch(a: string, b: string): boolean {
  const left = splitCommitDirty(a)
  const right = splitCommitDirty(b)
  if (!left.hash || !right.hash || left.dirty !== right.dirty)
    return false
  if (left.hash === right.hash)
    return true
  if (HEX_COMMIT_RE.test(left.hash) && HEX_COMMIT_RE.test(right.hash))
    return left.hash.startsWith(right.hash) || right.hash.startsWith(left.hash)
  return false
}

/** Formats a compact display label for a Worker or Hub build. */
export function formatBuildLabel(build: BuildVersionLike | null | undefined): string {
  if (!build)
    return ''
  const ver = normalizeVersion(build.version)
  if (!ver)
    return ''
  const commit = build.commitHash.trim()
  if (isDevVersion(ver) && commit) {
    const dirty = commit.toLowerCase().endsWith('-dirty')
    const rawHash = dirty
      ? commit.slice(0, -6)
      : commit
    const shortHash = rawHash.slice(0, 7)
    const displayHash = dirty
      ? `${shortHash}-dirty`
      : shortHash
    return `${ver} (${displayHash})`
  }
  return ver
}

/**
 * Compares a Worker's reported build against the Hub's build using the same
 * rules as Go's `version.CompareBuilds`:
 * - Empty version on either side yields `'unknown'`.
 * - Release vs. release compares normalized version strings.
 * - Dev vs. release yields `'mismatch'`.
 * - Dev vs. dev compares normalized version strings first (differing dev
 *   versions yield `'mismatch'`), then compares `commitHash`: matching hashes
 *   (exact or case-insensitive hex prefix of at least 7 chars with matching
 *   clean/dirty state) yield `'match'`, differing hashes (or one empty and one
 *   set) yield `'mismatch'`, and two empty hashes yield `'unknown'` so untagged
 *   multi-machine dev builds do not trigger false positives.
 */
export function compareWorkerBuild(
  worker: BuildVersionLike | null | undefined,
  hub: BuildVersionLike | null | undefined,
): BuildComparisonResult {
  return {
    status: buildRelation(worker, hub),
    workerLabel: formatBuildLabel(worker),
    hubLabel: formatBuildLabel(hub),
  }
}

function buildRelation(worker: BuildVersionLike | null | undefined, hub: BuildVersionLike | null | undefined): BuildComparisonStatus {
  if (!worker || !hub)
    return 'unknown'

  const verW = normalizeVersion(worker.version)
  const verH = normalizeVersion(hub.version)
  if (!verW || !verH)
    return 'unknown'

  if (verW !== verH)
    return 'mismatch'

  if (!isDevVersion(verW))
    return 'match'

  const commitW = worker.commitHash.trim()
  const commitH = hub.commitHash.trim()
  if (!commitW && !commitH)
    return 'unknown'
  if (commitsMatch(commitW, commitH))
    return 'match'
  return 'mismatch'
}

// Keep numeric identifiers as strings so large versions retain every digit.
const SEMVER = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*))?(?:\+[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*)?$/u

function versionParts(version: string) {
  const match = SEMVER.exec(version)
  if (!match)
    return
  const pre = match[4]?.split('.') ?? []
  if (pre.some(id => /^0\d+$/u.test(id)))
    return
  return {
    core: match.slice(1, 4),
    pre,
  }
}

function compareIdentifiers(a: string[], b: string[]): number {
  for (let i = 0; i < Math.min(a.length, b.length); i++) {
    const x = a[i]!
    const y = b[i]!
    if (x === y)
      continue
    const numericX = /^\d+$/u.test(x)
    const numericY = /^\d+$/u.test(y)
    if (numericX !== numericY) {
      return numericX
        ? -1
        : 1
    }
    if (numericX && x.length !== y.length)
      return x.length - y.length
    return x < y
      ? -1
      : 1
  }
  return a.length - b.length
}

function versionPrecedence(left: string, right: string): number {
  const a = versionParts(left)
  const b = versionParts(right)
  if (!a || !b)
    return 0
  const core = compareIdentifiers(a.core, b.core)
  if (core)
    return core
  if (!a.pre.length || !b.pre.length)
    return b.pre.length - a.pre.length
  return compareIdentifiers(a.pre, b.pre)
}

const COMMIT_TIME = /^(\d{4}-\d{2}-\d{2})T([01]\d|2[0-3]):([0-5]\d):([0-5]\d)(?:\.(\d{1,9}))?(Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$/u

function commitInstant(value: string | undefined) {
  const match = value && COMMIT_TIME.exec(value)
  if (!match)
    return
  const [, date, hour, minute, second, fraction, zone] = match
  // Date.parse normalizes invalid days such as February 30.
  const day = new Date(date!)
  if (!Number.isFinite(day.getTime()) || !day.toISOString().startsWith(date!))
    return
  const ms = Date.parse(`${date}T${hour}:${minute}:${second}${zone}`)
  return {
    ms,
    nanos: Number((fraction ?? '').padEnd(9, '0')),
  }
}

/** Estimate the first build's order relative to the second, as in Go's version.OrderBuilds. */
export function orderBuilds(a: BuildVersionLike | null | undefined, b: BuildVersionLike | null | undefined): BuildOrder {
  if (!a || !b)
    return 'unknown'
  const relation = buildRelation(a, b)
  if (relation === 'match')
    return 'same'
  if (relation === 'unknown')
    return 'unknown'

  const left = normalizeVersion(a.version)
  const right = normalizeVersion(b.version)
  let diff: number
  if (left !== right) {
    diff = versionPrecedence(left, right)
  }
  else {
    const x = splitCommitDirty(a.commitHash)
    const y = splitCommitDirty(b.commitHash)
    if (x.dirty || y.dirty || !x.hash || !y.hash)
      return 'unknown'
    const branchA = a.branch?.trim()
    const branchB = b.branch?.trim()
    if (branchA && branchB && branchA !== branchB)
      return 'unknown'
    const first = commitInstant(a.commitTime)
    const second = commitInstant(b.commitTime)
    if (!first || !second)
      return 'unknown'
    diff = first.ms - second.ms || first.nanos - second.nanos
  }
  if (!diff)
    return 'unknown'
  return diff < 0
    ? 'older'
    : 'newer'
}

export const buildNoticeLabels = {
  update_available: 'Update available',
  newer_than_hub: 'Newer than Hub',
  version_mismatch: 'Build mismatch',
} as const

export type BuildNotice = keyof typeof buildNoticeLabels

/** The Hub determines whether to warn. Only the actual refresh target can justify an update. */
export function workerBuildNotice(
  worker: BuildVersionLike | null | undefined,
  hub: BuildVersionLike | null | undefined,
  target: BuildVersionLike | undefined,
): BuildNotice | undefined {
  if (buildRelation(worker, hub) !== 'mismatch')
    return
  if (orderBuilds(worker, target) === 'older')
    return 'update_available'
  return orderBuilds(worker, hub) === 'newer'
    ? 'newer_than_hub'
    : 'version_mismatch'
}
