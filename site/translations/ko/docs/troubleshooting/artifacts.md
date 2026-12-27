---
title: "아티팩트 문제 해결하기"
description: "에이전트가 아티팩트를 게시하지 못하거나, 표에 오류가 표시되거나, 특정 버전의 링크가 열리지 않거나, HTML 미리 보기가 실행되지 않을 때 할 일을 설명합니다."
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

이 페이지의 각 제목은 겪을 수 있는 문제를 나타냅니다. 일반적인 사용 방법은 [아티팩트](/docs/workspace/artifacts/)와 [아티팩트 그룹](/docs/workspace/artifact-groups/)을 참고하세요.

## 에이전트나 터미널이 아티팩트를 게시하지 못할 때 {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish`나 `leapmux artifact revise`가 실패합니다.

**원인:** 다음 조건 중 하나에 해당합니다.

- 명령이 LeapMux 탭 밖에서 실행되거나 Quake 터미널에서 실행됩니다.
- 에이전트가 턴이 끝난 뒤에 명령을 실행합니다.
- 에이전트의 샌드박스 때문에 명령이 LeapMux에 연결하지 못합니다.
- 파일이 비어 있거나 10 MiB보다 큽니다.
- LeapMux가 파일 이름으로 종류를 알아낼 수 없습니다.

**해결 방법:**

1. 실패하는 탭에서, 명령을 LeapMux에 연결하는 변수를 출력하세요.

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   빈 줄이 출력되면 명령이 LeapMux 탭에서 실행되지 않는다는 뜻입니다. 에이전트 탭이나 터미널 탭에서 실행하세요.

2. 에이전트의 턴이 끝났다면, 파일을 게시하라고 요청하는 메시지를 에이전트에 보내세요.
3. 에이전트에 소켓을 사용할 권한이 없으면 승인 요청에서 명령을 허용하세요. 에이전트의 샌드박스 설정을 바꿔도 됩니다.
4. 메시지에서 `--kind`를 요구하면 `--kind markdown`처럼 종류를 추가하세요. `leapmux artifact publish --help`를 실행하면 모든 종류가 표시됩니다.

## 아티팩트 그룹이 너무 커서 게시할 수 없을 때 {#an-artifact-group-is-too-large-to-publish}

`leapmux artifact group publish`나 `leapmux artifact group revise`가 실패하고, 메시지에 제한이 표시됩니다.

**원인:** 다음 조건 중 하나에 해당합니다.

- 그룹에 아티팩트가 200개를 넘거나, 하위 그룹이 64개를 넘거나, 폴더 깊이가 8단계를 넘습니다.
- 명령 한 번으로 게시하는 크기가 50 MiB를 넘거나, 그룹 전체 크기가 100 MiB를 넘습니다.
- 비어 있거나 10 MiB보다 큰 파일이 있습니다.

**해결 방법:**

1. `--exclude "*.log"` 등으로 필요 없는 파일을 제외하세요.
2. 명령 한 번의 제한에 걸린 경우, 파일 일부를 먼저 게시하세요. 나머지는 `leapmux artifact group revise <group> <folder>`로 추가하세요.
3. 그래도 그룹이 너무 크면 여러 그룹으로 나누어 게시하세요.

## 원본을 사용할 수 없어 새 버전이 거부될 때 {#a-new-version-is-refused-because-the-source-is-unavailable}

`leapmux artifact revise`가 **artifact source or revision is unavailable** 메시지와 함께 실패합니다.

**원인:** 이 버전을 게시한 탭의 워크스페이스가 보관되어 있습니다. 다른 탭에서 실행하는 명령은 `--fork` 사용 여부와 관계없이 그 버전을 사용할 수 없습니다. LeapMux가 아티팩트를 삭제했을 수도 있습니다.

**해결 방법:** 워크스페이스의 보관을 해제하고 명령을 다시 실행하세요. 또는 `leapmux artifact publish`로 파일을 새 아티팩트로 게시하세요.

## 표에 행 대신 오류가 표시될 때 {#a-table-shows-an-error-instead-of-rows}

CSV 또는 TSV 아티팩트에 레코드 번호와 필드 번호가 있는 오류가 표시됩니다.

