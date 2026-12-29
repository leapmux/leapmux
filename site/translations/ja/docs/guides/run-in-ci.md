---
title: "CIからエージェントを実行する"
description: "CIジョブから自分のマシンでコミットをビルドしてテストし、エージェントに変更をレビューさせます。ビルドまたはレビューが失敗した場合は、ジョブを失敗させます。"
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

このガイドでは、自分のマシンを使うGitHub Actionsのジョブを作成します。ジョブは、そのマシンでコミットをビルドしてテストし、その後、エージェントが変更をレビューします。テストが失敗した場合、またはエージェントが重大なバグを見つけた場合、ジョブは失敗します。

同じコマンドは、ほかのどのCIシステムでも使えます。自分のマシンでスケジュールに従って、またはチェックコマンドが失敗したときにエージェントを実行したいだけであれば、外部のCIランナーではなく[オートメーション](/docs/automations/)を使ってください。

## 始める前に {#before-you-begin}

- HTTPSで[CIランナーから接続できるHub](/docs/guides/host-a-hub/)。例では`https://hub.example.com`を使います。
- このHubの管理者。手順1でトークンを作成します。
- このHubに[Worker](/docs/machines/workers/)として接続した自分のマシン。Workerは、そのマシンでエージェントを実行するプログラムです。例では、マシンを`build-box`と呼びます。このマシンには、次のものが必要です。
  - インストールし、サインインを済ませたClaude Code
  - `/srv/app`にあるリポジトリのクローン。パスワードなしで`git fetch`を実行できる必要があります。
  - `/srv/ci`フォルダー。LeapMuxを実行するアカウントが書き込める必要があります。
- `CI`というタイトルのワークスペース。`build-box`を所有するアカウントを使い、アプリで作成します。

{{< callout type="warning" >}}
ジョブは、ユーザーのマシンで、ユーザーの権限を使ってコマンドを実行します。信頼できる人のコミットにだけ使い、フォークからのプルリクエストには絶対に使わないでください。
{{< /callout >}}

## 1. トークンを作成する {#1-create-a-token}

トークンは1つのアカウントに属し、そのアカウントのWorkerとワークスペースにだけアクセスできます。Hubの管理者が、`build-box`を所有するアカウント用にトークンを作成します。この例では、`alice`というアカウントです。

管理者は、Webブラウザー、`leapmux`コマンド、`jq`があるコンピューターで、LeapMuxの外の新しいターミナルウィンドウを開き、次のコマンドを実行します。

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

3つ目のコマンドは、本人確認のためにブラウザーをもう一度開くことがあります。その後、トークンを1回だけ表示します。失敗した場合は、その理由を表示します。最後のコマンドは管理者のサインインを終了しますが、トークンは引き続き有効です。

- 最初の行は、このサインイン用に新しい空のフォルダーを作成します。この行がない場合、普段のサインインがこのサインインに置き換わります。
- サインインには、トークンに付与するすべての権限が必要です。自分が持っていない権限は、誰も付与できないためです。
- `--ttl 7776000`は、トークンを90日間有効にします。最大は{{< duration absolute-cap >}}です。トークンは自動的に更新されないため、期限が切れる前に新しいトークンを作成してください。

トークンを、GitHubのリポジトリのシークレット`LEAPMUX_TOKEN`として保存してください。

## 2. ジョブを追加する {#2-add-the-job}

次のファイルを`.github/workflows/check.yaml`として保存してください。`env`の下の値、ビルドコマンド、エージェントへの指示は、自分の環境に合わせて変更してください。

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

ブランチをプッシュしてください。ジョブは、テストの出力と、JSON形式のレビューを表示します。作業中のエージェントは、`CI`というワークスペースのタブとしても表示されます。

## ジョブの仕組み {#how-the-job-works}

- **`worker exec`は、プログラムの終了コードを返します。** そのため、テストが失敗すると、ステップも失敗します。
- **コミットごとに、Worker上に専用のフォルダーを作成します。** 2つのジョブを同時に実行でき、`/srv/app`のクローンは変更されません。
- **返信は検証されます。** `--output-schema`を使うと、返信はスキーマに一致する形式のJSONになります。一致しない場合、コマンドは失敗します。`blocking`が`true`の場合、`jq -e`によってステップが失敗します。
- **質問に答える人はいません。** エージェントが承認を求めた場合、`agent send`は終了コード6で終了します。`--permissions smart`を使うと、エージェントが確認を求める回数が減ります。「[権限と承認](/docs/agents/permissions/)」を参照してください。
- **トークンは引き続き有効です。** ジョブは`leapmux auth logout`を実行しません。このコマンドを実行すると、以降のすべてのジョブでトークンが使えなくなるためです。

トークンを持つ人は誰でも、そのアカウントのすべてのWorkerでプログラムを実行できます。1つだけを取り消せるように、リポジトリごとに専用のトークンを用意してください。トークンを取り消すには、そのアカウント（`alice`）でブラウザーからLeapMuxにサインインし、**Preferences → Apps**を開いて、トークンの名前`CI of app`の横にある**Revoke**をクリックしてください。このアカウントに新しいパスワードを設定した場合も、すべてのトークンが無効になります。

## 問題が起きた場合 {#if-something-goes-wrong}

| 終了コード | 原因 | 対処 |
| --- | --- | --- |
| 3 | トークンの期限が切れたか、トークンが取り消されたか、権限が不足しています。 | 新しいトークンを作成します。 |
| 4 | トークンのアカウントに、`build-box`というWorkerまたは`CI`というワークスペースがありません。 | 名前とアカウントを確認します。 |
| 6 | エージェントが質問したか、制限時間が過ぎたか、スキーマに一致する返信がありませんでした。 | ジョブの実行中に`CI`というワークスペースでエージェントのタブを開くか、エージェントに、より明確なタスクを与えます。 |
| 7 | Workerがオフラインです。 | Workerを起動し、ジョブをもう一度実行します。 |

- **エラーが`version_mismatch`の場合:** ジョブは最新バージョンのLeapMuxをインストールしますが、Hubまたは`build-box`のバージョンがそれより古い状態です。[両方をアップグレード](/docs/self-hosting/upgrade-backup-remove/)してください。ジョブのバージョンをHubに合わせたままにするには、インストールスクリプトに[`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command)を設定してください。プレリリース版は、それより新しいものが3つ公開されると入手できなくなるため、この方法を長期間使えるのは安定版の場合だけです。
- **Workerで`npm`が見つからない:** `bash -lc`は、アカウントのプロファイルを読み込みます。プロファイルで、プログラムを`PATH`に追加してください。
- **`git fetch`が失敗する:** Workerのアカウントには、デプロイキーなど、リポジトリへの専用のアクセス権が必要です。

## 次のステップ {#next-steps}

- [エージェント、ターミナル、イベントを待つ](/docs/cli/waits-and-events/): エージェントを待つそのほかの方法を確認します。
- [別のマシンでコマンドを実行する](/docs/cli/remote-commands/): ファイルをコピーし、プログラムの失敗と接続の失敗を区別します。
- [CLIリファレンス](/docs/reference/cli-reference/#exit-codes): すべての終了コードを確認します。
