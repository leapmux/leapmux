import { bootstrapModuleWorker } from './workerBootstrap'

/**
 * Thin module-worker entry for the isolated HTML artifact preview.
 *
 * Dynamically imports `artifactHtmlWorkerMain.ts` so `artifactHtmlGuest.ts`
 * imports shared protocol/type-guard helpers from that chunk rather than back
 * from this worker entry URL (avoiding WebKit Bug #324459 double evaluation).
 */
void bootstrapModuleWorker(() => import('./artifactHtmlWorkerMain'))
