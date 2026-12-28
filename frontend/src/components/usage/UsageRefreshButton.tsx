import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { UsageStore, UsageWorkerTarget } from '~/stores/usage.store'
import { createSignal } from 'solid-js'
import { RefreshButton } from '~/components/common/RefreshButton'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { usageStore } from '~/stores/usage.store'

interface UsageRefreshButtonProps {
  workers: readonly UsageWorkerTarget[]
  providers?: readonly AgentProvider[]
  store?: UsageStore
  loading?: boolean
  scanHistory?: boolean
  onRefresh?: () => void
  testId: string
  size?: 'sm' | 'md'
}

export function UsageRefreshButton(props: UsageRefreshButtonProps) {
  const [refreshing, setRefreshing] = createSignal(false)
  const offline = () => !props.workers.some(w => w.online)
  const refresh = async (event: MouseEvent) => {
    event.stopPropagation()
    event.preventDefault()
    if (refreshing() || offline())
      return
    const workers = props.workers
    setRefreshing(true)
    try {
      const result = await (props.store ?? usageStore).refreshQuotas(props.providers, true, {
        workers,
        scanHistory: props.scanHistory ?? false,
      })
      const statuses = Object.values(result.providerStatusesByWorker).flat()
      const failed = workers.filter(w => Object.hasOwn(result.errors, w.id))
      if (failed.length > 0)
        showWarnToast(`Could not refresh usage on ${failed.map(w => w.name).join(', ')}.`)
      else if (statuses.some(s => s.errorMessage))
        showWarnToast('Some agents could not report their limits. LeapMux kept their last readings.')
      else if (statuses.some(s => s.servedFromCache))
        showInfoToast('Some limits still show the last reading. The Worker must wait before it can ask again.')
    }
    catch (err) {
      showWarnToast('Failed to refresh limits', err)
    }
    finally {
      props.onRefresh?.()
      setRefreshing(false)
    }
  }

  return (
    <RefreshButton
      title={offline() ? 'No online Workers to refresh' : props.onRefresh ? 'Refresh Usage' : 'Refresh Limits'}
      size={props.size ?? 'md'}
      onClick={e => void refresh(e)}
      loading={refreshing() || props.loading}
      disabled={offline()}
      data-testid={props.testId}
    />
  )
}
