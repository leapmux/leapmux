import { bootstrapModuleWorker } from './workerBootstrap'

/**
 * Thin module-worker entry for Mermaid diagram rendering.
 *
 * Dynamically imports `mermaidWorkerMain.ts` so `pele/lazy`'s diagram chunks
 * import shared runtime helpers from that chunk rather than back from this
 * worker entry URL (avoiding WebKit Bug #324459 double evaluation).
 */
void bootstrapModuleWorker(() => import('./mermaidWorkerMain'))
