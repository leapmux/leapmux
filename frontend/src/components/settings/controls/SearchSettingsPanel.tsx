import type { Component } from 'solid-js'
import type { SettingBinding } from '../types'
import type { SearchIndexDomainStatus, SearchIndexStoreStatus } from '~/generated/proto/leapmux/v1/search_pb'
import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerSearch } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ClippedText } from '~/components/common/ClippedText'
import { Dialog } from '~/components/common/Dialog'
import { SEARCH_DEFAULT_CODE_QUOTA_BYTES, SEARCH_DEFAULT_DOC_QUOTA_BYTES } from '~/generated/contracts/search'
import {
  SearchDomain,
  SearchIndexAction,
  SearchIndexState,
} from '~/generated/proto/leapmux/v1/search_pb'
import { formatBytes } from '~/lib/formatBytes'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './SearchSettingsPanel.css'

const MIB = 1024 * 1024
const MIN_DOC_QUOTA_MIB = 16
const MIN_CODE_QUOTA_MIB = 32
const MAX_QUOTA_MIB = 1_048_576

function parseQuotaMiB(
  raw: string,
  minMiB: number,
  label: string,
): { ok: true, value: number } | { ok: false, error: string } {
  const trimmed = raw.trim()
  if (!/^\d+$/.test(trimmed)) {
    return { ok: false, error: `${label} quota must be a whole number of at least ${minMiB} MiB.` }
  }
  const value = Number(trimmed)
  if (!Number.isSafeInteger(value) || value < minMiB || value > MAX_QUOTA_MIB) {
    return { ok: false, error: `${label} quota must be a whole number between ${minMiB} and ${MAX_QUOTA_MIB} MiB.` }
  }
  return { ok: true, value }
}

export interface SearchSettingsWorkerRef {
  readonly id: string
  readonly name: string
}

export interface SearchSettingsPanelProps {
  readonly binding?: SettingBinding | undefined
  readonly workers?: readonly SearchSettingsWorkerRef[] | undefined
  readonly getStatusFn?: typeof workerSearch.getSearchIndexStatus | undefined
  readonly manageIndexFn?: typeof workerSearch.manageSearchIndex | undefined
}

interface WorkerIndexView {
  readonly workerId: string
  readonly name: string
  readonly docStore?: SearchIndexStoreStatus | undefined
  readonly codeStore?: SearchIndexStoreStatus | undefined
  readonly domains: readonly SearchIndexDomainStatus[]
  readonly error?: string | undefined
}

function summarizeWorker(view: WorkerIndexView) {
  const docStore = view.docStore
  const codeStore = view.codeStore
  const stores = [docStore, codeStore].filter((s): s is SearchIndexStoreStatus => s !== undefined)

  const docBytes = docStore?.diskBytes ?? 0n
  const codeBytes = codeStore?.diskBytes ?? 0n
  const docQuotaBytes = (docStore && docStore.quotaBytes > 0n)
    ? docStore.quotaBytes
    : BigInt(SEARCH_DEFAULT_DOC_QUOTA_BYTES)
  const codeQuotaBytes = (codeStore && codeStore.quotaBytes > 0n)
    ? codeStore.quotaBytes
    : BigInt(SEARCH_DEFAULT_CODE_QUOTA_BYTES)

  let docCount = 0n
  for (const d of view.domains) {
    if (d.domain !== SearchDomain.CODE)
      docCount += d.docCount
  }

  let paused = false
  let indexing = false
  let progress = 100
  for (const s of stores) {
    if (s.paused || s.state === SearchIndexState.PAUSED)
      paused = true
    if (s.state === SearchIndexState.INDEXING || s.state === SearchIndexState.REBUILDING) {
      indexing = true
      progress = Math.min(progress, s.progressPercent)
    }
  }

  const roots = [...new Set(codeStore?.indexedRoots ?? [])].sort()

  return {
    docBytes,
    docCount,
    codeBytes,
    docQuotaMiB: Math.max(1, Math.round(Number(docQuotaBytes) / MIB)),
    codeQuotaMiB: Math.max(1, Math.round(Number(codeQuotaBytes) / MIB)),
    paused,
    indexing,
    progress,
    roots,
  }
}

