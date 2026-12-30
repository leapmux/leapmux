import type { Component } from 'solid-js'
import ArrowUpRight from 'lucide-solid/icons/arrow-up-right'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { ThemeChooser } from '~/components/common/ThemeChooser'
import { useThemeChooser } from '~/components/common/useThemeChooser'
import { themeStore } from '~/lib/themeStore'
import * as css from './TabLauncher.css'
import { TipOfTheDay } from './TipOfTheDay'
import { openPreferences, setShowAboutDialog } from './UserMenuState'

const QuickLinks: Component = () => {
  const themeBinding = useThemeChooser()
  return (
    <footer class={css.footer} data-testid="launcher-footer">
      <div class={css.footerInner}>
        <ThemeChooser
          value={themeBinding.value()}
          onChange={themeBinding.onChange}
          showLabel={false}
          compact
          systemMode={themeStore.systemMode()}
        />
        <nav class={css.footerLinks} aria-label="Quick links">
          <button type="button" class={css.footerLink} onClick={() => openPreferences('appearance')}>
            Appearance
          </button>
          <button type="button" class={css.footerLink} onClick={() => openPreferences('devtools')}>
            Dev Tools
          </button>
          <a class={css.footerLink} href="https://leapmux.dev/" target="_blank" rel="noopener noreferrer">
            Homepage
            <Icon icon={ArrowUpRight} size="xs" class={css.footerExternalIcon} aria-hidden="true" />
          </a>
          <a class={css.footerLink} href="https://github.com/leapmux/leapmux" target="_blank" rel="noopener noreferrer">
            GitHub
            <Icon icon={ArrowUpRight} size="xs" class={css.footerExternalIcon} aria-hidden="true" />
          </a>
          <button type="button" class={css.footerLink} onClick={() => setShowAboutDialog(true)}>
            About
          </button>
        </nav>
      </div>
    </footer>
  )
}

/** The welcome screen and empty Automations include quick links. A regular draft shows just the tip. */
export const LauncherFooter: Component<{ showLinks: boolean }> = props => (
  <div class={css.bottomBand}>
    <div class={props.showLinks ? undefined : css.workspaceTip}>
      <TipOfTheDay />
    </div>
    <Show when={props.showLinks}>
      <QuickLinks />
    </Show>
  </div>
)
