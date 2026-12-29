import type { Component } from 'solid-js'
import type { ContentPart } from './automationContent'
import type { ReviewButton } from '~/components/common/ReviewDialog'
import type { ReviewDifference, ReviewEarlierVersion } from '~/components/common/ReviewVersions'
import type { Automation, AutomationDifference, AutomationEarlierVersion, GetAutomationResponse } from '~/generated/proto/leapmux/v1/automation_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createEffect, createMemo, createSignal, createUniqueId, For, on, onCleanup, onMount, Show } from 'solid-js'
import { workerAutomation } from '~/api/workerRpc'
import { NoticeBox } from '~/components/common/NoticeBox'
import { ReviewDialog } from '~/components/common/ReviewDialog'
import { EarlierVersions, formatReviewAgo, restoreVersionId, reviewClock, TotalDifferences, ValueBox } from '~/components/common/ReviewVersions'
import * as reviewStyles from '~/components/common/ReviewVersions.css'
import { Spinner } from '~/components/common/Spinner'
import { roleDisplayName } from '~/components/memory/roleMenu'
import { actorTitle, newsTitle } from '~/components/workspace/automationAttention'
import { AutomationNews } from '~/generated/proto/leapmux/v1/automation_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { createVersionPagination } from '~/hooks/createVersionPagination'
import { refusalCode } from '~/lib/channelError'
import { showHiddenCharacters, showHiddenInCode } from '~/lib/hiddenCharacters'
import { pluralize } from '~/lib/plural'
import { createSettling } from '~/lib/settling'
import { automationsStore } from '~/stores/automations.store'
import { memory } from '~/stores/memory.store'
import * as styles from './automation.css'
import { deleteAutomation, dismissEntry, failureText, pauseAutomation, restoreAutomation, resumeAutomation } from './automationActions'
import { contentOf } from './automationContent'
import { refOf } from './automationShell'
import { isPaused } from './automationState'

const Part: Component<{ part: ContentPart }> = (props) => {
  const id = createUniqueId()
  return (
    <div>
      <div id={id} class={reviewStyles.partLabel}>{showHiddenInCode(props.part.label)}</div>
      <ValueBox labelledBy={id} text={props.part.text} isCode={props.part.isCode} isWarning={props.part.isWarning} />
    </div>
  )
}

/** Permissions with Bypass and elevated shared-memory tidying rights carry a warning style. */
function isDifferenceWarning(label: string, value: string): boolean {
  return (label === 'Permissions' && /\bBypass\b/.test(value))
    || (label === 'Shared memory' && value !== 'Normal rights')
}

function toReviewDifference(diff: AutomationDifference): ReviewDifference {
  return {
    label: diff.label,
    oldValue: diff.oldValue,
    newValue: diff.newValue,
    isCode: diff.isCode,
    oldWarning: isDifferenceWarning(diff.label, diff.oldValue),
    newWarning: isDifferenceWarning(diff.label, diff.newValue),
  }
}

function toReviewEarlierVersion(version: AutomationEarlierVersion): ReviewEarlierVersion {
  return {
    number: version.number,
    replacedAtMs: version.replacedAt ? timestampMs(version.replacedAt) : undefined,
    replacedByLabel: actorTitle(version.replacedBy),
    differences: version.differences.map(toReviewDifference),
  }
}

/** The complete content of an Automation as its machine has it now. */
const PresentContent: Component<{ present: GetAutomationResponse }> = (props) => {
  const content = createMemo(() => contentOf(props.present.spec!, props.present.automation!, id => roleDisplayName(memory()?.roles() ?? [], id)))
  return (
    <>
      <For each={content().main}>{part => <Part part={part} />}</For>
      <dl class={styles.restValues}>
        <For each={content().rest}>
          {part => (
            <>
              <dt>{showHiddenInCode(part.label)}</dt>
              <dd class={part.isCode ? reviewStyles.codeText : undefined}>{part.isCode ? showHiddenInCode(part.text) : showHiddenCharacters(part.text)}</dd>
            </>
          )}
        </For>
      </dl>
    </>
  )
}