export const SearchSettingsPanel: Component<SearchSettingsPanelProps> = (props) => {
  const [views, setViews] = createSignal<readonly WorkerIndexView[]>([])
  const [busyWorkers, setBusyWorkers] = createSignal<ReadonlySet<string>>(new Set())
  const [confirmClearWorker, setConfirmClearWorker] = createSignal<SearchSettingsWorkerRef | null>(null)
  const [quotaDrafts, setQuotaDrafts] = createSignal<Record<string, { docMiB: string, codeMiB: string }>>({})
  const [actionErrors, setActionErrors] = createSignal<Record<string, string>>({})

  const clearActionError = (workerId: string): void => {
    setActionErrors((prev) => {
      if (!(workerId in prev))
        return prev
      const next = { ...prev }
      delete next[workerId]
      return next
    })
  }

  const setActionError = (workerId: string, message: string): void => {
    setActionErrors(prev => ({ ...prev, [workerId]: message }))
  }

  const getStatus = () => props.getStatusFn ?? workerSearch.getSearchIndexStatus
  const manageIndex = () => props.manageIndexFn ?? workerSearch.manageSearchIndex

  const resolveWorkers = async (signal?: AbortSignal): Promise<SearchSettingsWorkerRef[]> => {
    if (props.workers)
      return [...props.workers]
    try {
      const listed = await listAllWorkers(signal)
      return listed
        .map(w => ({
          id: w.id,
          name: workerInfoStore.getName(w.id) || w.id,
        }))
        .sort((a, b) => a.name.localeCompare(b.name))
    }
    catch {
      return []
    }
  }

  const refresh = async (signal?: AbortSignal): Promise<void> => {
    const list = await resolveWorkers(signal)
    if (signal?.aborted)
      return
    if (list.length === 0) {
      setViews([])
      return
    }
    const fetchStatus = getStatus()
    const results = await Promise.all(list.map(async (w): Promise<WorkerIndexView> => {
      try {
        const resp = await fetchStatus(w.id, {}, signal ? { signal } : undefined)
        return {
          workerId: w.id,
          name: w.name,
          docStore: resp.docStore,
          codeStore: resp.codeStore,
          domains: resp.domains,
        }
      }
      catch (err) {
        return {
          workerId: w.id,
          name: w.name,
          domains: [],
          error: err instanceof Error ? err.message : String(err),
        }
      }
    }))
    if (signal?.aborted)
      return
    setViews(results)
    setQuotaDrafts((prev) => {
      const next = { ...prev }
      for (const v of results) {
        if (!next[v.workerId]) {
          const sum = summarizeWorker(v)
          next[v.workerId] = {
            docMiB: String(sum.docQuotaMiB),
            codeMiB: String(sum.codeQuotaMiB),
          }
        }
      }
      return next
    })
  }

  createEffect(() => {
    const ctrl = new AbortController()
    onCleanup(() => ctrl.abort())
    void refresh(ctrl.signal)
  })

  const runManage = async (
    workerId: string,
    req: Parameters<typeof workerSearch.manageSearchIndex>[1],
  ): Promise<void> => {
    setBusyWorkers((prev) => {
      const next = new Set(prev)
      next.add(workerId)
      return next
    })
    clearActionError(workerId)
    try {
      const resp = await manageIndex()(workerId, req)
      setViews(prev => prev.map(v => (v.workerId === workerId
        ? { ...v, docStore: resp.docStore, codeStore: resp.codeStore, domains: resp.domains, error: undefined }
        : v)))
    }
    catch (err) {
      setActionError(workerId, err instanceof Error ? err.message : String(err))
    }
    finally {
      setBusyWorkers((prev) => {
        if (!prev.has(workerId))
          return prev
        const next = new Set(prev)
        next.delete(workerId)
        return next
      })
    }
  }

  return (
    <div class={styles.panelRoot} data-testid="search-settings-panel">
      <p class={styles.introText}>
        Full-text indexes stay local on each Worker. The Hub never reads queries or snippets.
      </p>

      <Show
        when={views().length > 0}
        fallback={<p class={styles.introText}>Connect a Worker to inspect and manage its local search indexes.</p>}
      >
        <For each={views()}>
          {(view) => {
            const sum = () => summarizeWorker(view)
            const draft = () => quotaDrafts()[view.workerId] ?? {
              docMiB: String(sum().docQuotaMiB),
              codeMiB: String(sum().codeQuotaMiB),
            }
            const setDraftField = (field: 'docMiB' | 'codeMiB', value: string): void => {
              clearActionError(view.workerId)
              setQuotaDrafts(prev => ({
                ...prev,
                [view.workerId]: {
                  docMiB: field === 'docMiB' ? value : (prev[view.workerId]?.docMiB ?? String(sum().docQuotaMiB)),
                  codeMiB: field === 'codeMiB' ? value : (prev[view.workerId]?.codeMiB ?? String(sum().codeQuotaMiB)),
                },
              }))
            }
            const busy = () => busyWorkers().has(view.workerId)
            const actionError = () => actionErrors()[view.workerId]

            return (
              <div class={styles.workerCard} data-testid={`search-worker-card-${view.workerId}`}>
                <div class={styles.workerHeader}>
                  <span class={styles.workerName}>{`Worker: ${view.name}`}</span>
                  <span
                    class="badge compact"
                    data-variant={view.error ? 'danger' : sum().paused ? 'warning' : sum().indexing ? 'secondary' : 'success'}
                  >
                    {view.error
                      ? 'Unavailable'
                      : sum().paused
                        ? 'Paused'
                        : sum().indexing
                          ? `Indexing (${sum().progress}%)`
                          : 'Up to date'}
                  </span>
                </div>

                <Show when={!view.error} fallback={<p class={styles.introText}>{view.error}</p>}>
                  <div class={styles.summaryGrid}>
                    <div class={styles.statBox}>
                      <span class={styles.statLabel}>Document index (search.db)</span>
                      <span class={styles.statValue}>
                        {`${formatBytes(Number(sum().docBytes))} · ${sum().docCount.toLocaleString()} docs`}
                      </span>
                    </div>
                    <div class={styles.statBox}>
                      <span class={styles.statLabel}>Code index (search-code.db)</span>
                      <span class={styles.statValue}>
                        {`${formatBytes(Number(sum().codeBytes))} · ${sum().roots.length} promoted repos`}
                      </span>
                    </div>
                  </div>

                  <div class={styles.quotaRow}>
                    <span class={styles.sectionTitle}>Quotas:</span>
                    <label class={styles.quotaLabel}>
                      <span>Docs (MiB)</span>
                      <input
                        type="number"
                        min="16"
                        class={styles.quotaInput}
                        data-testid={`search-doc-quota-${view.workerId}`}
                        value={draft().docMiB}
                        onInput={e => setDraftField('docMiB', e.currentTarget.value)}
                      />
                    </label>
                    <label class={styles.quotaLabel}>
                      <span>Code (MiB)</span>
                      <input
                        type="number"
                        min="32"
                        class={styles.quotaInput}
                        data-testid={`search-code-quota-${view.workerId}`}
                        value={draft().codeMiB}
                        onInput={e => setDraftField('codeMiB', e.currentTarget.value)}
                      />
                    </label>
                    <button
                      type="button"
                      class="outline"
                      data-testid={`search-save-quotas-${view.workerId}`}
                      disabled={busy()}
                      onClick={() => {
                        const docParsed = parseQuotaMiB(draft().docMiB, MIN_DOC_QUOTA_MIB, 'Docs')
                        if (!docParsed.ok) {
                          setActionError(view.workerId, docParsed.error)
                          return
                        }
                        const codeParsed = parseQuotaMiB(draft().codeMiB, MIN_CODE_QUOTA_MIB, 'Code')
                        if (!codeParsed.ok) {
                          setActionError(view.workerId, codeParsed.error)
                          return
                        }
                        const docBytes = BigInt(docParsed.value) * BigInt(MIB)
                        const codeBytes = BigInt(codeParsed.value) * BigInt(MIB)
                        void runManage(view.workerId, {
                          action: SearchIndexAction.SET_QUOTAS,
                          docQuotaBytes: docBytes,
                          codeQuotaBytes: codeBytes,
                        })
                      }}
                    >
                      Save Quotas
                    </button>
                  </div>

                  <Show when={actionError()}>
                    {err => (
                      <div
                        class={styles.actionError}
                        role="alert"
                        data-testid={`search-action-error-${view.workerId}`}
                      >
                        {err()}
                      </div>
                    )}
                  </Show>

                  <Show when={sum().roots.length > 0}>
                    <div class={styles.divider} />
                    <div class={styles.rootsSection}>
                      <div class={styles.sectionTitle}>Indexed code roots</div>
                      <For each={sum().roots}>
                        {root => (
                          <div class={styles.rootRow}>
                            <ClippedText text={root} class={styles.rootPath} />
                            <button
                              type="button"
                              class="outline"
                              data-testid="search-forget-root"
                              disabled={busy()}
                              onClick={() => void runManage(view.workerId, {
                                action: SearchIndexAction.FORGET_ROOT,
                                domain: SearchDomain.CODE,
                                rootPath: root,
                              })}
                            >
                              Forget
                            </button>
                          </div>
                        )}
                      </For>
                    </div>
                  </Show>

                  <div class={styles.divider} />

                  <div class={styles.actionsRow}>
                    <button
                      type="button"
                      class="outline"
                      data-testid={`search-toggle-pause-${view.workerId}`}
                      disabled={busy()}
                      onClick={() => void runManage(view.workerId, {
                        action: sum().paused ? SearchIndexAction.RESUME : SearchIndexAction.PAUSE,
                      })}
                    >
                      {sum().paused ? 'Resume Indexing' : 'Pause Indexing'}
                    </button>
                    <button
                      type="button"
                      class="outline"
                      data-testid={`search-rebuild-${view.workerId}`}
                      disabled={busy()}
                      onClick={() => void runManage(view.workerId, {
                        action: SearchIndexAction.REBUILD,
                      })}
                    >
                      Rebuild Index
                    </button>
                    <button
                      type="button"
                      class="outline"
                      data-variant="danger"
                      data-testid={`search-clear-${view.workerId}`}
                      disabled={busy()}
                      onClick={() => setConfirmClearWorker({ id: view.workerId, name: view.name })}
                    >
                      Clear Search Data…
                    </button>
                  </div>
                </Show>
              </div>
            )
          }}
        </For>
      </Show>

      <Show when={confirmClearWorker()} keyed>
        {target => (
          <Dialog
            title={`Clear Search Data on ${target.name}`}
            onClose={() => setConfirmClearWorker(null)}
          >
            <section>
              <p>
                Delete the local document and code search databases on this Worker and scrub their
                WAL files. Source transcripts, files, artifacts, and memory are not modified.
              </p>
            </section>
            <footer class={actionsFooter}>
              <button type="button" class="outline" onClick={() => setConfirmClearWorker(null)}>
                Cancel
              </button>
              <button
                type="button"
                data-variant="danger"
                data-testid="search-clear-confirm"
                onClick={() => {
                  const id = target.id
                  setConfirmClearWorker(null)
                  void runManage(id, { action: SearchIndexAction.CLEAR })
                }}
              >
                Clear Search Data
              </button>
            </footer>
          </Dialog>
        )}
      </Show>
    </div>
  )
}
