import { EventEmitter } from 'node:events'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { createRebuildQueue, readDiagramWatchSpec, runDevSite } from './dev-site.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'

const FIXTURE_TASKFILE = `version: '3'
tasks:
  prepare-site-diagrams:
    sources:
      - versions.env
      - scripts/prepare-site-diagrams.mjs
      - contracts/theme-default.json
      - frontend/package.json
      - frontend/patches/**/*
      - frontend/src/site/**/*
      - exclude: frontend/src/site/**/*.test.*
      - frontend/src/lib/mermaidSanitizeCore.ts
      - site/content/**/*.md
    generates:
      - site/assets/js/generated/mermaid-card.js
      - site/assets/css/generated/diagram-palette.css
      - site/data/generated/mermaid_diagrams.json
`

function makeFakeChild() {
  const child = new EventEmitter()
  child.killed = []
  child.kill = (sig = 'SIGTERM') => {
    child.killed.push(sig)
  }
  return child
}

function createFakeTimers() {
  let nextId = 1
  const pending = new Map()
  return {
    setTimeout(fn) {
      const id = nextId++
      pending.set(id, fn)
      return id
    },
    clearTimeout(id) {
      pending.delete(id)
    },
    flushAll() {
      while (pending.size > 0) {
        const entries = [
          ...pending.entries(),
        ]
        pending.clear()
        for (const [, fn] of entries)
          fn()
      }
    },
    pendingCount() {
      return pending.size
    },
  }
}

async function flushMicrotasks() {
  for (let i = 0; i < 6; i++)
    await Promise.resolve()
}

function startDevSiteFixture(scratch) {
  const root = scratch.create('dev-site-run')
  writeFiles(root, {
    'Taskfile.yaml': FIXTURE_TASKFILE,
    'site/content/docs/page.md': '# Page\n',
    'frontend/src/site/mermaidCard.ts': '// card\n',
  })
  // Intentionally omit `frontend/patches` to verify absent optional dirs are skipped cleanly.
  const taskfilePath = join(root, 'Taskfile.yaml')
  const timers = createFakeTimers()

  const watchedDirs = []
  const closedWatchers = []
  const listenersByDir = new Map()
  const watchersByDir = new Map()
  const watchFn = (absDir, opts, listener) => {
    watchedDirs.push({ absDir, recursive: opts.recursive })
    listenersByDir.set(absDir, listener)
    const watcher = new EventEmitter()
    watcher.close = () => closedWatchers.push(absDir)
    watchersByDir.set(absDir, watcher)
    return watcher
  }

  const hugoChild = makeFakeChild()
  const rebuildChildren = []
  const spawnCalls = []
  const spawnFn = (cmd, args, opts) => {
    spawnCalls.push({ cmd, args, opts })
    if (cmd === 'go')
      return hugoChild
    const child = makeFakeChild()
    rebuildChildren.push(child)
    return child
  }

  const fakeProcess = new EventEmitter()
  const loggedErrors = []

  const exitPromise = runDevSite({
    repoRoot: root,
    taskfilePath,
    debounceMs: 10,
    watchFn,
    spawnFn,
    processRef: fakeProcess,
    setTimeoutFn: timers.setTimeout,
    clearTimeoutFn: timers.clearTimeout,
    logger: {
      error: msg => loggedErrors.push(msg),
    },
  })

  expect(spawnCalls).toHaveLength(1)
  expect(spawnCalls[0].cmd).toBe('go')
  expect(spawnCalls[0].args).toEqual([
    'tool',
    'hugo',
    'server',
    '--buildDrafts',
    '--disableFastRender',
  ])
  expect(spawnCalls[0].opts.cwd).toBe(resolve(root, 'site'))
  expect(spawnCalls[0].opts.env.GOWORK).toBe('off')
  expect(spawnCalls[0].opts.stdio).toBe('inherit')

  return {
    root,
    timers,
    watchedDirs,
    closedWatchers,
    listenersByDir,
    watchersByDir,
    hugoChild,
    rebuildChildren,
    spawnCalls,
    fakeProcess,
    loggedErrors,
    exitPromise,
  }
}

