import type { Component } from 'solid-js'
import type { NoAnswer } from '~/stores/accountStoreWait'
import { warningBanner } from '~/styles/shared.css'
import * as styles from './workspaceList.css'

const TEXTS: Record<NoAnswer, string> = {
  offline: 'No machine is online. Your machines keep the titles of your workspaces, so start one of them.',
  silent: 'Your machines keep the titles of your workspaces, and none of the online ones answers. Restart one of them, or start another one.',
}

/** Says why no workspace shows its title. It has no button, because only the user can start a machine. */
export const TitlesOfflineNotice: Component<{ missing: NoAnswer }> = props => (
  <div class={styles.titlesNotice}>
    <p class={warningBanner} role="status" data-testid="titles-offline-notice">{TEXTS[props.missing]}</p>
  </div>
)
