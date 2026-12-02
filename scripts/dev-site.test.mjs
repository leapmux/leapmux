import { EventEmitter } from 'node:events'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { createRebuildQueue, readDiagramWatchSpec, runDevSite } from './dev-site.mjs'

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
`

function makeFakeChild() {
  const child = new EventEmitter()
  child.killed = []
  child.kill = (sig = 'SIGTERM') => {
    child.killed.push(sig)
  }
  return child
}

function startDevSiteFixture(tempDirs) {
  const root = mkdtempSync(join(tmpdir(), 'leapmux-dev-site-run-'))
  tempDirs.push(root)
  const taskfilePath = join(root, 'Taskfile.yaml')
  writeFileSync(taskfilePath, FIXTURE_TASKFILE, 'utf8')
  mkdirSync(join(root, 'site/content'), { recursive: true })
  mkdirSync(join(root, 'frontend/src/site'), { recursive: true })
  // Intentionally omit `frontend/patches` to verify absent optional dirs are skipped cleanly.

  const watchedDirs = []
  const closedWatchers = []
  const listenersByDir = new Map()
  const watchFn = (absDir, opts, listener) => {
    watchedDirs.push({ absDir, recursive: opts.recursive })
    listenersByDir.set(absDir, listener)
    return {
      close: () => closedWatchers.push(absDir),
    }
  }

  const hugoChild = makeFakeChild()
  const rebuildChildren = []
  const rebuildWaiters = []
  const spawnFn = (cmd) => {
    if (cmd === 'go')
      return hugoChild
    const child = makeFakeChild()
    rebuildChildren.push(child)
    while (rebuildWaiters.length > 0)
      rebuildWaiters.shift()(child)
    return child
  }

  const waitForNextRebuild = () => new Promise((resolve) => {
    rebuildWaiters.push(resolve)
  })

  const fakeProcess = new EventEmitter()
  const loggedErrors = []

  const exitPromise = runDevSite({
    repoRoot: root,
    taskfilePath,
    debounceMs: 10,
    watchFn,
    spawnFn,
    processRef: fakeProcess,
    logger: {
      error: msg => loggedErrors.push(msg),
    },
  })

  return {
    root,
    watchedDirs,
    closedWatchers,
    listenersByDir,
    hugoChild,
    rebuildChildren,
    fakeProcess,
    loggedErrors,
    exitPromise,
    waitForNextRebuild,
  }
}

describe('dev-site', () => {
  const tempDirs = []

  afterEach(() => {
    while (tempDirs.length > 0)
      rmSync(tempDirs.pop(), { recursive: true, force: true })
  })

  it('derives non-recursive root watches for single files, recursive watches for ** globs, and filters generated/ and *.test.* paths', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-dev-site-spec-'))
    tempDirs.push(dir)
    const taskfilePath = join(dir, 'Taskfile.yaml')
    writeFileSync(taskfilePath, FIXTURE_TASKFILE, 'utf8')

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
    )

    // Burst before first run starts -> coalesced into run #1.
    queue.schedule()
    queue.schedule()
    queue.schedule()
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
    )
    stopQueue.schedule()
    await blockedStarted
    expect(postStopRuns).toBe(1)
    stopQueue.schedule() // marks pending = true while running = true
    stopQueue.stop()
    releaseBlocked()
    await stopQueue.waitForIdle()
    await new Promise(resolve => setTimeout(resolve, 20))
    expect(postStopRuns).toBe(1)
  })

  it('skips absent optional directories without ENOENT and tears down watchers and in-flight children on SIGINT', async () => {
    const {
      root,
      watchedDirs,
      closedWatchers,
      listenersByDir,
      hugoChild,
      rebuildChildren,
      fakeProcess,
      loggedErrors,
      exitPromise,
      waitForNextRebuild,
    } = startDevSiteFixture(tempDirs)

    // Absent frontend/patches was skipped; existing dirs were watched with expected recursion.
    expect(watchedDirs.some(w => w.absDir === join(root, 'frontend/patches'))).toBe(false)
    expect(watchedDirs.some(w => w.absDir === root && w.recursive === false)).toBe(true)
    expect(watchedDirs.some(w => w.absDir === join(root, 'site/content') && w.recursive === true)).toBe(true)
    expect(fakeProcess.listenerCount('SIGINT')).toBe(1)
    expect(fakeProcess.listenerCount('SIGTERM')).toBe(1)

    // Emit an ignored test file edit on its own and confirm debounce elapses with zero rebuilds.
    const siteContentListener = listenersByDir.get(join(root, 'site/content'))
    const siteWidgetListener = listenersByDir.get(join(root, 'frontend/src/site'))
    siteWidgetListener('change', 'mermaidCard.test.ts')
    await new Promise(resolve => setTimeout(resolve, 30))
    expect(rebuildChildren).toHaveLength(0)

    // Emit a matching content edit to launch a rebuild subprocess.
    const firstRebuild = waitForNextRebuild()
    siteContentListener('change', 'docs/page.md')
    await firstRebuild
    expect(rebuildChildren).toHaveLength(1)

    // Queue another edit while rebuild #1 is in flight, then send SIGINT.
    siteContentListener('change', 'docs/page.md')
    fakeProcess.emit('SIGINT')
    expect(closedWatchers).toEqual(watchedDirs.map(w => w.absDir))
    expect(rebuildChildren[0].killed).toEqual(['SIGTERM'])
    expect(hugoChild.killed).toEqual(['SIGINT'])
    expect(fakeProcess.listenerCount('SIGINT')).toBe(0)
    expect(fakeProcess.listenerCount('SIGTERM')).toBe(0)

    // Closing rebuild #1 after shutdown must not spawn rebuild #2.
    rebuildChildren[0].emit('close', null, 'SIGTERM')
    await new Promise(resolve => setTimeout(resolve, 25))
    expect(rebuildChildren).toHaveLength(1)
    expect(loggedErrors).toEqual([])

    hugoChild.emit('close', 0, null)
    const exitCode = await exitPromise
    expect(exitCode).toBe(0)
  })

  it('tears down watchers and in-flight rebuilds and returns Hugo exit code when Hugo exits on its own', async () => {
    const {
      root,
      watchedDirs,
      closedWatchers,
      listenersByDir,
      hugoChild,
      rebuildChildren,
      fakeProcess,
      loggedErrors,
      exitPromise,
      waitForNextRebuild,
    } = startDevSiteFixture(tempDirs)

    const siteContentListener = listenersByDir.get(join(root, 'site/content'))
    const firstRebuild = waitForNextRebuild()
    siteContentListener('change', 'docs/page.md')
    await firstRebuild
    expect(rebuildChildren).toHaveLength(1)

    // Queue a second edit so the rebuild queue has both running and pending set.
    siteContentListener('change', 'docs/page.md')

    // Hugo exits on its own without SIGINT or SIGTERM.
    hugoChild.emit('close', 2, null)
    const exitCode = await exitPromise
    expect(exitCode).toBe(2)
    expect(closedWatchers).toEqual(watchedDirs.map(w => w.absDir))
    expect(rebuildChildren[0].killed).toEqual(['SIGTERM'])
    expect(hugoChild.killed).toEqual([])
    expect(fakeProcess.listenerCount('SIGINT')).toBe(0)
    expect(fakeProcess.listenerCount('SIGTERM')).toBe(0)

    // Closing rebuild #1 after Hugo exits must not launch the pending rebuild.
    rebuildChildren[0].emit('close', null, 'SIGTERM')
    await new Promise(resolve => setTimeout(resolve, 25))
    expect(rebuildChildren).toHaveLength(1)
    expect(loggedErrors).toEqual([])
  })

  it('tears down watchers and in-flight rebuilds and forwards SIGTERM to Hugo', async () => {
    const {
      root,
      watchedDirs,
      closedWatchers,
      listenersByDir,
      hugoChild,
      rebuildChildren,
      fakeProcess,
      loggedErrors,
      exitPromise,
      waitForNextRebuild,
    } = startDevSiteFixture(tempDirs)

    const siteContentListener = listenersByDir.get(join(root, 'site/content'))
    const firstRebuild = waitForNextRebuild()
    siteContentListener('change', 'docs/page.md')
    await firstRebuild
    expect(rebuildChildren).toHaveLength(1)

    // Queue a second edit so the rebuild queue has both running and pending set.
    siteContentListener('change', 'docs/page.md')
    fakeProcess.emit('SIGTERM')
    expect(closedWatchers).toEqual(watchedDirs.map(w => w.absDir))
    expect(rebuildChildren[0].killed).toEqual(['SIGTERM'])
    expect(hugoChild.killed).toEqual(['SIGTERM'])
    expect(fakeProcess.listenerCount('SIGINT')).toBe(0)
    expect(fakeProcess.listenerCount('SIGTERM')).toBe(0)

    // Closing rebuild #1 after SIGTERM must not spawn a follow-up rebuild.
    rebuildChildren[0].emit('close', null, 'SIGTERM')
    await new Promise(resolve => setTimeout(resolve, 25))
    expect(rebuildChildren).toHaveLength(1)
    expect(loggedErrors).toEqual([])

    hugoChild.emit('close', 0, null)
    const exitCode = await exitPromise
    expect(exitCode).toBe(0)
  })
})