async function runInFlightTeardownScenario(scratch, {
  trigger,
  expectedHugoSignals,
  expectedExitCode,
  closeHugoAfterTrigger,
}) {
  const fixture = startDevSiteFixture(scratch)
  const siteContentListener = fixture.listenersByDir.get(join(fixture.root, 'site/content'))

  // Launch rebuild #1 deterministically via fake debounce timer.
  siteContentListener('change', 'docs/page.md')
  fixture.timers.flushAll()
  await flushMicrotasks()
  expect(fixture.rebuildChildren).toHaveLength(1)
  expect(fixture.spawnCalls[1]).toEqual({
    cmd: 'bun',
    args: [
      resolve(fixture.root, 'scripts/prepare-site-diagrams.mjs'),
    ],
    opts: {
      cwd: resolve(fixture.root),
      stdio: 'inherit',
    },
  })

  // Queue a second edit so the rebuild queue has both running and pending set.
  siteContentListener('change', 'docs/page.md')
  trigger(fixture)

  const expectedWatchedAbsDirs = fixture.watchedDirs.map(w => w.absDir)
  expect(fixture.closedWatchers).toEqual(expectedWatchedAbsDirs)
  expect(fixture.rebuildChildren[0].killed).toEqual(['SIGTERM'])
  expect(fixture.hugoChild.killed).toEqual(expectedHugoSignals)
  expect(fixture.fakeProcess.listenerCount('SIGINT')).toBe(0)
  expect(fixture.fakeProcess.listenerCount('SIGTERM')).toBe(0)

  // Closing rebuild #1 after shutdown must not launch the pending rebuild.
  fixture.rebuildChildren[0].emit('close', null, 'SIGTERM')
  fixture.timers.flushAll()
  await flushMicrotasks()
  expect(fixture.rebuildChildren).toHaveLength(1)
  expect(fixture.loggedErrors).toEqual([])

  if (closeHugoAfterTrigger)
    fixture.hugoChild.emit('close', expectedExitCode, null)
  const exitCode = await fixture.exitPromise
  expect(exitCode).toBe(expectedExitCode)

  // Teardown must remain idempotent: subsequent close/signal events must not re-close or re-kill.
  fixture.hugoChild.emit('close', expectedExitCode, null)
  expect(fixture.closedWatchers).toEqual(expectedWatchedAbsDirs)
  expect(fixture.rebuildChildren[0].killed).toEqual(['SIGTERM'])
  expect(fixture.hugoChild.killed).toEqual(expectedHugoSignals)
  return fixture
}

