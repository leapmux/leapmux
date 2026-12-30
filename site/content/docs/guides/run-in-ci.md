---
title: "Run Agents from CI"
description: "Build and test a commit on your own machine from a CI job, let an agent review the change, and fail the job when the build or the review fails."
type: docs
weight: 6
---

This guide creates a GitHub Actions job that uses one of your own machines. The job builds and tests a commit there, and then an agent reviews the change. The job fails when the tests fail or when the agent finds a serious bug.

You can use the same commands in every other CI system. If you only want an agent to run on a schedule or when a check command fails on your own machine, use an [Automation](/docs/automations/) instead of an external CI runner.

## Before you begin

- A [Hub that the CI runner can reach](/docs/guides/host-a-hub/) over HTTPS. The examples use `https://hub.example.com`.
- An administrator of this Hub, who creates a token in step 1.
- One of your machines, connected to this Hub as a [Worker](/docs/machines/workers/). The Worker is the program that runs the agents there. The examples call the machine `build-box`. It has:
  - Claude Code, installed and signed in
  - A clone of the repository in `/srv/app`, where `git fetch` works without a password
  - A folder `/srv/ci`, where the account that runs LeapMux can write
- A workspace with the title `CI`, which you create in the app with the account that owns `build-box`.

{{< callout type="warning" >}}
The job runs commands on your machine with your rights. Use it only for commits of people that you trust, and never for pull requests from forks.
{{< /callout >}}

## 1. Create a token

A token belongs to one account and reaches only the Workers and workspaces of that account. An administrator of the Hub creates it for the account that owns `build-box`. In this example, that is `alice`.

On a computer with a web browser, the `leapmux` command, and `jq`, the administrator runs these commands in a new terminal window outside LeapMux:

```sh
export LEAPMUX_CONTROL_CONFIG_DIR="$(mktemp -d)"
leapmux auth login --hub https://hub.example.com \
  --scope "admin:users workspace:write agent:write worker:exec git:read"
leapmux admin api-token issue alice --hub https://hub.example.com \
  --installation-name "CI of app" --ttl 7776000 \
  --scope "workspace:write agent:write worker:exec git:read" --json |
  jq -r '.data.access_token // .error.message'
leapmux auth logout --hub https://hub.example.com
```

The third command can open the browser again to check who you are. Then it prints the token once, or the reason why it failed. The last command ends the sign-in of the administrator, and the token stays valid.

- The first line makes a new, empty folder for this sign-in. Without it, the sign-in replaces your normal one.
- The sign-in needs each permission of the token, because nobody can give more than they have.
- `--ttl 7776000` makes the token valid for 90 days, and {{< duration absolute-cap >}} is the maximum. The token does not renew itself, so create a new one before it ends.

Save the token as the secret `LEAPMUX_TOKEN` of the repository on GitHub.

## 2. Add the job

Save this file as `.github/workflows/check.yaml`. Change the values under `env`, the build command, and the text for the agent:

