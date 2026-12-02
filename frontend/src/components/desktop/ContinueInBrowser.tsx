import type { Component } from 'solid-js'
import { useNavigate } from '@solidjs/router'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import Globe from 'lucide-solid/icons/globe'
import { createSignal, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { useAuth } from '~/context/AuthContext'
import { formatErrorMessage } from '~/lib/errors'
import { hubOrigin, openHubPage } from '~/lib/hubSite'
import { loadSystemInfo } from '~/lib/systemInfo'
import * as ceremonyPage from './ceremonyPage.css'
import * as styles from './ContinueInBrowser.css'

/**
 * Shown in desktop remote-Hub mode in place of a ceremony page that needs
 * the Hub's origin (sign-up, setup, recovery, email verification, step-up).
 * Opens the corresponding Hub page in the system browser.
 */
export const ContinueInBrowser: Component<{
  onCheck?: () => Promise<void>
}> = (props) => {
  const navigate = useNavigate()
  const auth = useAuth()
  const [error, setError] = createSignal('')
  const [checking, setChecking] = createSignal(false)

  const handleOpen = async (): Promise<void> => {
    try {
      await openHubPage(`${window.location.pathname}${window.location.search}`)
    }
    catch (err) {
      setError(formatErrorMessage(err))
    }
  }

  const handleCheckAgain = async (): Promise<void> => {
    setChecking(true)
    setError('')
    try {
      if (props.onCheck) {
        await props.onCheck()
      }
      else {
        const [, adopted] = await Promise.all([
          loadSystemInfo(true),
          auth.reloadUser(),
        ])
        if (!adopted)
          throw new Error('The account changed while LeapMux checked it. Try again.')
      }
    }
    catch (err) {
      setError(formatErrorMessage(err))
    }
    finally {
      setChecking(false)
    }
  }

  return (
    <div class={ceremonyPage.container}>
      <div class={ceremonyPage.card}>
        <div class={ceremonyPage.header}>
          <h1 class={ceremonyPage.title}>Continue in your browser</h1>
          <p class={ceremonyPage.hubPill}>
            <Icon icon={Globe} size="xs" class={ceremonyPage.hubIcon} />
            <span>{`Hub: ${hubOrigin()}`}</span>
          </p>
        </div>
        <p class={ceremonyPage.description}>
          This step runs on the Hub's own page.
        </p>
        <div class={ceremonyPage.actions}>
          <button type="button" onClick={() => void handleOpen()}>
            Open in browser
          </button>
          <button type="button" class="outline" onClick={() => void handleCheckAgain()} disabled={checking()}>
            Check again
          </button>
        </div>
        <Show when={error()}>
          <p class={ceremonyPage.error}>{error()}</p>
        </Show>
        <div class={ceremonyPage.footer}>
          <button type="button" class={styles.backLink} onClick={() => navigate('/login')}>
            <Icon icon={ArrowLeft} size="xs" />
            <span>Back to sign-in</span>
          </button>
        </div>
      </div>
    </div>
  )
}
