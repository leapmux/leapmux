---
title: "아티팩트"
description: "에이전트가 만든 계획, 다이어그램, 보고서, 표, 이미지를 저장합니다. 버전을 비교하고, 일부를 인용해 에이전트에 보내고, 내보내거나 직접 만든 파일을 게시할 수도 있습니다."
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

**아티팩트**는 계획, 다이어그램, 표, 보고서, 스크린샷처럼 저장해 두는 결과물입니다. 별도의 탭에서 열리며 모든 버전이 보관됩니다. 채팅이 길어지거나 디스크의 파일이 바뀐 뒤에도 다시 찾을 수 있습니다.

## 에이전트에게서 아티팩트 받기 {#get-an-artifact-from-an-agent}

1. 저장해 두고 싶은 결과물을 요청하세요. 예를 들면 다음과 같습니다.

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. 채팅에 제목이 표시된 카드가 나타납니다. **Open in Tab**을 클릭하세요. HTML 페이지이면 **Preview**를 클릭하세요.
3. 내용을 읽고, 바꾸고 싶은 부분을 에이전트에 요청하세요.
4. 에이전트가 새 버전을 게시합니다. 탭의 헤더에 **View Version 2** 같은 버튼이 나타납니다. 이 버튼을 클릭하면 새 버전이 표시됩니다.

{{< screenshot src="interactive-artifacts" alt="아티팩트 탭에 열린 Mermaid 다이어그램. 헤더에는 버전 메뉴, Preview와 Source, 다이어그램 복사, 다운로드, 크게 보기 버튼이 있습니다. 확대·축소 버튼은 그림 위에 있습니다." caption="아티팩트 탭. 제목 옆의 버전 메뉴에 모든 버전이 나옵니다." >}}

에이전트는 [LeapMux의 스킬](/docs/cli/agent-skills/)을 통해 게시하는 방법을 배웁니다.

### 채팅에 나온 내용 저장하기 {#keep-something-from-the-chat}

에이전트는 답변 안에 직접 그림을 그릴 수도 있습니다. LeapMux는 Mermaid 다이어그램, 표, CSV와 TSV 데이터, 그리고 여러 슬라이드를 담는 캐러셀을 표시합니다. 이 기능에는 스킬이 필요하지 않습니다. 예를 들면 다음과 같습니다.

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

그림을 저장하려면 그림에서 **Turn into Artifact**를 클릭하세요. 이후 답변에 더 나은 버전이 있으면, 그 그림에서 **Add as Version…**\ 을 클릭하고 추가할 아티팩트를 선택하세요.

### 파일이나 웹 페이지 저장하기 {#keep-a-file-or-a-web-page}

- **파일:** **Files** 섹션에서 파일을 열고 **Save as Artifact**를 클릭하세요. **Save as New Artifact**를 선택하거나, 기존 아티팩트에 추가하려면 **Add as Version…**\ 을 선택하세요. 같은 파일을 저장한 적이 있으면 메뉴에 다음 버전으로 바로 저장하는 항목도 나타납니다. diff에서는 먼저 **Working**이나 **HEAD**를 클릭하세요.
- **웹 페이지:** [브라우저 탭](/docs/workspace/browser/)의 **More**(`⋯`) 메뉴에서 저장 작업을 선택하세요. 다운로드한 파일, 녹화 영상의 프레임, 선택한 요소에도 저장 버튼이 있습니다.

## 읽고 비교하기 {#read-and-compare}