```yaml
name: Build and review
on:
  push:
    branches-ignore: [main]

jobs:
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 60
    env:
      LEAPMUX_HUB: https://hub.example.com
      WORKER: name:build-box
      REPO: /srv/app
      CHECKOUT: /srv/ci/${{ github.run_id }}-${{ github.run_attempt }}
    steps:
      - name: Install LeapMux and sign in
        env:
          LEAPMUX_TOKEN: ${{ secrets.LEAPMUX_TOKEN }}
        run: |
          curl -fsSL https://leapmux.dev/install.sh | sh
          export LEAPMUX_CONTROL_CONFIG_DIR="$RUNNER_TEMP/leapmux"
          printf '%s' "$LEAPMUX_TOKEN" |
            "$HOME/.local/bin/leapmux" auth login --hub "$LEAPMUX_HUB" --with-token
          echo "LEAPMUX_CONTROL_CONFIG_DIR=$LEAPMUX_CONTROL_CONFIG_DIR" >> "$GITHUB_ENV"
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Check out the commit on the Worker
        run: |
          leapmux worker exec "$WORKER" --dir "$REPO" -- git fetch origin main "$GITHUB_SHA"
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree add --detach "$CHECKOUT" "$GITHUB_SHA"

      - name: Build and test
        run: |
          leapmux worker exec "$WORKER" --dir "$CHECKOUT" --timeout 30m -- \
            bash -lc 'npm ci && npm test'

      - name: Review the change
        run: |
          AGENT=$(leapmux agent open --provider claude --permissions smart -q \
            --worker "$WORKER" --workspace title:CI --dir "$CHECKOUT" \
            --title "Review $GITHUB_RUN_ID" \
            --request-id "open-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT")
          echo "AGENT=$AGENT" >> "$GITHUB_ENV"
          cat > schema.json <<'JSON'
          {
            "type": "object",
            "required": ["blocking", "summary"],
            "properties": {
              "blocking": { "type": "boolean" },
              "summary": { "type": "string" }
            }
          }
          JSON
          leapmux agent send "$AGENT" --wait --timeout 15m --output-schema schema.json \
            --request-id "review-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
            "Review the change from origin/main to HEAD. Do not change files. Set blocking to true only for a bug that must be fixed before the merge." \
            > review.json
          cat review.json
          jq -e '.blocking | not' review.json

      - name: Clean up
        if: always()
        run: |
          [ -z "$AGENT" ] || leapmux agent close "$AGENT" --worktree keep --allow-busy || true
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree remove --force "$CHECKOUT"
```

Push a branch. The job prints the output of the tests and the review as JSON. While the agent works, you also see it as a tab in the workspace `CI`.

## How the job works

- **`worker exec` returns the exit code of the program.** A failed test therefore fails the step.
- **The commit gets its own folder on the Worker.** Two jobs can run at the same time, and your clone in `/srv/app` stays as it is.
- **The reply is checked.** With `--output-schema`, the reply is JSON in the form of the schema, or the command fails. `jq -e` fails the step when `blocking` is `true`.
- **Nobody answers a question.** If the agent asks for an approval, `agent send` stops with exit code 6. With `--permissions smart`, the agent asks less often. See [Permissions and Approvals](/docs/agents/permissions/).
- **The token stays valid.** The job does not run `leapmux auth logout`, because that command ends the token for all later jobs.

Everybody who has the token can run programs on all Workers of its account. Give each repository its own token, so that you can end one alone. To end a token, sign in to LeapMux in a browser with its account (`alice`), open **Preferences → Apps**, and click **Revoke** beside the name of the token, `CI of app`. A new password for this account also ends all its tokens.

## If something goes wrong

| Exit code | Cause | What to do |
| --- | --- | --- |
| 3 | The token expired or was revoked, or it lacks a permission. | Create a new token. |
| 4 | The account of the token has no Worker `build-box` or no workspace `CI`. | Check the names and the account. |
| 6 | The agent asked something, the time ended, or no reply matched the schema. | Open the tab in the workspace `CI` while the job runs, or give the agent a clearer task. |
| 7 | The Worker is offline. | Start it, and run the job again. |

- **The error is `version_mismatch`:** The job installs the newest version of LeapMux, and your Hub or `build-box` has an older one. [Upgrade both](/docs/self-hosting/upgrade-backup-remove/). To keep the job on the version of your Hub, set [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command) for the install script. A pre-release disappears after three newer ones, so this helps for long only with a stable release.
- **The Worker does not find `npm`:** `bash -lc` reads the profile of the account. Add the program to the `PATH` there.
- **`git fetch` fails:** The account on the Worker needs its own access to the repository, for example a deploy key.

## Next steps

- [Wait for Agents, Terminals, and Events](/docs/cli/waits-and-events/) — more ways to wait for an agent.
- [Run Commands on Another Machine](/docs/cli/remote-commands/) — copy files, and tell a failed program from a failed connection.
- [CLI Reference](/docs/reference/cli-reference/#exit-codes) — every exit code.
