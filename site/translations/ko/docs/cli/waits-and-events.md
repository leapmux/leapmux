---
title: "에이전트, 터미널, 이벤트 기다리기"
description: "에이전트가 응답하거나, 질문하거나, 작업을 마쳤을 때, 터미널 명령이 끝났을 때, 또는 워크스페이스에서 이벤트가 일어났을 때 스크립트를 이어 가는 방법을 설명합니다."
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

스크립트는 에이전트의 응답, 빌드 완료, 질문을 기다려야 할 때가 많습니다. 이 페이지의 명령은 `sleep` 반복문 없이 기다립니다. 무언가 일어나면 LeapMux가 명령에 알려 주기 때문입니다.

| 기다리는 것 | 사용할 명령 |
| --- | --- |
| 메시지 하나에 대한 응답 | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| 동시에 작업하는 여러 에이전트 | [`leapmux agent wait`](#wait-for-several-agents) |
| 터미널 탭의 프로그램 | [`leapmux terminal wait`](#wait-for-a-terminal) |
| 터미널 없이 실행하는 프로그램과 그 종료 코드 | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| 워크스페이스에서 일어나는 모든 이벤트 | [`leapmux events`](#follow-events) |

예시는 LeapMux의 탭에서 실행합니다. 일반 터미널에서는 먼저 [새 탭이 열리는 위치를 선택](/docs/cli/cli-guide/#where-a-new-tab-opens)하세요. `npm test`는 프로젝트에서 쓰는 명령으로 바꾸세요.

## 에이전트에 요청하고 응답 기다리기 {#ask-an-agent-and-wait-for-the-reply}

1. 에이전트를 시작하고 ID를 저장하세요.

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. 메시지를 보내고 기다리세요.

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

메시지를 보낼 때 에이전트가 이미 작업 중이면, 메시지는 진행 중인 턴이 끝날 때까지 대기열에서 기다립니다. 명령은 에이전트의 마지막 응답을 출력합니다. `--all`을 쓰면 모든 응답을 출력합니다. `--timeout`은 항상 지정하세요. 지정하지 않으면 명령이 제한 없이 기다립니다.

스크립트는 종료 코드로 무슨 일이 일어났는지 알 수 있습니다.

| 종료 코드 | 일어난 일 | 조치 |
| --- | --- | --- |
| 0 | 에이전트가 턴을 마쳤고, 응답이 표준 출력으로 출력됩니다. | 계속 진행하세요. |
| 5 | 에이전트가 이미 답변을 기다리고 있어서 명령이 메시지를 보내지 않았습니다. | 에이전트에 답한 다음 메시지를 다시 보내세요. |
| 6 | 시간이 초과되었거나, 에이전트가 사용자에게 무언가를 묻고 있거나, 에이전트의 턴이 실패했습니다. | 메시지를 다시 보내지 마세요. `leapmux agent requests "$A"`와 `leapmux agent messages "$A"`를 확인하세요. |

`leapmux agent open --wait "Run npm test."`는 두 단계를 명령 하나로 처리합니다. `-q`를 쓰면 대기가 끝난 뒤 응답 대신 에이전트의 ID를 출력합니다.

### 응답을 JSON으로 받기 {#get-the-reply-as-json}

스크립트는 자유로운 형식의 텍스트에 의존할 수 없습니다. 명령에 [JSON Schema](https://json-schema.org/)를 지정하면, 스키마와 일치하는 응답만 받아들입니다.

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

응답이 스키마와 일치하지 않으면 명령은 오류를 에이전트에 보내고 새 응답을 기다립니다. 최대 두 번까지 이렇게 합니다. 이 횟수는 `--schema-retries`로 바꿀 수 있으며, 최댓값은 10입니다. 일치하는 응답이 없으면 명령은 종료 코드 6으로 종료됩니다.

`$LEAPMUX_DIR`은 LeapMux가 탭마다 설정하는 [임시 파일용 폴더](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir)입니다.

## 여러 에이전트 기다리기 {#wait-for-several-agents}

에이전트마다 작업을 주어 시작한 다음, 사용자가 확인해야 할 에이전트가 처음 나올 때까지 기다리세요.

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

`true`가 있는 각 행에서 **REASON**을 확인하세요.

- **`idle`:** 에이전트가 작업을 마쳤습니다. `leapmux agent messages <agent>`로 응답을 읽고, 다음에 기다릴 때는 이 에이전트를 빼세요.
- **`request`** 또는 **`waiting_for_user`:** 에이전트가 사용자에게 무언가를 묻고 있습니다. `leapmux agent requests <agent>`로 내용을 확인하세요. `leapmux agent approve`, `leapmux agent deny`, `leapmux agent answer` 중 하나로 답한 다음 다시 기다리세요. 답하기 전에는 다시 기다려도 같은 요청 때문에 대기가 바로 끝납니다.

`--any`가 없으면 명령은 모든 에이전트가 이 상태 중 하나가 될 때까지 기다립니다. 한 가지 상태만 기다리려면 `--until idle`처럼 `--until`을 추가하세요. 상태의 목록은 [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait)에 있습니다.

에이전트 탭에서 `leapmux agent wait children`은 이 에이전트가 시작한 모든 에이전트를 기다립니다. 에이전트는 자기 자신을 기다릴 수 없습니다.

## 터미널 기다리기 {#wait-for-a-terminal}

프로그램을 지켜보고 싶거나 프로그램에 화면이 필요할 때 터미널 탭을 사용하세요. 먼저 탭을 여세요.

```sh
T=$(leapmux terminal open -q)
```

아래의 대기 명령은 모두 `--timeout`으로 지정한 시간이 먼저 지나면 종료 코드 6으로 종료됩니다.

### 특정 텍스트가 있는 줄 기다리기 {#wait-for-a-line-of-text}

다음 명령은 개발 서버를 시작하고, `Local:`이 있는 줄이 나오면 끝납니다. 서버는 계속 실행됩니다.

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

대기하는 동안에는 실행한 명령 뒤에 나오는 출력만 확인합니다. 그 전에 터미널에 표시된 텍스트와 명령줄 자체는 건너뜁니다. 그래서 같은 명령을 다시 실행하거나, 각 명령을 `echo DONE` 같은 동일한 표식으로 끝낼 수 있습니다. `--regex`에는 `'^Local:'` 같은 패턴을 지정합니다.

터미널에서 다른 프로그램이 아직 실행 중이면 그 출력도 확인 대상에 포함됩니다.

터미널에 이미 표시된 텍스트까지 확인하려면 `leapmux terminal wait "$T" --text 'Local:'`을 사용하세요.

### 프로그램이 끝날 때까지 기다리기 {#wait-for-the-end-of-a-program}

명령 끝에서 `exit`로 셸을 종료해야 합니다. 그러면 대기 명령이 프로그램의 종료 코드를 출력합니다.

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

`terminal wait` 자체의 종료 코드는 셸이 끝났으면 0이며, 테스트가 실패했을 때도 0입니다. 따라서 스크립트는 `$CODE`를 확인해야 합니다. 탭이 필요하지 않으면 프로그램의 종료 코드를 그대로 반환하는 [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program)을 사용하세요.

### 화면이 바뀔 때까지 기다리기 {#wait-until-the-screen-changes}

키 하나씩 눌러 조작하는 프로그램에 사용하세요. 다음 예시는 많은 개발 서버에서 도움말을 표시하는 `h`를 입력합니다. 오프셋을 쓰면 기다리기 시작하기 전에 나온 출력도 놓치지 않습니다.

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## 이벤트 실시간으로 받기 {#follow-events}

`leapmux events`는 일이 일어날 때마다 한 줄씩 출력합니다. 탭이 열리거나, 에이전트가 턴을 마치거나 질문하거나, 터미널의 프로그램이 끝나는 일이 여기에 해당합니다. 이 명령은 `Ctrl+C`를 누를 때까지 실행됩니다.

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind`는 이벤트를 이름으로 선택하거나, `agent`, `terminal`, `automation`(`automation.created`, `automation.run_started`, `automation.run_ended`, `automation.check_failed`, `automation.condition_failed`) 같은 계열로 선택합니다. 전체 목록은 [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events)에 있습니다.
- `--workspace`는 이벤트를 워크스페이스 하나로 제한하며, 보관된 워크스페이스도 지정할 수 있습니다. `--tab`은 이벤트를 탭 하나로 제한합니다.
- `--limit 1`은 `--kind`가 선택한 첫 이벤트가 나오면 명령을 끝내고, `--timeout`은 일정 시간이 지나면 끝냅니다.
- `--json`은 이벤트마다 JSON 한 줄을 출력합니다. 필드는 `.data.kind`, `.data.tab_id`, `.data.summary`처럼 `.data` 안에 있습니다.
- `stream.ready`나 `stream.gap` 같은 이름의 이벤트는 연결 자체의 상태를 알립니다. `--kind`를 쓰면 이런 이벤트는 표준 오류로 나가므로, 스크립트는 선택한 이벤트만 읽게 됩니다.

`leapmux events`는 변화만 보여 줍니다. 현재 상태를 읽으려면 `leapmux tree`나 `leapmux agent list`를 사용하세요.

### 중단된 뒤 이어서 받기 {#continue-after-an-interruption}

`--checkpoint`를 쓰면 명령이 어디까지 읽었는지를 파일에 저장합니다. 다음에 같은 파일과 같은 `--kind`로 실행하면 그 위치에서 시작해 그사이에 일어난 일을 출력합니다.

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- `--snapshot`을 추가하면 놓친 이벤트를 출력한 다음 종료합니다. 정해진 시각에 실행되는 스크립트에 유용합니다.
- LeapMux는 에이전트와 터미널의 이벤트를 7일 동안, 탭마다 최대 4,096개까지 보관합니다. 스크립트가 더 오래 멈춰 있으면 일부 이벤트를 놓칠 수 있습니다. 이때 명령은 `stream.gap`을 보고합니다.
- 명령이 위치를 저장하는 동안 스크립트가 멈추면 같은 이벤트가 두 번 나올 수 있습니다. 두 이벤트의 `journal_id`, `tab_stream_id`, `sequence` 필드는 같습니다.

## 명령을 안전하게 다시 실행하기 {#repeat-a-command-safely}

명령을 실행하는 도중에 연결이 끊기면 에이전트가 메시지를 받았는지 알 수 없습니다. `--request-id`를 쓰면 같은 명령을 다시 실행할 수 있습니다. 그러면 LeapMux는 첫 실행의 결과를 반환하고, 아무것도 두 번 보내지 않습니다.

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

이 방법은 `agent send`, `agent open`, `agent fork`, `terminal run`에서 작동합니다. 다음 세 가지 규칙을 지키세요.

- 새 메시지마다 새 ID를 쓰세요. 같은 ID를 다른 텍스트와 함께 쓰면 `conflict`로 실패합니다.
- 종료 코드 7로 실패했으면 명령을 다시 실행하세요. Hub나 컴퓨터를 사용할 수 없었던 경우이므로, 다시 시도하면 성공할 수 있습니다.
- `--at`으로 예약하는 메시지에는 `2026-12-24T09:00:00Z` 같은 절대 시각을 지정하세요. `+10m` 같은 상대 시각은 실행할 때마다 달라집니다.

`--request-id`가 없으면 LeapMux가 ID를 정하고 오류 메시지에 출력합니다. `leapmux agent request-status <agent> <request-id>`를 실행하면 메시지가 어떻게 되었는지 볼 수 있습니다.

## 문제가 생기면 {#if-something-goes-wrong}

### 에이전트가 시작되지 않았을 수 있음 {#an-agent-possibly-did-not-start}

`agent open`이나 `agent fork`를 실행하는 동안 연결이 끊기면, 시작 여부를 확인하는 명령이 메시지에 나옵니다.

1. 메시지에 나온 `leapmux agent launch-status …` 명령을 실행하세요.
2. `ready`가 출력되면 에이전트가 있습니다. `pending`이 출력되면 에이전트가 아직 시작되는 중입니다. `refused`가 출력되면 에이전트가 시작되지 않았으며, 그 이유가 출력에 나옵니다.
3. `unknown`이 출력되면 그 컴퓨터는 아직 요청에 대해 아무것도 모르지만, 요청이 나중에 도착할 수도 있습니다. 메시지에 나온 재시도 명령을 실행하세요. 같은 요청 ID를 사용하므로 에이전트가 하나 더 시작되지는 않습니다.

`--file`, `--attach`, `--output-schema`, 표준 입력을 사용했다면 메시지에 재시도 명령이 나오지 않습니다. 이때는 잠시 뒤에 상태를 다시 확인하세요.

### 대기가 바로 끝남 {#the-wait-ends-at-once}

- **`leapmux agent wait`:** 이미 조건에 맞는 에이전트가 있습니다. 예를 들어 아직 질문에 대한 답변을 기다리고 있는 경우입니다.
- **`leapmux terminal wait`의 `--text`:** 화면에 이미 그 텍스트가 표시되어 있습니다. 새 명령의 출력만 기다리려면 [`leapmux terminal run --wait`](#wait-for-a-line-of-text)로 명령을 시작하세요.

## 관련 문서 {#related}

- [탭 안에서 쓰는 명령](/docs/cli/inside-a-tab/): 사용자에게 알리고, 탭에 진행 상황을 표시합니다.
- [CLI 참조](/docs/reference/cli-reference/#exit-codes): 모든 종료 코드와 해결 방법을 확인합니다.
- [CI에서 에이전트 실행하기](/docs/guides/run-in-ci/): 전체 작업 예시를 볼 수 있습니다.
