import type { BuildInfo } from '~/lib/buildEnv'
import type { WorkerInfo } from '~/lib/workerInfoCache'

export type BuildComparisonStatus = 'match' | 'mismatch' | 'unknown'

export interface BuildComparisonResult {
  status: BuildComparisonStatus
  workerLabel: string
  hubLabel: string
}

type BuildVersionLike = Pick<WorkerInfo, 'version' | 'commitHash'> | Pick<BuildInfo, 'version' | 'commitHash'>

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

/** Formats a compact display label for a Worker or Hub build. */
export function formatBuildLabel(build: BuildVersionLike | null | undefined): string {
  if (!build)
    return ''
  const ver = normalizeVersion(build.version)
  if (!ver)
    return ''
  const commit = build.commitHash.trim()
  if (isDevVersion(ver) && commit)
    return `${ver} (${commit.slice(0, 7)})`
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
 *   yield `'match'`, differing hashes (or one empty and one set) yield
 *   `'mismatch'`, and two empty hashes yield `'unknown'` so untagged
 *   multi-machine dev builds do not trigger false positives.
 */
export function compareWorkerBuild(
  worker: BuildVersionLike | null | undefined,
  hub: BuildVersionLike | null | undefined,
): BuildComparisonResult {
  const workerLabel = formatBuildLabel(worker)
  const hubLabel = formatBuildLabel(hub)
  if (!worker || !hub)
    return { status: 'unknown', workerLabel, hubLabel }

  const verW = normalizeVersion(worker.version)
  const verH = normalizeVersion(hub.version)
  if (!verW || !verH)
    return { status: 'unknown', workerLabel, hubLabel }

  const devW = isDevVersion(verW)
  const devH = isDevVersion(verH)
  if (devW !== devH || verW !== verH)
    return { status: 'mismatch', workerLabel, hubLabel }

  if (!devW)
    return { status: 'match', workerLabel, hubLabel }

  const commitW = worker.commitHash.trim()
  const commitH = hub.commitHash.trim()
  if (!commitW && !commitH)
    return { status: 'unknown', workerLabel, hubLabel }
  if (commitW === commitH)
    return { status: 'match', workerLabel, hubLabel }
  return { status: 'mismatch', workerLabel, hubLabel }
}
