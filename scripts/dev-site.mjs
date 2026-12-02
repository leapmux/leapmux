// Local documentation site preview runner with live Mermaid diagram rebuilds.
//
// Derives its watched directories and path filter directly from `Taskfile.yaml`'s
// `tasks['prepare-site-diagrams'].sources`, runs `go tool hugo server`, and
// coalesces source edits into single-flight subprocess runs of
// `scripts/prepare-site-diagrams.mjs`.

import { spawn } from 'node:child_process'
import { existsSync, readFileSync, watch } from 'node:fs'
import { dirname, posix, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url))
export const DEFAULT_REPO_ROOT = resolve(SCRIPT_DIR, '..')
const DEFAULT_DEBOUNCE_MS = 150
const GENERATED_SEGMENT_RE = /(?:^|\/)generated(?:\/|$)/

function normalizePosix(pathValue) {
  return pathValue.replace(/\\/g, '/').replace(/^\.\//, '').replace(/\/+$/, '')
}

function globToRegExp(pattern) {
  const normalized = normalizePosix(pattern)
  let regex = '^'
  for (let i = 0; i < normalized.length; i++) {
    const ch = normalized[i]
    if (ch === '*') {
      if (normalized[i + 1] === '*') {
        if (normalized[i + 2] === '/') {
          regex += '(?:.*/)?'
          i += 2
        }
        else {
          regex += '.*'
          i += 1
        }
      }
      else {
        regex += '[^/]*'
      }
    }
    else if (ch === '?') {
      regex += '[^/]'
    }
    else if ('\\^$.|+()[]{}'.includes(ch)) {
      regex += `\\${ch}`
    }
    else {
      regex += ch
    }
  }
  regex += '$'
  return new RegExp(regex)
}

function deriveWatchEntry(pattern) {
  const normalized = normalizePosix(pattern)
  const recursive = normalized.includes('**')
  const segments = normalized.split('/')
  const wildcardIdx = segments.findIndex(seg => /[*?[]/.test(seg))
  if (wildcardIdx === -1) {
    const dir = posix.dirname(normalized)
    return {
      dir: dir === ''
        ? '.'
        : dir,
      recursive: false,
    }
  }
  const baseSegments = segments.slice(0, wildcardIdx)
  return {
    dir: baseSegments.length > 0
      ? baseSegments.join('/')
      : '.',
    recursive,
  }
}

/**
 * Parse `Taskfile.yaml`'s `tasks['prepare-site-diagrams'].sources` into
 * per-directory `{ dir, recursive }` watch specs (ensuring single-file entries
 * such as `versions.env` watch `.` non-recursively) plus a path matcher that
 * honors exclusions and always ignores `generated/` outputs.
 */
export function readDiagramWatchSpec(taskfilePath = resolve(DEFAULT_REPO_ROOT, 'Taskfile.yaml')) {
  const parsed = Bun.YAML.parse(readFileSync(taskfilePath, 'utf8'))
  const rawSources = parsed?.tasks?.['prepare-site-diagrams']?.sources
  if (!Array.isArray(rawSources) || rawSources.length === 0)
    throw new Error(`${taskfilePath}: missing tasks['prepare-site-diagrams'].sources`)

  const includeRegexes = []
  const excludeRegexes = []
  const watchByDir = new Map()

  for (const entry of rawSources) {
    if (typeof entry === 'string') {
      includeRegexes.push(globToRegExp(entry))
      const { dir, recursive } = deriveWatchEntry(entry)
      const prev = watchByDir.get(dir)
      if (prev === undefined || (!prev && recursive))
        watchByDir.set(dir, recursive)
    }
    else if (entry && typeof entry === 'object' && typeof entry.exclude === 'string') {
      excludeRegexes.push(globToRegExp(entry.exclude))
    }
  }

  const watches = [
    ...watchByDir.entries(),
  ]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([dir, recursive]) => ({ dir, recursive }))

  const matchesPath = (relPath) => {
    const normalized = normalizePosix(relPath)
    if (!normalized || GENERATED_SEGMENT_RE.test(normalized))
      return false
    if (excludeRegexes.some(re => re.test(normalized)))
      return false
    return includeRegexes.some(re => re.test(normalized))
  }

  return { watches, matchesPath }
}

/**
 * Debounced, single-flight async rebuild queue with clean cancellation via
 * `stop()`. Coalesces bursts into one run, queues at most one follow-up run
 * while another run is in flight, and prevents post-stop launches.
 */
export function createRebuildQueue(runRebuild, onError, debounceMs = DEFAULT_DEBOUNCE_MS) {
  let timerId = null
  let running = false
  let pending = false
  let stopped = false
  let activeRun = null

  const kick = () => {
    if (stopped || running)
      return
    running = true
    pending = false
    activeRun = Promise.resolve()
      .then(() => runRebuild())
      .catch((err) => {
        if (!stopped)
          onError?.(err)
      })
      .finally(() => {
        running = false
        activeRun = null
        if (!stopped && pending) {
          pending = false
          kick()
        }
      })
  }

  const schedule = () => {
    if (stopped)
      return
    if (running) {
      pending = true
      return
    }
    if (timerId !== null)
      clearTimeout(timerId)
    timerId = setTimeout(() => {
      timerId = null
      if (!stopped)
        kick()
    }, debounceMs)
  }

  const stop = () => {
    stopped = true
    pending = false
    if (timerId !== null) {
      clearTimeout(timerId)
      timerId = null
    }
  }

  return {
    schedule,
    stop,
    isRunning: () => running,
    waitForIdle: () => activeRun ?? Promise.resolve(),
  }
}

/**
 * Run Hugo's live dev server alongside watched diagram rebuild subprocesses.
 * Skips absent optional directories without throwing `ENOENT`, coalesces edits
 * through `createRebuildQueue`, and shuts down watchers, timers, and child
 * processes cleanly on Hugo exit or `SIGINT`/`SIGTERM`.
 */
export function runDevSite(options = {}) {
  const repoRoot = options.repoRoot
    ? resolve(options.repoRoot)
    : DEFAULT_REPO_ROOT
  const taskfilePath = options.taskfilePath
    ? resolve(options.taskfilePath)
    : resolve(repoRoot, 'Taskfile.yaml')
  const debounceMs = options.debounceMs ?? DEFAULT_DEBOUNCE_MS
  const watchFn = options.watchFn ?? watch
  const existsFn = options.existsFn ?? existsSync
  const spawnFn = options.spawnFn ?? spawn
  const logger = options.logger ?? console
  const processRef = options.processRef ?? process

  const spec = readDiagramWatchSpec(taskfilePath)
  const watchers = []
  let activeRebuildChild = null
  let shuttingDown = false

  const queue = createRebuildQueue(
    () => new Promise((resolveRun, rejectRun) => {
      if (shuttingDown) {
        resolveRun()
        return
      }
      const child = spawnFn(
        'bun',
        [
          resolve(repoRoot, 'scripts/prepare-site-diagrams.mjs'),
        ],
        { cwd: repoRoot, stdio: 'inherit' },
      )
      activeRebuildChild = child
      let settled = false
      const settle = (err) => {
        if (settled)
          return
        settled = true
        if (activeRebuildChild === child)
          activeRebuildChild = null
        if (err)
          rejectRun(err)
        else
          resolveRun()
      }
      child.on('error', err => settle(err))
      child.on('close', (code, signal) => {
        if (shuttingDown || code === 0) {
          settle(null)
        }
        else {
          settle(new Error(`prepare-site-diagrams exited with ${code !== null
            ? `code ${code}`
            : `signal ${signal}`}`))
        }
      })
    }),
    (err) => {
      logger.error(`[dev-site] Diagram rebuild failed: ${err instanceof Error
        ? err.message
        : String(err)}`)
    },
    debounceMs,
  )

  for (const { dir, recursive } of spec.watches) {
    const absDir = resolve(repoRoot, dir)
    if (!existsFn(absDir))
      continue
    const watcher = watchFn(absDir, { recursive }, (_eventType, filename) => {
      if (!filename)
        return
      const relPath = dir === '.'
        ? normalizePosix(String(filename))
        : normalizePosix(`${dir}/${String(filename)}`)
      if (spec.matchesPath(relPath))
        queue.schedule()
    })
    watchers.push(watcher)
  }

  const hugoChild = spawnFn(
    'go',
    [
      'tool',
      'hugo',
      'server',
      '--buildDrafts',
      '--disableFastRender',
    ],
    {
      cwd: resolve(repoRoot, 'site'),
      env: { ...process.env, GOWORK: 'off' },
      stdio: 'inherit',
    },
  )

  let cleanedUp = false
  const teardown = (signal) => {
    if (cleanedUp)
      return
    cleanedUp = true
    shuttingDown = true
    queue.stop()
    for (const watcher of watchers) {
      try {
        watcher.close()
      }
      catch {
        // Ignore already-closed watchers during shutdown.
      }
    }
    if (activeRebuildChild) {
      try {
        activeRebuildChild.kill('SIGTERM')
      }
      catch {
        // Ignore already-exited rebuild child.
      }
    }
    processRef.off('SIGINT', onSigInt)
    processRef.off('SIGTERM', onSigTerm)
    if (signal) {
      try {
        hugoChild.kill(signal)
      }
      catch {
        // Ignore already-exited Hugo child.
      }
    }
  }

  function onSigInt() {
    teardown('SIGINT')
  }

  function onSigTerm() {
    teardown('SIGTERM')
  }

  processRef.on('SIGINT', onSigInt)
  processRef.on('SIGTERM', onSigTerm)

  return new Promise((resolveExit, rejectExit) => {
    hugoChild.on('error', (err) => {
      teardown()
      rejectExit(err)
    })
    hugoChild.on('close', (code, signal) => {
      teardown()
      resolveExit(code ?? (signal ? 128 : 0))
    })
  })
}

if (import.meta.main) {
  const exitCode = await runDevSite()
  process.exitCode = exitCode
}
