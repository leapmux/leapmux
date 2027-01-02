---
title: "파일과 diff"
description: "에이전트가 바꾼 내용을 보고, 파일의 버전을 비교하고, 원하는 줄에 의견을 달아 에이전트에 보내고, Markdown, 이미지, HTML을 미리 봅니다."
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

오른쪽 사이드바의 **Files** 섹션에는 활성 탭의 폴더가 표시됩니다. 이 폴더는 그 탭이 실행되는 컴퓨터에 있습니다. 이 섹션에서 에이전트가 바꾼 내용을 보고, 파일을 읽고, 원하는 줄에 의견을 달아 에이전트에 보낼 수 있습니다.

여기에서 파일을 편집할 수는 없습니다. 에이전트에 요청하거나 [터미널 탭](/docs/workspace/terminals/)에서 편집기를 사용하세요.

## 에이전트가 바꾼 내용 보기 {#see-what-an-agent-changed}

1. 에이전트의 탭을 선택하세요. **Files**에 그 에이전트의 폴더가 표시됩니다.
2. 섹션 위쪽에서 **Changes**를 선택하세요. 마지막 커밋과 달라진 파일과 새 파일이 모두 목록에 표시됩니다.
3. 파일을 클릭하세요. 마지막 커밋(`HEAD`)과 디스크에 있는 파일 사이의 diff가 탭에서 열립니다.
4. 두 버전을 나란히 보려면 **Split**을, 한 열로 보려면 **Unified**를 클릭하세요. 앞으로 여는 diff의 레이아웃은 **Preferences → Appearance → Diff view**에서 정합니다.

{{< screenshot src="file-browser-diff" alt="Changes 필터를 적용한 Files 섹션. 변경된 파일 세 개와 추가 및 삭제된 줄 수가 표시되어 있고, 옆에는 backoff.go의 diff가 열려 있습니다." caption="Changes 필터는 마지막 커밋과 다른 파일을 표시합니다. 파일을 클릭하면 diff가 열립니다." >}}

diff에는 파일의 최신 내용이 계속 반영됩니다. 에이전트가 파일을 다시 바꾸면 열려 있는 탭에 새 버전이 표시됩니다.

커밋을 포함해 변경 사항을 처음부터 끝까지 검토하는 방법은 [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/)를 참고하세요.

### 스테이징된 변경 사항과 스테이징되지 않은 변경 사항 {#staged-and-unstaged-changes}

섹션 위쪽에서 선택한 필터에 따라, 파일을 클릭했을 때 열리는 내용이 달라집니다. **Branch**와 **Changes**에는 실시간 파일 개수가 표시됩니다.

| 필터 | 목록에 있는 파일 | 클릭하면 열리는 내용 |
| --- | --- | --- |
| **All** | 모든 파일 | 디스크에 있는 그대로의 파일 |
| **Branch** | 기준 브랜치와 달라진 파일: 커밋, 커밋하지 않은 변경 사항, 새 파일 | 브랜치가 갈라져 나온 시점의 버전과 디스크에 있는 파일의 비교 |
| **Changes** | 커밋하지 않은 변경 사항이 있는 파일과 새 파일 | `HEAD`와 디스크에 있는 파일의 비교 |

저장소에 스테이징된 변경 사항이 있으면 **Changes**의 필터 막대 아래에 **All**, **Staged**, **Unstaged** 버튼이 나타납니다. **Staged**를 선택하면 스테이징된 파일만 표시되며 `HEAD`와 스테이징된 사본의 비교가 열립니다. **Unstaged**를 선택하면 스테이징되지 않은 파일만 표시되며 `HEAD`와 디스크에 있는 파일의 비교가 열립니다.

탭에서 **Base**는 브랜치가 갈라져 나온 시점의 버전을, **HEAD**는 마지막으로 커밋한 버전을, **Working**은 디스크에 있는 파일을 보여 줍니다.

파일에 스테이징된 변경 사항과 스테이징되지 않은 변경 사항이 모두 있으면 버튼이 두 개 더 나타납니다. **vs Working**은 `HEAD`를 디스크에 있는 파일과 비교합니다. **vs Staged**는 `HEAD`를 스테이징된 사본, 즉 다음 커밋에 들어갈 내용과 비교합니다.

{{< screenshot src="file-browser-split-diff" alt="Split 보기로 표시한 diff. 위의 도구 모음에 Base, HEAD, Working, Unified, Split, vs Working, vs Staged, Mark Viewed가 있습니다." caption="파일 위의 버튼으로 버전, 레이아웃, 비교 대상을 선택합니다." >}}

### 브랜치의 모든 변경 사항 보기 {#everything-that-a-branch-changes}

