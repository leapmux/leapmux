// Filesystem path helpers use an explicit platform or inspect the path prefix.
// A drive letter or Universal Naming Convention (UNC) prefix selects Windows. Other prefixes select POSIX.
// Pass the worker platform when the caller knows it.

export type PathFlavor = 'win32' | 'posix'

const DRIVE_LETTER_RE = /^[A-Z]:[\\/]/i
const DRIVE_PREFIX_RE = /^[A-Z]:/i
const SEP_SPLIT_RE = /[\\/]+/
const LEADING_SEP_RE = /^[\\/]+/
const LEADING_POSIX_SEP_RE = /^\/+/
const TRAILING_SEP_RE = /[\\/]+$/
const TRAILING_POSIX_SEP_RE = /\/+$/
const FWD_SLASH_G = /\//g
const BACK_SLASH_G = /\\/g
const PERCENT_RUN_RE = /(?:%[0-9A-F]{2})+/gi

function isSep(ch: string | undefined): boolean {
  return ch === '\\' || ch === '/'
}

function stripLeadingSep(p: string, flavor: PathFlavor): string {
  return p.replace(flavor === 'win32'
    ? LEADING_SEP_RE
    : LEADING_POSIX_SEP_RE, '')
}

// Remove every trailing separator for the flavor: both `/` and `\` on win32
// (since a user can type `C:/Users`), and only `/` on posix (where `\` is a
// legal filename character).
function stripTrailingSep(p: string, flavor: PathFlavor): string {
  return p.replace(flavor === 'win32'
    ? TRAILING_SEP_RE
    : TRAILING_POSIX_SEP_RE, '')
}

// Parse a \\server\share prefix. Returns the normalized `\\server\share`
// volume and the remainder, or null if the input isn't a well-formed UNC.
function parseUncHead(p: string): { volume: string, rest: string } | null {
  if (!p.startsWith('\\\\'))
    return null
  const n = p.length
  let i = 2
  while (i < n && !isSep(p[i])) i++
  if (i === 2 || i === n)
    return null
  const server = p.slice(2, i)
  i++
  const shareStart = i
  while (i < n && !isSep(p[i])) i++
  if (i === shareStart)
    return null
  return {
    volume: `\\\\${server}\\${p.slice(shareStart, i)}`,
    rest: p.slice(i),
  }
}

// Split a rooted win32 volume (`C:` followed by a separator, or `\\server\share`)
// from the remainder of `p`. Returns an empty volume when `p` has no rooted volume.
function splitWin32Volume(p: string): { volume: string, rest: string } {
  if (DRIVE_LETTER_RE.test(p)) {
    return {
      volume: p.slice(0, 2),
      rest: p.slice(2),
    }
  }
  const unc = parseUncHead(p)
  if (unc)
    return unc
  return { volume: '', rest: p }
}

// The win32 volume of `p` (`C:` or `\\server\share`), WITHOUT a trailing
// separator, or '' when the path has none. Private on purpose: a volume alone
// is not a directory, and `filesystemRoot` is the answer callers want.
function extractVolume(p: string): string {
  return splitWin32Volume(p).volume
}

export function detectFlavor(p: string): PathFlavor {
  if (!p)
    return 'posix'
  if (p.startsWith('\\') || DRIVE_LETTER_RE.test(p))
    return 'win32'
  return 'posix'
}

/** Map a worker's reported OS (e.g. "windows", "linux") to a flavor. */
export function flavorFromOs(os?: string): PathFlavor {
  return os?.toLowerCase() === 'windows'
    ? 'win32'
    : 'posix'
}

function flavorOf(p: string, flavor?: PathFlavor): PathFlavor {
  return flavor ?? detectFlavor(p)
}

/** Native separator for the given flavor. */
export function sep(flavor: PathFlavor): string {
  return flavor === 'win32'
    ? '\\'
    : '/'
}

// Index of the last separator in `p`. On posix only `/` counts; on win32
// either `/` or `\` is accepted. Returns -1 when there's no separator.
export function lastSepIndex(p: string, flavor: PathFlavor): number {
  return flavor === 'win32'
    ? Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
    : p.lastIndexOf('/')
}

// Strip everything from the last occurrence of `separator` onward. Returns
// '' at or above the root. Distinct from `parentDirectory`: this strips a
// trailing separator in place (`foo/` → `foo`), where `parentDirectory`
// treats the trailing sep as part of the segment and goes up a level
// (`foo/` → root).
export function trimLastSegment(p: string, separator: string): string {
  const i = p.lastIndexOf(separator)
  return i <= 0
    ? ''
    : p.substring(0, i)
}

