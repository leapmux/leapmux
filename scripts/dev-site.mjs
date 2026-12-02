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

function normalizePosix(pathValue) {
  return pathValue.replace(/\\/g, '/').replace(/^\.\//, '').replace(/\/+$/, '')
}

function deriveWatchEntry(pattern) {
  const normalized = normalizePosix(pattern)
  const recursive = normalized.includes('**')
  const segments = normalized.split('/')
  const wildcardIdx = segments.findIndex(seg => /[*?[{]/.test(seg))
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
 * honors exclusions and task `generates` outputs (and their atomic `.tmp` siblings).
 */
export function readDiagramWatchSpec(taskfilePath = resolve(DEFAULT_REPO_ROOT, 'Taskfile.yaml')) {
  const parsed = Bun.YAML.parse(readFileSync(taskfilePath, 'utf8'))
  const taskDef = parsed?.tasks?.['prepare-site-diagrams']
  const rawSources = taskDef?.sources
  if (!Array.isArray(rawSources) || rawSources.length === 0)
    throw new Error(`${taskfilePath}: missing tasks['prepare-site-diagrams'].sources`)

  const includeGlobs = []
  const excludeGlobs = []
  const watchByDir = new Map()

  for (const entry of rawSources) {
    if (typeof entry === 'string') {
      includeGlobs.push(new Bun.Glob(normalizePosix(entry)))
      const { dir, recursive } = deriveWatchEntry(entry)
      const prev = watchByDir.get(dir)
      if (prev === undefined || (!prev && recursive))
        watchByDir.set(dir, recursive)
    }
    else if (entry && typeof entry === 'object' && typeof entry.exclude === 'string') {
      excludeGlobs.push(new Bun.Glob(normalizePosix(entry.exclude)))
    }
  }

  const rawGenerates = taskDef?.generates
  if (Array.isArray(rawGenerates)) {
    for (const entry of rawGenerates) {
      if (typeof entry === 'string') {
        const normalizedGen = normalizePosix(entry)
        excludeGlobs.push(new Bun.Glob(normalizedGen))
        excludeGlobs.push(new Bun.Glob(`${normalizedGen}.*.tmp`))
      }
    }
  }

  const watches = [
    ...watchByDir.entries(),
  ]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([dir, recursive]) => ({ dir, recursive }))

  const matchesPath = (relPath) => {
    const normalized = normalizePosix(relPath)
    if (!normalized)
      return false
    if (excludeGlobs.some(glob => glob.match(normalized)))
      return false
    return includeGlobs.some(glob => glob.match(normalized))
  }

  return { watches, matchesPath }
}

/**
 * Debounced, single-flight async rebuild queue with clean cancellation via
 * `stop()`. Coalesces bursts into one run, queues at most one follow-up run
 * while another run is in flight, and prevents post-stop launches.
 */
export function createRebuildQueue(runRebuild, onError, debounceMs = DEFAULT_DEBOUNCE_MS, timers = {}) {
  const setTimeoutFn = timers.setTimeout ?? setTimeout
  const clearTimeoutFn = timers.clearTimeout ?? clearTimeout
  let timerId = null
  let running = false
  let pending = false
  let stopped = false
  const idleWaiters = []

  const settleIdleWaiters = () => {
    if (running || pending || timerId !== null)
      return
    while (idleWaiters.length > 0)
      idleWaiters.shift()()
  }

  const kick = () => {
    if (stopped || running)
      return
    running = true
    pending = false
    Promise.resolve()
      .then(() => runRebuild())
      .catch((err) => {
        if (!stopped)
          onError?.(err)
      })
      .finally(() => {
        running = false
        if (!stopped && pending) {
          pending = false
          kick()
        }
        else {
          settleIdleWaiters()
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
      clearTimeoutFn(timerId)
    timerId = setTimeoutFn(() => {
      timerId = null
      if (!stopped)
        kick()
      else
        settleIdleWaiters()
    }, debounceMs)
  }

  const stop = () => {
    stopped = true
    pending = false
    if (timerId !== null) {
      clearTimeoutFn(timerId)
      timerId = null
    }
    settleIdleWaiters()
  }

  const waitForIdle = () => {
    if (!running && !pending && timerId === null)
      return Promise.resolve()
    return new Promise((resolveIdle) => {
      idleWaiters.push(resolveIdle)
    })
  }

  return {
    schedule,
    stop,
    isRunning: () => running,
    waitForIdle,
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
  const timers = {
    setTimeout: options.setTimeoutFn,
    clearTimeout: options.clearTimeoutFn,
  }

  const spec = readDiagramWatchSpec(taskfilePath)
  const watchers = []
  let activeRebuildChild = null
  let shuttingDown = false

  const closeWatchers = () => {
    for (const watcher of watchers) {
      try {
        watcher.close()
      }
      catch {
        // Ignore already-closed watchers during shutdown.
      }
    }
  }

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
    timers,
  )

  try {
    for (const { dir, recursive } of spec.watches) {
      const absDir = resolve(repoRoot, dir)
      if (!existsFn(absDir))
        continue
      const watcher = watchFn(absDir, { recursive }, (_eventType, filename) => {
        if (!filename) {
          queue.schedule()
          return
        }
        const relPath = dir === '.'
          ? normalizePosix(String(filename))
          : normalizePosix(`${dir}/${String(filename)}`)
        if (spec.matchesPath(relPath))
          queue.schedule()
      })
      watcher?.on?.('error', (err) => {
        if (!shuttingDown) {
          logger.error(`[dev-site] File watcher error on ${dir}: ${err instanceof Error
            ? err.message
            : String(err)}`)
        }
      })
      watchers.push(watcher)
    }
  }
  catch (err) {
    closeWatchers()
    throw err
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

  const teardown = (signal) => {
    if (shuttingDown)
      return
    shuttingDown = true
    queue.stop()
    closeWatchers()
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
