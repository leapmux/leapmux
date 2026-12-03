import type { Component } from 'solid-js'
import type { DiscoverSshConfigHostsResult } from '~/api/sshHosts'
import type { SshConfigHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { discoverSshConfigHosts } from '~/api/sshHosts'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { formatErrorMessage } from '~/lib/errors'
import { errorText } from '~/styles/shared.css'
import * as styles from './SshHostDialog.css'
import { formatSshEndpoint } from './sshHostFormat'

export interface SshConfigDiscoverySectionProps {
  gatewayId: string
  gatewayName: string
  selectedTarget: string
  onSelectHost: (host: SshConfigHost) => void
}

function formatConfigHostEndpoint(host: SshConfigHost): string {
  return formatSshEndpoint({
    target: host.hostname || host.alias,
    user: host.user,
    port: host.port,
  }, host.alias)
}

export const SshConfigDiscoverySection: Component<SshConfigDiscoverySectionProps> = (props) => {
  let disposed = false
  let discoverSeq = 0
  let discoverAbort: AbortController | undefined
  const discoveryCache = new Map<string, DiscoverSshConfigHostsResult>()

  const [discoveredHosts, setDiscoveredHosts] = createSignal<SshConfigHost[]>([])
  const [sshAvailable, setSshAvailable] = createSignal(true)
  const [discoverLoading, setDiscoverLoading] = createSignal(false)
  const [discoverError, setDiscoverError] = createSignal<string | null>(null)
  const [configFilter, setConfigFilter] = createSignal('')

  const filteredConfigHosts = createMemo(() => {
    const q = configFilter().trim().toLowerCase()
    const list = discoveredHosts()
    if (!q)
      return list
    return list.filter(host =>
      host.alias.toLowerCase().includes(q)
      || host.hostname.toLowerCase().includes(q)
      || host.user.toLowerCase().includes(q)
      || host.proxyJump.toLowerCase().includes(q),
    )
  })

  const discoveryHeading = () => (props.gatewayName
    ? `From ~/.ssh/config (on ${props.gatewayName})`
    : 'From ~/.ssh/config')

  async function loadConfigHosts(gwId: string, opts?: { force?: boolean }): Promise<void> {
    if (!gwId)
      return
    if (!opts?.force) {
      const cached = discoveryCache.get(gwId)
      if (cached) {
        discoverAbort?.abort()
        discoverAbort = undefined
        ++discoverSeq
        setDiscoverLoading(false)
        setDiscoverError(null)
        setSshAvailable(cached.sshAvailable)
        setDiscoveredHosts(cached.hosts)
        return
      }
    }
    discoverAbort?.abort()
    const controller = new AbortController()
    discoverAbort = controller
    const seq = ++discoverSeq
    if (!opts?.force) {
      setDiscoveredHosts([])
      setSshAvailable(true)
    }
    setDiscoverLoading(true)
    setDiscoverError(null)
    try {
      const res = await discoverSshConfigHosts(gwId, { signal: controller.signal })
      if (disposed || seq !== discoverSeq)
        return
      discoveryCache.set(gwId, res)
      setSshAvailable(res.sshAvailable)
      setDiscoveredHosts(res.hosts)
    }
    catch (err) {
      if (disposed || seq !== discoverSeq)
        return
      setDiscoverError(formatErrorMessage(err, 'Failed to read ~/.ssh/config.'))
    }
    finally {
      if (!disposed && seq === discoverSeq)
        setDiscoverLoading(false)
    }
  }

  createEffect(() => {
    const gwId = props.gatewayId
    if (!gwId) {
      discoverAbort?.abort()
      discoverAbort = undefined
      ++discoverSeq
      setDiscoverLoading(false)
      return
    }
    void loadConfigHosts(gwId)
  })

  onCleanup(() => {
    disposed = true
    discoverAbort?.abort()
  })

  return (
    <div class={styles.discoverySection}>
      <div class={styles.discoveryHeader}>
        <span class={styles.discoveryTitle} data-testid="ssh-config-heading">{discoveryHeading()}</span>
        <div class={styles.discoveryControls}>
          <input
            type="text"
            class={styles.discoveryFilter}
            placeholder="Filter..."
            aria-label="Filter SSH config hosts"
            data-testid="ssh-config-filter"
            value={configFilter()}
            onInput={e => setConfigFilter(e.currentTarget.value)}
          />
          <IconButton
            icon={RefreshCw}
            size="sm"
            title="Refresh SSH config"
            data-testid="ssh-config-refresh"
            state={discoverLoading()
              ? IconButtonState.Loading
              : IconButtonState.Enabled}
            onClick={() => void loadConfigHosts(props.gatewayId, { force: true })}
          />
        </div>
      </div>

      <Show when={!sshAvailable()}>
        <Alert variant="warning" data-testid="ssh-binary-missing">
          <div class={styles.alertRow}>
            <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
            <span>OpenSSH (ssh) was not found in PATH. Install OpenSSH before connecting over SSH.</span>
          </div>
        </Alert>
      </Show>

      <Show when={discoverError()}>
        {msg => <div class={errorText} role="alert">{msg()}</div>}
      </Show>

      <Show when={sshAvailable()}>
        <div class={styles.discoveryList} data-testid="ssh-config-list">
          <Show
            when={filteredConfigHosts().length > 0}
            fallback={(
              <div class={styles.discoveryEmpty}>
                {discoverLoading()
                  ? 'Reading ~/.ssh/config...'
                  : 'No hosts found in ~/.ssh/config'}
              </div>
            )}
          >
            <For each={filteredConfigHosts()}>
              {host => (
                <button
                  type="button"
                  class={styles.discoveryItem}
                  classList={{
                    [styles.discoveryItemSelected]: props.selectedTarget.trim() === host.alias,
                  }}
                  data-testid={`ssh-config-host-${host.alias}`}
                  onClick={() => props.onSelectHost(host)}
                >
                  <span class={styles.discoveryAlias}>{host.alias}</span>
                  <span class={styles.discoveryMeta}>
                    <span>{formatConfigHostEndpoint(host)}</span>
                    <Show when={host.proxyJump}>
                      <span>{`via ${host.proxyJump}`}</span>
                    </Show>
                    <Show when={host.alreadySaved}>
                      <span class={styles.savedBadge}>Saved</span>
                    </Show>
                  </span>
                </button>
              )}
            </For>
          </Show>
        </div>
      </Show>
    </div>
  )
}
