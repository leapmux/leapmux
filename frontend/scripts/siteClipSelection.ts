/**
 * The clips of the site media generator (generate-site-media.ts), and the choice of a
 * clips-only run. `DOCS_CLIPS_ONLY=1` records the clips only, and `DOCS_CLIPS_FILTER` lists the
 * keys of the clips to record, separated by commas. An empty filter records every clip.
 */

/** The key of each clip, in the order of a full run. */
export const CLIP_KEYS = [
  'team',
  'review',
  'tiling',
  'workers',
  'queue',
  'navigation',
  'browser',
  'usage',
  'phone',
] as const

export type ClipKey = typeof CLIP_KEYS[number]

/**
 * The clips that a clips-only run records, in the order of CLIP_KEYS. The run calls this before it
 * starts any process, and an unknown key fails it there: a run that records nothing otherwise reports
 * success.
 */
export function selectedClipKeys(filter: string | undefined): ClipKey[] {
  const requested = (filter ?? '')
    .split(',')
    .map(key => key.trim().toLowerCase())
    .filter(key => key !== '')
  const known: readonly string[] = CLIP_KEYS
  const unknown = requested.filter(key => !known.includes(key))
  if (unknown.length > 0)
    throw new Error(`DOCS_CLIPS_FILTER lists the unknown clips ${unknown.join(', ')}. The clips are ${CLIP_KEYS.join(', ')}.`)
  return requested.length === 0
    ? [...CLIP_KEYS]
    : CLIP_KEYS.filter(key => requested.includes(key))
}
