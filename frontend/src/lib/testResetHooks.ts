// Lightweight registry for test-only state reset hooks so `vitest.setup.ts`
// only runs teardown for stores that a test file actually imported, avoiding
// eager loading of theme catalogs and worker loaders in every DOM test isolate.

export type TestResetPhase = 'beforeWorkers' | 'afterWorkers'

const beforeWorkerHooks = new Set<() => void>()
const afterWorkerHooks = new Set<() => void>()

export function registerTestResetHook(hook: () => void, phase: TestResetPhase = 'afterWorkers'): () => void {
  const bucket = phase === 'beforeWorkers'
    ? beforeWorkerHooks
    : afterWorkerHooks
  bucket.add(hook)
  return () => {
    bucket.delete(hook)
  }
}

export function runTestResetHooks(phase: TestResetPhase): void {
  const bucket = phase === 'beforeWorkers'
    ? beforeWorkerHooks
    : afterWorkerHooks
  for (const hook of bucket)
    hook()
}
