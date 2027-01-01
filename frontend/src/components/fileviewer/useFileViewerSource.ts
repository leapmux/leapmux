import type { Accessor } from 'solid-js'
import type { GitModeLoad, ReadFailure, ViewerSource, WorkingSnapshot } from './fileViewerSource'
import { batch, createComputed, createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { isHtmlExt, isImageExt, isLikelyBinaryExt } from '~/lib/fileType'
import { MAX_FILE_IMAGE_BYTES } from '~/lib/imageBlocks'
import { extname } from '~/lib/paths'
import { authoritative, BaseBranchGoneError, checkWorkingSnapshot, hasShortWorkingPrefix, loadGitMode, readFailure, readWorkingSnapshot, statWorkingFile } from './fileViewerSource'

const WORKING_HTML_CHECK_INTERVAL_MS = 1000
const VIEWER_CHECK_INTERVAL_MS = 2000

export function useFileViewerSource(options: {
  source: Accessor<ViewerSource>
  active: Accessor<boolean>
  transferActive: Accessor<boolean>
  beforeReplacement: () => void
  onBaseGone: (baseRef: string) => void
}) {
  const [working, setWorking] = createSignal<WorkingSnapshot>()
  const [git, setGit] = createSignal<GitModeLoad>()
  const [failure, setFailure] = createSignal<ReadFailure | null>(null)
  const error = createMemo(() => failure()?.message ?? null)
  // A new click can retry a failed request before the next scheduled check.
  const [hex, setHex] = createSignal(false, {
    equals: (previous, next) => !previous && !next,
  })
  const [loadingAnyway, setLoadingAnyway] = createSignal(false)
  const source = options.source
  const gitModeContent = createMemo(() => git()?.content)
  const content = createMemo(() => working()?.bytes ?? null)
  const totalSize = createMemo(() => Number(working()?.totalSize ?? 0n))
  const viewMode = createMemo(() => working()?.mode ?? 'text')
  const showAnyway = () => hex() && content() !== null && totalSize() > 0
    && (viewMode() === 'binary' || (viewMode() === 'image' && totalSize() > MAX_FILE_IMAGE_BYTES))

  createComputed(on(source, (next, old) => {
    if (old)
      options.beforeReplacement()
    setGit(undefined)
    if (old?.workerId !== next.workerId || old.filePath !== next.filePath) {
      setWorking(undefined)
      setHex(false)
      setFailure(null)
    }
  }))

  let resumeTransfer: (() => void) | undefined
  createEffect(on(options.transferActive, (busy) => {
    if (!busy)
      resumeTransfer?.()
  }))

  createEffect(on([source, options.active, hex], ([target, active, inspect], last) => {
    setLoadingAnyway(false)
    if (!active || !target.workerId || !target.filePath)
      return
    const controller = new AbortController()
    const { signal } = controller
    const ext = extname(target.filePath)
    const disk = target.mode === 'working'
    const diff = target.mode.startsWith('diff:')
    const delay = disk && isHtmlExt(ext)
      ? WORKING_HTML_CHECK_INTERVAL_MS
      : VIEWER_CHECK_INTERVAL_MS
    const statusOnly = diff && isLikelyBinaryExt(ext)
    let timer: ReturnType<typeof setTimeout> | undefined
    let deferred = false
    let resume = true
    let warnOnFailure = inspect && working()?.bytes === null

    // A download owns its selected Git object until the transfer settles.
    function waitForTransfer() {
      if (disk || !options.transferActive())
        return false
      deferred = true
      resumeTransfer = () => {
        resumeTransfer = undefined
        deferred = false
        void cycle()
      }
      return true
    }

    async function cycle() {
      if (waitForTransfer())
        return
      let changed = false
      try {
        if (disk) {
          const old = working()
          const lazy = inspect && old?.bytes === null
          setLoadingAnyway(lazy)
          let next: WorkingSnapshot | undefined
          if (old && !lazy) {
            next = await checkWorkingSnapshot(target, old, signal)
            if (!next) {
              changed = true
              old.filePreview?.retire()
            }
            else if (resume && hasShortWorkingPrefix(next)) {
              // The probe verified the retained bytes. Try to extend the preview.
              next = undefined
            }
          }
          else if (!old && error() && !isLikelyBinaryExt(ext)) {
            await statWorkingFile(target, signal)
          }
          next ??= await readWorkingSnapshot(target, signal, inspect)
          signal.throwIfAborted()
          resume = false
          warnOnFailure = false
          if (old && old.bytes !== next.bytes)
            options.beforeReplacement()
          const card = next.mode === 'binary' || (next.mode === 'image' && next.totalSize > BigInt(MAX_FILE_IMAGE_BYTES))
          batch(() => {
            setWorking(next)
            setFailure(null)
            if (!card || next.totalSize === 0n)
              setHex(false)
          })
        }
        else {
          const previous = git()
          const next = await loadGitMode(target, previous, signal, resume, () => {
            changed = true
          }, working())
          const missing = next.content.kind === 'ref' && !next.content.version
          if (!signal.aborted && (missing || !waitForTransfer())) {
            resume = false
            if (previous?.content.kind === 'ref' && next !== previous)
              options.beforeReplacement()
            setGit(next)
          }
        }
      }
      catch (err) {
        if (signal.aborted)
          return
        if (err instanceof BaseBranchGoneError) {
          options.onBaseGone(err.baseRef)
          // The owner of the viewer gave it another base, which loads now.
          if (signal.aborted)
            return
        }
        if (disk) {
          if (!working() || changed || authoritative(err)) {
            options.beforeReplacement()
            batch(() => {
              setWorking(undefined)
              setFailure(readFailure(err, 'Failed to load file'))
            })
          }
          else if (warnOnFailure) {
            warnOnFailure = false
            showWarnToast('Failed to load preview', err)
          }
        }
        else {
          const failed = readFailure(err, 'Failed to read the file from git')
          const current = gitModeContent()
          // What the Worker says about the file replaces an earlier failure on the way to it.
          const replacesTransient = current?.kind === 'failed' && current.transient && !failed.transient
          if (!git() || changed || replacesTransient || authoritative(err)) {
            if (current?.kind === 'ref')
              current.version?.filePreview?.retire()
            if (authoritative(err) || !waitForTransfer()) {
              options.beforeReplacement()
              setGit({ content: { kind: 'failed', ...failed } })
            }
          }
        }
      }
      finally {
        if (!signal.aborted) {
          setLoadingAnyway(false)
          if (!deferred && !statusOnly)
            timer = setTimeout(() => void cycle(), delay)
        }
      }
    }
    onCleanup(() => {
      resumeTransfer = undefined
      clearTimeout(timer)
      controller.abort()
    })
    // Selecting an already loaded prefix only changes its presentation.
    if (disk && last?.[0] === target && last[1] && last[2] !== inspect && working()?.bytes) {
      resume = false
      timer = setTimeout(() => void cycle(), delay)
    }
    else {
      void cycle()
    }
  }))

  return {
    working,
    comparedWorking: () => git()?.working,
    /** The version on the left of the diff. */
    comparedLeft: () => git()?.left,
    content,
    viewMode,
    totalSize,
    error,
    /** Why the working file cannot be read, as `error` says. */
    workingFailure: failure,
    gitModeContent,
    showAnyway,
    loadingAnyway,
    loading: () => !working() && !error(),
    handleShowAnyway: () => setHex(true),
    showDownloadView: () => {
      const old = working()
      const ext = extname(source().filePath)
      batch(() => {
        if (old && (isLikelyBinaryExt(ext) || isImageExt(ext))) {
          setWorking({
            mode: old.mode,
            coverage: 'metadata',
            bytes: null,
            totalSize: old.totalSize,
            modTime: old.modTime,
          })
        }
        setHex(false)
      })
    },
  }
}
