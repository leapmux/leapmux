---
title: "通过 CI 运行智能体"
description: "通过 CI 作业在您自己的机器上构建并测试某个提交，让智能体审查更改，并在构建或审查失败时使作业失败。"
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

本指南介绍如何创建一个 GitHub Actions 作业，并让它使用您自己的一台机器。该作业在这台机器上构建并测试一个提交，然后由智能体审查更改。如果测试失败，或者智能体发现严重错误，作业就会失败。

您可以在其他任何 CI 系统中使用相同的命令。如果您只希望在自己的机器上按计划或在检查命令失败时运行智能体，请改用[自动化](/docs/automations/)，而无需使用外部 CI 运行器。

## 开始之前 {#before-you-begin}

- 一个 [CI 运行器可以通过 HTTPS 访问的 Hub](/docs/guides/host-a-hub/)。示例使用 `https://hub.example.com`。
- 该 Hub 的一名管理员，由其在第 1 步中创建令牌。
- 您的一台机器，已作为 [Worker](/docs/machines/workers/) 连接到该 Hub。Worker 是在该机器上运行智能体的程序。示例将这台机器称为 `build-box`。该机器上有：
  - Claude Code，已安装并登录
  - 位于 `/srv/app` 的仓库克隆，在其中运行 `git fetch` 不需要密码
  - 文件夹 `/srv/ci`，运行 LeapMux 的账户可以写入其中
- 一个标题为 `CI` 的工作空间，由您使用拥有 `build-box` 的账户在应用中创建。

{{< callout type="warning" >}}
该作业会以您的权限在您的机器上运行命令。请仅将其用于您信任的人的提交，切勿用于来自 fork 仓库的拉取请求。
{{< /callout >}}

## 1. 创建令牌 {#1-create-a-token}

令牌属于一个账户，并且只能访问该账户的 Worker 和工作空间。Hub 的管理员为拥有 `build-box` 的账户创建令牌。在本示例中，该账户是 `alice`。

在一台装有网页浏览器、`leapmux` 命令和 `jq` 的电脑上，管理员在 LeapMux 之外的新终端窗口中运行以下命令：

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

第三条命令可能会再次打开浏览器以验证您的身份。然后，它会输出令牌（仅输出一次），或者输出失败的原因。最后一条命令会使管理员退出登录，而令牌仍然有效。

- 第一行为此次登录创建一个新的空文件夹。如果没有这一行，此次登录会替换您平时使用的登录信息。
- 此次登录需要具备令牌的每一项权限，因为任何人都无法授予自己没有的权限。
- `--ttl 7776000` 使令牌在 90 天内有效，最长可以设置为 {{< duration absolute-cap >}}。令牌不会自动续期，因此请在其失效之前创建新的令牌。

在 GitHub 上，将令牌保存为该仓库的机密信息 `LEAPMUX_TOKEN`。

## 2. 添加作业 {#2-add-the-job}

将以下文件保存为 `.github/workflows/check.yaml`。更改 `env` 下的值、构建命令以及发给智能体的文本：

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

推送一个分支。该作业会显示测试的输出，以及 JSON 格式的审查结果。智能体工作期间，您还会在工作空间 `CI` 中看到它的标签页。

## 作业的工作原理 {#how-the-job-works}

- **`worker exec` 会返回程序的退出码。**\ 因此，如果测试失败，该步骤也会失败。
- **每个提交在 Worker 上都有自己的文件夹。**\ 两个作业可以同时运行，`/srv/app` 中的克隆保持不变。
- **回复会经过检查。**\ 使用 `--output-schema` 时，回复必须是符合该 schema 的 JSON，否则命令会失败。当 `blocking` 为 `true` 时，`jq -e` 会使该步骤失败。
- **没有人回答问题。**\ 如果智能体请求审批，`agent send` 会停止，退出码为 6。使用 `--permissions smart` 时，智能体询问的次数会更少。请参阅[权限与审批](/docs/agents/permissions/)。
- **令牌保持有效。**\ 该作业不运行 `leapmux auth logout`，因为该命令会使令牌失效，之后的所有作业都无法再使用它。

任何持有该令牌的人都可以在该账户的所有 Worker 上运行程序。请为每个仓库提供单独的令牌，以便可以单独撤销其中一个。如需撤销令牌，请在浏览器中使用该令牌的账户（`alice`）登录 LeapMux，打开 **Preferences → Apps**，然后点击令牌名称 `CI of app` 旁边的 **Revoke**。为该账户设置新密码也会使其所有令牌失效。

## 如果出现问题 {#if-something-goes-wrong}

| 退出码 | 原因 | 处理方法 |
| --- | --- | --- |
| 3 | 令牌已过期、已被撤销，或者缺少某项权限。 | 创建新的令牌。 |
| 4 | 令牌的账户没有 Worker `build-box`，或者没有工作空间 `CI`。 | 检查名称和账户。 |
| 6 | 智能体提出了问题、等待超时，或者没有符合 schema 的回复。 | 在作业运行期间打开工作空间 `CI` 中的标签页，或者为智能体提供更明确的任务。 |
| 7 | Worker 处于离线状态。 | 启动 Worker，然后再次运行作业。 |

- **错误为 `version_mismatch`：**\ 该作业会安装最新版本的 LeapMux，而您的 Hub 或 `build-box` 使用的是较旧的版本。请[升级两者](/docs/self-hosting/upgrade-backup-remove/)。如需让作业使用与 Hub 相同的版本，请为安装脚本设置 [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command)。预发布版在出现三个更新的预发布版后就会消失，因此只有使用稳定版时，这种方法才能长期有效。
- **Worker 找不到 `npm`：**\ `bash -lc` 会读取该账户的 shell 配置文件。请在该文件中将程序添加到 `PATH`。
- **`git fetch` 失败：**\ Worker 上的账户需要自己的仓库访问权限，例如部署密钥。

## 后续步骤 {#next-steps}

- [等待智能体、终端和事件](/docs/cli/waits-and-events/)：了解等待智能体的更多方法。
- [在另一台机器上运行命令](/docs/cli/remote-commands/)：复制文件，并区分程序失败和连接失败。
- [CLI 参考](/docs/reference/cli-reference/#exit-codes)：查看所有退出码。
