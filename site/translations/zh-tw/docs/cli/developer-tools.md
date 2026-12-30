---
title: "設定開發者工具"
description: "在應用程式中或使用 leapmux setup，於每台機器上安裝 leapmux 命令、shell 自動完成功能與 Agent Skills，並進行修復或移除。"
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

開發者工具包括供您自己的終端機使用的 `leapmux` 命令，以及供代理程式使用的 Agent Skills。本頁說明如何安裝、修復與移除這些工具。LeapMux 會在機器上為您的作業系統帳號安裝這些工具：

| 開關 | 安裝的項目 | 位置 |
| --- | --- | --- |
| **Terminal** | `leapmux`、`lmx`，以及適用於 Bash、Zsh、Fish、PowerShell、Nushell 與 Elvish 的自動完成功能 | `~/.local/bin`。在 Windows 上：`%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills`，以及 LeapMux 找到的代理程式的資料夾，例如 `~/.claude/skills` |

在 macOS 與 Linux 上，LeapMux 會以符號連結的方式安裝這兩個命令。`lmx` 指向同一個資料夾中的 `leapmux`。如果 LeapMux Desktop 與 Worker 以同一個作業系統帳號執行，兩者就會共用這兩個連結。只要兩者使用相同的建置版本，無論啟動哪一個，shell 執行的仍是原本那份 `leapmux`。

## 在應用程式中安裝 {#install-them-in-the-app}

每當機器連線時，LeapMux 就會檢查該機器上的開發者工具。依預設，只要有任一開關未啟用，或工具需要修復，就會顯示橫幅。檔案遺失或版本過舊也屬於需要修復的情況。LeapMux 會略過離線或無法連線的機器。

選取 **Review…**，即可在 **Preferences → Developer Tools** 中查看需要處理的機器。如果 LeapMux Desktop 顯示 **Set Up**，按一下即可一次啟用這台電腦上缺少的工具。您也可以[停用設定提醒](/docs/preferences/settings/#developer-tools)，不必變更工具。

1. 開啟 **Preferences → Developer Tools**。清單會顯示您的 Worker，也就是為您執行代理程式的機器。LeapMux Desktop 還會顯示您目前使用的電腦。
2. 為機器啟用 **Terminal**、**Coding agents**，或兩者皆啟用。如果有多台機器，**Turn On Terminal for All** 與 **Turn On Coding Agents for All** 會為所有機器啟用。
3. 在該機器上開啟新的終端機視窗，然後執行 `leapmux --version`。

{{< screenshot src="preferences-devtools" alt="Developer Tools 頁面，其中一列是 Linux 機器，另一列是 Windows 機器。每一列都有 Terminal 與 Coding agents 開關，Windows 的列顯示 1 issue 與 Fix (1) 按鈕。" caption="每台機器各有一列。當開關已啟用且有項目需要修復時，就會出現 Fix 按鈕。" >}}

- **修復：**\ **Fix** 會修復單一開關的項目，**Fix All** 會修復所有項目。按鈕上的數字表示 LeapMux 會取代的檔案數量。LeapMux 會先儲存每個檔案的副本，**Changes** 會列出這些副本。
- **更新：**\ LeapMux Desktop 與每個 Worker 都會在啟動時更新各自的工具。如果已啟用 **Coding agents**，就會更新由 LeapMux 管理的技能，並保留您編輯過的副本。如果您之後安裝其他代理程式，請按一下 **Fix**，將技能新增至該代理程式的資料夾。
- **移除：**\ 停用開關。LeapMux 會移除自己的檔案，並保留您變更過的檔案。
- **Shell 啟動設定：**\ LeapMux 會在您的 shell 設定檔中新增一行。若要查看該行，請展開機器的列，然後選取 **Show Startup Line**。如果您刪除該行，只有在您選取 **Add It Back** 時，LeapMux 才會再次加入該行。對於 Fish，LeapMux 則會改為新增檔案。

## 從 shell 安裝 {#install-them-from-a-shell}

`leapmux setup` 會在執行該命令的電腦上進行相同的操作。此命令會顯示計畫，並在變更任何內容之前詢問您：

```sh
leapmux setup
```

- 加上 `terminal` 或 `agents`，即可只設定其中一項；加上 `--off` 則會移除。
- `--dry-run` 只會顯示計畫，`--yes` 會略過詢問。
- `--force` 也會取代您變更過的檔案。取代之前會先儲存副本。
- `leapmux setup status` 會顯示哪些項目已啟用，以及哪些項目需要修復。

若要設定其他 Worker，請使用應用程式中的開關。`leapmux setup --worker name:build-box` 可以從 shell 進行設定，但需要使用 `--scope "worker:setup"` 另外登入。該次登入會取代您平常的登入資訊，因此請在完成後再次登入，且不要加上 `--scope`。

[命令參考資料](/docs/reference/commands/devtools/)列出所有旗標。若要自行載入自動完成功能，請使用 `leapmux completion <shell>` 輸出的指令碼。

## 如果發生問題 {#if-something-goes-wrong}

- **在 Windows 上，Terminal 開關回報有另一個 `leapmux` 程式：**\ LeapMux 不會取代不是由 LeapMux 安裝的程式。請將該程式移至其他位置，然後再次啟用該開關。
- **您的 shell 找不到 `leapmux`：**\ 開啟新的終端機視窗。如果仍然找不到，請在 LeapMux 的終端機分頁中執行 `leapmux setup status`。

## 相關頁面 {#related}

- [使用命令列](/docs/cli/cli-guide/)：登入，並執行幾個入門命令。
- [Agent Skills](/docs/cli/agent-skills/)：代理程式可以運用這些技能完成的工作。