describe('dev-site', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  it('derives non-recursive root watches for single files, recursive watches for ** globs, and filters generates outputs and *.test.* paths', () => {
    const dir = scratch.create('dev-site-spec')
    writeFiles(dir, { 'Taskfile.yaml': FIXTURE_TASKFILE })
    const taskfilePath = join(dir, 'Taskfile.yaml')

    const spec = readDiagramWatchSpec(taskfilePath)
    expect(spec.watches).toContainEqual({ dir: '.', recursive: false })
    expect(spec.watches).toContainEqual({ dir: 'frontend', recursive: false })
    expect(spec.watches).toContainEqual({ dir: 'frontend/patches', recursive: true })
    expect(spec.watches).toContainEqual({ dir: 'frontend/src/site', recursive: true })
    expect(spec.watches).toContainEqual({ dir: 'site/content', recursive: true })

    expect(spec.matchesPath('versions.env')).toBe(true)
    expect(spec.matchesPath('site/content/docs/arch.md')).toBe(true)
    expect(spec.matchesPath('frontend/src/site/mermaidCard.ts')).toBe(true)
    expect(spec.matchesPath('frontend/src/lib/mermaidSanitizeCore.ts')).toBe(true)
    expect(spec.matchesPath('frontend/src/site/mermaidCard.test.ts')).toBe(false)
    expect(spec.matchesPath('site/assets/js/generated/mermaid-card.js')).toBe(false)
    expect(spec.matchesPath('site/data/generated/mermaid_diagrams.json')).toBe(false)
    expect(spec.matchesPath('README.md')).toBe(false)
  })

  it('coalesces rapid bursts into a single-flight queue, recovers from errors, and never launches after stop()', async () => {
    const timers = createFakeTimers()
    let runCount = 0
    const errors = []
    let releaseFirst
    const firstGate = new Promise((resolve) => {
      releaseFirst = resolve
    })
    let markFirstStarted
    const firstStarted = new Promise((resolve) => {
      markFirstStarted = resolve
    })
    let markSecondFinished
    const secondFinished = new Promise((resolve) => {
      markSecondFinished = resolve
    })

    const queue = createRebuildQueue(
      async () => {
        runCount += 1
        if (runCount === 1) {
          markFirstStarted()
          await firstGate
          throw new Error('temporary syntax error')
        }
        if (runCount === 2)
          markSecondFinished()
      },
      err => errors.push(err.message),
      15,
      timers,
    )

    // Burst before first run starts -> coalesced into one debounced timer and run #1.
    queue.schedule()
    queue.schedule()
    queue.schedule()
    expect(timers.pendingCount()).toBe(1)
    timers.flushAll()
    await firstStarted
    expect(runCount).toBe(1)
    expect(queue.isRunning()).toBe(true)

    // Events arriving while run #1 is running queue at most ONE follow-up run (#2).
    queue.schedule()
    queue.schedule()
    releaseFirst()
    await secondFinished
    await queue.waitForIdle()

    expect(errors).toEqual(['temporary syntax error'])
    expect(runCount).toBe(2)

    // Stop while a run is BOTH running and pending -> no additional run is started after stop().
    const stopTimers = createFakeTimers()
    let releaseBlocked
    const blockedGate = new Promise((resolve) => {
      releaseBlocked = resolve
    })
    let markBlockedStarted
    const blockedStarted = new Promise((resolve) => {
      markBlockedStarted = resolve
    })
    let postStopRuns = 0
    const stopQueue = createRebuildQueue(
      async () => {
        postStopRuns += 1
        if (postStopRuns === 1) {
          markBlockedStarted()
          await blockedGate
        }
      },
      () => {},
      5,
      stopTimers,
    )
    stopQueue.schedule()
    stopTimers.flushAll()
    await blockedStarted
    expect(postStopRuns).toBe(1)
    stopQueue.schedule() // marks pending = true while running = true
    stopQueue.stop()
    releaseBlocked()
    await stopQueue.waitForIdle()
    stopTimers.flushAll()
    await flushMicrotasks()
    expect(postStopRuns).toBe(1)
  })

  it('skips absent optional directories without ENOENT and tears down watchers and in-flight children on SIGINT', async () => {
    const fixture = startDevSiteFixture(scratch)

    // Absent frontend/patches was skipped; existing dirs were watched with expected recursion.
    expect(fixture.watchedDirs.some(w => w.absDir === join(fixture.root, 'frontend/patches'))).toBe(false)
    expect(fixture.watchedDirs.some(w => w.absDir === fixture.root && w.recursive === false)).toBe(true)
    expect(fixture.watchedDirs.some(w => w.absDir === join(fixture.root, 'site/content') && w.recursive === true)).toBe(true)
    expect(fixture.fakeProcess.listenerCount('SIGINT')).toBe(1)
    expect(fixture.fakeProcess.listenerCount('SIGTERM')).toBe(1)

    // Emit an ignored test file edit on its own and confirm no timer or rebuild is scheduled.
    const siteWidgetListener = fixture.listenersByDir.get(join(fixture.root, 'frontend/src/site'))
    siteWidgetListener('change', 'mermaidCard.test.ts')
    expect(fixture.timers.pendingCount()).toBe(0)
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(0)

    fixture.hugoChild.emit('close', 0, null)
    expect(await fixture.exitPromise).toBe(0)

    await runInFlightTeardownScenario(scratch, {
      trigger: f => f.fakeProcess.emit('SIGINT'),
      expectedHugoSignals: ['SIGINT'],
      expectedExitCode: 0,
      closeHugoAfterTrigger: true,
    })
  })

  it('tears down watchers and in-flight rebuilds and returns Hugo exit code when Hugo exits on its own', async () => {
    await runInFlightTeardownScenario(scratch, {
      trigger: f => f.hugoChild.emit('close', 2, null),
      expectedHugoSignals: [],
      expectedExitCode: 2,
      closeHugoAfterTrigger: false,
    })
  })

  it('tears down watchers and in-flight rebuilds and forwards SIGTERM to Hugo', async () => {
    await runInFlightTeardownScenario(scratch, {
      trigger: f => f.fakeProcess.emit('SIGTERM'),
      expectedHugoSignals: ['SIGTERM'],
      expectedExitCode: 0,
      closeHugoAfterTrigger: true,
    })
  })

  it('waits in waitForIdle() until a queued follow-up rebuild also finishes', async () => {
    const timers = createFakeTimers()
    let runCount = 0
    let releaseFirst
    const firstGate = new Promise((resolve) => {
      releaseFirst = resolve
    })
    let releaseSecond
    const secondGate = new Promise((resolve) => {
      releaseSecond = resolve
    })
    let markFirstStarted
    const firstStarted = new Promise((resolve) => {
      markFirstStarted = resolve
    })
    let markSecondStarted
    const secondStarted = new Promise((resolve) => {
      markSecondStarted = resolve
    })

    const queue = createRebuildQueue(
      async () => {
        runCount += 1
        if (runCount === 1) {
          markFirstStarted()
          await firstGate
        }
        else if (runCount === 2) {
          markSecondStarted()
          await secondGate
        }
      },
      () => {},
      10,
      timers,
    )

    queue.schedule()
    timers.flushAll()
    await firstStarted
    queue.schedule() // queues follow-up run #2

    let idleResolved = false
    const idlePromise = queue.waitForIdle().then(() => {
      idleResolved = true
    })

    releaseFirst()
    await secondStarted
    await flushMicrotasks()
    expect(idleResolved).toBe(false)

    releaseSecond()
    await idlePromise
    expect(idleResolved).toBe(true)
    expect(queue.isRunning()).toBe(false)
    expect(runCount).toBe(2)
  })

  it('handles watcher errors, closes earlier watchers on partial startup failure, and rebuilds on null filename events', async () => {
    const dir = scratch.create('dev-site-watch-err')
    writeFiles(dir, {
      'Taskfile.yaml': FIXTURE_TASKFILE,
      'site/content/docs/page.md': '# Page\n',
      'frontend/src/site/mermaidCard.ts': '// card\n',
    })
    const taskfilePath = join(dir, 'Taskfile.yaml')

    // Partial startup failure must close already-opened watchers and never spawn Hugo.
    const openedDirs = []
    const openedThenClosed = []
    let watchAttempt = 0
    let spawnCount = 0
    expect(() => runDevSite({
      repoRoot: dir,
      taskfilePath,
      watchFn: (absDir) => {
        watchAttempt += 1
        if (watchAttempt === 2)
          throw new Error('EMFILE: too many open files')
        openedDirs.push(absDir)
        const w = new EventEmitter()
        w.close = () => openedThenClosed.push(absDir)
        return w
      },
      spawnFn: () => {
        spawnCount += 1
        return makeFakeChild()
      },
      processRef: new EventEmitter(),
    })).toThrow(/EMFILE/)
    expect(spawnCount).toBe(0)
    expect(openedDirs).toHaveLength(1)
    expect(openedThenClosed).toEqual(openedDirs)

    // Watcher error event logs cleanly without throwing, and null filename schedules a rebuild.
    const timers = createFakeTimers()
    const watchers = []
    const listeners = []
    const hugoChild = makeFakeChild()
    const rebuildChildren = []
    const loggedErrors = []
    const exitPromise = runDevSite({
      repoRoot: dir,
      taskfilePath,
      debounceMs: 10,
      setTimeoutFn: timers.setTimeout,
      clearTimeoutFn: timers.clearTimeout,
      watchFn: (_absDir, _opts, listener) => {
        const w = new EventEmitter()
        w.close = () => {}
        watchers.push(w)
        listeners.push(listener)
        return w
      },
      spawnFn: (cmd) => {
        if (cmd === 'go')
          return hugoChild
        const child = makeFakeChild()
        rebuildChildren.push(child)
        return child
      },
      processRef: new EventEmitter(),
      logger: {
        error: msg => loggedErrors.push(msg),
      },
    })

    expect(() => watchers[0].emit('error', new Error('watcher boom'))).not.toThrow()
    expect(loggedErrors.some(msg => msg.includes('watcher boom'))).toBe(true)

    listeners[0]('rename', null)
    timers.flushAll()
    await flushMicrotasks()
    expect(rebuildChildren).toHaveLength(1)

    hugoChild.emit('close', 0, null)
    expect(rebuildChildren[0].killed).toEqual(['SIGTERM'])
    expect(await exitPromise).toBe(0)
  })

  it('supports character classes, brace globs, and Taskfile generates exclusions in readDiagramWatchSpec', () => {
    const dir = scratch.create('dev-site-globs')
    writeFiles(dir, {
      'Taskfile.yaml': [
        'version: "3"',
        'tasks:',
        '  prepare-site-diagrams:',
        '    sources:',
        '      - "site/content/**/*.md"',
        '      - "site/assets/**/*"',
        '      - "contracts/{theme,design}-[a-z]*.json"',
        '    generates:',
        '      - "site/assets/js/generated/mermaid-card.js"',
        '      - "site/assets/custom-out.css"',
      ].join('\n'),
    })
    const taskfilePath = join(dir, 'Taskfile.yaml')

    const spec = readDiagramWatchSpec(taskfilePath)
    expect(spec.watches).toContainEqual({ dir: 'contracts', recursive: false })
    expect(spec.matchesPath('contracts/theme-default.json')).toBe(true)
    expect(spec.matchesPath('contracts/design-tokens.json')).toBe(true)
    expect(spec.matchesPath('site/assets/js/generated/mermaid-card.js')).toBe(false)
    expect(spec.matchesPath('site/assets/js/generated/mermaid-card.js.123.abcd.tmp')).toBe(false)
    expect(spec.matchesPath('site/assets/custom-out.css')).toBe(false)
    expect(spec.matchesPath('site/content/docs/generated/overview.md')).toBe(true)
  })

  it('validates missing tasks or empty sources, merges recursive flags in both orders, handles segment-0 wildcards, normalizes paths, and supports omitted generates in readDiagramWatchSpec', () => {
    const dir = scratch.create('dev-site-spec-edges')
    writeFiles(dir, {
      'missing-task.yaml': 'version: "3"\ntasks:\n  other:\n    sources:\n      - a.md\n',
      'missing-sources.yaml': 'version: "3"\ntasks:\n  prepare-site-diagrams:\n    cmds:\n      - echo hi\n',
      'empty-sources.yaml': 'version: "3"\ntasks:\n  prepare-site-diagrams:\n    sources: []\n',
      'merge-order.yaml': [
        'version: "3"',
        'tasks:',
        '  prepare-site-diagrams:',
        '    sources:',
        '      - docs/index.md',
        '      - docs/**/*.md',
        '      - guides/**/*.md',
        '      - guides/index.md',
        '      - versions.env',
        '      - site/content/**/*.md',
      ].join('\n'),
      'seg0-shallow.yaml': 'version: "3"\ntasks:\n  prepare-site-diagrams:\n    sources:\n      - "*.env"\n',
      'seg0-recursive.yaml': 'version: "3"\ntasks:\n  prepare-site-diagrams:\n    sources:\n      - "**/*.md"\n',
    })

    expect(() => readDiagramWatchSpec(join(dir, 'missing-task.yaml'))).toThrow(/missing tasks\['prepare-site-diagrams'\]\.sources/)
    expect(() => readDiagramWatchSpec(join(dir, 'missing-sources.yaml'))).toThrow(/missing tasks\['prepare-site-diagrams'\]\.sources/)
    expect(() => readDiagramWatchSpec(join(dir, 'empty-sources.yaml'))).toThrow(/missing tasks\['prepare-site-diagrams'\]\.sources/)

    const merged = readDiagramWatchSpec(join(dir, 'merge-order.yaml'))
    expect(merged.watches).toEqual([
      { dir: '.', recursive: false },
      { dir: 'docs', recursive: true },
      { dir: 'guides', recursive: true },
      { dir: 'site/content', recursive: true },
    ])
    expect(merged.matchesPath('')).toBe(false)
    expect(merged.matchesPath('./')).toBe(false)
    expect(merged.matchesPath('/')).toBe(false)
    expect(merged.matchesPath('site\\content\\docs\\arch.md')).toBe(true)
    expect(merged.matchesPath('./versions.env')).toBe(true)

    const shallow = readDiagramWatchSpec(join(dir, 'seg0-shallow.yaml'))
    expect(shallow.watches).toEqual([
      { dir: '.', recursive: false },
    ])
    expect(shallow.matchesPath('versions.env')).toBe(true)
    expect(shallow.matchesPath('sub/versions.env')).toBe(false)

    const deep = readDiagramWatchSpec(join(dir, 'seg0-recursive.yaml'))
    expect(deep.watches).toEqual([
      { dir: '.', recursive: true },
    ])
    expect(deep.matchesPath('README.md')).toBe(true)
    expect(deep.matchesPath('site/content/docs/arch.md')).toBe(true)
  })

  it('reads the repository Taskfile.yaml with default readDiagramWatchSpec() arguments', () => {
    const spec = readDiagramWatchSpec()
    expect(spec.watches).toContainEqual({ dir: '.', recursive: false })
    expect(spec.watches).toContainEqual({ dir: 'site/content', recursive: true })
    expect(spec.matchesPath('versions.env')).toBe(true)
    expect(spec.matchesPath('site/content/docs/arch.md')).toBe(true)
    expect(spec.matchesPath('frontend/src/lib/clipboardCore.ts')).toBe(true)
    expect(spec.matchesPath('frontend/src/site/mermaidCard.test.ts')).toBe(false)
    expect(spec.matchesPath('site/assets/js/generated/mermaid-card.js')).toBe(false)
    expect(spec.matchesPath('site/assets/js/generated/mermaid-card.js.42.beef.tmp')).toBe(false)
  })

  it('handles idle waitForIdle, stop during debounce, post-stop schedule/rejection, synchronous throws, and concurrent waitForIdle callers in createRebuildQueue', async () => {
    // Already-idle queue resolves waitForIdle() immediately.
    const idleTimers = createFakeTimers()
    let idleRuns = 0
    const idleQueue = createRebuildQueue(async () => {
      idleRuns += 1
    }, () => {}, 10, idleTimers)
    await idleQueue.waitForIdle()
    expect(idleRuns).toBe(0)
    expect(idleQueue.isRunning()).toBe(false)

    // stop() during debounce clears the pending timer, resolves waitForIdle(), and ignores post-stop schedule().
    const debounceTimers = createFakeTimers()
    let debounceRuns = 0
    const debounceQueue = createRebuildQueue(async () => {
      debounceRuns += 1
    }, () => {}, 10, debounceTimers)
    debounceQueue.schedule()
    expect(debounceTimers.pendingCount()).toBe(1)
    const waitingIdle = debounceQueue.waitForIdle()
    debounceQueue.stop()
    expect(debounceTimers.pendingCount()).toBe(0)
    await waitingIdle
    debounceQueue.schedule()
    expect(debounceTimers.pendingCount()).toBe(0)
    debounceTimers.flushAll()
    await flushMicrotasks()
    expect(debounceRuns).toBe(0)

    // Rejection after stop() must not invoke onError.
    const rejectTimers = createFakeTimers()
    let rejectInFlight
    const inFlightPromise = new Promise((_resolve, reject) => {
      rejectInFlight = reject
    })
    let markInFlightStarted
    const inFlightStarted = new Promise((resolve) => {
      markInFlightStarted = resolve
    })
    const postStopErrors = []
    const rejectQueue = createRebuildQueue(
      () => {
        markInFlightStarted()
        return inFlightPromise
      },
      err => postStopErrors.push(err),
      10,
      rejectTimers,
    )
    rejectQueue.schedule()
    rejectTimers.flushAll()
    await inFlightStarted
    rejectQueue.stop()
    rejectInFlight(new Error('killed during shutdown'))
    await rejectQueue.waitForIdle()
    expect(postStopErrors).toEqual([])
    expect(rejectQueue.isRunning()).toBe(false)

    // Synchronous throw in runRebuild reports to onError, resets isRunning(), and allows recovery.
    const syncTimers = createFakeTimers()
    let syncAttempt = 0
    const syncErrors = []
    const syncQueue = createRebuildQueue(
      () => {
        syncAttempt += 1
        if (syncAttempt === 1)
          throw new Error('sync boom')
        return Promise.resolve()
      },
      err => syncErrors.push(err.message),
      10,
      syncTimers,
    )
    syncQueue.schedule()
    syncTimers.flushAll()
    await syncQueue.waitForIdle()
    expect(syncErrors).toEqual(['sync boom'])
    expect(syncQueue.isRunning()).toBe(false)
    syncQueue.schedule()
    syncTimers.flushAll()
    await syncQueue.waitForIdle()
    expect(syncAttempt).toBe(2)
    expect(syncQueue.isRunning()).toBe(false)

    // Multiple concurrent waitForIdle() callers all resolve once the in-flight run completes.
    const multiTimers = createFakeTimers()
    let releaseMulti
    const multiGate = new Promise((resolve) => {
      releaseMulti = resolve
    })
    let markMultiStarted
    const multiStarted = new Promise((resolve) => {
      markMultiStarted = resolve
    })
    const multiQueue = createRebuildQueue(
      async () => {
        markMultiStarted()
        await multiGate
      },
      () => {},
      10,
      multiTimers,
    )
    multiQueue.schedule()
    multiTimers.flushAll()
    await multiStarted
    const resolvedFlags = [false, false, false]
    const waiters = resolvedFlags.map((_, index) => multiQueue.waitForIdle().then(() => {
      resolvedFlags[index] = true
    }))
    await flushMicrotasks()
    expect(resolvedFlags).toEqual([false, false, false])
    releaseMulti()
    await Promise.all(waiters)
    expect(resolvedFlags).toEqual([true, true, true])
  })

  it('logs rebuild child error, non-zero exit, signal exit, and non-Error values, then recovers on the next edit', async () => {
    const fixture = startDevSiteFixture(scratch)
    const siteContentListener = fixture.listenersByDir.get(join(fixture.root, 'site/content'))

    // 1. Rebuild child emits an Error object.
    siteContentListener('change', 'docs/page.md')
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(1)
    fixture.rebuildChildren[0].emit('error', new Error('spawn ENOENT'))
    await flushMicrotasks()

    // 2. Rebuild child exits with non-zero code 1.
    siteContentListener('change', 'docs/page.md')
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(2)
    fixture.rebuildChildren[1].emit('close', 1, null)
    await flushMicrotasks()

    // 3. Rebuild child terminates by signal SIGKILL.
    siteContentListener('change', 'docs/page.md')
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(3)
    fixture.rebuildChildren[2].emit('close', null, 'SIGKILL')
    await flushMicrotasks()

    // 4. Rebuild child emits a non-Error string.
    siteContentListener('change', 'docs/page.md')
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(4)
    fixture.rebuildChildren[3].emit('error', 'spawn EACCES')
    await flushMicrotasks()

    // 5. Next edit still launches rebuild #5 and succeeds cleanly.
    siteContentListener('change', 'docs/page.md')
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(5)
    fixture.rebuildChildren[4].emit('close', 0, null)
    await flushMicrotasks()

    expect(fixture.loggedErrors).toEqual([
      '[dev-site] Diagram rebuild failed: spawn ENOENT',
      '[dev-site] Diagram rebuild failed: prepare-site-diagrams exited with code 1',
      '[dev-site] Diagram rebuild failed: prepare-site-diagrams exited with signal SIGKILL',
      '[dev-site] Diagram rebuild failed: spawn EACCES',
    ])

    fixture.hugoChild.emit('close', 0, null)
    expect(await fixture.exitPromise).toBe(0)
  })

  it('tears down watchers, in-flight rebuilds, and signal listeners when Hugo emits error', async () => {
    const fixture = startDevSiteFixture(scratch)
    const siteContentListener = fixture.listenersByDir.get(join(fixture.root, 'site/content'))
    siteContentListener('change', 'docs/page.md')
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(1)

    const boom = new Error('hugo spawn failed')
    fixture.hugoChild.emit('error', boom)

    await expect(fixture.exitPromise).rejects.toThrow('hugo spawn failed')
    expect(fixture.closedWatchers).toEqual(fixture.watchedDirs.map(w => w.absDir))
    expect(fixture.rebuildChildren[0].killed).toEqual(['SIGTERM'])
    expect(fixture.fakeProcess.listenerCount('SIGINT')).toBe(0)
    expect(fixture.fakeProcess.listenerCount('SIGTERM')).toBe(0)
  })

  it('resolves Hugo close with (null, SIGKILL) to 128 and (null, null) to 0', async () => {
    const killedFixture = startDevSiteFixture(scratch)
    killedFixture.hugoChild.emit('close', null, 'SIGKILL')
    expect(await killedFixture.exitPromise).toBe(128)

    const cleanFixture = startDevSiteFixture(scratch)
    cleanFixture.hugoChild.emit('close', null, null)
    expect(await cleanFixture.exitPromise).toBe(0)
  })

  it('matches root single-file edits, normalizes Windows backslash filenames, suppresses post-shutdown watcher errors, and closes remaining watchers when one close() throws', async () => {
    const fixture = startDevSiteFixture(scratch)
    const rootListener = fixture.listenersByDir.get(fixture.root)
    const siteContentListener = fixture.listenersByDir.get(join(fixture.root, 'site/content'))
    const rootWatcher = fixture.watchersByDir.get(fixture.root)

    // Root '.' watcher ignores README.md and matches versions.env.
    rootListener('change', 'README.md')
    expect(fixture.timers.pendingCount()).toBe(0)
    rootListener('change', 'versions.env')
    expect(fixture.timers.pendingCount()).toBe(1)
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(1)
    fixture.rebuildChildren[0].emit('close', 0, null)
    await flushMicrotasks()

    // Windows backslash filename on site/content watcher matches and triggers rebuild #2.
    siteContentListener('change', 'docs\\page.md')
    expect(fixture.timers.pendingCount()).toBe(1)
    fixture.timers.flushAll()
    await flushMicrotasks()
    expect(fixture.rebuildChildren).toHaveLength(2)
    fixture.rebuildChildren[1].emit('close', 0, null)
    await flushMicrotasks()

    // Non-Error watcher error before shutdown formats cleanly.
    rootWatcher.emit('error', 'disk offline')
    expect(fixture.loggedErrors).toEqual([
      '[dev-site] File watcher error on .: disk offline',
    ])

    // Make the first watcher's close() throw and verify later watchers still close.
    const orderedDirs = fixture.watchedDirs.map(w => w.absDir)
    expect(orderedDirs.length).toBeGreaterThanOrEqual(2)
    fixture.watchersByDir.get(orderedDirs[0]).close = () => {
      throw new Error('EBADF')
    }

    fixture.hugoChild.emit('close', 0, null)
    expect(await fixture.exitPromise).toBe(0)
    expect(fixture.closedWatchers).toEqual(orderedDirs.slice(1))

    // Watcher error emitted after shutdown must not log.
    rootWatcher.emit('error', new Error('late watcher error'))
    expect(fixture.loggedErrors).toEqual([
      '[dev-site] File watcher error on .: disk offline',
    ])
  })
})
