import { render } from 'solid-js/web'
import * as styles from '../src/components/settings/agents/Agents.css'
import { AgentsControl } from '../src/components/settings/agents/AgentsControl'
import { AGENTS_DIAGNOSTICS_HELP } from '../src/lib/agentReadiness'
import { defaultTheme } from '../src/styles/themes/default'
import '@knadh/oat/oat.min.css'
import '../src/styles/global.css'

const params = new URLSearchParams(location.search)
document.documentElement.setAttribute('data-ui-light', defaultTheme.defaults.light)
document.documentElement.setAttribute('data-ui-dark', defaultTheme.defaults.dark)
document.documentElement.setAttribute('data-theme', params.get('theme') === 'dark'
  ? 'dark'
  : 'light')
render(() => (
  <main class={styles.panel} style={{ 'padding': 'var(--space-6)', 'max-width': '48rem', 'margin': 'auto' }}>
    <h2>Agents on your Workers</h2>
    <p class={styles.subtitle}>{AGENTS_DIAGNOSTICS_HELP}</p>
    <AgentsControl />
  </main>
), document.body)
