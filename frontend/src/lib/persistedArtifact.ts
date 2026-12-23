import type { ArtifactNamespace } from './renderArtifactStore'
import { storageAccountId } from './browserStorage'
import { getArtifact, isArtifactStoreAvailable, putArtifact, RENDER_ARTIFACT_CACHE_VERSION } from './renderArtifactStore'
import { syntaxThemeKey } from './syntaxThemeState'

/**
 * A reload warm-start cache for worker-rendered artifacts whose output carries
 * baked environment state — tokenized code rows (`tok`, syntax theme), rendered
 * Markdown bodies (`md`, syntax theme), and laid-out Mermaid SVGs (`mmd`,
 * diagram font stacks and optional Gantt calendar day).
 *
 * The one rule this exists to make structural is: READ THE NAMESPACE AT
 * DISPATCH, AND PASS IT TO THE WRITE. `write` therefore takes an `ns` rather
 * than calling `ns()` itself. A writer runs from a worker reply, by which time
 * the user may have changed theme or fonts — reading the live key there would
 * file old output under the new key's namespace, where the next session would
 * read it back as valid and paint stale colours or misaligned diagram layout
 * for as long as the artifact lived.
 *
 * `read` uses the LIVE namespace, which is correct and is the asymmetry: a read
 * wants the artifacts of the settings showing now. It also RE-CHECKS that
 * namespace when the lookup resolves, and answers a miss when it moved. The
 * store round trip is asynchronous, so the user can switch theme or fonts
 * inside it, and the value that comes back then belongs to settings nobody is
 * showing. Every consumer feeds that value to a cache keyed on the source (and
 * optional suffix), so the staleness check lives once here rather than in each
 * caller.
 */
export interface PersistedArtifact<S, R> {
  /**
   * The namespace for the account and the key that are live NOW (plus optional
   * per-call suffix), or undefined before an account is known. Capture at dispatch.
   */
  ns: (suffix?: string) => ArtifactNamespace | undefined
  /**
   * Look up an artifact. Returns undefined SYNCHRONOUSLY when the store cannot
   * serve here (no indexedDB, no account, oversized source), so a caller keeps its
   * same-frame dispatch timing rather than paying an async hop for nothing.
   *
   * It answers a MISS when the namespace moved while the lookup was in flight,
   * so a caller may treat whatever it resolves to as belonging to the key
   * that is live now.
   */
  read: (source: string, suffix?: string) => Promise<R | undefined> | undefined
  /** Store an artifact under the namespace its value was produced for. Undefined stores nothing. */
  write: (ns: ArtifactNamespace | undefined, source: string, value: S) => void
}

export interface PersistedArtifactOptions<S, R> {
  /** Short namespace prefix, e.g. `tok`, `md`, or `mmd`. */
  prefix: string
  /** One pathological body must not dominate the store: the key embeds the source. */
  maxSourceLength: number
  /** Key folded into the namespace after version; defaults to `syntaxThemeKey`. */
  namespaceKey?: () => string
  /** Narrow whatever the store returned; anything else is treated as a miss. */
  isValid: (stored: unknown) => stored is S
  /** Map a valid stored value to what the caller wants, or undefined to miss. */
  decode: (stored: S) => R | undefined
}

export function createPersistedArtifact<S, R>(
  opts: PersistedArtifactOptions<S, R>,
): PersistedArtifact<S, R> {
  // The namespace carries the account, because the artifacts hold its text.
  // Its name folds in the cache version AND the live key (and optional
  // per-call suffix): a persisted artifact outlives the bundle that produced
  // it, so a wire-shape or key change must ORPHAN the old entries rather than
  // serve them. Orphaned entries are never looked up again and the store's TTL
  // sweep collects them, so nothing has to delete them.
  const baseKey = opts.namespaceKey ?? syntaxThemeKey
  const ns = (suffix?: string): ArtifactNamespace | undefined => {
    const account = storageAccountId()
    if (account === null)
      return undefined
    return {
      account,
      name: `${opts.prefix}@${RENDER_ARTIFACT_CACHE_VERSION}|${baseKey()}${suffix
        ? `|${suffix}`
        : ''}`,
    }
  }

  return {
    ns,
    read: (source, suffix) => {
      if (!isArtifactStoreAvailable() || source.length > opts.maxSourceLength)
        return undefined
      // The namespace this lookup asks under, held so the answer can be tested
      // against the one that is live when it arrives.
      const asked = ns(suffix)
      if (asked === undefined)
        return undefined
      return getArtifact<unknown>(asked, source).then((stored) => {
        // The account or the key moved during the round trip. This value carries
        // the abandoned one's output, so it is a miss: the caller re-derives under
        // the key that is live now.
        const live = ns(suffix)
        if (live?.account !== asked.account || live.name !== asked.name)
          return undefined
        if (!opts.isValid(stored))
          return undefined
        return opts.decode(stored)
      })
    },
    write: (namespace, source, value) => {
      if (namespace === undefined || !isArtifactStoreAvailable() || source.length > opts.maxSourceLength)
        return
      void putArtifact(namespace, source, value)
    },
  }
}
