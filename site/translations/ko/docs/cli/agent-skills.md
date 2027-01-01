---
title: "Agent Skills"
description: "코딩 에이전트가 LeapMux로 작업을 여러 에이전트에 나누어 맡기고, 다른 의견을 구하고, 작업을 넘기고, 아티팩트를 게시하게 합니다. 설치와 업데이트 방법도 설명합니다."
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

Agent Skills가 있으면 사용자가 LeapMux에서 직접 하는 일을 에이전트 하나가 대신할 수 있습니다. 다른 에이전트를 시작하고, 기다리고, 질문에 답하고, 작업 결과를 합칩니다. 스킬은 코딩 에이전트가 필요할 때 읽는 지침을 담은 텍스트 파일입니다. LeapMux에는 스킬 8개가 들어 있습니다.

## 요청할 수 있는 작업 {#what-you-can-ask-for}

먼저 [스킬 설치하기](#install-the-skills)의 안내를 따르세요. 그런 다음 LeapMux의 에이전트에 다음과 같은 메시지를 보내세요.

| 하려는 일 | 보낼 메시지 | 일어나는 일 |
| --- | --- | --- |
| 큰 작업을 더 빨리 끝내기 | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | 에이전트마다 워크트리를 따로 받고 하위 탭으로 열립니다. 내 에이전트가 합친 결과를 검토하고 테스트합니다. |
| 다른 에이전트의 의견 듣기 | `/leapmux-review --role Reviewer Review the change on this branch against main` | [역할](/docs/workspace/shared-memory/#give-an-agent-a-role)이나 서로 다른 모델 제공사에서 선택한 에이전트 하나 이상이 변경 사항을 읽습니다(`--role <role>`, `--reviewers 2`, 또는 `--provider`를 전달하세요). 내 에이전트는 보고된 문제를 취합해 하나씩 확인합니다. |
| 어려운 문제 판단하기 | `/leapmux-council --role Architect Why does this test fail only on Linux?` | 지정한 제공자, 역할에서 사용할 수 있는 모든 에이전트(최대 `--members <n>`개), 또는 서로 다른 모델 제공사의 에이전트 두 개 이상이 같은 문제를 동시에 살펴봅니다. 내 에이전트는 그 답변을 코드와 비교합니다. |
| 다른 에이전트로 이어서 작업하기 | `/leapmux-handoff --provider codex Finish the tests` | 작업 요약을 받은 새 에이전트가 열리고, 내 에이전트는 작업을 멈춥니다. |
| 계획, 보고서, 목업 보관하기 | `/leapmux-artifacts Write a migration plan` | 결과가 버전 관리되는 [아티팩트](/docs/workspace/artifacts/)로 열립니다. |
| 일정에 따라 또는 검사가 실패할 때 작업 실행하기 | `/leapmux-automations Fix CI when main breaks` | 내 에이전트가 YAML 자동화를 작성하고, 검사 명령을 테스트한 뒤 Worker에 저장합니다. |
| LeapMux 사용법을 알아보거나 문제 해결하기 | `/leapmux-help Why is my machine offline?` | 내 에이전트가 이 문서를 읽고 아무것도 변경하지 않은 채 점검합니다. |

여러 에이전트가 함께 작업할 때 각 에이전트는 [탭 제목 옆에 상태를 표시](/docs/cli/inside-a-tab/#tell-the-user-what-happens)해 현재 어떤 작업을 하는지 알릴 수 있습니다. 기본 제공 스킬은 턴이 끝날 때마다 이렇게 임시로 표시한 상태를 지웁니다. 작업을 조율하는 에이전트의 탭에 표시되는 숫자는 현재 단계의 진행 상황만 나타냅니다. 예를 들어 `2/3 reviews`는 검토 에이전트 세 개 중 두 개가 보고서를 제출했다는 뜻입니다. 작업을 조율하는 에이전트가 보고된 문제를 확인하는 단계는 아직 남아 있습니다.

여덟 번째 스킬인 `leapmux`는 `leapmux` 명령을 설명합니다. 다른 스킬이 이 스킬을 사용하며, "터미널을 열고 개발 서버를 시작해 주세요"처럼 그 밖의 일을 요청할 때도 에이전트가 이 스킬을 읽습니다.

- 에이전트가 `/`로 시작하는 메시지를 인식하지 못하면 평소처럼 문장으로 쓰세요. 예: "leapmux-delegate 스킬을 사용해 이 작업을 나눠 주세요."
- 스킬이 시작하는 에이전트는 선택한 역할이나 명시적 플래그로 지정되어 있지 않은 한 **Agents that an agent opens**의 [시작 기본값](/docs/agents/permissions/#launch-defaults)(기본값 **Smart** 권한)을 따릅니다.
- `--provider`도 `--role`도 지정하지 않으면 `/leapmux-review`와 `/leapmux-council`은 서로 다른 모델 제공사의 후보를 고르기 전에 역할의 **When to use it** 설명을 먼저 확인합니다.
- 스킬은 `leapmux` 명령을 사용합니다. LeapMux Desktop의 `.AppImage`에는 이 명령이 없으므로 스킬이 작동하지 않습니다.

[에이전트를 병렬로 실행하기](/docs/guides/parallel-agents/)와 [다른 에이전트의 의견 듣기](/docs/guides/second-opinion-review/)에서 전체 예시를 볼 수 있습니다.

## 직접 만든 스킬에서 주요 단계 표시하기 {#show-milestones-in-your-own-skills}

에이전트에 작업의 주요 단계를 알려 주세요. [탭 상태 가이드](/skills/leapmux/references/tab-status.md)에서는 각 단계를 보고하는 방법을 설명합니다. 스킬이 다른 스킬을 호출하거나 승인을 기다릴 때의 보고 방법도 다룹니다. 스킬을 한 번도 설치하지 않았어도 CLI에 이 가이드가 들어 있습니다.

`AGENTS.md` 같은 에이전트 지침 파일에 다음 규칙을 추가할 수 있습니다.

> 탭에 표시할 주요 단계가 작업 절차서나 작업 지시서에 명시되어 있고 `LEAPMUX_CONTROL_SOCK`이 빈 문자열이 아닌 값으로 설정되어 있으면, `leapmux guide tab-status`를 실행하고 단계별 보고 규칙을 따르세요. 자신의 탭에서 해당 작업을 수행하는 에이전트만 진행 상황을 보고해야 합니다.

그런 다음 스킬이나 작업 설명에 주요 단계를 명시하세요. 다음은 릴리스 작업의 예입니다.

> `release`로 보고하세요. 0%에서는 `Preparing`을 표시하세요. 20%부터 80%까지는 `Verifying`을 표시하고 완료한 검사 수에 따라 진행률을 갱신하세요. 80%에서 `Publishing`을 표시하세요. 게시에 성공한 뒤에만 진행률을 100%로 설정하고 `Released`를 표시하세요.

에이전트가 상태 명령을 실행합니다. 최종 결과는 누군가가 해당 항목을 바꾸거나 지우거나, 탭이 닫히거나, 해당 탭의 Worker가 중지될 때까지 탭에 표시됩니다.

## 스킬 설치하기 {#install-the-skills}

에이전트를 실행하는 컴퓨터마다 **Preferences → Developer Tools**에서 **Coding agents** 스위치를 켜세요. 스킬을 설치, 복구, 제거하는 자세한 방법은 [개발자 도구 설정하기](/docs/cli/developer-tools/)에 나와 있습니다. 그런 다음 에이전트를 새로 시작하세요. 이미 실행 중인 에이전트는 새 스킬을 읽지 않는 경우가 있기 때문입니다.

{{< screenshot src="preferences-agent-skills" alt="Preferences의 Developer Tools 페이지. 컴퓨터 한 대의 Terminal 스위치와 Coding agents 스위치가 있습니다." caption="Coding agents 스위치를 켜면 이 컴퓨터에 모든 스킬이 설치됩니다." >}}

### 일부 스킬만 설치하기 {#install-only-some-of-them}

`leapmux skill install`을 쓰면 설치할 스킬과 위치를 더 세밀하게 정할 수 있습니다.

```sh
# 스킬 두 개를 모든 프로젝트에 설치
leapmux skill install leapmux-review leapmux

# 모든 스킬을 현재 폴더의 저장소에만 설치
leapmux skill install --all --scope project

# 모든 스킬을 다른 컴퓨터에 설치하고 자동으로 업데이트
leapmux skill install --all --worker name:build-box --auto-sync
```

LeapMux는 시작할 때 홈 폴더에 있는 스킬 사본을 업데이트합니다. 단, 그 컴퓨터의 **Coding agents** 스위치가 켜져 있거나 `--worker`와 `--auto-sync`로 설치한 경우에만 업데이트합니다. 그 밖의 경우에는 LeapMux를 업데이트한 뒤 명령을 다시 실행하세요. 저장소에 설치한 스킬은 언제나 이렇게 해야 합니다. `leapmux skill status`로 어떤 사본이 오래되었는지 확인할 수 있습니다.

### 스킬이 설치되는 위치 {#where-the-skills-go}

| `--target` | 폴더 | `--target`이 없을 때 사용 여부 |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | 항상 사용 |
| `claude` | `~/.claude/skills` 또는 `CLAUDE_CONFIG_DIR`의 `skills` | `~/.claude`가 있으면 사용 |
| `codex` | `~/.codex/skills` | 폴더가 있으면 사용 |
| `antigravity` | `~/.gemini/config/skills` | 폴더가 있으면 사용 |
| `hermes` | `~/.hermes/skills` 또는 `HERMES_HOME`의 `skills` | 폴더가 있으면 사용 |
| `dir:<path>` | 내 컴퓨터에서 직접 선택한 폴더 | 사용 안 함 |

`--scope project`를 쓰면 `.agents/skills`나 `.claude/skills`처럼 저장소 안의 폴더에 설치됩니다. 팀과 스킬을 공유하려면 이 폴더를 커밋하세요.

### LeapMux 없이 설치하기 {#install-without-leapmux}

`npx skills add leapmux/leapmux`는 GitHub 저장소에서 스킬을 설치합니다. 저장소의 최신 버전이 설치되므로, 사용 중인 LeapMux에 없는 기능을 설명할 수도 있습니다.

## 스킬 수정하기 {#change-a-skill}

설치된 파일을 직접 편집할 수 있습니다. LeapMux는 사용자가 수정한 파일을 덮어쓰지 않으므로, 그 파일은 업데이트되지도 않습니다.

- 수정한 사본을 원본과 비교하려면 `leapmux skill diff leapmux-review`를 실행하세요. 앱에서는 **Developer Tools**에서 컴퓨터의 행을 펼치고 **View Diff**를 선택하세요.
- 원본으로 되돌리려면 앱에서 **Reset to Bundled**를 선택하거나 `leapmux skill install leapmux-review --force`를 실행하세요. 앱은 수정한 사본을 먼저 백업해 둡니다.
- 스킬을 제거하려면 `leapmux skill uninstall leapmux-review`를 실행하세요. `--dry-run`을 추가하면 명령이 무엇을 제거하는지 먼저 볼 수 있습니다.

## 스킬 읽기 {#read-a-skill}

`leapmux skill show leapmux-review`는 스킬을 셸에 출력합니다. `leapmux guide`는 `leapmux` 스킬 전체 또는 그중 한 섹션을 출력합니다. 다음 링크에서도 모든 스킬을 읽을 수 있습니다.

| 스킬 | 스킬의 추가 페이지 |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [에이전트 선택](/skills/leapmux/references/choose-agents.md), [탭 상태](/skills/leapmux/references/tab-status.md), [에이전트 감독](/skills/leapmux/references/supervise-agents.md), [워크트리](/skills/leapmux/references/worktree-coordination.md), [합친 작업의 검증](/skills/leapmux/references/integration-verification.md), [원격 명령](/skills/leapmux/references/remote-execution.md), [브라우저 명령](/skills/leapmux/references/browser.md), [공유 메모리](/skills/leapmux/references/memory.md), [명령 세부 정보](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [형식과 한도](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [검사 명령과 완성된 파일](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [검토용 스키마](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [교차 검토](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## 에이전트에 이 문서 제공하기 {#give-an-agent-these-docs}

스킬이 없는 에이전트도 이 문서를 Markdown으로 읽을 수 있습니다. [llms.txt](/llms.txt)에 모든 페이지와 모든 스킬의 목록이 있습니다.

## 관련 문서 {#related}

- [명령줄 사용하기](/docs/cli/cli-guide/): 스킬이 사용하는 명령을 알아봅니다.
- [탭 안에서 쓰는 명령](/docs/cli/inside-a-tab/): 탭에 있는 에이전트가 할 수 있는 일과 할 수 없는 일을 알아봅니다.
- [스킬 명령](/docs/reference/commands/devtools/): `leapmux skill`의 모든 플래그를 확인합니다.
