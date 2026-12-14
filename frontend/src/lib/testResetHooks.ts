// Lightweight registry for test-only state reset hooks so `vitest.setup.ts`
// only runs teardown for stores that a test file actually imported, avoiding
// eager loading of theme catalogs and worker loaders in every DOM test isolate.

export type TestResetPhase = 'beforeWorkers' | 'afterWorkers' | 'afterStorageAccount'

const beforeWorkerHooks = new Set<() => void>()
const afterWorkerHooks = new Set<() => void>()
const afterStorageAccountHooks = new Set<() => void>()

function hooksForPhase(phase: TestResetPhase): Set<() => void> {
  if (phase === 'beforeWorkers')
    return beforeWorkerHooks
  if (phase === 'afterStorageAccount')
    return afterStorageAccountHooks
  return afterWorkerHooks
}

export function registerTestResetHook(hook: () => void, phase: TestResetPhase = 'afterWorkers'): () => void {
  const bucket = hooksForPhase(phase)
  bucket.add(hook)
  return () => {
    bucket.delete(hook)
  }
}

export function runTestResetHooks(phase: TestResetPhase): void {
  for (const hook of hooksForPhase(phase))
    hook()
}