에이전트가 작업을 커밋한다면 **Branch**를 선택하세요. 목록 위의 텍스트에는 **4 changed since main**처럼 파일의 개수와 기준 브랜치가 표시됩니다. 이 텍스트를 클릭하면 [다른 기준 브랜치를 선택](/docs/guides/review-a-change/#choose-the-base-branch)할 수 있습니다.

- diff 위의 **Mark Viewed**는 읽은 파일을 확인한 것으로 표시합니다. 이 표시는 파일의 현재 내용에만 유효합니다. 파일이 다시 바뀌면 파일의 탭에 **Changed since last review**가 표시되고, **Since Last Review**는 그 변경 사항만 보여 줍니다.
- **Branch**와 **Changes**는 모두 **Tree View**로 시작하며 **Tree View** / **Flat List** 전환 상태를 공유합니다. **Branch**에서 **Sort By → Review Risk**를 선택하면 검토하기 좋은 순서로 파일을 정렬합니다. 데이터베이스 스키마와 API 정의가 먼저 나오고, 빌드 파일과 lock 파일, 소스 코드, 테스트, 문서가 차례로 이어집니다.
- 텍스트나 줄을 선택하면 나타나는 도구 모음에서 **Comment**를 클릭해 diff(삭제된 줄과 추가된 줄을 함께 선택한 경우 포함), 소스 파일, 렌더링된 Markdown, HTML 미리 보기, 아티팩트, 채팅 메시지, 터미널 출력에 Markdown과 선택적인 첨부 파일이 담긴 의견 초안을 쓸 수 있습니다. 코드와 diff의 의견은 해당 줄 아래에 인라인으로 표시되며, 렌더링된 본문, 아티팩트, 채팅 메시지의 의견은 강조 표시와 핀으로 나타납니다. 터미널 출력에 대한 의견은 **Drafts**에만 표시됩니다. 제목 표시줄이나 파일 아래에서 **Drafts**를 열면 초안을 필터링하거나 해당 위치로 이동하고, 편집하거나 선택한 에이전트에 보낼 수 있습니다. 줄에 대한 의견은 그 줄의 버전이 나오는 모든 보기에 표시됩니다. 예를 들어 디스크에 있는 파일과 비교하는 diff에서 추가된 줄에 쓴 의견은 **Working**에도 표시됩니다. 저장하지 않은 의견의 편집기도 같은 규칙에 따라 표시되며, 입력한 텍스트는 유지됩니다. 의견이 가리키는 줄에 의견을 남긴 텍스트가 더 이상 없으면(예: 에이전트가 파일을 편집한 경우), 의견은 같은 줄에 그대로 남고 **Anchor moved**와 의견을 남긴 텍스트가 표시됩니다. 파일이 열려 있는 동안에는 **Drafts**에도 같은 배지가 표시됩니다. 보기에 의견을 표시할 수 없으면 파일 아래의 막대에 그 이유가 **1 comment in another version**, **1 comment on a line not shown here**, **1 comment past the shown part** 중 하나로 표시됩니다. 저장하지 않은 의견은 그곳에 **1 unsaved comment**로 표시됩니다. 그곳에서 **Show**를 클릭하면 해당 의견으로 이동합니다.

확인한 파일의 표시는 브랜치별로 저장되며, 의견 초안은 Git 외부의 폴더나 브랜치 없는 체크아웃(detached HEAD)을 포함해 모든 탭에 걸쳐 워크스페이스 단위로 유지됩니다. 모든 기기에서 볼 수 있으며, `leapmux git review`도 같은 브랜치 의견과 표시를 사용합니다. 다른 기기나 명령줄에서 변경한 내용은 바로 나타납니다. 파일을 확인한 것으로 표시하려면 체크아웃된 브랜치가 필요하므로, detached HEAD 상태에서는 **Mark Viewed**가 비활성화됩니다.

{{< screenshot src="branch-review-comments" alt="Branch 필터를 적용한 Files 섹션. 3 changed since main과 1 of 3 viewed가 표시되어 있고, 옆에는 Mark Viewed, 18~19번째 줄의 의견 초안, Send 2 Comments 버튼이 있는 backoff.go의 diff가 열려 있습니다." caption="Branch 필터는 브랜치에서 변경된 모든 파일을 나열하고, Viewed 표시를 추적하며, 함께 보낼 의견 초안을 모아 둡니다." >}}

## 특정 줄을 에이전트에 보내기 {#send-lines-to-an-agent}

1. 파일이나 diff의 줄 번호를 따라 아래로 드래그해 줄 전체를 선택하세요. 텍스트의 일부만 선택할 수도 있습니다.
2. 작은 도구 모음이 나타나면 **Quote**를 클릭하세요. 먼저 버튼에 마우스 포인터를 올리면 어느 에이전트에 선택한 줄을 보내는지 확인할 수 있습니다.
3. 채팅 아래의 메시지 입력란인 컴포저에 경로, 줄 번호, 선택한 줄이 들어갑니다. 그 아래에 의견을 쓰고 메시지를 보내세요.

LeapMux는 화면에 표시되어 있고 같은 체크아웃, 즉 저장소의 같은 사본에서 작업하는 에이전트를 선택합니다. 그런 에이전트가 없으면 마지막으로 사용한 에이전트를 선택합니다.

같은 도구 모음의 **Paste into Chat**은 같은 텍스트를 인용 표시 없이 넣습니다. **Copy**는 텍스트를 클립보드에 복사합니다.

에이전트에 메시지를 보내지 않고 선택한 줄에 관해 질문하려면 **Ask in Side Chat…**\ 을 클릭하세요. [사이드 채팅](/docs/agents/side-chats/)이 그 줄 아래에 열립니다.

{{< screenshot src="side-chat-inline" alt="추가된 줄 두 개 아래에 사이드 채팅이 열린 Go 파일의 diff. 질문 두 개와 각 답변, 후속 질문 입력란이 표시됩니다." >}}

파일 전체를 언급하려면 파일의 **`⋯`** 메뉴를 열고 **Mention in Chat**을 선택하세요. 그러면 `@src/app.ts` 같은 경로가 메시지에 추가됩니다.

## 파일 찾기 {#find-a-file}

파일 목록 위의 검색 상자에 입력하면 **All**, **Branch**, **Changes**에서 파일 이름이나 경로로 필터링할 수 있습니다. **All**에서 검색하면 펼치지 않은 폴더 안의 일치하는 파일도 찾으며, `Escape`를 누르면 필터가 지워집니다.

LeapMux는 에이전트가 턴을 마칠 때마다 폴더를 다시 읽습니다. 다른 때에 다시 읽으려면 **Refresh**(`⌘R` / `Ctrl+R`)를 클릭하세요.

나머지 작업은 섹션 헤더의 아이콘으로 합니다.

- **Locate Active File**은 활성 탭의 파일을 트리에서 보여 줍니다.
- **Collapse All**은 모든 폴더를 접습니다.
- **Hide Hidden Files**와 **Show Hidden Files**(`⇧⌘H` / `Ctrl+Shift+H`)는 `.env` 같은 파일을 숨기거나 표시합니다. 기본적으로는 표시됩니다.
- **Sort By**는 파일을 이름, 변경 날짜, 크기, 유형 또는 (**Branch**에서) **Review Risk** 기준으로 정렬합니다.
- **Tree View**와 **Flat List**는 **Branch**와 **Changes**의 표시 방식을 전환하며 두 탭 모두에서 선택을 기억합니다.

에이전트에는 [폴더가 둘 이상](/docs/agents/start-an-agent/) 있을 수 있습니다. 그런 경우에는 트리 위의 메뉴에서 **Files**에 표시할 폴더를 선택합니다.

아이콘의 색은 파일의 상태를 나타냅니다. 초록색은 새 파일이거나 스테이징된 파일, 황색은 변경된 파일, 빨간색은 병합 충돌입니다. 이름 옆의 숫자는 변경된 양입니다. `+16 -9 *1`은 추가된 줄 16개, 삭제된 줄 9개, 새 파일 1개를 뜻합니다.

항목이 256개가 넘는 폴더에는 이름순으로 처음 256개만 표시됩니다.

### 파일이나 폴더에서 할 수 있는 작업 {#actions-on-a-file-or-a-folder}

행의 **`⋯`** 메뉴에는 다음 작업이 있습니다.

- **Mention in Chat**은 에이전트에 보낼 메시지에 경로를 추가합니다.
- **Open as Child Tab…**\ 은 사이드바에서 다른 탭 아래에 파일을 엽니다.
- **Open a Terminal Tab Here**는 폴더에서 셸을 시작합니다.
- **Copy Path**와 **Copy Relative Path**는 경로를 복사합니다.
- **Download**는 파일을 사용 중인 기기에 저장합니다. LeapMux Desktop에는 대신 **Save As…**\ 와 **Save to Downloads**가 있습니다.

{{< screenshot src="file-context-menu" alt="Files 섹션에 있는 파일의 메뉴. 파일의 크기와 변경 날짜, Mention in Chat, Open as Child Tab, Copy Path, Copy Relative Path, Download가 있습니다." caption="파일의 메뉴에는 크기와 마지막으로 변경된 시각도 표시됩니다." >}}

## 파일 읽기 {#read-a-file}

| 유형 | 표시되는 내용 | 제한 |
| --- | --- | --- |
| 텍스트와 코드 | 줄 번호와 구문 강조가 있는 텍스트 | 처음 1 MiB, 최대 16,384줄 |
| Markdown | **Rendered View**, **Side-by-Side View**, **Source View** 중 하나 | 처음 1 MiB |
| 이미지 | 확대하고 이동할 수 있는 이미지 | 5.25 MiB |
| SVG | 이미지, 소스, 또는 둘 다 | 5.25 MiB |
| HTML | **Preview** 또는 **Source** | 미리 보기는 10 MiB |
| 그 밖의 파일 | 다운로드 버튼과, 바이트를 표시하는 **Show Anyway** | |

LeapMux는 1,000자가 넘는 줄을 잘라서 표시합니다. 잘린 곳에 있는 버튼을 클릭하면 줄의 나머지가 표시됩니다.

{{< screenshot src="file-viewer-markdown" alt="README 파일의 나란히 보기. 왼쪽에 렌더링된 텍스트가, 오른쪽에 Markdown 소스가 있습니다. 오른쪽 위의 아이콘 세 개로 보기를 전환합니다." caption="Markdown이나 SVG 파일에서는 아이콘 세 개로 렌더링된 보기, 나란히 보기, 소스 보기 사이를 전환합니다." >}}

**Rendered View**와 **Side-by-Side View**에서는 제목이 두 개 이상인 긴 Markdown 파일의 오른쪽 위에 떠 있는 **Contents** 패널이 나타납니다. 스크롤할 때 현재 섹션이 강조 표시되며, 제목을 클릭하면 해당 위치로 바로 이동합니다. 넓은 영역에서는 패널이 펼쳐진 상태로 열리며, **Minimize Table of Contents**를 클릭하면 **Show Table of Contents** 아이콘 버튼으로 접히고 이 선택이 다른 파일에도 기억됩니다. 좁은 영역에서는 접힌 상태로 시작합니다.

이미지를 확대하거나 축소하려면 `⌘` 또는 `Ctrl`을 누른 채 마우스 휠을 돌리거나, 두 손가락을 벌리거나 오므리세요. 이동하려면 드래그하세요.

### HTML 파일 {#html-files}

HTML 파일은 스크립트 없이 페이지로 열립니다. **Run Preview**를 클릭하면 간단한 스크립트가 격리된 미리 보기에서 실행됩니다. 파일이 바뀌면 LeapMux가 스크립트를 중지하고 새 버전을 표시합니다.

미리 보기는 HTML과 CSS의 일부만 지원합니다. 전체 페이지를 보려면 지구본 아이콘인 **Open in Offline Browser Tab**을 클릭하세요. 그러면 페이지가 네트워크 연결 없이 실제 브라우저에서 실행됩니다. 이 페이지는 그 시점의 사본이며 이후의 변경은 반영하지 않습니다. 서버가 필요한 페이지이면 [브라우저 탭](/docs/workspace/browser/)에서 개발 서버를 여세요.

## 파일의 버전 저장하기 {#keep-a-version-of-a-file}

파일 위쪽의 **Save as Artifact**는 내용을 [아티팩트](/docs/workspace/artifacts/)로 저장합니다. 아티팩트에는 저장한 모든 버전이 보관되며, 파일이 바뀌거나 사라진 뒤에도 남아 있습니다. diff에서는 먼저 **Working**이나 **HEAD**를 클릭하세요. LeapMux가 diff가 아니라 파일의 한 버전을 저장하기 때문입니다.

## 문제가 생기면 {#if-something-goes-wrong}

- **필터가 없습니다:** 폴더가 Git 저장소 안에 있지 않습니다. 런처에서 폴더를 선택하고 아직 탭을 열지 않았다면, 먼저 **Refresh**를 클릭하세요.
- **최근 변경 사항이 보이지 않습니다:** **Refresh**를 클릭하세요.
- **스테이징된 사본을 파일로 읽고 싶습니다:** 이를 표시하는 버튼은 없습니다. 터미널 탭에서 `leapmux file open <path> --view-mode staged`를 실행하세요.
- **탭이 열려 있는 동안 파일이 사라졌습니다:** 탭을 열어 두세요. 파일이 다시 생기면 탭에 다시 표시됩니다.
- **닫은 에이전트의 스크래치 폴더에 있는 파일이 필요합니다:** **New Agent**를 클릭하고, 폴더 메뉴를 열어 **Previous Scratch Folders**를 선택하세요. 폴더를 선택하고 에이전트를 여세요. 그러면 **Files**에 그 폴더가 표시됩니다.

## 관련 문서 {#related}

- [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/): diff에서 커밋까지의 과정을 설명합니다.
- [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/): 각 에이전트의 변경 사항이 있는 위치와 푸시하는 방법을 설명합니다.
- [아티팩트](/docs/workspace/artifacts/): 결과를 저장하고, 비교하고, 인용합니다.
