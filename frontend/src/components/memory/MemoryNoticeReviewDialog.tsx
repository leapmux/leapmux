import type { Component, JSX } from 'solid-js'
import type { MemoryNames } from './memoryNames'
import type { NoticeReviewTarget } from './memoryShell'
import type { ReviewButton } from '~/components/common/ReviewDialog'
import type { ReviewDifference, ReviewEarlierVersion } from '~/components/common/ReviewVersions'
import type { LaunchDefaults } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  GetMemoryNoticeResponse,
  MemoryNoticeDifference,
  MemoryNoticeEarlierVersion,
  MemoryNoticeView,
  MemoryRoleView,
} from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { NoticeBox } from '~/components/common/NoticeBox'
import { ReviewDialog } from '~/components/common/ReviewDialog'
import { EarlierVersions, formatReviewAgo, restoreVersionId, reviewClock, TotalDifferences, ValueBox } from '~/components/common/ReviewVersions'
import * as reviewStyles from '~/components/common/ReviewVersions.css'
import { Spinner } from '~/components/common/Spinner'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { AgentProvider, DefaultPermission } from '~/generated/proto/leapmux/v1/agent_pb'
import { MemoryNoticeKind } from '~/generated/proto/leapmux/v1/memory_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { createVersionPagination } from '~/hooks/createVersionPagination'
import { refusalCode } from '~/lib/channelError'
import { showHiddenCharacters } from '~/lib/hiddenCharacters'
import { defaultPermissionLabel, LAUNCH_DEFAULT_CONTEXTS, LAUNCH_DEFAULT_ROW_TITLES } from '~/lib/launchDefaults'
import { pluralize } from '~/lib/plural'
import { createSettling } from '~/lib/settling'
import { normalizeLaunchDefault } from '~/stores/accountStore.store'
import { keyOfLevel } from './levelKeys'
import * as memoryStyles from './memory.css'
import { createMemoryNames } from './memoryNames'
import {
  deleteCreatedTarget,
  dismissMemoryNotice,
  formatRoleAgentLine,
  isNeverAsksProvider,
  isRoleAgentWarning,
  memoryNoticeItem,
  noticeActorLabel,
  noticeErrorText,
  restoreMemoryNotice,
} from './memoryNotices'
import { MemoryPanel } from './MemoryPanel'

function toReviewDifference(diff: MemoryNoticeDifference): ReviewDifference {
  return {
    label: diff.label,
    oldValue: diff.oldValue,
    newValue: diff.newValue,
    isMarkdown: diff.label === 'Instructions',
    newWarning: diff.isWarning,
  }
}

function toReviewEarlierVersion(version: MemoryNoticeEarlierVersion): ReviewEarlierVersion {
  return {
    number: version.number,
    replacedAtMs: version.replacedAt ? timestampMs(version.replacedAt) : undefined,
    replacedByLabel: noticeActorLabel(version.replacedBy),
    differences: version.differences.map(toReviewDifference),
  }
}

/** Present state of a Role (live or deleted). */
const RolePresent: Component<{ roleView: MemoryRoleView, isCreated: boolean, isDeleted: boolean, deletedEntries: number }> = (props) => {
  const role = () => props.roleView.role
  const startsWith = () => (role()?.agents ?? []).map(formatRoleAgentLine).join('\n')
  const startsWithWarning = () => !props.isDeleted && (role()?.agents ?? []).some(isRoleAgentWarning)
  const deletedRoleInfo = () => {
    if (props.deletedEntries === 1)
      return `1 entry was deleted with this role and remains recoverable for ${MEMORY_LIMITS.recoverDays} days. Restoring this role brings back that entry too (skipping it if you already restored it elsewhere).`
    if (props.deletedEntries > 1)
      return `${props.deletedEntries} entries were deleted with this role and remain recoverable for ${MEMORY_LIMITS.recoverDays} days. Restoring this role brings back those entries too (skipping any you already restored elsewhere).`
    return `This role had no entries. Restoring it brings back the role within ${MEMORY_LIMITS.recoverDays} days.`
  }
  const createdEntriesInfo = () => {
    const count = props.roleView.entries
    return count === 1
      ? '1 entry belongs to this role and will also be deleted if you delete it.'
      : `${count} entries belong to this role and will also be deleted if you delete it.`
  }
  return (
    <>
      <Show when={props.isDeleted}>
        <NoticeBox data-testid="memory-notice-deleted-role-info">
          {deletedRoleInfo()}
        </NoticeBox>
      </Show>
      <Show when={!props.isDeleted && props.isCreated && props.roleView.entries > 0}>
        <NoticeBox data-testid="memory-notice-created-role-entries">
          {createdEntriesInfo()}
        </NoticeBox>
      </Show>
      <ValueBox label="When to use it" text={role()?.whenToUse ?? ''} />
      <ValueBox label="Starts with" text={startsWith()} isWarning={startsWithWarning()} />
      <ValueBox isMarkdown label="Instructions" text={role()?.instructions ?? ''} />
    </>
  )
}

