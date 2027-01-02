---
title: "검색"
description: "모든 컴퓨터의 채팅, 코드, 아티팩트, 공유 메모리, 검토 의견 초안, 자동화를 검색하거나, 열려 있는 탭 안에서 텍스트를 찾는 방법을 설명합니다."
type: docs
weight: 15
source_blob: 8c4f9f535b000a303dcc45ad2cd082d78f7925ce
---

LeapMux는 각 Worker에서 채팅, 아티팩트, 워크스페이스 코드를 인덱싱하며, 공유 메모리, 검토 의견 초안, 자동화는 각 Worker에서 직접 검색합니다. 이 페이지에서는 전체 검색을 여는 방법, 타일 옆에 검색 패널을 도킹하는 방법, 탭 하나 안에서 텍스트를 찾는 방법, 검색어 필터를 쓰는 방법, 로컬 인덱스를 관리하는 방법을 설명합니다.

## 전체 검색 열기 {#open-global-search}

macOS에서는 `⇧⌘F`, Windows와 Linux에서는 `Ctrl+Shift+F`를 눌러 **Global Search**를 여세요. Windows와 Linux에서 터미널에 포커스가 있으면 터미널이 `Ctrl+Shift+F`를 터미널 찾기에 대신 사용합니다.

다른 두 가지 방법으로도 **Global Search**를 열 수 있습니다.

- [명령 팔레트](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)(`⇧⌘P` / `Ctrl+Shift+P`)를 열고 아무 텍스트나 입력한 다음 **Search Everything for “…”**\ 를 선택하세요.
- 휴대폰이나 좁은 화면에서는 상단 표시줄의 **Search** 버튼을 누르세요.

**Global Search**는 **This workspace** 범위로 시작합니다. 모든 워크스페이스와 온라인 Worker에서 검색하려면 범위 선택 버튼을 **Everywhere**로 전환하세요.

- 도메인 탭(**All**, **Chats**, **Files**, **Artifacts**, **Memory**, **Reviews**, **Automations**)을 사용하면 한 종류의 결과에 집중할 수 있습니다. **Chats**에는 열려 있는 탭의 이전 장애 조치 시도(**Earlier attempt** 레이블 표시)도 포함되며, **Reviews**는 파일, diff, 인용, 아티팩트, 채팅, 터미널, 첨부 파일 이름 전반의 검토 의견 초안을 찾습니다.
- 범위 선택 버튼 옆의 메뉴에서 Worker별로 필터링하거나 **Best match**와 **Newest** 정렬을 전환하세요.
- `↑`와 `↓`로 결과를 이동하며 미리 보기 영역을 확인하세요.
- `Enter`를 누르면 선택한 결과가 열립니다. `⌘Enter` / `Ctrl+Enter`를 누르거나 **Dock Search**를 클릭하면 결과가 타일 옆에 도킹된 패널로 옮겨집니다.

### 검색 결과 비교하기 {#compare-searches}

Global Search나 도킹된 패널에서 **Open in Tab**을 클릭하면 검색어와 필터가 검색 탭에 복사됩니다. 검색어를 바꿔 같은 방법으로 탭을 하나 더 여세요. 두 탭을 서로 다른 타일에 놓으세요. 탭마다 검색 결과와 선택한 항목이 따로 유지됩니다. 창을 새로고침하면 검색어와 검색 결과가 지워집니다.

### 타일 옆에 검색 패널 도킹하기 {#dock-search-beside-your-tiles}

도킹된 **Search** 패널은 지금 사용하는 창에만 유지되며, 다른 기기의 레이아웃은 바꾸지 않습니다.

- 도킹된 패널 옆의 구분선을 끌어 너비를 조절하세요.
- **Previous**와 **Next**를 클릭하거나 `Shift+F4`와 `F4`를 누르면, 목록 옆에 활성 파일이나 채팅, 아티팩트를 열어 둔 채 결과를 차례대로 살펴볼 수 있습니다.
- **Close**를 클릭하면 도킹된 패널이 숨겨집니다.

## 탭 하나 안에서 찾기 {#find-inside-one-tab}

macOS에서는 `⌘F`, Windows와 Linux에서는 `Ctrl+F`를 눌러 활성 탭 안에 **Find** 표시줄을 여세요. Windows와 Linux에서 터미널에 포커스가 있으면 터미널이 `Ctrl+F`를 직접 받으므로, 그 터미널에서 **Find**를 열려면 `Ctrl+Shift+F`를 누르세요.

탭 종류마다 자체 찾기 표시줄과 일치 옵션(**Case**, **Whole Word**, **Regex**)이 유지됩니다.

