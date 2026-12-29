---
title: "다른 에이전트의 의견 듣기"
description: "변경 사항을 병합하기 전에 다른 회사의 에이전트가 검토하게 합니다. 앱에서 하는 방법, /leapmux-review 스킬을 쓰는 방법, 스크립트에서 응답을 검사하는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

에이전트가 자신이 만든 변경 사항을 직접 검토하면 같은 실수를 또 놓치는 경우가 많습니다. 이 가이드에서는 다른 회사의 모델을 사용하는 두 번째 에이전트가 변경 사항을 읽고 잘못된 점을 보고하게 하는 방법을 설명합니다.

예시에서는 Claude Code가 변경 사항을 작성하고 Codex가 검토합니다.

## 시작하기 전에 {#before-you-begin}

- 브랜치에 있는 변경 사항. 커밋했는지 여부는 상관없습니다.
- LeapMux에서 작동하는 두 번째 에이전트. [지원하는 에이전트](/agents/)를 참고하세요.

## 앱에서 {#in-the-app}

1. 변경 사항을 작성한 에이전트의 탭을 선택하세요. 그래야 새 에이전트가 같은 폴더에서 시작됩니다.
2. 탭 표시줄에서 **New Agent**를 클릭하세요. 검토 에이전트가 같은 파일을 볼 수 있도록 **Use Current State**를 그대로 두세요.
3. 메시지 입력란 아래에서 Codex를 선택하세요.
4. **More Agent Options**(**…**)를 클릭하세요. **Settings** 목록에서 **Permissions**를 열고 **Read Only**를 선택하세요. 그러면 Codex는 파일을 변경하기 전에 묻습니다. 다른 에이전트를 사용한다면 변경하기 전에 묻는 모드를 유지하세요.
5. 작업을 입력하고 **Send**를 클릭하세요.

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. 보고 내용을 읽고 각 문제를 코드에서 확인하세요. 검토 에이전트도 틀릴 수 있습니다.
7. 채팅에서 올바른 보고 내용을 선택하고 **Copy**를 클릭하세요. 첫 번째 에이전트의 컴포저에 붙여 넣고 수정해 달라고 요청하세요.
8. 검토 에이전트의 탭을 닫으세요. 폴더와 변경 사항은 그대로 남습니다.

## 스킬로 검토하기 {#with-the-skill}

변경 사항을 작성한 에이전트가 검토 에이전트를 직접 시작할 수도 있습니다. [Agent Skills를 설치](/docs/cli/agent-skills/)하고, 그 에이전트의 탭에서 다음 메시지를 보내세요.

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

검토 에이전트가 하위 탭으로 열립니다. 변경 사항을 작성한 에이전트는 검토가 끝날 때까지 기다리고, 보고된 각 문제를 코드와 비교한 다음, 어느 것이 실제 문제인지 알려 줍니다.

서로 다른 모델 제공사의 검토 에이전트 두 개를 병렬로 실행하고 검토 결과를 취합하려면 `--reviewers 2`를 전달하거나 `--provider`를 여러 번 지정하세요.

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

원하는 검토 에이전트와 지침을 정의해 둔 [역할](/docs/workspace/shared-memory/#give-an-agent-a-role)을 사용하려면 `--role <role>`을 전달하세요. 역할에서 사용할 수 있는 에이전트 중 열리는 개수를 제한하려면 `--reviewers <n>`을 함께 지정하세요.

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## 스크립트에서 {#from-a-script}

스크립트에는 프로그램으로 읽을 수 있는 응답이 필요합니다. `--output-schema`를 사용하면 LeapMux가 응답을 JSON 스키마로 검사합니다. 응답이 스키마에 맞지 않으면 LeapMux가 에이전트에 최대 두 번까지 다시 요청합니다.

변경 사항이 있는 폴더에서 LeapMux의 터미널 탭을 열고 다음 명령을 실행하세요. LeapMux는 그곳에서 `LEAPMUX_DIR`을 설정하고, Git이 그 아래의 `tmp` 폴더를 무시하게 합니다. 먼저 스키마를 작성하세요.

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

그런 다음 검토 에이전트를 시작하고 응답을 기다리세요.

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

이 명령은 JSON 응답을 출력하고 종료 코드 `0`으로 종료됩니다. `--provider`, `--model`, `--effort`, `--permissions`가 없으면 `leapmux agent open`은 [시작 기본값](/docs/agents/permissions/#launch-defaults)을 사용합니다. 시간이 다 되었거나, 검토 에이전트가 승인을 기다리거나, 스키마에 맞는 응답이 없으면 종료 코드 `6`으로 종료됩니다. 이런 경우에는 검토 에이전트에 무엇이 필요한지 확인하세요.

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

검토 에이전트의 요청에 답하거나 시간을 더 주세요. 그런 다음 응답을 다시 요청하세요. LeapMux는 명령이 응답을 기다리는 동안에만 응답을 검사하기 때문입니다.

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

마지막으로 검토 에이전트를 닫으세요. `--worktree keep`을 사용하면 폴더와 브랜치가 확실히 남습니다.

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas`는 계획 검토용 스키마 등 다른 스키마를 출력합니다.

## 다음 단계 {#next-steps}

- [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/): 특정 줄에 직접 의견을 보냅니다.
- [CI에서 에이전트 실행하기](/docs/guides/run-in-ci/): CI 작업에서 에이전트를 실행합니다.
- [Agent Skills](/docs/cli/agent-skills/): 어려운 결정을 내릴 때 `/leapmux-council`로 여러 에이전트의 의견을 구합니다.
