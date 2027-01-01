---
title: "아티팩트 그룹"
description: "에이전트가 만든 관련 스크린샷, 보고서, 표를 그룹 하나로 모아 관리합니다. 갤러리에서 차례대로 살펴보고, ZIP 파일로 다운로드하고, 폴더를 게시할 수 있습니다."
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

**아티팩트 그룹**은 한 번의 테스트 실행에서 나온 스크린샷과 보고서처럼 서로 관련된 [아티팩트](/docs/workspace/artifacts/)를 모아 둔 폴더입니다. 안에 하위 그룹을 둘 수 있으며, 그룹 안의 각 아티팩트는 자체 버전을 유지합니다.

## 에이전트에게서 그룹 받기 {#get-a-group-from-an-agent}

1. 서로 관련된 결과물 여러 개를 요청하세요. 예를 들면 다음과 같습니다.

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. 채팅에 그룹 전체를 나타내는 카드 하나가 나타나며, 처음 몇 개 이미지의 작은 미리 보기가 함께 표시됩니다. 작은 이미지를 클릭하면 채팅 위에 미리 보기 창이 열립니다. 다른 파일을 미리 보려면 **View Contents**를 클릭한 다음 파일 이름을 클릭하세요. 갤러리를 보려면 카드에서 **Open in Tab**을 클릭하세요.

미리 보기 창에서는 하위 그룹에 있는 항목까지 모두 차례로 넘겨 볼 수 있습니다. **Previous Item**이나 **Next Item**을 클릭하거나 `[` 또는 `]` 키를 누르세요. 채팅으로 돌아가려면 `Esc`를 누르세요.

에이전트가 파일을 수정하고 폴더를 다시 게시하면, 그 파일에 새 버전이 추가되며 그룹은 그대로 유지됩니다. 열려 있는 탭에서는 새로고침하지 않아도 변경 사항이 바로 표시됩니다.

## 그룹 살펴보기 {#look-through-a-group}

그룹 탭을 열면 갤러리가 먼저 표시됩니다. 왼쪽 목록에는 하위 그룹과 아티팩트가 나타납니다. 타일이 좁으면 목록이 갤러리 위에 표시됩니다. 휴대폰에서는 목록 대신 위쪽 메뉴가 표시됩니다.