// POSIX: starts with /
// Win32: drive-letter (C:\, C:/), UNC (\\server\share), rooted (\foo or /foo)
export function isAbsolute(p: string, flavor?: PathFlavor): boolean {
  const f = flavorOf(p, flavor)
  if (f === 'win32')
    return p.startsWith('\\') || p.startsWith('/') || DRIVE_LETTER_RE.test(p)
  return p.startsWith('/')
}

/**
 * Return the filesystem root, or undefined for a path without an absolute volume.
 *
 *   filesystemRoot('/etc/hosts', 'posix')        -> '/'
 *   filesystemRoot('C:/Users/a', 'win32')        -> 'C:\\'
 *   filesystemRoot('\\\\srv\\share\\x', 'win32') -> '\\\\srv\\share\\'
 *   filesystemRoot('proj/src', 'posix')          -> undefined
 *   filesystemRoot('\\rooted', 'win32')          -> undefined
 *
 * The result ends with the platform separator. The worker's ListDirectory requires this form.
 * `C:` selects the current directory on drive C. It does not identify the drive root.
 * A Windows path without a volume depends on the worker's current drive.
 * The browser cannot select that drive. Callers use their fallback.
 */
export function filesystemRoot(p: string, flavor?: PathFlavor): string | undefined {
  if (!p)
    return undefined
  const f = flavorOf(p, flavor)
  if (f === 'posix') {
    return p.startsWith('/')
      ? '/'
      : undefined
  }
  const volume = extractVolume(p)
  return volume
    ? `${volume}${sep(f)}`
    : undefined
}

/**
 * Classify a displayed filesystem path without changing its spelling.
 * This check proves no file existence or access permission.
 * A native producer can permit relative paths explicitly.
 */
export function isFilesystemPath(value: unknown, allowRelative = false): value is string {
  if (typeof value !== 'string' || !value.trim() || value.includes('\0'))
    return false
  // A drive letter followed by a separator identifies a Windows path, not a URI scheme.
  if (DRIVE_LETTER_RE.test(value))
    return true
  if (/^[A-Za-z][A-Za-z0-9+.-]*:/u.test(value))
    return false
  return filesystemRoot(value) !== undefined || allowRelative
}

/**
 * Detect a filesystem root across its valid native spellings.
 *
 *   isFilesystemRoot('/', 'posix')            -> true
 *   isFilesystemRoot('//', 'posix')           -> true
 *   isFilesystemRoot('C:/', 'win32')          -> true
 *   isFilesystemRoot('\\\\srv\\share', 'win32') -> true
 *   isFilesystemRoot('C:', 'win32')           -> false
 *   isFilesystemRoot('/home', 'posix')        -> false
 *
 * `split` removes empty segments. A root has no segments below its volume.
 * Comparing only with filesystemRoot misses valid separator variants.
 * The tree uses this check for root labels. "Copy relative path" rejects a root as its base.
 * `C:` stays relative to the current directory on drive C. filesystemRoot returns undefined for it.
 */
export function isFilesystemRoot(p: string, flavor?: PathFlavor): boolean {
  if (!p)
    return false
  const f = flavorOf(p, flavor)
  const root = filesystemRoot(p, f)
  if (root === undefined)
    return false
  return split(p, f).length === split(root, f).length
}

// Split a path into non-empty components. On Win32 the volume (`C:` or
// `\\srv\share`) is emitted as a single leading segment.
export function split(p: string, flavor?: PathFlavor): string[] {
  if (!p)
    return []
  const f = flavorOf(p, flavor)
  if (f === 'win32') {
    const { volume, rest } = splitWin32Volume(p)
    const parts = rest.split(SEP_SPLIT_RE).filter(Boolean)
    return volume
      ? [volume, ...parts]
      : parts
  }
  return p.split('/').filter(Boolean)
}

/** Decode a contiguous run of `%XX` sequences, preserving invalid bytes without aborting valid neighbors. */
function decodePercentRun(run: string): string {
  try {
    return decodeURIComponent(run)
  }
  catch {
    let out = ''
    let i = 0
    while (i < run.length) {
      let decoded: string | undefined
      for (let bytes = Math.min(4, (run.length - i) / 3); bytes >= 1; bytes--) {
        const slice = run.slice(i, i + bytes * 3)
        try {
          decoded = decodeURIComponent(slice)
          i += bytes * 3
          break
        }
        catch {}
      }
      if (decoded !== undefined) {
        out += decoded
      }
      else {
        out += run.slice(i, i + 3)
        i += 3
      }
    }
    return out
  }
}

