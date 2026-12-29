---
title: "접근 권한 회수하기"
description: "LeapMux를 쓰던 기기를 도난당했을 때 할 일과 앱, 브라우저, Worker, 사용자의 접근 권한을 회수하거나 Hub의 모든 자격 증명을 무효화하는 방법을 설명합니다."
type: docs
weight: 3
source_blob: e8f88c8fec1344b6b7e496a4ac219f2c1677a4d6
---

이 페이지에서는 기기를 도난당했을 때 할 일과, 계정이나 Hub에 대한 그 밖의 접근 권한을 회수하는 방법을 설명합니다.

## 기기를 도난당한 경우 {#a-device-was-stolen}

다른 기기에서 다음 단계를 순서대로 진행하세요. 도난당한 기기에서 LeapMux를 Solo 모드로만 사용했다면 Hub도 그 기기에 있었으므로, 6단계만 도움이 됩니다.

1. **그 기기의 패스키를 제거하세요.** **Preferences → Account**를 여세요. **Passkeys** 아래에서 해당 패스키 옆의 **Remove**를 클릭하세요. 비밀번호를 바꿔도 패스키는 계속 작동하므로 이 단계를 먼저 하세요. 이 패스키가 유일한 패스키이고 비밀번호가 없다면, LeapMux가 여기에서 새 비밀번호를 요청합니다.
2. **그 기기에서 Worker를 실행했다면 등록을 해제하세요.** 사이드바의 **Workers** 섹션에서 그 컴퓨터의 메뉴를 열고 **Deregister…**\ 를 선택하세요. 이 단계를 건너뛰면, 그 기기의 파일을 가진 사람이 사용자의 권한으로 작업하는 자격 증명을 계속 받을 수 있습니다. 등록을 해제한 뒤에는 워크스페이스 제목이나 [공유 메모리](/docs/workspace/shared-memory/)가 바뀌어도 그 기기에 전달되지 않습니다. 이미 받은 사본은 그 기기에 남습니다. 사용자의 유일한 컴퓨터였다면 [제목과 공유 메모리를 모두 잃게 되므로](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), 앱이 한 번 더 확인합니다.
3. **비밀번호를 바꾸세요.** **Password** 아래에 새 비밀번호를 입력하고 **Change Password**를 클릭하세요. 그러면 다른 모든 세션이 종료되고, 모든 앱 자격 증명과 모든 서비스 토큰이 무효화됩니다. 기기를 훔친 사람이 그사이에 만든 것도 포함됩니다.
4. **계정을 확인하세요.** 이메일 주소, 패스키, 연결된 계정이 본인의 것인지, **Sessions**에 **This session** 표시가 있는 세션만 있는지, **Workers** 아래에 모르는 컴퓨터가 없는지 확인하세요.
5. **모든 Worker의 자동화를 확인하세요.** 컴퓨터마다 자동화를 살펴보고, 모르는 자동화는 일시 정지하거나 삭제하세요. 앱이나 기기의 접근 권한을 회수한 뒤에도 자동화는 해당 Worker에서 계속 실행됩니다.
6. **LeapMux가 관리하지 않는 접근 권한을 회수하세요.** 그 기기에는 코딩 에이전트의 로그인 정보, SSH 키, Git 토큰도 있었습니다. 해당 제공자에서 각각을 무효화하고, 다른 컴퓨터에서 그 기기의 SSH 키를 제거하세요.

**로그인할 수 없거나** LeapMux가 어떤 본인 확인 방법도 받아들이지 않는다면, 로그인 페이지의 **Can't sign in?** 링크로 [계정을 복구하세요](/docs/preferences/account/). 이 링크는 Hub가 이메일을 보낼 수 있을 때만 있습니다. 계정을 복구하면 1단계와 3단계가 함께 처리됩니다. 그 뒤에 2단계를 진행하세요.

**관리자**가 1~3단계를 대신 처리할 수도 있습니다.

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password`는 새 비밀번호를 묻고, 그 사용자의 모든 패스키를 삭제하고, 모든 세션을 종료하고, 모든 앱 자격 증명, 서비스 토큰, 위임 토큰을 무효화합니다. 도난당한 기기가 그 사용자의 유일한 컴퓨터였다면 `admin worker deregister`에 `--remove-only-copy`를 추가하세요. 그러면 그 사용자는 LeapMux에서 워크스페이스 제목과 공유 메모리를 모두 잃게 됩니다.

도난당한 Worker의 디스크에는 대화, 터미널 출력, 모든 워크스페이스의 제목, 공유 메모리가 암호화되지 않은 상태로 있습니다. 모든 Worker에서 운영체제의 디스크 암호화를 사용하세요.

## 접근 권한을 종류별로 회수하기 {#end-one-kind-of-access}

| 접근 권한을 회수할 대상 | 앱에서 | 명령으로 |
| --- | --- | --- |
| 컴퓨터 한 대의 앱 하나, 또는 서비스 토큰 하나 | **Preferences → Apps → Revoke** | `leapmux` 명령의 경우 그 컴퓨터에서 `leapmux auth logout` |
| 모든 컴퓨터의 앱 하나 | **Preferences → Apps → Disconnect** | |
| 내 브라우저 하나, 또는 컴퓨터 한 대의 LeapMux Desktop | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| 내 다른 모든 브라우저와 데스크톱 앱 | **Preferences → Account → Sessions → Sign Out All Others** | |
| 지금 사용하는 것을 제외한 내 모든 브라우저와 앱 | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| Worker 하나 | 그 컴퓨터의 메뉴에서 **Deregister…** | `leapmux worker deregister <worker>` |
| 다른 사용자의 브라우저 하나 | | `leapmux admin session revoke <session>` |
| 한 사용자의 모든 브라우저와 앱 | | `leapmux admin session revoke-user <user>` |
| 한 사용자의 모든 브라우저와 앱, 그리고 모든 패스키 | | `leapmux admin user reset-password <user>` |
| Hub의 모든 자격 증명 | | [페퍼 교체](/docs/security/encryption-and-data/#end-every-credential-at-once) |

접근 권한은 즉시 회수됩니다. Hub는 그 자격 증명으로 열린 연결도 모두 닫으므로, 앱이 이전에 연 채널로 데이터를 계속 읽을 수 없습니다. `leapmux recover`로 변경한 내용은 몇 초 안에 실행 중인 Hub에 반영됩니다.

- **비밀번호를 바꿔도** 패스키는 제거되지 않습니다. Worker의 접근 권한도 회수되지 않습니다. Worker에는 자체 자격 증명이 있기 때문입니다.
- **패스키를 제거해도** 그 패스키로 이미 로그인한 세션은 종료되지 않습니다. **Sessions**에서 종료하세요.
- **세션을 종료해도** 그 세션을 만든 비밀번호나 패스키는 제거되지 않습니다. 둘 중 하나를 가진 사람은 다시 로그인할 수 있으므로, 도난당한 뒤에는 이것만으로 충분하지 않습니다.

## 관련 문서 {#related}

- [로그인과 권한 상승](/docs/security/authentication/): 각 자격 증명과, 아무 조치를 하지 않을 때의 유효 기간을 설명합니다.
- [계정과 연결된 앱](/docs/preferences/account/): 앱에서 패스키, 비밀번호, 연결된 앱을 관리하는 방법을 설명합니다.
- [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/): 사용자와 토큰을 관리하는 명령을 설명합니다.
