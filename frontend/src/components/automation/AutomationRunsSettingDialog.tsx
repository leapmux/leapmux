import type { Component } from 'solid-js'
import { createEffect, createSignal, on, onCleanup, Show } from 'solid-js'
import { workerAutomation } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { BusyLabel } from '~/components/common/BusyLabel'
import { Dialog } from '~/components/common/Dialog'
import { PillGroup } from '~/components/common/PillGroup'
import { Spinner } from '~/components/common/Spinner'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { machineName } from '~/components/memory/memoryNames'
import { AUTOMATION } from '~/generated/contracts/automations'
import { pluralize } from '~/lib/plural'
import { errorText } from '~/styles/shared.css'
import { failureText } from './automationActions'
import * as styles from './automationRuns.css'
import { bumpAutomationSettingsVersion } from './automationShell'

export interface AutomationRunsSettingDialogProps {
  workerId: string
  onClose: () => void
}

type KeepMode = 'number' | 'all'

export const AutomationRunsSettingDialog: Component<AutomationRunsSettingDialogProps> = (props) => {
  const [loading, setLoading] = createSignal(true)
  const [loadError, setLoadError] = createSignal<string>()
  const [loadedKeepRuns, setLoadedKeepRuns] = createSignal<number>(AUTOMATION.keepRuns.default)
  const [mode, setMode] = createSignal<KeepMode>('number')
  const [countText, setCountText] = createSignal(String(AUTOMATION.keepRuns.default))
  const [dryRunDeletes, setDryRunDeletes] = createSignal<number>()
  const [dryRunError, setDryRunError] = createSignal<string>()
  const [saving, setSaving] = createSignal(false)
  const [saveError, setSaveError] = createSignal<string>()

  const name = () => machineName(props.workerId)

  const load = async () => {
    setLoading(true)
    setLoadError(undefined)
    try {
      const { settings } = await workerAutomation.getAutomationSettings(props.workerId, {})
      const value = settings?.keepRuns ?? AUTOMATION.keepRuns.default
      setLoadedKeepRuns(value)
      if (value === 0) {
        setMode('all')
        setCountText(String(AUTOMATION.keepRuns.default))
      }
      else {
        setMode('number')
        setCountText(String(value))
      }
    }
    catch (err) {
      setLoadError(failureText(err, props.workerId))
    }
    finally {
      setLoading(false)
    }
  }

  createEffect(on(() => props.workerId, () => void load()))

  const parsedCount = (): number | undefined => {
    if (mode() === 'all')
      return 0
    const trimmed = countText().trim()
    if (!/^\d+$/.test(trimmed))
      return undefined
    const n = Number(trimmed)
    if (!Number.isSafeInteger(n) || n < AUTOMATION.keepRuns.min || n > AUTOMATION.keepRuns.max)
      return undefined
    return n
  }

  const countFault = (): string | undefined => {
    if (mode() === 'all' || parsedCount() !== undefined)
      return undefined
    return `Enter a whole number from ${AUTOMATION.keepRuns.min} to ${AUTOMATION.keepRuns.max}.`
  }

  const isLowering = (): boolean => {
    const next = parsedCount()
    if (loading() || next === undefined || next === 0)
      return false
    const current = loadedKeepRuns()
    return current === 0 || next < current
  }

  createEffect(() => {
    const next = parsedCount()
    if (!isLowering() || next === undefined) {
      setDryRunDeletes(undefined)
      setDryRunError(undefined)
      return
    }
    const controller = new AbortController()
    const timer = setTimeout(() => {
      void workerAutomation.setAutomationSettings(
        props.workerId,
        { settings: { keepRuns: next }, dryRun: true },
        { signal: controller.signal },
      ).then(({ deletedRuns }) => {
        if (!controller.signal.aborted) {
          setDryRunDeletes(deletedRuns)
          setDryRunError(undefined)
        }
      }).catch((err: unknown) => {
        if (!controller.signal.aborted) {
          setDryRunDeletes(undefined)
          setDryRunError(failureText(err, props.workerId))
        }
      })
    }, 250)
    onCleanup(() => {
      clearTimeout(timer)
      controller.abort()
    })
  })

  const canSave = () => !loading() && !loadError() && !saving() && parsedCount() !== undefined && parsedCount() !== loadedKeepRuns()

  const handleSave = async () => {
    const next = parsedCount()
    if (next === undefined || !canSave())
      return
    setSaving(true)
    setSaveError(undefined)
    try {
      await workerAutomation.setAutomationSettings(props.workerId, { settings: { keepRuns: next }, dryRun: false })
      bumpAutomationSettingsVersion(props.workerId)
      props.onClose()
    }
    catch (err) {
      setSaveError(failureText(err, props.workerId))
    }
    finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      title={`Automation Runs on ${name()}`}
      class={styles.settingDialog}
      busy={saving()}
      onClose={props.onClose}
      data-testid="automation-runs-setting-dialog"
    >
      <section class={styles.settingBody}>
        <div class={styles.settingTitle}>
          <WorkerIcon workerId={props.workerId} size="sm" />
          <span>{name()}</span>
        </div>
        <Show
          when={!loading()}
          fallback={(
            <div class={styles.loadingBox}>
              <Spinner size="sm" />
              <span>Loading…</span>
            </div>
          )}
        >
          <Show
            when={!loadError()}
            fallback={(
              <div class={styles.banner} role="alert">
                <div class={styles.bannerRow}>
                  <span class={styles.bannerTitle}>{loadError()}</span>
                  <button type="button" class="outline small" onClick={() => void load()}>Retry</button>
                </div>
              </div>
            )}
          >
            <div class={styles.sectionLabel} id="automation-keep-runs-mode-label">
              Finished runs to keep for each Automation
            </div>
            <div class={styles.settingControls}>
              <PillGroup
                label="Finished runs to keep for each Automation"
                options={[
                  { key: 'number' as const, label: 'Keep a number' },
                  { key: 'all' as const, label: 'Keep all' },
                ]}
                selectedKey={mode()}
                disabled={saving()}
                onSelect={setMode}
              />
              <Show when={mode() === 'number'}>
                <input
                  type="number"
                  aria-label="Finished runs to keep"
                  class={styles.settingNumber}
                  min={AUTOMATION.keepRuns.min}
                  max={AUTOMATION.keepRuns.max}
                  value={countText()}
                  disabled={saving()}
                  onInput={e => setCountText(e.currentTarget.value)}
                />
              </Show>
            </div>
            <Show when={countFault()}>
              {fault => <p class={errorText} role="alert">{fault()}</p>}
            </Show>
            <p class={styles.settingHelp}>
              Failed and stopped runs stay, and so does each run with a pinned tab, and each one to whose agent you wrote. They do not count here.
            </p>
            <p class={styles.settingHelp}>
              Files that Git ignores go with their worktree. A worktree with changed or new files stays.
            </p>
            <Show when={(dryRunDeletes() ?? 0) > 0}>
              <p class={styles.settingWarning} data-testid="automation-keep-runs-delete-warning">
                {`This deletes ${pluralize(dryRunDeletes()!, 'old run')} with their tabs, worktrees, and scratch folders.`}
              </p>
            </Show>
            <Show when={dryRunError()}>
              {err => <p class={errorText} role="alert">{err()}</p>}
            </Show>
            <Show when={saveError()}>
              {err => <p class={errorText} role="alert">{err()}</p>}
            </Show>
          </Show>
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={saving()} onClick={() => props.onClose()}>Cancel</button>
        <button
          type="button"
          disabled={!canSave()}
          aria-label={saving() ? 'Save' : undefined}
          onClick={() => void handleSave()}
        >
          <BusyLabel busy={saving()}>Save</BusyLabel>
        </button>
      </footer>
    </Dialog>
  )
}