/** Who did what, when, and whether it works now. `replacedAt` is the time of the last change by an agent. */
function newsText(automation: Automation, replacedAt: number | undefined): string {
  const { ancestors, createdAt, createdBy, news, newsBy, runs, updatedAt } = automation
  const creator = news === AutomationNews.CREATED ? ancestors.at(-1) : undefined
  const who = creator ? `A run of ${creator.name}` : actorTitle(newsBy ?? createdBy)
  const [verb, at] = news === AutomationNews.CREATED
    ? ['created', createdAt && timestampMs(createdAt)]
    : [news === AutomationNews.DELETED ? 'deleted' : 'changed', replacedAt ?? (updatedAt && timestampMs(updatedAt))]
  const state = news === AutomationNews.DELETED
    ? `It had ${pluralize(runs, 'run')}. A restored version starts without its runs.`
    : isPaused(automation) ? 'It is paused.' : 'It is active.'
  return `${showHiddenCharacters(who)} ${verb} it${at ? ` ${formatReviewAgo(at)}` : ''}. ${state}`
}

/**
 * The complete content of an Automation that an agent created, changed, or deleted, and each version that a change replaced.
 *
 * It follows the Automation while it is open, and each action states the version that it shows. So nobody dismisses or replaces a
 * change that was not on the screen.
 */
