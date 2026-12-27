import { render } from 'solid-js/web'
import * as styles from '../src/components/settings/agents/Agents.css'
import { AgentsControl } from '../src/components/settings/agents/AgentsControl'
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
    <p class={styles.subtitle}>
      Check whether each agent can start on each of your Workers, and see what stops one. A check starts the program of each agent and stops it again. The gateway of Hermes can stay running. A check sends no message to a model.
    </p>
    <AgentsControl />
  </main>
), document.body)
