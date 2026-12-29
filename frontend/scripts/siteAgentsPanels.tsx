import { render } from 'solid-js/web'
import * as styles from '../src/components/settings/agents/Agents.css'
import { AgentsControl } from '../src/components/settings/agents/AgentsControl'
import { LaunchDefaults } from '../src/components/settings/LaunchDefaults'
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
  <main class={styles.panel} style={{ 'padding': 'var(--space-6)', 'max-width': '48rem', 'margin': 'auto', 'gap': 'var(--space-6)' }}>
    <section style={{ 'display': 'flex', 'flex-direction': 'column', 'gap': 'var(--space-3)' }}>
      <h2 style={{ margin: 0 }}>Launch defaults</h2>
      <LaunchDefaults />
    </section>
    <section style={{ 'display': 'flex', 'flex-direction': 'column', 'gap': 'var(--space-2)' }}>
      <h2 style={{ margin: 0 }}>Agents on your Workers</h2>
      <p class={styles.subtitle}>{AGENTS_DIAGNOSTICS_HELP}</p>
      <AgentsControl />
    </section>
  </main>
), document.body)