/** Present state of Launch Defaults (3-context table matching mockup). */
const LaunchDefaultsPresent: Component<{ defaults: LaunchDefaults | undefined }> = (props) => {
  const rows = createMemo(() => LAUNCH_DEFAULT_CONTEXTS.map((ctx) => {
    const norm = normalizeLaunchDefault(props.defaults?.[ctx])
    const agent = norm.provider === AgentProvider.UNSPECIFIED ? 'Not set' : agentProviderLabel(norm.provider)
    const modelEffort = [norm.model, norm.effort].filter(Boolean).join(' · ') || 'Not set'
    const permission = defaultPermissionLabel(norm.permission)
    return {
      ctx,
      title: LAUNCH_DEFAULT_ROW_TITLES[ctx],
      agent,
      agentWarn: isNeverAsksProvider(norm.provider),
      modelEffort,
      permission,
      permissionWarn: norm.permission === DefaultPermission.BYPASS,
    }
  }))
  return (
    <div>
      <div class={reviewStyles.partLabel}>Current defaults</div>
      <div class={memoryStyles.defaultsTableWrap} data-testid="memory-notice-launch-defaults-table">
        <table class={memoryStyles.defaultsTable}>
          <thead>
            <tr>
              <th>Context</th>
              <th>Agent</th>
              <th>Model / effort</th>
              <th>Permissions</th>
            </tr>
          </thead>
          <tbody>
            <For each={rows()}>
              {row => (
                <tr>
                  <td>{row.title}</td>
                  <td>
                    <span class={row.agentWarn ? memoryStyles.warnEmph : undefined}>{row.agent}</span>
                  </td>
                  <td>{showHiddenCharacters(row.modelEffort)}</td>
                  <td>
                    <span class={row.permissionWarn ? memoryStyles.warnEmph : undefined}>{row.permission}</span>
                  </td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </div>
    </div>
  )
}

/** Full present state for any of the 5 target kinds. */
const PresentContent: Component<{ view: MemoryNoticeView, names: MemoryNames }> = (props) => {
  const presentRole = () => props.view.presentTarget.case === 'presentRole' ? props.view.presentTarget.value : undefined
  const presentDefaults = () => props.view.presentTarget.case === 'presentLaunchDefaults' ? props.view.presentTarget.value : undefined
  const presentInstructions = () => props.view.presentTarget.case === 'presentInstructions' ? props.view.presentTarget.value : undefined
  const presentSettings = () => props.view.presentTarget.case === 'presentSettings' ? props.view.presentTarget.value : undefined
  const presentEntry = () => props.view.presentTarget.case === 'presentEntry' ? props.view.presentTarget.value : undefined
  const kind = () => props.view.notice?.kind ?? MemoryNoticeKind.UNSPECIFIED
  const isDeleted = () => kind() === MemoryNoticeKind.DELETED
  const levelName = (level: Parameters<typeof keyOfLevel>[0]) => {
    const key = keyOfLevel(level)
    return key ? props.names.nameOf(key) : ''
  }
  return (
    <>
      <Show when={props.view.hasPermissionWarning && props.view.permissionWarning}>
        {warning => (
          <NoticeBox warning data-testid="memory-notice-permission-warning">
            {warning()}
          </NoticeBox>
        )}
      </Show>
      <Show when={presentRole()}>
        {roleView => (
          <RolePresent
            roleView={roleView()}
            isCreated={kind() === MemoryNoticeKind.CREATED}
            isDeleted={isDeleted()}
            deletedEntries={props.view.deletedEntries}
          />
        )}
      </Show>
      <Show when={presentDefaults()}>
        {defaultsView => <LaunchDefaultsPresent defaults={defaultsView().defaults} />}
      </Show>
      <Show when={presentInstructions()}>
        {(instrView) => {
          const level = () => instrView().instructions?.level ?? (props.view.notice?.target?.target.case === 'instructionsLevel' ? props.view.notice.target.target.value : undefined)
          const label = () => {
            const name = levelName(level())
            return name ? `Instructions (${name})` : 'Instructions'
          }
          return (
            <ValueBox
              label={label()}
              isMarkdown
              text={instrView().instructions?.text ?? ''}
              emptyLabel="Cleared"
            />
          )
        }}
      </Show>
      <Show when={presentSettings()}>
        {settingsView => (
          <ValueBox
            label="Shared memory"
            text={settingsView().settings?.enabled ? 'On' : 'Off'}
          />
        )}
      </Show>
      <Show when={presentEntry()}>
        {(entryView) => {
          const entry = () => entryView().entry
          const lvl = () => levelName(entry()?.level ?? props.view.notice?.entryLevel)
          return (
            <>
              <Show when={isDeleted()}>
                <NoticeBox data-testid="memory-notice-deleted-entry-info">
                  {`This entry was deleted and remains recoverable for ${MEMORY_LIMITS.recoverDays} days.`}
                </NoticeBox>
              </Show>
              <ValueBox label="Title" text={entry()?.title ?? props.view.notice?.targetLabel ?? ''} />
              <Show when={lvl()}>
                {name => <ValueBox label="Level" text={name()} />}
              </Show>
              <ValueBox label="Text" text={entry()?.text ?? ''} />
            </>
          )
        }}
      </Show>
    </>
  )
}

function sourceLineText(view: MemoryNoticeView): string {
  const notice = view.notice
  if (!notice)
    return ''
  const who = showHiddenCharacters(noticeActorLabel(notice.changedBy))
  const verb = notice.kind === MemoryNoticeKind.CREATED
    ? 'created'
    : notice.kind === MemoryNoticeKind.DELETED
      ? 'deleted'
      : 'changed'
  const pronoun = notice.target?.target.case === 'launchDefaults' || notice.target?.target.case === 'settings' || notice.target?.target.case === 'instructionsLevel'
    ? 'them'
    : 'it'
  const at = notice.changedAt ? ` ${formatReviewAgo(timestampMs(notice.changedAt))}` : ''
  const parts = [`${who} ${verb} ${pronoun}${at}.`]
  if (view.presentTarget.case === 'presentRole') {
    const running = view.presentTarget.value.runningAgents
    if (running > 0) {
      if (notice.kind === MemoryNoticeKind.DELETED) {
        parts.push(running === 1
          ? '1 running agent still uses this role and will lose its memory on the next input.'
          : `${running} running agents still use this role and will lose its memory on the next input.`)
      }
      else {
        parts.push(running === 1 ? '1 running agent uses this role.' : `${running} running agents use this role.`)
      }
    }
  }
  return parts.join(' ')
}

function footerAsideText(view: MemoryNoticeView): string {
  const notice = view.notice
  const target = notice?.target?.target
  if (target?.case === 'roleId' && notice?.kind === MemoryNoticeKind.DELETED) {
    return view.deletedEntries > 0
      ? `Acknowledge keeps the deletion. The role and its ${pluralize(view.deletedEntries, 'entry', 'entries')} stay recoverable for ${MEMORY_LIMITS.recoverDays} days.`
      : `Acknowledge keeps the deletion. The role stays recoverable for ${MEMORY_LIMITS.recoverDays} days.`
  }
  if (target?.case === 'launchDefaults')
    return `Acknowledge keeps the current defaults. Earlier versions stay recoverable for ${MEMORY_LIMITS.recoverDays} days.`
  return `Acknowledge keeps the current state. Earlier versions stay recoverable for ${MEMORY_LIMITS.recoverDays} days.`
}

/**
 * Post-change review dialog for a MemoryNotice (Role, Instructions, Memory Settings, Launch Defaults, or Entry).
 *
 * Follows the notice live while open and passes `expectedChangeId` on Acknowledge and Restore so concurrent changes
 * are never silently overwritten or dismissed.
 */
export const MemoryNoticeReviewDialog: Component<{
  store: MemoryStore
  target: NoticeReviewTarget
  inline?: boolean
  onClose: () => void
}> = (props) => {
  // oxlint-disable-next-line solid/reactivity -- The host mounts one keyed view per noticeId.
  const { store, target: { noticeId } } = props
  const names = createMemoryNames(store)
  reviewClock.subscribe()

  const liveNotice = createMemo(() => store.notices().find(v => v.noticeId === noticeId))
  const lastKnown = createMemo<MemoryNoticeView | undefined>(last => liveNotice() ?? last)

  const [detail, setDetail] = createSignal<GetMemoryNoticeResponse>()
  const [failure, setFailure] = createSignal<string>()
  const [notFound, setNotFound] = createSignal(false)
  const [refusal, setRefusal] = createSignal<string>()
  let isClosed = false

  const initialVersions = () => detail()?.earlierVersions ?? []
  const pagination = createVersionPagination<MemoryNoticeEarlierVersion>({
    initialVersions,
    fetchPage: async (beforeVersion, pageSize, signal) => {
      const response = await store.listNoticeVersions(noticeId, beforeVersion, pageSize, signal)
      return response.versions
    },
    formatError: err => noticeErrorText(err, 'loading earlier versions'),
  })

  const { run: read, loading } = createGuardedFetch<void, GetMemoryNoticeResponse>({
    fetch: (_arg, signal) => store.getNotice(noticeId, signal),
    applySuccess: (response) => {
      setDetail(response)
      setFailure(undefined)
      setNotFound(false)
    },
    onError: (err) => {
      if (refusalCode(err) === Code.NotFound) {
        setFailure(undefined)
        setNotFound(true)
      }
      else {
        setFailure(noticeErrorText(err, 'reading this notice'))
      }
    },
  })

  const isGone = () => notFound() || (liveNotice() === undefined && store.status().kind === 'loaded')
  const versionKey = createMemo(() => {
    const cur = liveNotice()
    return cur ? `${cur.changeId}:${cur.revision}:${cur.earlierVersions}` : ''
  })

  createEffect(on([versionKey, isGone], ([, gone]) => {
    pagination.reset()
    if (gone) {
      setRefusal(undefined)
      void read(null)
    }
    else if (liveNotice()) {
      setNotFound(false)
      void read()
    }
  }))

  // Close automatically if the notice was already gone before the dialog ever loaded it.
  createEffect(() => {
    if (!lastKnown() && !detail()?.notice && store.status().kind === 'loaded')
      props.onClose()
  })

  const shown = (): MemoryNoticeView | undefined => detail()?.notice ?? lastKnown()
  const item = createMemo(() => {
    const view = shown()
    return view ? memoryNoticeItem(view, names) : undefined
  })
  const reviewVersions = createMemo(() => pagination.allVersions().map(toReviewEarlierVersion))
  const totalDifferences = createMemo(() => (detail()?.totalDifferences ?? []).map(toReviewDifference))

  const subject = createMemo(() => {
    const cur = shown()
    return JSON.stringify([cur?.changeId ?? '', cur?.notice?.kind ?? 0, initialVersions().map(({ number }) => number)])
  })
  const isNew = createSettling(() => [subject(), loading()])

  const [busy, setBusy] = createSignal<string>()
  onCleanup(() => {
    isClosed = true
  })

  const act = async (id: string, action: (seen: MemoryNoticeView) => Promise<boolean>) => {
    const seen = shown()
    if (!seen || busy() !== undefined)
      return
    setBusy(id)
    setRefusal(undefined)
    const closes = await action(seen)
    if (isClosed)
      return
    setBusy(undefined)
    if (closes)
      props.onClose()
    else
      void read()
  }

  const restore = (version: number) => act(restoreVersionId(version), async (seen) => {
    const result = await restoreMemoryNotice(store, seen, { version })
    if (result.kind === 'refused')
      setRefusal(result.reason)
    return result.kind === 'restored'
  })

  const over = () => {
    if (busy() !== undefined)
      return undefined
    if (isGone())
      return 'Somebody dismissed this notice already, or restored an earlier version.'
    return undefined
  }

  const buttons = (): ReviewButton[] => {
    const cur = shown()
    const loadRefusal = failure() !== undefined && detail() === undefined ? 'LeapMux could not read this notice.' : undefined
    const dismiss: ReviewButton = {
      id: 'dismiss',
      label: 'Acknowledge',
      refusal: loadRefusal,
      onPress: () => void act('dismiss', seen => dismissMemoryNotice(store, seen)),
    }
    if (cur?.notice?.kind === MemoryNoticeKind.CREATED && (cur.notice.target?.target.case === 'roleId' || cur.notice.target?.target.case === 'entryId')) {
      return [
        {
          id: 'delete',
          label: 'Delete',
          look: 'danger',
          refusal: loadRefusal,
          onPress: () => void act('delete', seen => deleteCreatedTarget(store, seen)),
        },
        dismiss,
      ]
    }
    return [dismiss]
  }

  // Browsing versions in Memory does not acknowledge the notice. Needs Attention
  // keeps the explicit Acknowledge and Delete actions in its review dialog.
  const Frame: Component<{ view: MemoryNoticeView, children: JSX.Element }> = (frame) => {
    const title = () => item()?.title ?? 'Review Change'
    return (
      <Show
        when={props.inline}
        fallback={(
          <ReviewDialog
            title={title()}
            source={sourceLineText(frame.view)}
            askedAt={0}
            subject={subject()}
            isLoading={loading()}
            buttons={buttons()}
            busy={busy()}
            over={over()}
            onClose={() => props.onClose()}
            aside={<span class={reviewStyles.dismissNote}>{footerAsideText(frame.view)}</span>}
            testId="memory-notice-review"
          >
            {frame.children}
          </ReviewDialog>
        )}
      >
        <MemoryPanel inline title={title()} class={memoryStyles.dialog} busy={busy() !== undefined} onClose={props.onClose} data-testid="memory-versions">
          <section class={memoryStyles.dialogBody}>
            <p class={memoryStyles.muted}>{sourceLineText(frame.view)}</p>
            {frame.children}
            <Show when={over()}>{text => <NoticeBox warning>{text()}</NoticeBox>}</Show>
          </section>
          <footer class={actionsFooter}>
            <button type="button" class="outline" disabled={busy() !== undefined} onClick={() => props.onClose()}>Close</button>
          </footer>
        </MemoryPanel>
      </Show>
    )
  }

  return (
    <Show when={shown()}>
      {view => (
        <Frame view={view()}>
          <Show
            when={detail()}
            fallback={(
              <Show when={over() === undefined}>
                <Show
                  when={failure()}
                  fallback={(
                    <p class={reviewStyles.reading} role="status">
                      <Spinner size="xs" />
                      Reading the notice…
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
                <PresentContent view={response().notice ?? view()} names={names} />
                <Show when={(response().notice ?? view()).baselineExpired}>
                  <NoticeBox warning data-testid="memory-notice-expired">
                    {`Versions older than ${MEMORY_LIMITS.recoverDays} days are no longer available to restore.`}
                  </NoticeBox>
                </Show>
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
            {reason => (
              <div ref={box => onMount(() => box.scrollIntoView?.({ block: 'nearest' }))}>
                <NoticeBox warning data-testid="memory-notice-refusal">{reason()}</NoticeBox>
              </div>
            )}
          </Show>
        </Frame>
      )}
    </Show>
  )
}
