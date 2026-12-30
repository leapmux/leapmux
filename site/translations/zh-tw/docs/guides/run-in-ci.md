---
title: "從 CI 執行代理程式"
description: "透過 CI 作業在您自己的機器上建置並測試某個提交，讓代理程式審查變更，並在建置或審查失敗時讓作業失敗。"
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

本指南會建立一個使用您自己機器的 GitHub Actions 作業。此作業會在該機器上建置並測試某個提交，然後由代理程式審查變更。如果測試失敗，或代理程式發現嚴重的錯誤，作業就會失敗。

您可以在其他任何 CI 系統中使用相同的命令。如果您只希望代理程式在自己的機器上依排程或在檢查命令失敗時執行，請使用[自動化](/docs/automations/)，而無需外部 CI 執行器。

## 開始之前 {#before-you-begin}

- [CI 執行器可以連線的 Hub](/docs/guides/host-a-hub/)，且使用 HTTPS。範例使用 `https://hub.example.com`。
- 此 Hub 的管理員，負責在步驟 1 建立權杖。
- 您的其中一台機器，且該機器已作為 [Worker](/docs/machines/workers/) 連線至此 Hub。Worker 是在該機器上執行代理程式的程式。範例將該機器稱為 `build-box`。該機器需要：
  - 已安裝並登入的 Claude Code
  - 位於 `/srv/app` 的儲存庫副本（clone），且在該處執行 `git fetch` 時不需要密碼
  - `/srv/ci` 資料夾，且執行 LeapMux 的帳號可以寫入
- 標題為 `CI` 的工作空間。請使用擁有 `build-box` 的帳號，在應用程式中建立。

{{< callout type="warning" >}}
此作業會以您的權限在您的機器上執行命令。請只用於由您信任的人所建立的提交，且絕不可用於來自分叉（fork）儲存庫的 pull request。
{{< /callout >}}

## 1. 建立權杖 {#1-create-a-token}

權杖（token）屬於單一帳號，且只能存取該帳號的 Worker 與工作空間。Hub 的管理員會為擁有 `build-box` 的帳號建立權杖。在此範例中，該帳號為 `alice`。

在具備網頁瀏覽器、`leapmux` 命令與 `jq` 的電腦上，管理員在 LeapMux 之外的新終端機視窗中執行下列命令：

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

第三個命令可能會再次開啟瀏覽器以確認您的身分，然後顯示權杖或失敗的原因。權杖只會顯示一次。最後一個命令會結束管理員的登入狀態，而權杖仍然有效。

- 第一行會為這次登入建立新的空白資料夾。如果省略此行，這次登入會取代您平常的登入資訊。
- 登入時必須具備權杖的每一項權限，因為任何人都無法授予超出自己所擁有的權限。
- `--ttl 7776000` 會讓權杖的有效期間為 90 天，上限為 {{< duration absolute-cap >}}。權杖不會自動更新，因此請在到期之前建立新的權杖。

在 GitHub 上，將權杖儲存為儲存庫的機密資訊（secret），名稱為 `LEAPMUX_TOKEN`。

## 2. 加入作業 {#2-add-the-job}

將此檔案儲存為 `.github/workflows/check.yaml`。請變更 `env` 下方的值、建置命令，以及要傳送給代理程式的文字：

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

推送一個分支。作業會顯示測試的輸出，以及 JSON 格式的審查結果。代理程式工作時，您也可以在工作空間 `CI` 中看到該代理程式的分頁。

## 作業的運作方式 {#how-the-job-works}

- **`worker exec` 會傳回程式的結束代碼。**\ 因此，測試失敗時，該步驟也會失敗。
- **提交在 Worker 上有專屬的資料夾。**\ 兩個作業可以同時執行，而您在 `/srv/app` 中的儲存庫副本會維持原狀。
- **回覆會經過檢查。**\ 使用 `--output-schema` 時，回覆會是符合結構描述（schema）的 JSON，否則命令會失敗。當 `blocking` 為 `true` 時，`jq -e` 會讓該步驟失敗。
- **沒有人會回答問題。**\ 如果代理程式要求核准，`agent send` 會停止，結束代碼為 6。使用 `--permissions smart` 時，代理程式較少提出要求。請參閱[權限與核准](/docs/agents/permissions/)。
- **權杖會保持有效。**\ 此作業不會執行 `leapmux auth logout`，因為該命令會使權杖失效，之後的所有作業都無法使用。

任何擁有權杖的人都可以在該帳號的所有 Worker 上執行程式。請為每個儲存庫提供專屬的權杖，以便單獨撤銷其中一個。若要撤銷權杖，請以權杖所屬的帳號（`alice`）在瀏覽器中登入 LeapMux，開啟 **Preferences → Apps**，然後按一下權杖名稱 `CI of app` 旁的 **Revoke**。為此帳號設定新密碼，也會使該帳號的所有權杖失效。

## 如果發生問題 {#if-something-goes-wrong}

| 結束代碼 | 原因 | 處理方式 |
| --- | --- | --- |
| 3 | 權杖已到期、已撤銷，或缺少權限。 | 建立新的權杖。 |
| 4 | 權杖所屬的帳號沒有 Worker `build-box` 或沒有工作空間 `CI`。 | 檢查名稱與帳號。 |
| 6 | 代理程式提出了問題、執行逾時，或沒有任何回覆符合結構描述。 | 在作業執行期間，於工作空間 `CI` 中開啟該分頁，或為代理程式指定更明確的工作。 |
| 7 | Worker 處於離線狀態。 | 啟動 Worker，然後再次執行作業。 |

- **錯誤為 `version_mismatch`：**\ 作業會安裝最新版本的 LeapMux，而您的 Hub 或 `build-box` 使用較舊的版本。[請升級兩者](/docs/self-hosting/upgrade-backup-remove/)。若要讓作業維持使用與 Hub 相同的版本，請為安裝指令碼設定 [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command)。預先發行版會在推出 3 個更新的版本後消失，因此只有使用穩定版時，此方法才能長期有效。
- **Worker 找不到 `npm`：**\ `bash -lc` 會讀取帳號的 shell 設定檔。請在該檔案中將程式加入 `PATH`。
- **`git fetch` 失敗：**\ Worker 上的帳號需要有自己的儲存庫存取權，例如部署金鑰（deploy key）。

## 後續步驟 {#next-steps}

- [等待代理程式、終端機與事件](/docs/cli/waits-and-events/)：等待代理程式的更多方式。
- [在另一台機器上執行命令](/docs/cli/remote-commands/)：複製檔案，並區分程式失敗與連線失敗。
- [CLI 參考資料](/docs/reference/cli-reference/#exit-codes)：所有結束代碼。
