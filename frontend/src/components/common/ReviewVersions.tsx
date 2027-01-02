import type { Component } from 'solid-js'
import { createSignal, createUniqueId, For, Show } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { agoText } from '~/lib/durationText'
import { showHiddenCharacters, showHiddenInCode } from '~/lib/hiddenCharacters'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { pluralize } from '~/lib/plural'
import { BusyLabel } from './BusyLabel'
import { NoticeBox } from './NoticeBox'
import * as styles from './ReviewVersions.css'
import { textLabel } from './textParts.css'
import { Tooltip } from './Tooltip'

/** Shared 30-second clock for relative timestamps inside review dialogs. */
export const reviewClock = createSharedTicker(30_000)

export function formatReviewAgo(ms: number): string {
  reviewClock.tick()
  return agoText(Date.now() - ms)
}

export const restoreVersionId = (version: number): string => `restore:${version}`

export interface ReviewDifference {
  label: string
  oldValue: string
  newValue: string
  isCode?: boolean | undefined
  isMarkdown?: boolean | undefined
  oldWarning?: boolean | undefined
  newWarning?: boolean | undefined
}

export interface ReviewEarlierVersion {
  number: number
  replacedAtMs?: number | undefined
  replacedByLabel: string
  differences: readonly ReviewDifference[]
}

/** One read-only text in a box. Code uses monospace and keeps hidden-character escapes readable. */
export const ValueBox: Component<{
  label: string
  fieldId?: string
  text: string
  isCode?: boolean | undefined
  isMarkdown?: boolean | undefined
  isWarning?: boolean | undefined
  emptyLabel?: string | undefined
}> = (props) => {
  const labelId = createUniqueId()
  const valueId = createUniqueId()
  const [source, setSource] = createSignal(false)
  const markdown = () => props.isMarkdown && !props.isCode && props.text !== ''
  const text = () => props.isCode ? showHiddenInCode(props.text) : showHiddenCharacters(props.text)
  return (
    <div>
      <div class={styles.valueHeader}>
        <div id={labelId} class={props.fieldId ? textLabel : styles.partLabel}>{showHiddenInCode(props.label)}</div>
        <Show when={markdown()}>
          <button type="button" class={styles.sourceButton} aria-controls={valueId} onClick={() => setSource(value => !value)}>
            {source() ? 'Show Preview' : 'Show Source'}
          </button>
        </Show>
      </div>
      <div
        id={valueId}
        class={styles.value}
        classList={{ [styles.codeValue]: Boolean(props.isCode || source()), [styles.attention]: Boolean(props.isWarning) }}
        role="group"
        aria-labelledby={props.fieldId ? `${props.fieldId} ${labelId}` : labelId}
        tabIndex={0}
      >
        <Show when={props.text !== ''} fallback={<span class={styles.absentValue}>{props.emptyLabel ?? 'Not set'}</span>}>
          <Show when={markdown() && !source()} fallback={text()}>
            <div class={styles.preview}><MarkdownText text={text()} nonInteractive /></div>
          </Show>
        </Show>
      </div>
    </div>
  )
}

/** Side-by-side Before / After boxes for one changed field. */
export const DifferenceBoxes: Component<{ difference: ReviewDifference, hideLabel: boolean }> = (props) => {
  const fieldId = createUniqueId()
  const side = (label: string, value: string, warn?: boolean) => (
    <ValueBox
      label={label}
      fieldId={fieldId}
      text={value}
      isCode={props.difference.isCode}
      isMarkdown={props.difference.isMarkdown}
      isWarning={warn}
    />
  )
  return (
    <div>
      <div id={fieldId} class={styles.partLabel} hidden={props.hideLabel}>{showHiddenInCode(props.difference.label)}</div>
      <div class={styles.sideBySide}>
        {side('Before', props.difference.oldValue, props.difference.oldWarning)}
        {side('After', props.difference.newValue, props.difference.newWarning)}
      </div>
    </div>
  )
}

/** Net differences from version 1 to the present version (or to the last version before deletion). */
export const TotalDifferences: Component<{ differences: readonly ReviewDifference[] }> = props => (
  <Show when={props.differences.length > 0}>
    <hr class={styles.divider} />
    <h3 class={styles.partTitle}>Changes since version 1</h3>
    <For each={props.differences}>
      {difference => <DifferenceBoxes difference={difference} hideLabel={false} />}
    </For>
  </Show>
)