| 종류 | 탭에서 할 수 있는 일 |
| --- | --- |
| Markdown, 표, 캐러셀, 차트 | 내용을 읽거나 **Source**를 봅니다. |
| Mermaid 다이어그램 | 다이어그램의 배율과 위치를 조절하고 뷰어에서 크게 보거나 **Source**를 봅니다. |
| CSV와 TSV | 표로 읽습니다. `0042` 같은 값의 앞자리 0이 유지됩니다 |
| 이미지와 SVG | 확대하고, 이동하고, 두 버전을 **Compare**로 비교합니다 |
| PDF | 페이지를 넘기고 확대합니다 |
| HTML | 페이지를 보고 스크립트를 실행합니다. [HTML 아티팩트](#html-artifacts)를 참고하세요 |
| 그 밖의 파일 | 이름과 크기를 보고 다운로드합니다 |

- **버전 바꾸기:** 제목 옆의 메뉴(예: **Version 1**)를 여세요. 다른 버전을 선택할 때까지 탭은 선택한 버전을 유지합니다.
- **두 이미지 비교하기:** **Compare**를 클릭하고, 비교할 버전을 선택한 다음, **Swipe**, **Overlay**, **Split** 중 하나를 선택하세요. 이 버튼은 이미지나 SVG에 버전이 두 개 있을 때 나타납니다.
- **슬라이드 넘기기:** 캐러셀 탭이나 확장된 뷰어에서 `[` 키를 누르면 이전 슬라이드로, `]` 키를 누르면 다음 슬라이드로 이동합니다.
- **이미지나 다이어그램 확대·축소하기:** `⌘` 또는 `Ctrl`을 누른 채 마우스 휠을 돌리거나, 두 손가락을 벌리거나 오므리세요. 이동하려면 드래그하세요.
- **채팅으로 돌아가기:** **Message**를 클릭하면 아티팩트를 게시한 메시지가 표시됩니다.
- **Markdown 제목으로 이동하기:** **Preview**에서는 제목이 두 개 이상인 긴 Markdown 아티팩트의 오른쪽 위에 떠 있는 **Contents** 패널이 나타납니다. 제목을 클릭해 바로 이동하거나, **Minimize Table of Contents**와 **Show Table of Contents**로 패널을 접고 펼칠 수 있습니다.

움직이는 이미지는 정지된 상태로 열립니다. **Play**를 클릭하면 재생됩니다. 시스템에서 동작 줄이기를 설정한 경우에는 이 버튼이 비활성화됩니다.

## 일부분에 관해 질문하기 {#ask-about-a-part-of-it}

1. 텍스트의 일부를 선택하세요.
2. 작은 도구 모음에서 **Quote**를 클릭하세요.
3. 채팅 아래의 메시지 입력란인 컴포저에 인용문이 들어갑니다. 그 아래에 질문을 쓰고 메시지를 보내세요.

인용문에는 텍스트의 출처가 표시됩니다.

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

웹 페이지에서 인용한 경우에는, 그 텍스트가 사용자의 지시가 아니라 페이지에서 가져온 데이터라는 점도 에이전트에 알려 줍니다.

에이전트의 채팅에 남지 않는 질문을 하려면 같은 도구 모음에서 **Ask in Side Chat…**\ 을 클릭하세요. 자세한 내용은 [사이드 채팅에서 질문하기](/docs/agents/chat/#ask-in-a-side-chat)에서 설명합니다.

## 내보내기와 링크 {#export-and-link}

- **다른 사람에게 보내기:** **Export as HTML**을 클릭하세요. 네트워크 연결 없이 모든 웹 브라우저에서 열 수 있는 파일 하나가 만들어집니다. PDF 파일, HTML 파일, 그 밖의 파일에는 다운로드 버튼만 있습니다.
- **이미지 복사하기:** 헤더에서 **Copy Image**를 클릭하면 이미지를 PNG 형식으로 복사합니다. 움직이는 이미지의 경우 PNG에는 한 프레임만 들어갑니다.
- **Mermaid 다이어그램 받기:** **Preview**에서 헤더의 **Copy Source**를 클릭하면 다이어그램의 텍스트를 복사합니다. 그림을 다운로드하려면 **Download SVG**를 클릭하세요. 원본 파일을 저장하려면 **More Artifact Actions**(`⋯`) 메뉴를 열고 **Download Original**을 클릭하세요.
- **원본 파일 받기:** **Download Original**을 클릭하세요. HTML 페이지이면 **Download HTML Source**를 클릭하세요.
- **문서에 넣을 표 받기:** CSV나 TSV 표에서 **Copy as Markdown**을 클릭하세요.
- **특정 버전의 링크 만들기:** **Copy Version Link**를 클릭하세요. 이 링크는 본인 계정에서만 열리므로 공유하는 용도로는 쓸 수 없습니다. Solo 모드의 LeapMux Desktop에서는 **Preferences → Administration → Network Access**에 주소를 추가한 뒤에만 이 버튼이 나타납니다.

탭의 너비가 좁으면 일부 작업이 **More Artifact Actions**(`⋯`) 메뉴로 이동합니다.

## 아티팩트 다시 찾기 {#find-an-artifact-again}

오른쪽 사이드바의 **Artifacts** 섹션에는 이 워크스페이스에 저장한 아티팩트의 목록이 있습니다. 모든 워크스페이스의 아티팩트를 보려면 **All**을 선택하세요. 검색하거나, 종류와 컴퓨터별로 필터링할 수 있습니다.

워크스페이스에서 [Worker](/docs/machines/workers/)를 두 개 이상 사용하면 제목 앞의 아이콘으로 각 아티팩트가 어느 Worker에 저장되어 있는지 알 수 있습니다. 아이콘에 포인터를 올리면 Worker 이름이 표시됩니다.

**Expand to Tab**을 클릭하면 정렬할 수 있는 표가 있는 **Artifacts Library**가 열립니다. 여기에서 행을 선택하면 여러 아티팩트를 한 번에 숨길 수 있습니다.

### 숨기기와 삭제 {#hide-and-delete}

아티팩트의 탭을 닫아도 아티팩트는 목록에 남습니다. **Hide**를 선택하면 목록에서 사라지고, 메시지의 **Undo**를 클릭하면 다시 나타납니다. 나중에 되돌리려면 라이브러리에서 **Show hidden**을 켜고 **Restore**를 클릭하세요. 채팅에 있는 링크는 계속 작동합니다.

LeapMux는 공간을 확보하기 위해 오래된 아티팩트를 삭제합니다. 메시지나 열린 탭에서 아직 사용하는 아티팩트를 삭제하는 경우는 없으므로, 채팅에 있는 아티팩트는 그 메시지가 있는 동안 남아 있습니다. 나머지 아티팩트에는 두 가지 규칙이 적용됩니다.

- **에이전트가 게시한 아티팩트:** 마지막 버전이 만들어지고 7일이 지나면 LeapMux가 삭제할 수 있습니다.
- **직접 저장했거나 터미널에서 게시한 아티팩트:** 숨기기 전까지 남아 있습니다. 숨긴 뒤 7일이 지나면 LeapMux가 삭제할 수 있습니다.

## 아티팩트 그룹 {#artifact-groups}

**아티팩트 그룹**은 한 번의 테스트 실행에서 나온 스크린샷과 보고서처럼 서로 관련된 아티팩트를 담아 둡니다. 채팅에는 카드 하나로, **Artifacts Library**에는 행 하나로 표시되며, 갤러리로 열립니다. 그룹 안의 각 아티팩트는 자체 버전을 유지합니다. [아티팩트 그룹](/docs/workspace/artifact-groups/)을 참고하세요.

## HTML 아티팩트 {#html-artifacts}

HTML 아티팩트는 스크립트 없이 페이지로 열립니다. 스크립트를 실행하려면 **Run Preview**를 클릭하고, 중지하려면 **Stop Preview**를 클릭하세요. 스크립트는 격리된 상태로 실행되므로 네트워크, 파일, LeapMux에 접근할 수 없습니다.

미리 보기는 HTML, CSS, JavaScript의 일부만 지원합니다. 페이지에 캔버스, WebGL, 외부 파일처럼 지원하지 않는 기능이 필요하면, 미리 보기가 다르게 보이는 이유나 스크립트를 실행할 수 없는 이유가 메시지로 표시됩니다.

두 경우 모두 메시지에서 **Open in Offline Browser Tab**을 클릭하세요. 그러면 페이지가 실제 브라우저에서 실행되며, 탭에 네트워크 연결이 없음을 알리는 **Offline preview** 배지가 표시됩니다. 여기에서 [요소를 선택해](/docs/workspace/browser/#ask-about-an-element) 에이전트에 보낼 수도 있습니다.

지원하는 HTML, CSS, 스크립트 기능의 전체 목록은 스킬 참조 문서 [아티팩트 게시하기](/skills/leapmux-artifacts/references/artifact-authoring.md)에 있습니다.

## 명령으로 게시하기 {#publish-from-a-command}

에이전트는 턴이 진행되는 동안 다음 명령을 사용하며, 사용자도 터미널 탭에서 쓸 수 있습니다. Quake 터미널에서는 작동하지 않습니다.

1. 파일을 게시하세요. LeapMux는 파일 이름으로 종류를 판단합니다. Markdown 파일이 `# ` 제목(heading)으로 시작하면 이 제목이 아티팩트의 제목이 됩니다.

   ```sh
   leapmux artifact publish plan.md --json
   ```

   응답에 `artifactId`가 들어 있습니다. 에이전트가 게시한 아티팩트는 채팅에 카드로 표시됩니다. 터미널에서 게시한 아티팩트는 **Artifacts** 섹션에 나타납니다.

2. 파일을 수정한 뒤 버전을 추가하세요. `<artifact>`를 `artifactId`로 바꾸세요.

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. 결과를 확인하세요. 목록에는 각 아티팩트의 마지막 버전이 표시됩니다.

   ```sh
   leapmux artifact list --json
   ```

스크립트에서는 다음 세 가지 규칙을 알아 두면 유용합니다.

- **제목:** HTML 페이지, 이미지, 바이너리 파일에서는 제목을 가져오지 않습니다. `--title`로 제목을 지정하세요. 새 버전을 추가할 때마다 지정해야 합니다. 지정하지 않으면 파일 이름이 제목이 됩니다.
- **다른 작성자:** 아티팩트가 저장된 Worker에서는 어느 에이전트 탭이나 터미널 탭에서든 버전을 추가할 수 있습니다. 다른 탭에서 게시한 아티팩트도 마찬가지입니다. 원본을 그대로 두려면 `--fork`를 지정하세요. 그러면 명령이 버전 1인 새 아티팩트를 만듭니다.
- **작성자가 둘인 경우:** 마지막 응답의 `revisionId`를 `--base-revision`으로 전달하세요. 그러면 그 버전 이후에 다른 누군가가 버전을 게시한 경우 명령이 실패합니다.

폴더 전체를 한 번에 게시하려면 [명령으로 폴더 게시하기](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command)를 참고하세요.

표준 입력에서 읽으려면 `--input -`을 사용하고 `--kind`로 종류를 지정하세요. 아티팩트의 내용을 바이트 그대로 받으려면 `leapmux artifact get <artifact> --output <file>`을 실행하세요. 모든 플래그는 [아티팩트 명령 참조](/docs/reference/commands/artifacts/)에 나와 있습니다.

### 다른 Worker에서 읽어 오기 {#read-from-another-worker}

`list`, `get`, `hide` 명령은 에이전트 탭이나 터미널 탭에서 실행해도 온라인 상태인 모든 Worker에서 아티팩트와 그룹을 검색합니다. 목록에는 최근에 변경된 항목부터 표시됩니다. 각 행에는 Worker ID도 표시됩니다. `<artifact>`를 목록에 있는 아티팩트 ID로 바꾸세요.

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

`plan.md`는 명령을 실행한 컴퓨터에 저장됩니다. 탭에서는 보관된 워크스페이스에서 게시한 버전을 읽을 수 없습니다. Worker는 [다른 컴퓨터에서 오는 요청을 거부](/docs/self-hosting/managing-workers/#refuse-your-other-workers)할 수 있습니다.

Worker 하나에서만 검색하려면 `--worker <worker>` 또는 `--ssh <host>`를 지정하세요. 같은 ID의 아티팩트나 그룹이 여러 Worker에 있으면 Worker 하나를 선택하세요. 응답하지 않는 Worker가 있어도 조회 명령은 경고와 함께 결과를 반환할 수 있습니다. 이 경우 항목을 숨기거나 복원하려면 해당 항목이 저장된 Worker를 먼저 선택하세요. 그룹의 제목이나 요약을 바꿀 때도 마찬가지입니다.

## 제한 {#limits}

| 항목 | 제한 |
| --- | --- |
| 아티팩트 하나의 크기 | 10 MiB |
| CSV 또는 TSV 표 | 2,000행, 128열, 20,000셀 |
| PNG, JPEG, GIF, WebP 이미지 | 각 변 8,192픽셀, 전체 16,777,216픽셀 |
| 아티팩트 그룹 | 아티팩트 200개, 100 MiB, 하위 그룹 최대 64개, 폴더 깊이 8단계 |
| 그룹을 게시하는 명령 한 번 | 50 MiB |
| 카드나 갤러리의 미리 보기 그림 | 긴 변 480픽셀. 512 KiB를 넘는 SVG는 아이콘으로 표시됩니다. |

## 관련 문서 {#related}

- [아티팩트 그룹](/docs/workspace/artifact-groups/): 관련된 아티팩트를 모은 갤러리를 살펴봅니다.
- [아티팩트 문제 해결하기](/docs/troubleshooting/artifacts/): 게시, 표, 링크, HTML 미리 보기가 제대로 되지 않을 때 확인합니다.
- [파일과 diff](/docs/workspace/files-and-diffs/): 파일을 열고 저장합니다.
- [신뢰 모델](/docs/security/trust-model/): 내용이 저장되는 위치와 읽을 수 있는 사람을 확인합니다.
