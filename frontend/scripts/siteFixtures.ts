/**
 * The fixture repositories of the site media generator (generate-site-media.ts): one payments-api
 * repository with three linked worktrees, each with the changes that the screenshots show, and a
 * repository of its own for each scene that must not share one.
 */

import { copyFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { PICK_PAGES_DIR } from '../tests/e2e/helpers/testPages'
import { initGitRepo } from '../tests/e2e/helpers/worktree'
import { fixtureGit } from './fixtureGit'
import { settingsPageHtml } from './siteBrowserPage'

export interface FixtureRepos {
  paymentsMain: string
  wtRetryJitter: string
  wtWebhookSigs: string
  wtTokenRace: string
  telemetryRepo: string
  mobileRepo: string
  /** The web app of the Browser tab screenshots. The page gives its `src/SaveBar.tsx` as the source of Save (siteBrowserPage.ts). */
  billingWebRepo: string
  backoffPath: string
  mobileBackoffPath: string
  webhookPath: string
  readmePath: string
}

const README_CONTENT = `# payments-api

Checkout retry backoff and signed webhook delivery service.

## Retry policy

Outgoing webhook deliveries use **full-jitter exponential backoff** capped at \`30s\` so retrying clients never synchronize after a downstream outage:

\`\`\`go
ceiling := min(baseBackoff<<min(attempt, 10), maxBackoff)
delay := rand.N(ceiling + 1)
\`\`\`

## Packages

- \`internal/retry\` — jittered backoff calculator and cap enforcement
- \`internal/handler\` — webhook receiver and HMAC-SHA256 verification
- \`internal/auth\` — thread-safe token cache with \`sync.RWMutex\`
`

const BACKOFF_BEFORE = `package retry

import "time"

const (
\tbaseBackoff = 150 * time.Millisecond
\tmaxBackoff  = 30 * time.Second
)

// CalculateBackoff returns the delay before retrying an HTTP call.
func CalculateBackoff(attempt int) time.Duration {
\tif attempt <= 0 {
\t\treturn baseBackoff
\t}
\tdelay := baseBackoff << min(attempt, 10)
\tif delay > maxBackoff {
\t\tdelay = maxBackoff
\t}
\treturn delay
}
`

export const BACKOFF_OLD_SNIPPET = `import "time"

const (
\tbaseBackoff = 150 * time.Millisecond
\tmaxBackoff  = 30 * time.Second
)

// CalculateBackoff returns the delay before retrying an HTTP call.
func CalculateBackoff(attempt int) time.Duration {
\tif attempt <= 0 {
\t\treturn baseBackoff
\t}
\tdelay := baseBackoff << min(attempt, 10)
\tif delay > maxBackoff {
\t\tdelay = maxBackoff
\t}
\treturn delay
}`

export const BACKOFF_NEW_SNIPPET = `import (
\t"math/rand/v2"
\t"time"
)

const (
\tbaseBackoff = 150 * time.Millisecond
\tmaxBackoff  = 30 * time.Second
)

// CalculateBackoff returns a full-jitter delay before retrying an HTTP call.
func CalculateBackoff(attempt int) time.Duration {
\tif attempt <= 0 {
\t\treturn baseBackoff
\t}
\tceiling := min(baseBackoff<<min(attempt, 10), maxBackoff)
\treturn rand.N(ceiling + 1)
}`

const BACKOFF_TEST = `package retry

import (
\t"testing"
\t"time"
)

func TestCalculateBackoffRespectsCap(t *testing.T) {
\tfor attempt := 0; attempt < 20; attempt++ {
\t\td := CalculateBackoff(attempt)
\t\tif d < 0 || d > maxBackoff {
\t\t\tt.Fatalf("attempt %d: backoff %v outside [0, %v]", attempt, d, maxBackoff)
\t\t}
\t}
}

func TestCalculateBackoffZeroAttempt(t *testing.T) {
\tif got := CalculateBackoff(0); got != baseBackoff {
\t\tt.Fatalf("attempt 0: got %v, want %v", got, baseBackoff)
\t}
}

func TestCalculateBackoffSpreadsAttempts(t *testing.T) {
\tseen := make(map[time.Duration]struct{})
\tfor range 32 {
\t\tseen[CalculateBackoff(4)] = struct{}{}
\t}
\tif len(seen) < 2 {
\t\tt.Fatalf("expected jittered samples, got %d distinct values", len(seen))
\t}
}
`

const WEBHOOK_INITIAL = `package handler

import "net/http"

func HandleWebhook(w http.ResponseWriter, r *http.Request) {
\tw.WriteHeader(http.StatusAccepted)
}
`

const WEBHOOK_RETRY_STAGED = `package handler

import (
\t"net/http"
\t"strconv"
)

func HandleWebhook(w http.ResponseWriter, r *http.Request) {
\tif attempt, err := strconv.Atoi(r.Header.Get("X-Retry-Attempt")); err == nil && attempt > 0 {
\t\tw.Header().Set("X-Backoff-Policy", "exponential")
\t}
\tw.WriteHeader(http.StatusAccepted)
}
`

const WEBHOOK_RETRY_MOD = `package handler

import (
\t"net/http"
\t"strconv"
)

func HandleWebhook(w http.ResponseWriter, r *http.Request) {
\tif attempt, err := strconv.Atoi(r.Header.Get("X-Retry-Attempt")); err == nil && attempt > 0 {
\t\tw.Header().Set("X-Backoff-Policy", "full-jitter")
\t\tw.Header().Set("X-Backoff-Cap", "30s")
\t}
\tw.WriteHeader(http.StatusAccepted)
}
`

const WEBHOOK_HMAC_MOD = `package handler

import (
\t"crypto/hmac"
\t"crypto/sha256"
\t"encoding/hex"
\t"net/http"
)

func VerifySignature(secret, payload []byte, header string) bool {
\tmac := hmac.New(sha256.New, secret)
\tmac.Write(payload)
\texpected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
\treturn hmac.Equal([]byte(expected), []byte(header))
}

func HandleWebhook(w http.ResponseWriter, r *http.Request) {
\tw.WriteHeader(http.StatusAccepted)
}
`

const TOKEN_INITIAL = `package auth

import "time"

type TokenCache struct {
\tvalue     string
\texpiresAt time.Time
}

func (c *TokenCache) Valid(now time.Time) bool {
\treturn c.value != "" && now.Before(c.expiresAt)
}
`

const TOKEN_RACE_MOD = `package auth

import (
\t"sync"
\t"time"
)

type TokenCache struct {
\tmu        sync.RWMutex
\tvalue     string
\texpiresAt time.Time
}

func (c *TokenCache) Valid(now time.Time) bool {
\tc.mu.RLock()
\tdefer c.mu.RUnlock()
\treturn c.value != "" && now.Before(c.expiresAt)
}
`

const BILLING_WEB_PACKAGE_JSON = `${JSON.stringify({
  name: 'billing-web',
  private: true,
  type: 'module',
  scripts: { dev: 'vite' },
}, null, 2)}\n`

function writeFile(filePath: string, content: string): void {
  mkdirSync(dirname(filePath), { recursive: true })
  writeFileSync(filePath, content, 'utf8')
}

export function createFixtureRepos(runDir: string): FixtureRepos {
  const paymentsMain = join(runDir, 'repos', 'payments-api')
  mkdirSync(paymentsMain, { recursive: true })
  initGitRepo(paymentsMain)
  fixtureGit(paymentsMain, 'remote', 'add', 'origin', 'https://github.com/acme/payments-api.git')

  writeFile(join(paymentsMain, 'go.mod'), 'module acme.dev/payments\n\ngo 1.24\n')
  writeFile(join(paymentsMain, 'README.md'), README_CONTENT)
  fixtureGit(paymentsMain, 'add', '.')
  fixtureGit(paymentsMain, 'commit', '-m', 'chore: scaffold payments-api module and docs')

  writeFile(join(paymentsMain, 'internal/retry/backoff.go'), BACKOFF_BEFORE)
  fixtureGit(paymentsMain, 'add', '.')
  fixtureGit(paymentsMain, 'commit', '-m', 'feat(retry): add exponential backoff helper')

  writeFile(join(paymentsMain, 'internal/handler/webhook.go'), WEBHOOK_INITIAL)
  writeFile(join(paymentsMain, 'internal/auth/token.go'), TOKEN_INITIAL)
  fixtureGit(paymentsMain, 'add', '.')
  fixtureGit(paymentsMain, 'commit', '-m', 'feat(webhook): add handler and token cache')

  // Create linked worktrees whose leaf directory basename is `payments-api` so
  // the File Browser root node displays `payments-api` cleanly.
  const wtRetryJitter = join(runDir, 'wt', 'retry-jitter', 'payments-api')
  const wtWebhookSigs = join(runDir, 'wt', 'webhook-signatures', 'payments-api')
  const wtTokenRace = join(runDir, 'wt', 'token-refresh-race', 'payments-api')
  mkdirSync(dirname(wtRetryJitter), { recursive: true })
  mkdirSync(dirname(wtWebhookSigs), { recursive: true })
  mkdirSync(dirname(wtTokenRace), { recursive: true })

  fixtureGit(paymentsMain, 'worktree', 'add', '-b', 'feat/retry-jitter', wtRetryJitter)
  fixtureGit(paymentsMain, 'worktree', 'add', '-b', 'feat/webhook-signatures', wtWebhookSigs)
  fixtureGit(paymentsMain, 'worktree', 'add', '-b', 'fix/token-refresh-race', wtTokenRace)

  // Seed realistic working-tree diffs so File Browser and sidebar diff badges
  // display authentic modified/untracked files. Stage one change on webhook.go
  // before writing the working-tree edit so the Split Diff toolbar exposes both
  // `vs Working` and `vs Staged` controls.
  writeFile(join(wtRetryJitter, 'internal/handler/webhook.go'), WEBHOOK_RETRY_STAGED)
  fixtureGit(wtRetryJitter, 'add', 'internal/handler/webhook.go')
  writeFile(join(wtRetryJitter, 'internal/handler/webhook.go'), WEBHOOK_RETRY_MOD)
  writeFile(join(wtRetryJitter, 'internal/retry/backoff_test.go'), BACKOFF_TEST)
  writeFile(join(wtWebhookSigs, 'internal/handler/webhook.go'), WEBHOOK_HMAC_MOD)
  writeFile(join(wtTokenRace, 'internal/auth/token.go'), TOKEN_RACE_MOD)

  // Secondary repository for a collapsed workspace in the sidebar.
  const telemetryRepo = join(runDir, 'repos', 'telemetry-store')
  mkdirSync(telemetryRepo, { recursive: true })
  initGitRepo(telemetryRepo)
  fixtureGit(telemetryRepo, 'remote', 'add', 'origin', 'https://github.com/acme/telemetry-store.git')
  writeFile(join(telemetryRepo, 'go.mod'), 'module github.com/acme/telemetry-store\n\ngo 1.24\n')
  writeFile(join(telemetryRepo, 'store/wal.go'), 'package store\n\nconst JournalMode = "DELETE"\n')
  fixtureGit(telemetryRepo, 'add', '.')
  fixtureGit(telemetryRepo, 'commit', '-m', 'feat: initial telemetry store')
  fixtureGit(telemetryRepo, 'checkout', '-b', 'perf/sqlite-wal')
  writeFile(
    join(telemetryRepo, 'store/wal.go'),
    'package store\n\nconst (\n\tJournalMode     = "WAL"\n\tBusyTimeoutMS   = 5000\n\tSynchronousMode = "NORMAL"\n)\n',
  )

  // Dedicated repository for the self-contained mobile-layout screenshot so its
  // inline-diff turn stays independent from the main workspace's Mermaid reply.
  const mobileRepo = join(runDir, 'repos', 'mobile', 'payments-api')
  mkdirSync(mobileRepo, { recursive: true })
  initGitRepo(mobileRepo)
  fixtureGit(mobileRepo, 'remote', 'add', 'origin', 'https://github.com/acme/payments-api.git')
  writeFile(join(mobileRepo, 'go.mod'), 'module acme.dev/payments\n\ngo 1.24\n')
  writeFile(join(mobileRepo, 'internal/retry/backoff.go'), BACKOFF_BEFORE)
  writeFile(join(mobileRepo, 'internal/retry/backoff_test.go'), BACKOFF_TEST)
  fixtureGit(mobileRepo, 'add', '.')
  fixtureGit(mobileRepo, 'commit', '-m', 'feat(retry): add exponential backoff helper')
  fixtureGit(mobileRepo, 'checkout', '-b', 'feat/retry-jitter')

  // The web app of the Browser tab screenshots. A pick resolves the source location that the page
  // states by its suffix among the files of the agent's working directory, so the save bar of the
  // page must exist here. The file is the one that the Worker's pick fixtures hold, so the Go
  // tests, the pick spec, and these screenshots read one copy.
  const billingWebRepo = join(runDir, 'repos', 'billing-web')
  mkdirSync(billingWebRepo, { recursive: true })
  initGitRepo(billingWebRepo)
  fixtureGit(billingWebRepo, 'remote', 'add', 'origin', 'https://github.com/acme/billing-web.git')
  writeFile(join(billingWebRepo, 'package.json'), BILLING_WEB_PACKAGE_JSON)
  writeFile(join(billingWebRepo, 'settings.html'), settingsPageHtml('light'))
  mkdirSync(join(billingWebRepo, 'src'), { recursive: true })
  copyFileSync(join(PICK_PAGES_DIR, 'src', 'SaveBar.tsx'), join(billingWebRepo, 'src', 'SaveBar.tsx'))
  fixtureGit(billingWebRepo, 'add', '.')
  fixtureGit(billingWebRepo, 'commit', '-m', 'feat(settings): add the billing settings page')
  fixtureGit(billingWebRepo, 'checkout', '-b', 'fix/settings-save')

  return {
    paymentsMain,
    wtRetryJitter,
    wtWebhookSigs,
    wtTokenRace,
    telemetryRepo,
    mobileRepo,
    billingWebRepo,
    backoffPath: join(wtRetryJitter, 'internal/retry/backoff.go'),
    mobileBackoffPath: join(mobileRepo, 'internal/retry/backoff.go'),
    webhookPath: join(wtRetryJitter, 'internal/handler/webhook.go'),
    readmePath: join(wtRetryJitter, 'README.md'),
  }
}
