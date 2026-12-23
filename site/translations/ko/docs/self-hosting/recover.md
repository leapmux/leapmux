---
title: "접근 권한 복구하기"
description: "leapmux recover로 LeapMux Hub의 첫 관리자를 만들고, 아무도 로그인할 수 없을 때 비밀번호를 재설정하고, 키나 데이터베이스를 복구하는 방법입니다."
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover`는 로그인 없이 Hub를 복구하는 명령입니다. 첫 관리자를 만들 때나, 로그인할 수 있는 관리자가 없을 때 사용하세요. Hub가 실행 중이고 관리자가 로그인할 수 있다면 대신 [`leapmux admin`](/docs/self-hosting/admin-cli/)을 사용하세요.

이 명령들은 데이터베이스와 키 파일을 직접 엽니다. Hub 호스트에서, Hub를 실행하는 운영체제 계정으로 실행하세요. 이 계정을 쓸 수 있는 사람은 누구나 Hub를 제어할 수 있으므로, 이 계정에 대한 접근을 제한하세요.

## Hub 선택하기 {#select-the-hub}

각 명령은 올바른 데이터베이스를 찾아야 합니다. 방법은 Hub를 실행하는 방식에 따라 다릅니다.

| Hub | 각 명령에 추가할 내용 |
| --- | --- |
| 기본 데이터 디렉터리와 기본 데이터베이스인 SQLite를 쓰는 `leapmux daemon hub` | 없음 |
| `data_dir`, `storage` 또는 `encryption_key_path`를 지정한 설정 파일로 실행하는 `leapmux daemon hub` | `--config <file>` |
| `--data-dir`을 따로 지정한 `leapmux daemon hub` | 같은 `--data-dir` |
| `leapmux up` 또는 Solo 모드의 LeapMux Desktop | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **`--config`를 쓰지 않으면,** 명령은 데이터 디렉터리의 `hub.db`와 `encryption.key`를 엽니다. `~/.config/leapmux/hub/hub.yaml` 같은 기본 설정 파일이나 `LEAPMUX_HUB_` 변수가 다른 데이터베이스, 키 파일 또는 데이터 디렉터리를 지정하면 명령이 중단됩니다. 그 대신 실행해야 할 정확한 명령은 메시지에 나옵니다. `listen` 같은 다른 옵션만 설정하는 설정 파일 때문에 명령이 중단되지는 않습니다.
- **`--config`를 쓰면,** 명령은 Hub와 똑같이 파일과 `LEAPMUX_HUB_` 변수를 읽습니다. PostgreSQL, MySQL 또는 다른 데이터베이스 서버를 쓰는 Hub는 이 방법으로만 다룰 수 있습니다. Solo 모드와 dev 모드에서는 Hub의 파일이 `hub/`에 있으므로 `--data-dir`도 추가하세요.

명령은 다른 위치에 있는 설정 파일이나 `leapmux daemon hub start`에 지정한 스토리지 플래그를 알지 못합니다. 그 파일을 `--config`로 지정하거나, 플래그의 내용을 먼저 설정 파일에 쓰세요.

{{< callout type="warning" >}}
Solo 모드와 dev 모드에서 Hub는 데이터 디렉터리 안의 `hub/` 디렉터리에 파일을 보관합니다.

`/hub`가 없는 상위 디렉터리는 잘못된 위치입니다. 그곳을 지정하면 명령이 중단되며, 그 대신 실행해야 할 정확한 명령이 메시지에 나옵니다.
{{< /callout >}}

## 첫 관리자 만들기 {#create-the-first-administrator}

새 Hub에서는 다른 사람이 접속할 수 있게 되기 전에 이 작업을 하세요. 그렇지 않으면 Hub를 처음 여는 사람이 관리자가 됩니다.

```bash
leapmux recover create-admin alice
```

이 명령은 비밀번호를 묻고, 계정이 저장된 데이터베이스와 함께 `Created administrator "alice"`를 출력합니다. Hub를 처음 시작하기 전에도, Hub가 실행 중일 때도 작동합니다. 그런 다음 브라우저에서 이 계정으로 로그인하세요.

- 스크립트에서는 `--password-stdin`을 써서 표준 입력으로 비밀번호를 전달하세요. `--password`에 쓴 비밀번호는 그 컴퓨터의 다른 사용자에게 보입니다.
- 관리자가 이미 있으면 이 명령은 실행을 거부합니다. 다른 계정은 [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account)로 만드세요.

## 비밀번호 재설정하기 {#reset-a-password}

{{< callout type="warning" >}}
이 작업은 계정의 모든 패스키를 삭제하고, 모든 세션을 종료하고, 모든 앱 자격 증명을 무효화합니다.
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

이 명령은 새 비밀번호를 묻습니다. Hub를 중지할 필요는 없습니다. 실행 중인 Hub는 몇 초 안에 이전 세션을 종료합니다.

Solo 모드의 계정 이름은 `solo`입니다.

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## 모든 명령 {#all-commands}

| 명령 | Hub 실행 중에 사용 가능 | 하는 일 |
| --- | --- | --- |
| `create-admin <username>` | 예 | 첫 관리자를 만듭니다. |
| `reset-password <user>` | 예 | 새 비밀번호를 설정하고, 계정에 대한 모든 접근 권한을 회수합니다. |
| `encryption-key rotate` | 예. 명령을 실행한 뒤 Hub를 다시 시작하세요. | `encryption.key`에 새 키 버전을 추가합니다. |
| `encryption-key reencrypt` | 예. 단, `rotate` 후에 Hub를 다시 시작한 다음에만 가능합니다. | 모든 데이터를 최신 키 버전으로 옮깁니다. |
| `encryption-key remove <version>` | 예. 명령을 실행한 뒤 Hub를 다시 시작하세요. | 보호하는 데이터가 없는 이전 키 버전을 제거합니다. |
| `encryption-key rotate-pepper --yes` | 예. 다음에 다시 시작할 때부터 적용됩니다. | Hub의 모든 자격 증명을 무효화합니다. |
| `db path` | 예 | SQLite 파일의 경로를 출력합니다. Hub가 다른 데이터베이스를 쓸 때도 이 경로를 출력합니다. |
| `db version` | 예 | 데이터베이스 스키마의 현재 버전과 최신 버전을 출력합니다. |
| `db migrate` | 먼저 Hub를 중지하세요. | 스키마를 최신 버전으로 업데이트합니다. Hub가 시작할 때마다 직접 하는 작업이므로 이 명령은 거의 필요 없습니다. |

키 명령의 전체 절차는 [암호화 키 교체하기](/docs/security/encryption-and-data/#rotate-the-encryption-key)와 [모든 자격 증명을 한 번에 무효화하기](/docs/security/encryption-and-data/#end-every-credential-at-once)에 있습니다. 모든 플래그의 목록은 [`leapmux recover`](/docs/reference/commands/recover/)에 있습니다.

{{< callout type="warning" >}}
이전 버전을 지정해 `leapmux recover db migrate --to <version>`을 실행하면 그 스키마로 되돌아가며, 데이터가 삭제될 수 있습니다. `--to 0`은 모든 테이블을 삭제합니다. 두 경우 모두 `--yes`를 추가해야만 명령이 실행됩니다. 먼저 [백업](/docs/self-hosting/upgrade-backup-remove/)하세요.
{{< /callout >}}

## 문제가 생기면 {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`:** Hub가 이 명령과 다른 데이터베이스를 사용합니다. 힌트에 나오는 명령을 실행하세요.
- **`encryption key file ... is missing, but the database already contains encrypted data`:** `create-admin`이 이미 있는 데이터베이스에 새 키를 만드는 경우는 없습니다. [키 파일을 복원하세요](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`no encryption key file at ...`:** 명령이 잘못된 디렉터리에서 키 파일을 찾고 있거나, Hub를 한 번도 시작하지 않았습니다. [Hub 선택하기](#select-the-hub)에서 디렉터리를 확인하세요.
- **`verify keyring`:** 키 파일이 이 데이터베이스의 것이 아닙니다. [백업을 복원한 뒤 Hub가 시작되지 않을 때](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)를 참고하세요.
- **`an administrator already exists`:** `reset-password`로 그 관리자의 비밀번호를 재설정하세요.

## 관련 문서 {#related}

- [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/)에서 일상적인 관리 작업을 설명합니다.
- [암호화와 데이터](/docs/security/encryption-and-data/)에서 키 파일을 설명합니다.
- [로그인과 데이터 문제 해결하기](/docs/troubleshooting/auth-and-data/)에서 로그인에 실패했을 때의 해결 방법을 확인할 수 있습니다.
