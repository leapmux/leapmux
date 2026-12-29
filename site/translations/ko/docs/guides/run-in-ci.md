---
title: "CI에서 에이전트 실행하기"
description: "CI 작업에서 내 컴퓨터로 커밋을 빌드하고 테스트하고, 에이전트가 변경 사항을 검토하게 하고, 빌드나 검토가 실패하면 작업도 실패하게 만듭니다."
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

이 가이드에서는 내 컴퓨터 중 한 대를 사용하는 GitHub Actions 작업(job)을 만듭니다. 작업은 그 컴퓨터에서 커밋을 빌드하고 테스트하며, 이어서 에이전트가 변경 사항을 검토합니다. 테스트가 실패하거나 에이전트가 심각한 버그를 발견하면 작업이 실패합니다.

다른 모든 CI 시스템에서도 같은 명령을 사용할 수 있습니다. 내 컴퓨터에서 일정에 따라 또는 검사 명령이 실패할 때만 에이전트를 실행하려는 경우라면, 외부 CI 러너 대신 [자동화](/docs/automations/)를 사용하세요.

## 시작하기 전에 {#before-you-begin}

- [CI 러너가 HTTPS로 접속할 수 있는 Hub](/docs/guides/host-a-hub/). 예시에서는 `https://hub.example.com`을 사용합니다.
- 이 Hub의 관리자. 1단계에서 토큰을 만듭니다.
- 이 Hub에 [Worker](/docs/machines/workers/)로 연결된 컴퓨터 한 대. Worker는 그 컴퓨터에서 에이전트를 실행하는 프로그램입니다. 예시에서는 이 컴퓨터를 `build-box`라고 부릅니다. 이 컴퓨터에는 다음이 있어야 합니다.
  - 설치하고 로그인해 둔 Claude Code
  - `/srv/app`에 있는 저장소의 클론. 그곳에서 `git fetch`가 비밀번호 없이 작동해야 합니다.
  - LeapMux를 실행하는 계정에 쓰기 권한이 있는 `/srv/ci` 폴더
- 제목이 `CI`인 워크스페이스. `build-box`를 소유한 계정으로 앱에서 만드세요.

{{< callout type="warning" >}}
이 작업은 사용자의 권한으로 사용자의 컴퓨터에서 명령을 실행합니다. 신뢰하는 사람의 커밋에만 사용하고, 포크에서 온 풀 리퀘스트에는 절대 사용하지 마세요.
{{< /callout >}}

## 1. 토큰 만들기 {#1-create-a-token}

토큰은 계정 하나에 속하며, 그 계정의 Worker와 워크스페이스에만 접근할 수 있습니다. Hub의 관리자가 `build-box`를 소유한 계정의 토큰을 만듭니다. 이 예시에서는 `alice` 계정입니다.

웹 브라우저, `leapmux` 명령, `jq`가 있는 컴퓨터에서, 관리자가 LeapMux 밖의 새 터미널 창을 열고 다음 명령을 실행합니다.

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

세 번째 명령은 본인 확인을 위해 브라우저를 다시 열 수 있습니다. 그런 다음 토큰을 한 번만 출력하거나, 실패한 이유를 출력합니다. 마지막 명령을 실행하면 관리자가 로그아웃되며, 토큰은 계속 유효합니다.

- 첫 번째 줄은 이 로그인을 위한 비어 있는 새 폴더를 만듭니다. 이 줄이 없으면 평소에 쓰던 로그인 정보를 덮어씁니다.
- 누구도 자신에게 없는 권한을 줄 수 없으므로, 이 로그인에는 토큰에 줄 권한이 모두 있어야 합니다.
- `--ttl 7776000`은 토큰을 90일 동안 유효하게 합니다. 최대 기간은 {{< duration absolute-cap >}}입니다. 토큰은 자동으로 갱신되지 않으므로, 만료되기 전에 새 토큰을 만드세요.

GitHub에서 토큰을 저장소의 시크릿 `LEAPMUX_TOKEN`으로 저장하세요.

## 2. 작업 추가하기 {#2-add-the-job}

이 파일을 `.github/workflows/check.yaml`로 저장하세요. `env` 아래의 값, 빌드 명령, 에이전트에 보내는 텍스트를 변경하세요.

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