- **채팅:** 스크롤 보기에 아직 불러오지 않은 메시지와 접혀 있는 도구 출력을 포함해 Worker의 전체 대화 기록을 검색합니다. 일치하는 위치는 스크롤 레일에 눈금으로 표시되며, **Search Everywhere**를 클릭하면 검색어가 **Global Search**로 넘어갑니다.
- **파일:** Worker에 있는 전체 파일을 검색하고 화면에 보이는 일치 항목을 강조 표시합니다. 크기가 1 MiB보다 큰 파일에서 멀리 떨어진 일치 항목으로 이동하면, 파일 전체를 다운로드하지 않고 그 위치 주변의 줄 번호가 붙은 구간만 불러옵니다.
- **아티팩트:** 렌더링된 미리 보기와 텍스트 또는 코드 원본 보기를 검색하며, 바이너리 아티팩트에 들어 있는 유효한 UTF-8 텍스트도 포함합니다. **Global Search**에서 이전 버전을 열면 최신 버전으로 이동하지 않고 그 버전이 고정된 상태로 유지됩니다.
- **터미널:** 찾기 입력란의 포커스를 유지한 채 활성 터미널의 스크롤 기록과 현재 화면 버퍼를 검색합니다.

## 검색어 문법 {#query-syntax}

일반 단어는 인덱싱된 모든 도메인에서 일치하는 항목을 찾습니다. 연산자를 추가하면 검색 범위를 좁힐 수 있습니다.

| 연산자 | 예 | 일치하는 대상 |
| --- | --- | --- |
| `"..."` | `"connection refused"` | 정확한 문구 |
| `-term` | `oauth -mock` | `term`이 들어 있는 문서 제외 |
| `type:` | `type:chat`, `type:code`, `type:artifact` | 하나의 도메인(`chat`, `code`, `artifact`, `memory`, `review`, `automation`) |
| `in:` / `part:` | `in:tool_output`, `part:prompt` | 채팅 대화 기록의 특정 부분(`prompt`, `reply`, `thinking`, `plan`, `tool_call`, `tool_output`, `error`, `notification`) |
| `is:closed` | `retryDelay is:closed` | 7일 보관 기간 동안 남아 있는 닫힌 에이전트 대화 기록 포함 |
| `is:archived` | `migration is:archived` | 보관된 워크스페이스와 탭 포함 |
| `versions:all` | `design versions:all` | 최신 버전뿐만 아니라 아티팩트의 모든 이전 버전 검색 |
| `path:` | `path:backend/internal/` | 해당 경로나 glob 패턴과 일치하는 파일 |
| `lang:` | `lang:go` | 해당 언어로 작성된 파일 |

결과를 특정 Worker로 좁히려면 범위 선택 버튼 옆의 **All Workers** 메뉴를 사용하세요. `http://localhost:4327`이나 `std::vector`처럼 콜론이 들어 있는 단어는 일반 검색어로 처리됩니다.

### 다국어와 코드 검색 {#multilingual-and-code-search}

LeapMux는 영어, 독일어, 스페인어, 프랑스어, 포르투갈어, 한국어, 일본어, 중국어 간체, 중국어 번체 등 아홉 가지 언어의 텍스트를 토큰화하고 어간을 추출합니다. camelCase와 snake_case 식별자도 분리하므로 `retry`를 검색하면 `retryDelay`와 `retry_delay`가 모두 일치하며, `연결 retryDelay`처럼 여러 언어를 섞은 검색어도 별도 문법 없이 작동합니다.

## 인덱스 관리와 개인정보 보호 {#manage-indexes-and-privacy}

각 Worker는 자체 데이터 디렉터리에 로컬 검색 인덱스(`search.db`와 `search-code.db`)를 만들고 저장합니다. Hub는 검색어, 검색 결과, 인덱스 내용을 전혀 볼 수 없습니다. 저장과 삭제 보장에 관한 자세한 내용은 [신뢰 모델](/docs/security/trust-model/)을 참고하세요.

**Preferences → Search**를 열면 인덱스 상태를 확인하거나, Worker별 디스크 할당량을 조정하거나, 백그라운드 인덱싱을 일시 정지·재개하거나, 인덱싱된 폴더를 검색 대상에서 제외하거나, 인덱스를 다시 만들거나, Worker의 모든 로컬 검색 데이터를 삭제할 수 있습니다.

명령줄에서도 `leapmux search`로 같은 검색과 인덱스 제어를 실행할 수 있습니다. [검색 명령](/docs/reference/commands/search/)을 참고하세요.