/** Percent-decode valid escape sequences in `value`, leaving malformed `%` sequences intact. */
export function safeDecodeURIComponent(value: string): string {
  if (!value.includes('%'))
    return value
  return value.replace(PERCENT_RUN_RE, decodePercentRun)
}

/** Decode a file URI for the worker's platform, independent of the browser's platform. */
export function fileUriToPath(uri: string): string | undefined {
  if (!/^file:\/\//i.test(uri))
    return undefined
  try {
    const url = new URL(uri)
    if (url.protocol !== 'file:')
      return undefined
    const path = safeDecodeURIComponent(url.pathname)
    const host = safeDecodeURIComponent(url.host)
    if (!path || path.includes('\0') || host.includes('\0'))
      return undefined
    return host
      ? `//${host}${path}`
      : /^\/[a-z]:/i.test(path)
        ? path.slice(1)
        : path
  }
  catch {
    return undefined
  }
}

export function join(parts: string[], flavor?: PathFlavor): string {
  const filtered = parts.filter(p => p !== undefined && p !== null && p !== '')
  const first = filtered[0]
  if (first === undefined)
    return ''
  const f = flavorOf(first, flavor)
  const s = sep(f)
  // A first element that is NOTHING BUT separators is a filesystem root: `/`,
  // and win32's volume-less `\`. It becomes a prefix rather than an element,
  // because the loop below strips the trailing separator from every element
  // but the last -- which empties a root and drops it, so `join(['/', 'home'])`
  // answered `'home'`. Every path built from a POSIX root then came out
  // RELATIVE, which is how a tree rooted at `/` lost its git decorations.
  // Win32 hides the defect: `C:\` strips to `C:`, which still identifies the
  // drive.
  const rooted = stripTrailingSep(first, f) === ''
  const out: string[] = []
  for (let i = rooted ? 1 : 0; i < filtered.length; i++) {
    let piece = filtered[i]
    if (piece === undefined)
      continue
    if (i > 0)
      piece = stripLeadingSep(piece, f)
    if (i < filtered.length - 1)
      piece = stripTrailingSep(piece, f)
    if (piece !== '')
      out.push(piece)
  }
  let joined = out.join(s)
  if (f === 'win32')
    joined = joined.replace(FWD_SLASH_G, '\\')
  // One separator, never two: the root supplies it, so the elements must not.
  return rooted
    ? `${s}${joined}`
    : joined
}

/**
 * Normalize separators for the platform flavor and collapse `.` and `..`
 * segments. Clamps `..` at filesystem roots, preserves leading `..` on
 * relative paths, and keeps trailing separators only on filesystem roots.
 */
export function cleanPath(p: string, flavor?: PathFlavor): string {
  if (!p)
    return ''
  const f = flavorOf(p, flavor)
  const s = sep(f)

  let volume = ''
  let rooted = false
  let rest = p

  if (f === 'win32') {
    const normalized = normalizeSeparators(p, 'win32')
    const splitVol = splitWin32Volume(normalized)
    if (splitVol.volume) {
      volume = splitVol.volume
      rooted = true
      rest = splitVol.rest
    }
    else if (DRIVE_PREFIX_RE.test(normalized)) {
      volume = normalized.slice(0, 2)
      rest = normalized.slice(2)
    }
    else {
      rooted = normalized.startsWith('\\')
      rest = normalized
    }
  }
  else {
    rooted = p.startsWith('/')
  }

  const rawSegments = f === 'win32'
    ? rest.split(SEP_SPLIT_RE)
    : rest.split('/')
  const stack: string[] = []
  for (const segment of rawSegments) {
    if (segment === '' || segment === '.')
      continue
    if (segment === '..') {
      if (stack.length > 0 && stack[stack.length - 1] !== '..')
        stack.pop()
      else if (!rooted)
        stack.push('..')
      continue
    }
    stack.push(segment)
  }

  if (rooted) {
    return stack.length === 0
      ? `${volume}${s}`
      : `${volume}${s}${stack.join(s)}`
  }
  const rel = stack.length === 0
    ? '.'
    : stack.join(s)
  return `${volume}${rel}`
}

/**
 * Resolve `target` against `baseDir` and clean `.` / `..` segments.
 *
 * - An absolute target with a volume (or any POSIX `/...`) resolves independently of `baseDir`.
 * - A volume-less rooted Win32 target (`/foo` or `\foo`) inherits `baseDir`'s filesystem root when present.
 * - A relative target joins onto `baseDir` before cleaning.
 */
export function resolvePath(baseDir: string, target: string, flavor?: PathFlavor): string {
  const inferred = baseDir
    ? detectFlavor(baseDir)
    : detectFlavor(target)
  const f = flavor ?? inferred
  if (!target) {
    return baseDir
      ? cleanPath(baseDir, f)
      : ''
  }

  if (f === 'win32') {
    const normTarget = normalizeSeparators(target, 'win32')
    if (filesystemRoot(normTarget, 'win32') !== undefined)
      return cleanPath(normTarget, 'win32')
    if (isAbsolute(normTarget, 'win32')) {
      const root = baseDir
        ? filesystemRoot(normalizeSeparators(baseDir, 'win32'), 'win32')
        : undefined
      if (root !== undefined)
        return cleanPath(`${root}${normTarget.replace(LEADING_SEP_RE, '')}`, 'win32')
      return cleanPath(normTarget, 'win32')
    }
    return baseDir
      ? cleanPath(join([baseDir, normTarget], 'win32'), 'win32')
      : cleanPath(normTarget, 'win32')
  }

  if (isAbsolute(target, 'posix'))
    return cleanPath(target, 'posix')
  return baseDir
    ? cleanPath(`${baseDir}/${target}`, 'posix')
    : cleanPath(target, 'posix')
}

// Parent directory of `p`. For a root, returns the root itself.
export function parentDirectory(p: string, flavor?: PathFlavor): string {
  if (!p)
    return ''
  const f = flavorOf(p, flavor)
  if (f === 'posix') {
    const i = lastSepIndex(p, f)
    return i <= 0
      ? '/'
      : p.substring(0, i)
  }
  // Fall back to segment-aware logic for Win32 volume handling.
  const parts = split(p, f)
  const s = sep(f)
  if (parts.length <= 1) {
    return parts.length === 1
      ? `${parts[0]}${s}`
      : p
  }
  const [volume, ...rest] = parts
  if (rest.length === 1)
    return `${volume}${s}`
  return `${volume}${s}${rest.slice(0, -1).join(s)}`
}

/**
 * Lowercase file extension (without the leading dot), or empty string
 * if the last path component has none. Accepts both POSIX and Windows
 * separators without needing a flavor — extensions are universally
 * defined by the last dot inside the final path segment.
 *
 * Examples:
 *   extname('photo.PNG')       → 'png'
 *   extname('archive.tar.gz')  → 'gz'
 *   extname('/etc/hosts')      → ''
 *   extname('.gitignore')      → 'gitignore'
 *   extname('dir.zip/file')    → ''   (dot before last separator)
 */
export function extname(p: string): string {
  const dot = p.lastIndexOf('.')
  if (dot < 0)
    return ''
  const sep = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
  if (dot <= sep)
    return ''
  return p.substring(dot + 1).toLowerCase()
}

// Last component of the path, or empty string if none.
export function basename(p: string, flavor?: PathFlavor): string {
  if (!p)
    return ''
  const f = flavorOf(p, flavor)
  const i = lastSepIndex(p, f)
  // Strip any leading volume to avoid returning 'C:' as a basename.
  const tail = i < 0
    ? p
    : p.substring(i + 1)
  if (tail)
    return tail
  // No tail after the last separator: fall back to segment-aware split so
  // `basename('C:\\')` returns the volume, `basename('/')` returns ''.
  const parts = split(p, f)
  return parts.length === 0
    ? ''
    : (parts[parts.length - 1] ?? '')
}

/**
 * Rewrite `p` with the flavor's own separator, where the flavor HAS a second
 * one.
 *
 * Win32 accepts both `/` and `\`, so a path a user typed as `C:/Users` and the
 * same path a worker reported as `C:\Users` must reduce to one spelling before
 * any comparison.
 *
 * POSIX returns `p` unchanged, and that is the RULE, not a shortcut. `\` is a
 * legal character in a POSIX file name, so `a\b` is ONE component, and a
 * rewrite to `a/b` makes it compare equal to the directory `a/b`. Use
 * `toPosixSeparators` where the target really is `/`: git reports its paths
 * that way whatever the host OS.
 */
export function normalizeSeparators(p: string, flavor: PathFlavor): string {
  return flavor === 'win32'
    ? p.replace(FWD_SLASH_G, '\\')
    : p
}

// Convert any flavor's separators to posix `/`. Useful for comparing against
// git-reported paths, which always use `/` regardless of host OS.
export function toPosixSeparators(p: string): string {
  return p.replace(BACK_SLASH_G, '/')
}

// Compare two path TEXTS under the flavor's case rules: case-insensitive on
// win32, byte-exact on posix.
//
// Text, not paths: it neither cleans nor normalizes separators, and callers
// apply it to a whole path, to one segment, and to a prefix slice. A caller
// that wants "the same directory" must normalize first. Deliberately NOT
// named `samePath`, because Go's `pathutil.SamePath` cleans both inputs and
// the shared name would mean two different things across the two languages.
export function pathEq(a: string, b: string, flavor: PathFlavor): boolean {
  return flavor === 'win32'
    ? a.toLowerCase() === b.toLowerCase()
    : a === b
}

// Returns '' when abs === base, the slice after `base + sep` when abs is
// strictly under base, or null otherwise. Separators are normalized for
// `flavor` first (forward slashes become `\` on win32; POSIX backslashes stay
// literal).
//
// A TRAILING SEPARATOR on `base` is tolerated and stripped, because a
// filesystem root is nothing but one (`/`, `C:\`, `\\srv\share\`). Without
// that, every path under a root answered null -- so a tree rooted at `/` found
// none of its own descendants.
export function relativeUnder(abs: string, base: string, flavor: PathFlavor): string | null {
  if (!abs)
    return null
  const absNorm = normalizeSeparators(abs, flavor)
  const baseNorm = normalizeSeparators(base, flavor)
  // A relative path is under no absolute base. The strip below is what makes
  // this necessary: it turns `C:\` into `C:`, and the equality test would then
  // report the drive-RELATIVE `C:` -- the current directory on drive C -- as
  // the drive's root. Every other spelling survives the strip unchanged.
  if (isAbsolute(baseNorm, flavor) && !isAbsolute(absNorm, flavor))
    return null
  const s = sep(flavor)
  const trimmed = stripTrailingSep(baseNorm, flavor)
  if (pathEq(absNorm, baseNorm, flavor) || pathEq(absNorm, trimmed, flavor))
    return ''
  // A root trims to '' (or to the bare volume), so the prefix IS the root.
  // `abs` may spell that root with more separators than `base` did.
  const prefix = `${trimmed}${s}`
  if (pathEq(absNorm, prefix, flavor))
    return ''
  if (pathEq(absNorm.slice(0, prefix.length), prefix, flavor))
    return absNorm.slice(prefix.length)
  return null
}

// Replace a leading home-directory prefix with `~`, using the flavor's
// separator. Win32 matches the home prefix case-insensitively.
export function tildify(absPath: string, homeDir?: string, flavor?: PathFlavor): string {
  if (!homeDir)
    return absPath
  const f = flavorOf(absPath, flavor)
  const rem = relativeUnder(absPath, homeDir, f)
  if (rem === '')
    return '~'
  if (rem !== null)
    return `~${sep(f)}${rem}`
  return absPath
}

// Expand a leading `~` or `~/…` (`~\…` on Win32) against homeDir. Anything
// not starting with `~` is returned unchanged, as is the input if homeDir
// is missing.
export function untildify(value: string, homeDir?: string, flavor?: PathFlavor): string {
  if (!homeDir || !value)
    return value
  if (value === '~')
    return homeDir
  const f = flavorOf(homeDir, flavor)
  const hasTildePrefix = f === 'win32'
    ? (value.startsWith('~/') || value.startsWith('~\\'))
    : value.startsWith('~/')
  if (!hasTildePrefix)
    return value
  const rest = stripLeadingSep(value.slice(2), f)
  return rest
    ? join([homeDir, rest], f)
    : homeDir
}

// Return the shortest reasonable rendering of `absPath` against a working
// directory: a direct relative path, an `../` chain, or a tilde path. When
// the paths don't share a root (different drive letters, POSIX vs. UNC) the
// `../` candidate is suppressed.
export function relativizePath(
  absPath: string,
  workingDir?: string,
  homeDir?: string,
  flavor?: PathFlavor,
): string {
  if (!workingDir)
    return absPath
  const f = flavorOf(absPath, flavor)
  const s = sep(f)

  const wdTrimmed = stripTrailingSep(workingDir, f)
  const absNorm = normalizeSeparators(absPath, f)
  const wdNorm = normalizeSeparators(wdTrimmed, f)

  // A FILESYSTEM ROOT is a base in name only. Every absolute path is under it,
  // so the direct-relative answer below is just the path with its root sliced
  // off -- one character shorter and no more readable. The directory picker's
  // tree is rooted at `/` (or `C:\`), so without this "Copy relative path" on
  // `~/proj/a.ts` answers `home/alice/proj/a.ts`.
  //
  // Only the TILDE candidate competes after this. The `..` candidate cannot:
  // `wdTrimmed` reduces a root to '' (or to the bare volume `C:`), so
  // `rootsMatch` compares an undefined root and answers false. That is the
  // correct outcome -- for a root base the `..` chain is empty, so it would
  // rebuild the same one-character-shorter answer this guard just refused --
  // and a caller outside the home directory therefore gets the ABSOLUTE path.
  // `FileActionsMenu` hides "Copy relative path" for a root base rather than
  // offer a second item that copies what "Copy path" already copies.
  const baseIsRoot = isFilesystemRoot(workingDir, f)

  const rem = relativeUnder(absNorm, wdNorm, f)
  if (rem === '')
    return '.'
  if (rem !== null && !baseIsRoot)
    return rem

  let best = absNorm
  if (rootsMatch(absNorm, wdNorm, f)) {
    const baseParts = split(wdNorm, f)
    const absParts = split(absNorm, f)
    let common = 0
    while (common < baseParts.length && common < absParts.length) {
      const basePart = baseParts[common]
      const absPart = absParts[common]
      if (basePart === undefined || absPart === undefined || !pathEq(basePart, absPart, f))
        break
      common++
    }
    const ups = baseParts.length - common
    const dotRel = `${'..'.concat(s).repeat(ups)}${absParts.slice(common).join(s)}`
    if (dotRel.length < best.length)
      best = dotRel
  }
  const tildePath = tildify(absNorm, homeDir, f)
  if (tildePath !== absNorm && tildePath.length < best.length)
    best = tildePath
  return best
}

// Whether two paths hang off the SAME root: the same drive or UNC share on
// win32, and both-absolute-or-both-relative on posix. Built on
// `filesystemRoot` so "what root does this path have" is stated once.
function rootsMatch(a: string, b: string, flavor: PathFlavor): boolean {
  const rootA = filesystemRoot(a, flavor)
  const rootB = filesystemRoot(b, flavor)
  if (rootA === undefined || rootB === undefined)
    return rootA === rootB
  return pathEq(rootA, rootB, flavor)
}

/** Split a folder path into a scannable basename and muted parent path for quick-pick rows and tab labels. */
export function splitQuickFolderLabel(dir: string): { name: string, parent: string } {
  const flavor = detectFlavor(dir)
  const parent = parentDirectory(dir, flavor)
  if (!parent || parent === dir)
    return { name: dir, parent: '' }
  const name = basename(dir, flavor)
  if (!name)
    return { name: dir, parent: '' }
  return { name, parent }
}

/**
 * Split a path into a shrinkable parent prefix, its separating slash, and its
 * final segment so `prefix + sep + name === dir` always holds. Keeping `sep`
 * outside `prefix` preserves a visible `/` or `\` right before `name` even when
 * `prefix` ellipsizes in narrow containers.
 */
export function splitPathTail(dir: string): { prefix: string, sep: string, name: string } {
  if (!dir)
    return { prefix: '', sep: '', name: '' }
  // Tildified (`~\repo\file`) and relative (`src\app.ts`) Windows paths carry
  // backslashes without a drive/UNC prefix; treat backslash-only paths as win32.
  const flavor: PathFlavor = detectFlavor(dir) === 'win32' || (dir.includes('\\') && !dir.includes('/'))
    ? 'win32'
    : 'posix'
  const trimmed = stripTrailingSep(dir, flavor)
  if (!trimmed)
    return { prefix: '', sep: '', name: dir }
  const idx = lastSepIndex(trimmed, flavor)
  if (idx < 0)
    return { prefix: '', sep: '', name: dir }
  return {
    prefix: dir.slice(0, idx),
    sep: dir[idx]!,
    name: dir.slice(idx + 1),
  }
}