- **표시할 항목 고르기:** **This Folder**는 폴더 하나의 하위 그룹과 아티팩트를 보여 줍니다. **All Items**는 모든 하위 그룹의 아티팩트를 함께 보여 줍니다. 제목 아래의 버튼으로 이미지 등 한 종류만 표시할 수 있습니다. **List**는 미리 보기 그림 대신 행으로 보여 줍니다.
- **아티팩트 열기:** 카드를 클릭하세요. 그러면 [별도의 탭](/docs/workspace/artifacts/#read-and-compare)에서 열었을 때와 마찬가지로 아티팩트와 그 버전이 현재 탭에 표시됩니다. **Open in Tab**을 클릭하면 아티팩트가 별도의 탭에서 열립니다.
- **다음 항목으로 이동하기:** **Previous Item**이나 **Next Item**을 클릭하거나 `[` 또는 `]` 키를 누르세요. 갤러리에 표시된 아티팩트를 차례대로 넘겨 보게 되므로, 이미지만 보려면 먼저 이미지 종류를 선택하세요. `Esc`를 누르면 갤러리로 돌아갑니다.
- **하위 그룹 열기:** 갤러리나 목록에서 하위 그룹을 클릭하세요. **Open Group in Tab**을 클릭하면 하위 그룹이 별도의 탭에서 열립니다.

아티팩트나 하위 그룹 위에 표시되는 경로는 **Gallery**로 시작합니다. 이 버튼을 클릭하면 그룹의 최상위 폴더로 돌아갑니다. 경로에 폴더 이름을 표시할 공간이 부족하면 **Parent Folders**(⋯) 메뉴에서 폴더를 선택하세요.

## 그룹 저장, 링크, 숨기기 {#keep-link-and-hide-a-group}

- **사본 저장하기:** 갤러리에서 **Download Archive**를 클릭하세요. ZIP 파일에는 그룹의 폴더 구조 그대로 각 아티팩트의 최신 버전이 들어 있습니다.
- **그룹 링크 만들기:** **Copy Group Link**를 클릭하세요. 이 링크는 본인 계정에서만 열립니다.
- **다시 찾기:** **Artifacts** 섹션과 **Artifacts Library**에서는 그룹이 행 하나로 표시됩니다. 라이브러리에서 행의 화살표를 클릭하면 안의 내용을 볼 수 있습니다. 검색하면 그룹 안의 파일도 찾을 수 있습니다.
- **숨기기:** 라이브러리에서 해당 행을 선택하고 **Hide**를 클릭하세요. 그러면 그룹 안의 모든 항목이 숨겨집니다. 채팅에 있는 링크는 계속 작동합니다.

## 명령으로 폴더 게시하기 {#publish-a-folder-from-a-command}

에이전트는 턴이 진행되는 동안 다음 명령을 사용하며, 사용자도 터미널 탭에서 쓸 수 있습니다.

1. 폴더를 게시하세요. `<folder>`를 폴더 경로로 바꾸세요. 그 안의 각 폴더는 하위 그룹이 됩니다.

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   응답에 `groupId`가 들어 있습니다.

2. 파일을 수정한 뒤 같은 폴더를 다시 게시하세요. `<group>`을 `groupId`로 바꾸세요.

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   변경된 각 파일에는 새 버전이 추가됩니다. 새로 추가된 파일은 그룹 안의 새 아티팩트가 됩니다.

3. 결과를 확인하세요.

   ```sh
   leapmux artifact group get <group> --json
   ```

스크립트에서는 다음 옵션이 유용합니다.

- **파일 제외하기:** `--exclude "*.log"`를 지정하세요. LeapMux는 `.git`을 항상 제외합니다.
- **하나씩 게시한 아티팩트 모으기:** 아티팩트마다 `--artifact <artifact>`를 지정하세요. 폴더는 함께 지정해도 되고 생략해도 됩니다. 각 아티팩트는 모든 버전을 유지한 채 그룹으로 이동합니다. 아티팩트의 파일 이름은 그대로 유지되며, 파일 이름이 없으면 제목을 사용합니다. 그룹에 같은 이름이 이미 있으면 LeapMux가 `screenshot-2.png`처럼 번호를 붙입니다.
- **삭제된 파일:** 파일이 폴더에서 사라져도 아티팩트는 그룹에 그대로 남습니다. 그룹에서 제거하려면 `--prune`을 지정하세요.
- **파일 하나:** `leapmux artifact publish <file> --group <group>`은 그룹에 아티팩트 하나를 추가합니다.
- **채팅 카드 생략:** `--no-card`를 지정하세요.
- **ZIP 파일:** `leapmux artifact group get <group> --output <file>`로 그룹을 다운로드합니다.

[다른 Worker에 있는 그룹의 내용도 확인](/docs/workspace/artifacts/#read-from-another-worker)할 수 있습니다. 그룹의 제목이나 요약은 `leapmux artifact group revise <group> --worker <worker> --title "Final results"`로 변경할 수 있습니다. 파일은 그룹이 저장된 Worker의 탭에서 게시하세요.

[아티팩트 명령 참조](/docs/reference/commands/artifacts/)에 모든 플래그와, 각 파일에 별도의 제목을 지정하는 매니페스트 형식이 나와 있습니다.

## 관련 문서 {#related}

- [아티팩트](/docs/workspace/artifacts/#limits): 버전, 인용, 내보내기와 모든 제한을 확인합니다.
- [아티팩트 문제 해결하기](/docs/troubleshooting/artifacts/): 그룹이 너무 크거나 LeapMux가 새 버전을 거부할 때 해결 방법을 확인합니다.