브랜치를 푸시하세요. 작업은 테스트의 출력과 JSON 형식의 검토 결과를 출력합니다. 에이전트가 작업하는 동안 워크스페이스 `CI`에서도 에이전트의 탭을 볼 수 있습니다.

## CI 작업의 작동 방식 {#how-the-job-works}

- **`worker exec`는 프로그램의 종료 코드를 반환합니다.** 따라서 테스트가 실패하면 단계(step)도 실패합니다.
- **커밋마다 Worker에 별도의 폴더가 생깁니다.** 두 작업을 동시에 실행할 수 있으며, `/srv/app`의 클론은 그대로 유지됩니다.
- **응답을 검사합니다.** `--output-schema`를 사용하면 응답은 스키마 형식의 JSON이며, 응답이 스키마에 맞지 않으면 명령이 실패합니다. `jq -e`는 `blocking`이 `true`이면 단계가 실패하게 합니다.
- **질문에 답할 사람이 없습니다.** 에이전트가 승인을 요청하면 `agent send`가 종료 코드 6으로 종료됩니다. `--permissions smart`를 사용하면 에이전트가 덜 자주 묻습니다. [권한과 승인](/docs/agents/permissions/)을 참고하세요.
- **토큰은 계속 유효합니다.** `leapmux auth logout`은 이후의 모든 작업에서 쓸 토큰을 무효화하므로, 이 작업에서는 실행하지 않습니다.

토큰이 있으면 누구나 그 계정의 모든 Worker에서 프로그램을 실행할 수 있습니다. 토큰을 하나씩 따로 무효화할 수 있도록 저장소마다 별도의 토큰을 사용하세요. 토큰을 무효화하려면 브라우저에서 토큰의 계정(`alice`)으로 LeapMux에 로그인하고, **Preferences → Apps**를 연 다음, 토큰의 이름인 `CI of app` 옆의 **Revoke**를 클릭하세요. 이 계정의 비밀번호를 새로 설정해도 계정의 모든 토큰이 무효화됩니다.

## 문제가 생기면 {#if-something-goes-wrong}

| 종료 코드 | 원인 | 조치 |
| --- | --- | --- |
| 3 | 토큰이 만료되었거나, 무효화되었거나, 필요한 권한이 없습니다. | 새 토큰을 만드세요. |
| 4 | 토큰의 계정에 Worker `build-box`가 없거나 워크스페이스 `CI`가 없습니다. | 이름과 계정을 확인하세요. |
| 6 | 에이전트가 무언가를 물었거나, 시간이 다 되었거나, 스키마에 맞는 응답이 없었습니다. | 작업이 실행되는 동안 워크스페이스 `CI`에서 탭을 열거나, 에이전트에 더 명확하게 지시하세요. |
| 7 | Worker가 오프라인입니다. | Worker를 시작하고 작업을 다시 실행하세요. |

- **오류가 `version_mismatch`인 경우:** 작업은 최신 버전의 LeapMux를 설치하는데, Hub나 `build-box`의 버전이 더 오래되었습니다. [둘 다 업그레이드하세요](/docs/self-hosting/upgrade-backup-remove/). 작업에서 Hub와 같은 버전을 계속 사용하려면 설치 스크립트에 [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command)을 설정하세요. 사전 릴리스는 더 새로운 사전 릴리스가 세 개 나오면 사라지므로, 이 방법은 안정 릴리스에서만 오래 효과가 있습니다.
- **Worker가 `npm`을 찾지 못하는 경우:** `bash -lc`는 계정의 셸 프로필을 읽습니다. 그곳에서 `PATH`에 프로그램을 추가하세요.
- **`git fetch`가 실패하는 경우:** Worker의 계정에 배포 키(deploy key) 같은 저장소 접근 수단이 따로 필요합니다.

## 다음 단계 {#next-steps}

- [에이전트, 터미널, 이벤트 기다리기](/docs/cli/waits-and-events/): 에이전트를 기다리는 다른 방법을 알아봅니다.
- [다른 컴퓨터에서 명령 실행하기](/docs/cli/remote-commands/): 파일을 복사하고, 프로그램 실패와 연결 실패를 구분합니다.
- [CLI 참조](/docs/reference/cli-reference/#exit-codes): 모든 종료 코드를 확인합니다.