**원인:** 표가 다음 규칙 중 하나를 지키지 않았습니다.

- 첫 번째 줄은 헤더입니다.
- 각 행의 필드 수는 헤더의 필드 수와 같습니다.
- 구분자, 따옴표, 줄바꿈이 들어 있는 필드는 따옴표로 묶습니다.
- 표에는 행 2,000개, 열 128개, 셀 20,000개까지만 넣을 수 있습니다.

**해결 방법:** 메시지에 나온 행을 수정하고 파일을 다시 게시하세요. 원본 파일을 그대로 보려면 **Download Original**을 클릭하세요.

## 특정 버전의 링크가 열리지 않을 때 {#a-revision-link-does-not-open}

LeapMux에 **Cannot open the artifact link**가 표시됩니다.

**원인:** 다음 조건 중 하나에 해당합니다.

- 링크를 만든 계정으로 로그인하지 않았습니다.
- 아티팩트가 저장된 컴퓨터가 오프라인입니다.
- LeapMux가 아티팩트를 삭제했습니다.

**해결 방법:**

1. 링크를 만든 계정으로 로그인하세요. 다른 계정에서는 링크가 작동하지 않습니다.
2. 왼쪽 사이드바에서 컴퓨터 목록이 있는 **Workers** 섹션을 보세요. 컴퓨터가 오프라인이면 그 컴퓨터에서 LeapMux를 시작하세요.
3. **Retry**를 클릭하세요.

그래도 링크가 열리지 않으면 **Artifacts** 섹션에서 제목을 검색하세요. LeapMux는 아무 데서도 사용하지 않는 아티팩트를 삭제할 수 있습니다. [숨기기와 삭제](/docs/workspace/artifacts/#hide-and-delete)를 참고하세요.

## Message 버튼으로 메시지를 찾을 수 없을 때 {#the-message-button-does-not-find-the-message}

아티팩트 탭에서 **Message**를 클릭하면 탭에 **The source message is unavailable. The saved version is still here.**\ 가 표시됩니다. 또는 버튼이 없습니다.

**원인:** 아티팩트를 게시한 메시지가 더는 존재하지 않습니다. 파일에서 저장했거나 터미널이 게시한 아티팩트에는 처음부터 메시지가 없습니다.

**해결 방법:** 유실된 내용은 없습니다. 아티팩트를 계속 읽고, 인용하고, 다운로드할 수 있습니다.

## HTML 미리 보기가 정적인 페이지로만 표시되거나 실행되지 않을 때 {#an-html-preview-stays-static-or-does-not-run}

**Run Preview** 버튼이 없거나, 미리 보기가 메시지를 표시하며 중단됩니다.

**원인:** 페이지에 스크립트가 없거나, 격리된 미리 보기가 지원하지 않는 기능을 페이지가 사용합니다. 캔버스, 외부 파일, 매우 큰 문서가 그 예입니다.

**해결 방법:** 미리 보기 위의 메시지를 읽으세요. 그다음 **Open in Offline Browser Tab**을 클릭하면 네트워크에 연결되지 않은 실제 브라우저에서 페이지를 볼 수 있습니다. 페이지를 수정하려면 **Source**를 여세요.

## PDF가 표시되지 않을 때 {#a-pdf-does-not-show}

**원인:** PDF에 비밀번호가 설정되어 있습니다. LeapMux는 이런 파일을 표시할 수 없습니다.

**해결 방법:** **Download Original**을 클릭하고, 사용 중인 기기에서 파일을 여세요.

## 다운로드 시 Git 파일이 변경되었다는 메시지가 표시될 때 {#a-download-says-that-the-git-file-changed}

HTML 파일의 **HEAD** 버전이나 스테이징된 사본을 다운로드하면 LeapMux에 **The selected Git file changed. Refresh it and try again.**\ 이 표시됩니다.

**원인:** 파일이 열려 있는 동안 누군가 새 버전을 커밋하거나 스테이징했습니다.

**해결 방법:** **Working**을 클릭하고 **HEAD**를 다시 클릭한 다음 다운로드를 시작하세요. 스테이징된 사본이라면 `leapmux file open <path> --view-mode staged`를 다시 실행하세요.
