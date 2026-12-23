---
title: "復原存取權"
description: "使用 leapmux recover 建立 LeapMux Hub 的第一位管理員、在沒有人能登入時重設密碼，以及修復金鑰或資料庫。"
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover` 無須登入即可修復 Hub。請使用此命令建立第一位管理員，或在沒有任何管理員能登入時使用。如果 Hub 正在執行，且有管理員可以登入，請改用 [`leapmux admin`](/docs/self-hosting/admin-cli/)。

這些命令會直接開啟資料庫與金鑰檔案。請在 Hub 的主機上，以執行 Hub 的作業系統帳號執行這些命令。任何能使用此帳號的人都可以控制 Hub，因此請限制對該帳號的存取。

## 選擇 Hub {#select-the-hub}

每個命令都必須找到正確的資料庫，而這取決於 Hub 的執行方式：

| Hub | 在每個命令中加入 |
| --- | --- |
| 使用預設資料目錄與預設資料庫 SQLite 的 `leapmux daemon hub` | 無須加入 |
| `leapmux daemon hub`，且設定檔設定了 `data_dir`、`storage` 或 `encryption_key_path` | `--config <file>` |
| `leapmux daemon hub`，且另外指定了 `--data-dir` | 相同的 `--data-dir` |
| `leapmux up`，或 Solo 模式的 LeapMux Desktop | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **未使用 `--config` 時，**\ 命令會開啟資料目錄中的 `hub.db` 與 `encryption.key`。如果預設的設定檔（例如 `~/.config/leapmux/hub/hub.yaml`）或 `LEAPMUX_HUB_` 變數指定了其他資料庫、金鑰檔案或資料目錄，命令就會停止。訊息中會包含應改為執行的確切命令。只設定其他選項（例如 `listen`）的設定檔，不會使任何命令停止。
- **使用 `--config` 時，**\ 命令會讀取該檔案與 `LEAPMUX_HUB_` 變數，與 Hub 的行為相同。若要存取使用 PostgreSQL、MySQL 或其他資料庫伺服器的 Hub，這是唯一的方式。對於 Solo 與 dev 模式，還需要加入 `--data-dir`，因為 Hub 的檔案位於 `hub/` 中。

命令無法得知位於其他位置的設定檔，也無法得知您傳給 `leapmux daemon hub start` 的儲存相關旗標。請使用 `--config` 指定該檔案，或先將這些旗標寫入設定檔。

{{< callout type="warning" >}}
在 Solo 與 dev 模式下，Hub 會將檔案存放在資料目錄中的 `hub/` 目錄。

不含 `/hub` 的上層目錄是錯誤的位置。如果指定該目錄，命令會停止執行，並在訊息中顯示應改為執行的確切命令。
{{< /callout >}}

## 建立第一位管理員 {#create-the-first-administrator}

請在其他人能夠存取新的 Hub 之前執行此步驟。否則，第一個開啟 Hub 的人會成為管理員。

```bash
leapmux recover create-admin alice
```

此命令會要求輸入密碼，並顯示 `Created administrator "alice"` 以及存放該帳號的資料庫。在 Hub 第一次啟動之前，以及 Hub 執行期間，都可以使用此命令。接著請在瀏覽器中以此帳號登入。

- 在指令碼中，請使用 `--password-stdin` 透過標準輸入提供密碼。使用 `--password` 傳入的密碼，機器上的其他使用者都看得到。
- 如果已有管理員，此命令會拒絕執行。請使用 [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account) 建立其他帳號。

## 重設密碼 {#reset-a-password}

{{< callout type="warning" >}}
這項操作會刪除該帳號的所有密碼金鑰、結束所有工作階段，並使所有應用程式認證資訊失效。
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

此命令會要求輸入新密碼。您不需要停止 Hub。執行中的 Hub 會在數秒內結束舊的工作階段。

Solo 模式的帳號名稱為 `solo`：

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## 所有命令 {#all-commands}

| 命令 | Hub 執行中是否可用 | 作用 |
| --- | --- | --- |
| `create-admin <username>` | 是 | 建立第一位管理員。 |
| `reset-password <user>` | 是 | 設定新密碼，並終止該帳號的所有存取權。 |
| `encryption-key rotate` | 是。命令完成後請重新啟動 Hub。 | 在 `encryption.key` 中加入新的金鑰版本。 |
| `encryption-key reencrypt` | 是，但只能在執行 `rotate` 並重新啟動之後 | 將所有資料移至最新的金鑰版本。 |
| `encryption-key remove <version>` | 是。命令完成後請重新啟動 Hub。 | 移除不再保護任何資料的舊金鑰版本。 |
| `encryption-key rotate-pepper --yes` | 是。下次重新啟動後生效。 | 使 Hub 上的所有認證資訊失效。 |
| `db path` | 是 | 顯示 SQLite 檔案的路徑。即使 Hub 使用其他資料庫，也會顯示此路徑。 |
| `db version` | 是 | 顯示資料庫 schema 的目前版本與最新版本。 |
| `db migrate` | 請先停止 Hub | 將 schema 更新至最新版本。Hub 每次啟動時都會自行更新，因此您很少需要使用此命令。 |

如需金鑰命令的完整程序，請參閱[輪替加密金鑰](/docs/security/encryption-and-data/#rotate-the-encryption-key)與[一次讓所有認證資訊失效](/docs/security/encryption-and-data/#end-every-credential-at-once)。如需所有旗標的清單，請參閱 [`leapmux recover`](/docs/reference/commands/recover/)。

{{< callout type="warning" >}}
如果在 `leapmux recover db migrate --to <version>` 中指定較舊的版本，會回復至該 schema，並可能刪除資料。`--to 0` 會刪除所有資料表。在您加入 `--yes` 之前，命令會拒絕執行這兩項操作。請先建立[備份](/docs/self-hosting/upgrade-backup-remove/)。
{{< /callout >}}

## 如果發生問題 {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`：**\ Hub 使用的資料庫與此命令使用的資料庫不同。請執行提示中顯示的命令。
- **`encryption key file ... is missing, but the database already contains encrypted data`：**\ `create-admin` 絕不會為現有的資料庫建立新的金鑰。請[還原金鑰檔案](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)。
- **`no encryption key file at ...`：**\ 命令尋找金鑰檔案的目錄不正確，或 Hub 從未啟動過。請在[選擇 Hub](#select-the-hub) 中確認目錄。
- **`verify keyring`：**\ 金鑰檔案不屬於此資料庫。請參閱[還原後 Hub 無法啟動](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)。
- **`an administrator already exists`：**\ 請對該管理員使用 `reset-password`。

## 相關頁面 {#related}

- [管理執行中的 Hub](/docs/self-hosting/admin-cli/)：日常管理工作。
- [加密與資料](/docs/security/encryption-and-data/)：金鑰檔案的說明。
- [解決登入與資料問題](/docs/troubleshooting/auth-and-data/)：登入失敗時的解決方式。