export const AutomationReviewDialog: Component<{ known: KnownAutomation, onClose: () => void }> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- The host shows one dialog for one Automation.
  const { known: opened } = props
  const { workerId, automation: { automationId } } = opened
  reviewClock.subscribe()

  const stored = () => automationsStore.find(automationId)?.automation
  /** The last level of the Automation. It stays after a deletion. */
  const level = createMemo<Automation>(last => stored() ?? last, opened.automation)
  const isGone = () => stored() === undefined && automationsStore.knowsListOf(workerId)

  const [present, setPresent] = createSignal<GetAutomationResponse>()
  const [failure, setFailure] = createSignal<string>()
  /** Why its machine could not save an earlier version. */
  const [refusal, setRefusal] = createSignal<string>()
  let isClosed = false
  const versions = () => present()?.earlierVersions ?? []
  const pagination = createVersionPagination<AutomationEarlierVersion>({
    initialVersions: versions,
    fetchPage: async (beforeVersion, pageSize, signal) => {
      const response = await workerAutomation.listAutomationVersions(
        workerId,
        { automationId, beforeVersion, pageSize },
        { signal },
      )
      return response.versions
    },
    formatError: err => failureText(err, workerId),
  })
  const { run: read, loading } = createGuardedFetch<void, GetAutomationResponse>({
    fetch: (_, signal) => workerAutomation.getAutomation(workerId, { automationId }, { signal }),
    applySuccess: (response) => {
      setPresent(response)
      setFailure(undefined)
    },
    onError: err => setFailure(refusalCode(err) === Code.NotFound ? undefined : failureText(err, workerId)),
  })
  /** A level has everything that says whether the content on the screen is old. */
  const version = createMemo(() => [level().revision, level().news, level().earlierVersions].join(':'))
  createEffect(on([version, isGone], ([, gone]) => {
    pagination.reset()
    setRefusal(undefined)
    if (gone)
      void read(null)
    else
      void read()
  }))

  const shown = () => present()?.automation ?? level()
  const reviewVersions = createMemo(() => pagination.allVersions().map(toReviewEarlierVersion))
  const totalDifferences = createMemo(() => (present()?.totalDifferences ?? []).map(toReviewDifference))
  /** It changes with everything that a button can act on. */
  const subject = createMemo(() => JSON.stringify([String(shown().revision), shown().news, versions().map(({ number }) => number)]))
  const isNew = createSettling(() => [subject(), loading()])

  const [busy, setBusy] = createSignal<string>()
  onCleanup(() => {
    isClosed = true
  })
  /**
   * Run the action of a button with the version on the screen. It says whether the dialog closes. Otherwise the user sees the
   * present state and can go on.
   */
  const act = async (id: string, action: (seen: KnownAutomation) => Promise<boolean>) => {
    if (busy() !== undefined)
      return
    const { onClose } = props
    const seen = { ...opened, automation: shown() }
    setBusy(id)
    setRefusal(undefined)
    const closes = await action(seen)
    if (isClosed)
      return
    setBusy(undefined)
    if (closes)
      onClose()
    else
      void read()
  }
  /** After a pause, the entry still waits for **Dismiss**. */
  const stays = async (change: Promise<boolean>) => {
    await change
    return false
  }
  const restore = (number: number) => act(restoreVersionId(number), async (seen) => {
    const result = await restoreAutomation(seen, number)
    if (result.kind === 'refused')
      setRefusal(result.reason)
    return result.kind === 'restored'
  })

  const over = () => {
    if (busy() !== undefined)
      return undefined
    if (isGone())
      return 'This Automation is not there any more.'
    return present()?.automation?.news === AutomationNews.UNSPECIFIED
      ? 'Somebody dismissed this entry already, or restored an earlier version.'
      : undefined
  }

  const buttons = (): ReviewButton[] => {
    const dismiss: ReviewButton = {
      id: 'dismiss',
      label: 'Dismiss',
      refusal: failure() !== undefined && present() === undefined ? 'LeapMux could not read the Automation.' : undefined,
      onPress: () => void act('dismiss', seen => dismissEntry(seen, 'news')),
    }
    // Nothing of a deleted one works any more, and each of its versions has its own button.
    if (shown().news === AutomationNews.DELETED)
      return [dismiss]
    return [
      { id: 'delete', label: 'Delete', look: 'danger', onPress: () => void act('delete', seen => deleteAutomation(refOf(seen))) },
      isPaused(shown())
        ? { id: 'resume', label: 'Resume', look: 'outline', onPress: () => void act('resume', seen => stays(resumeAutomation(refOf(seen)))) }
        : { id: 'pause', label: 'Pause', look: 'outline', onPress: () => void act('pause', seen => stays(pauseAutomation(refOf(seen)))) },
      dismiss,
    ]
  }

  return (
    <ReviewDialog
      title={`${newsTitle(shown().news || level().news)}: ${showHiddenCharacters(shown().name)}`}
      source={newsText(shown(), versions()[0]?.replacedAt && timestampMs(versions()[0]!.replacedAt!))}
      askedAt={0}
      subject={subject()}
      isLoading={loading()}
      buttons={buttons()}
      busy={busy()}
      over={over()}
      onClose={() => props.onClose()}
      aside={(
        <Show when={versions().length > 0}>
          <span class={reviewStyles.dismissNote}>Dismiss also deletes the earlier versions.</span>
        </Show>
      )}
      testId="automation-review"
    >
      <Show
        when={present()}
        fallback={(
          <Show when={over() === undefined}>
            <Show
              when={failure()}
              fallback={(
                <p class={reviewStyles.reading} role="status">
                  <Spinner size="xs" />
                  Reading the Automation…
                </p>
              )}
            >
              {text => <NoticeBox warning actions={<button type="button" class="outline" onClick={() => void read()}>Retry</button>}>{text()}</NoticeBox>}
            </Show>
          </Show>
        )}
      >
        {response => (
          <>
            <PresentContent present={response()} />
            <TotalDifferences differences={totalDifferences()} />
            <EarlierVersions
              versions={reviewVersions()}
              busy={busy()}
              settling={isNew() || loading() || over() !== undefined}
              loadingMore={pagination.loadingMore()}
              loadMoreError={pagination.loadMoreError()}
              onLoadMore={before => void pagination.loadMore(before)}
              onRestore={number => void restore(number)}
            />
          </>
        )}
      </Show>
      <Show when={refusal()}>
        {/* The button can stand far above, and this stands at the end. */}
        {reason => <div ref={box => onMount(() => box.scrollIntoView?.({ block: 'nearest' }))}><NoticeBox warning data-testid="automation-review-refusal">{reason()}</NoticeBox></div>}
      </Show>
    </ReviewDialog>
  )
}