/** Gap indicator and button to fetch intermediate versions hidden between two version numbers. */
export const VersionGap: Component<{
  missing: number
  beforeVersion: number
  disabled: boolean
  settling: boolean
  loading: boolean
  error: string | undefined
  onLoadMore: (beforeVersion: number) => void
}> = props => (
  <div class={styles.earlierVersion} data-testid="earlier-versions-gap">
    <div class={styles.versionGap}>
      <span class={styles.reviewNote}>{`${pluralize(props.missing, 'earlier version')} not shown`}</span>
      <button
        type="button"
        class="outline small"
        aria-label={props.loading ? 'Load Earlier Versions' : undefined}
        aria-busy={props.loading || undefined}
        aria-disabled={props.settling || undefined}
        disabled={props.disabled || props.loading}
        onClick={() => !props.settling && props.onLoadMore(props.beforeVersion)}
      >
        <BusyLabel busy={props.loading}>Load Earlier Versions</BusyLabel>
      </button>
    </div>
    <Show when={props.error}>
      {text => <NoticeBox warning>{text()}</NoticeBox>}
    </Show>
  </div>
)

/** Paginated list of earlier versions with per-version Restore buttons. */
export const EarlierVersions: Component<{
  versions: readonly ReviewEarlierVersion[]
  /** The ID of the button whose action runs. */
  busy: string | undefined
  settling: boolean
  loadingMore: boolean
  loadMoreError: string | undefined
  onLoadMore: (beforeVersion: number) => void
  onRestore: (version: number) => void
}> = (props) => {
  // One element for each version, so that a new one takes no focus away.
  const { keys, byKey } = createKeyedRows(() => props.versions, ({ number }) => String(number))
  const gapBefore = (number: number) => {
    const index = props.versions.findIndex(v => v.number === number)
    if (index <= 0)
      return undefined
    const prev = props.versions[index - 1]
    if (!prev || prev.number <= number + 1)
      return undefined
    return { missing: prev.number - number - 1, beforeVersion: prev.number }
  }
  const tailGap = () => {
    const last = props.versions.at(-1)
    if (!last || last.number <= 1)
      return undefined
    return { missing: last.number - 1, beforeVersion: last.number }
  }
  return (
    <Show when={props.versions.length > 0}>
      <hr class={styles.divider} />
      <h3 class={styles.partTitle}>Earlier versions</h3>
      <KeyedFor each={keys()} lookup={key => byKey().get(key)}>
        {(version) => {
          const atMs = () => version().replacedAtMs
          const changes = () => version().differences.map(({ label }) => showHiddenInCode(label)).join(', ')
          const isBusy = () => props.busy === restoreVersionId(version().number)
          const gap = () => gapBefore(version().number)
          return (
            <>
              <Show when={gap()}>
                {info => (
                  <VersionGap
                    missing={info().missing}
                    beforeVersion={info().beforeVersion}
                    disabled={props.busy !== undefined}
                    settling={props.settling}
                    loading={props.loadingMore}
                    error={props.loadMoreError}
                    onLoadMore={props.onLoadMore}
                  />
                )}
              </Show>
              <div class={styles.earlierVersion}>
                <div class={styles.versionHead}>
                  <span class={styles.versionTitle}>
                    {`Version ${version().number} · ${atMs() !== undefined ? `${formatReviewAgo(atMs()!)}, ` : ''}by ${showHiddenCharacters(version().replacedByLabel)}${changes() ? `: ${changes()}` : ''}`}
                  </span>
                  <Tooltip text="Undo this change and each later one.">
                    <button
                      type="button"
                      class="outline small"
                      aria-label={`Restore Version ${version().number}`}
                      aria-disabled={props.settling || undefined}
                      disabled={props.busy !== undefined}
                      onClick={() => !props.settling && props.onRestore(version().number)}
                    >
                      <BusyLabel busy={isBusy()}>Restore</BusyLabel>
                    </button>
                  </Tooltip>
                </div>
                <For each={version().differences}>
                  {difference => <DifferenceBoxes difference={difference} hideLabel={version().differences.length === 1} />}
                </For>
              </div>
            </>
          )
        }}
      </KeyedFor>
      <Show when={tailGap()}>
        {info => (
          <VersionGap
            missing={info().missing}
            beforeVersion={info().beforeVersion}
            disabled={props.busy !== undefined}
            settling={props.settling}
            loading={props.loadingMore}
            error={props.loadMoreError}
            onLoadMore={props.onLoadMore}
          />
        )}
      </Show>
    </Show>
  )
}
