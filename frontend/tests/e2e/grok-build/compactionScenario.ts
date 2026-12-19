import type { NativeCompactionOptions } from '../helpers/manualCompaction'

/**
 * The native compaction of Grok Build. Its summarizer request falls through to the fallback, which answers the summary.
 * Grok Build 2.0.15 opens that request with this system prompt, and offers no tool in it.
 */
export const GROK_COMPACTION: NativeCompactionOptions = {
  summary: { route: 'fallback', requestMarker: 'You are an intelligent assistant, tasked with summarizing the following conversation' },
}
