import { render } from 'solid-js/web'
import * as styles from '../src/components/settings/devtools/Devtools.css'
import { DevtoolsControl } from '../src/components/settings/devtools/DevtoolsControl'
import { DEVTOOLS_HELP } from '../src/components/settings/devtools/repair'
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
  <main class={styles.panel} style={{ 'padding': 'var(--space-6)', 'max-width': '46rem', 'margin': 'auto' }}>
    <h2>Developer tools</h2>
    <p class={styles.subtitle}>{DEVTOOLS_HELP}</p>
    <DevtoolsControl />
  </main>
), document.body)
