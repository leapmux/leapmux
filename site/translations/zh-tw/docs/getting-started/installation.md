---
title: "安裝 LeapMux"
description: "在 macOS、Windows 與 Linux 上安裝 LeapMux Desktop 或 leapmux 命令。了解系統需求，以及首次開啟、更新與移除的步驟。"
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

本頁涵蓋在電腦上安裝 LeapMux 的所有方式。若要安裝並立即啟動第一批代理程式，請依照[快速入門](/docs/getting-started/quick-start/)操作。

- **LeapMux Desktop：**\ 有專屬視窗的應用程式。適合您平常工作的電腦。
- **`leapmux` 命令：**\ LeapMux 在背景執行，您則透過網頁瀏覽器使用。適合伺服器，或在未開啟應用程式時也必須執行代理程式的電腦。

兩者顯示相同的介面。如需兩者的比較，請參閱[選擇部署方式](/docs/getting-started/choose-a-setup/)。

## 系統需求 {#requirements}

| 系統 | LeapMux Desktop | `leapmux` 命令 |
| --- | --- | --- |
| macOS（Apple 晶片） | 支援 | 支援 |
| macOS（Intel） | 不支援 | 僅支援[從原始碼建置](#other-ways-to-install) |
| Windows（x64） | 支援 | 支援 |
| Linux（x64 或 ARM64） | 支援 | 支援 |

您還需要：

- 至少一個[支援的程式開發代理程式](/agents/)，而且已在要執行該代理程式的電腦上完成安裝與登入。LeapMux 不會安裝任何代理程式。在 Windows 上，請將代理程式安裝在 Windows 本身，因為 LeapMux 找不到僅安裝在 WSL 中的代理程式。
- Git（如果您要為每個代理程式提供專屬的 worktree）。

## 安裝 LeapMux Desktop {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [下載 `.dmg` 檔案](/download/#macos)並開啟檔案。
2. 將 **LeapMux Desktop** 拖曳到「應用程式」（Applications）資料夾。

如果使用 [Homebrew](https://brew.sh/)，請改為執行下列命令：

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [下載 `.msi` 檔案](/download/#windows)。
2. 安裝程式沒有程式碼簽章。若要在執行前檢查檔案，請在下載資料夾中開啟 PowerShell，並計算檔案的 SHA-256 總和檢查碼：

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   `Hash` 下方的值必須與[下載頁面](/download/#windows)上的總和檢查碼相同，不區分大小寫。
3. 執行檔案。安裝程式會為您的帳號安裝 LeapMux，不需要系統管理員權限。如果 Windows 警告發行者不明，請按一下「其他資訊」（More info），再按一下「仍要執行」（Run anyway）。

安裝程式也會將 `leapmux` 命令加入 `PATH`。
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop 需要 2.39 或更新版本的 glibc（系統的 C 函式庫）。Ubuntu 24.04、Debian 13 及其後續版本皆符合此需求。若要查看系統的 glibc 版本，請執行 `ldd --version`。在較舊的系統上，請改為[安裝 `leapmux` 命令](#install-the-leapmux-command)，並在網頁瀏覽器中使用 LeapMux。此命令不需要 glibc。

LeapMux 提供兩種套件，[兩種都可以下載](/download/#linux)：

- **`.deb`，適用於 Debian 與 Ubuntu：**\ 此套件也會安裝 `leapmux` 命令。請在下載資料夾中執行：

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`，適用於其他發行版：**\ 不需要安裝即可執行的單一檔案。請在下載資料夾中執行：

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  如果 AppImage 回報找不到 `fusermount`，請在第二個命令中加上 `--appimage-extract-and-run` 選項。

AppImage 不包含 `leapmux` 命令。您的代理程式可以正常運作，但無法啟動其他代理程式或向其傳送訊息，[Agent Skills](/docs/cli/agent-skills/) 也無法使用。若要使用這些功能，請另外[安裝 `leapmux` 命令](#install-the-leapmux-command)。
{{< /tab >}}
{{< /tabs >}}

## 首次開啟 LeapMux Desktop {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="LeapMux Desktop 的啟動畫面，包含 Solo 與 Distributed 兩張卡片" caption="啟動畫面。Solo 會在這台電腦上執行所有元件。" >}}

按一下 **Solo** 即可在這台電腦上啟動 LeapMux。在 macOS 上，如果應用程式要求存取權限，請為 **LeapMux Desktop** [授予「完全取用磁碟」（Full Disk Access）權限](/docs/getting-started/operating-system-permissions/#full-disk-access)。您也可以啟用 **Computer Use**。按一下 **Launch**，讓應用程式重新啟動 1 次。

若要使用團隊的 Hub，請按一下 **Distributed**。輸入 **Hub URL**，然後按一下 **Connect**。若要變更選擇，請按一下 **Back** 或按 `Escape`。

LeapMux 會記住您的選擇。若要日後變更，請按一下左上角的 **Menu** 按鈕，然後選取 **Switch Mode…**。

在 macOS 上，應用程式不會為您自己的終端機安裝 `leapmux` 命令。若要新增此命令，請開啟 **Preferences → Developer Tools**，然後啟用 **Terminal** 開關。如需這些工具的說明，請參閱[設定開發者工具](/docs/cli/developer-tools/)。

## 安裝 `leapmux` 命令 {#install-the-leapmux-command}

在 macOS 與 Linux 上，安裝指令碼會下載程式、檢查程式的 SHA-256 總和檢查碼，並將 `leapmux` 及其簡稱 `lmx` 安裝到 `~/.local/bin`。在 macOS 上，安裝指令碼會將 `LeapMux Service.app` 放在同一個資料夾中，這 2 個命令都指向該應用程式內的執行檔。更新時，安裝指令碼會將原本的獨立執行檔換成連結。該應用程式包含 LeapMux Computer Use。在 Linux 上，安裝指令碼會將 `leapmux-computer-use` 安裝到與這 2 個命令相同的目錄：

{{< install-command kind="install-script" >}}

執行之前，您可以先[閱讀指令碼](/install.sh)。有 3 個變數可以改變指令碼的行為。請為 `sh` 設定這些變數，例如 `curl … | LEAPMUX_CHANNEL=prerelease sh`：

- `LEAPMUX_INSTALL_DIR` 指定存放程式的其他資料夾。
- `LEAPMUX_CHANNEL` 用於選擇 `stable` 或 `prerelease`。如果未設定，指令碼會安裝最新的穩定版；在沒有穩定版時，則會安裝最新的預先發行版。
- `LEAPMUX_VERSION` 用於安裝特定版本，可以是 `1.2.3` 之類的版本號碼，或 `prerelease-20261222-083440` 之類的預先發行版標籤。請在[版本清單](https://github.com/leapmux/leapmux/releases)中查詢。只有最新的 3 個預先發行版會繼續提供下載。請勿與 `LEAPMUX_CHANNEL` 同時使用。

如果使用 [Homebrew](https://brew.sh/)，請改為執行下列命令：

{{< install-command kind="homebrew-cli" >}}

在 Windows 上，或不使用指令碼時，請[使用壓縮檔](/download/#install-from-an-archive)。

檢查安裝結果：

```sh
leapmux --version
```

接著啟動 LeapMux，並回答兩個問題：

```sh
leapmux up
```

如需這兩個問題與首次在瀏覽器中開啟的說明，請參閱[快速入門](/docs/getting-started/quick-start/#install-and-open-leapmux)。如果是多人使用的伺服器，請繼續閱讀[選擇部署方式](/docs/getting-started/choose-a-setup/#a-team)。

## 更新 {#update}

LeapMux 不會自動更新。更新會停止當時正在工作的代理程式。工作空間與對話通常會保留。

{{< callout type="warning" >}}
LeapMux 目前仍為預先發行版，新版本可能無法讀取舊版本的資料庫。如果您需要保留對話，請在更新之前結束 LeapMux 或執行 `leapmux down`，並複製 `~/.local/share/leapmux/solo` 資料夾。在 Windows 上，此資料夾為 `%LOCALAPPDATA%\leapmux\data\solo`。
{{< /callout >}}

- **LeapMux Desktop：**\ 結束應用程式，下載最新的安裝程式，然後直接安裝以覆寫舊版本。如果使用 Homebrew，請執行 `brew upgrade`。
- **`leapmux` 命令：**\ 再次執行安裝指令碼，或執行 `brew upgrade`。然後重新啟動 LeapMux，因為舊版本仍在執行：

  ```sh
  leapmux down
  leapmux up
  ```

如果是伺服器，請先閱讀[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。該頁說明備份方式、各機器的升級順序，以及如何回到舊版本。

每個 Homebrew 套件都屬於一個發行頻道。帶有 `@prerelease` 尾碼的套件只會取得預先發行版。若要改用穩定版頻道，請先解除安裝該套件，再安裝另一個套件。

## 移除 {#remove}

1. 移除 LeapMux 儲存在自身資料夾以外的項目：
   - **開發者工具：**\ 在 **Preferences → Developer Tools** 中，停用 **Terminal** 與 **Coding agents**。
   - **Start at login：**\ 在 LeapMux Desktop 中，開啟 **Preferences → Desktop**，然後停用 **Start at login**。如果您在其他電腦上使用同一個帳號，請先選擇設定旁的 **Override on This Device**，其他電腦便會保留此設定。
   - **已儲存的 SSH 密碼與密碼片語（passphrase）：**\ 在作業系統的密碼儲存區中，例如 macOS 的「鑰匙圈」（Keychain），刪除 `LeapMux SSH Credentials` 的項目。
2. 如果您使用 `leapmux up`，請停止 LeapMux 並移除其背景服務：

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. 結束 LeapMux Desktop，然後移除程式：
   - **macOS：**\ 將 **LeapMux Desktop** 移到「垃圾桶」（Trash）。如果您曾啟用 Computer Use，每個 Worker 的資料目錄都會保留一份 **LeapMux Computer Use** 副本。若要只移除該副本，請刪除該目錄中的 `LeapMux Computer Use.app`。在 Solo 模式下，Worker 的預設目錄為 `~/.local/share/leapmux/solo/worker`。若要撤銷存取權限，請在「系統設定」（System Settings）中停用[這 2 項權限](/docs/getting-started/operating-system-permissions/#computer-use)。
   - **Windows：**\ 在 Windows 的「設定」（Settings）中解除安裝 **LeapMux Desktop**。
   - **Debian 與 Ubuntu：**\ 執行 `sudo apt remove leapmux-desktop`。
   - **`.AppImage`：**\ 刪除檔案。
   - **安裝指令碼：**\ 在 `~/.local/bin` 中刪除 `leapmux` 與 `lmx`。在 macOS 上，還要移除 `LeapMux Service.app`。在 Linux 上，還要刪除 `leapmux-computer-use`。
   - **Homebrew：**\ 執行 `brew uninstall`，並加上套件名稱。在 Mac 上，移除其中一個套件後，另一個套件與兩者共用的資料都會保留在原處。
4. 若要同時刪除工作空間、對話與記錄檔，請刪除資料所在的資料夾。此步驟無法復原。
   - **macOS 與 Linux：**\ `~/.config/leapmux`、`~/.local/share/leapmux`、`~/.local/state/leapmux` 與 `~/.cache/leapmux`
   - **Windows：**\ `%APPDATA%\leapmux` 與 `%LOCALAPPDATA%\leapmux`

   若只要刪除 LeapMux Desktop 的記錄檔，請刪除 `~/.local/state/leapmux` 中的 `desktop/logs` 資料夾；在 Windows 上，則刪除 `%LOCALAPPDATA%\leapmux\state` 中的同名資料夾。
5. LeapMux Desktop 的視窗會保留您檢視過的訊息與程式碼副本。請同時刪除下列資料夾：
   - **macOS：**\ `~/Library/WebKit/dev.leapmux.desktop` 與 `~/Library/Caches/dev.leapmux.desktop`
   - **Linux：**\ `~/.local/share/dev.leapmux.desktop`
   - **Windows：**\ `%LOCALAPPDATA%\dev.leapmux.desktop`

如果您曾在網頁瀏覽器中使用 LeapMux，請在該瀏覽器中清除 LeapMux 位址的網站資料。

LeapMux 建立的 worktree 是一般的 git worktree。除非您自行刪除，否則會一直保留在磁碟上。

## 其他安裝方式 {#other-ways-to-install}

- **容器：**\ 如需適用於伺服器的映像檔，請參閱[在容器中執行](/docs/self-hosting/containers/)。映像檔不包含程式開發代理程式，因此您必須自行新增。
- **從原始碼建置：**\ 所需工具與建置命令列於 [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md)。

## 如果發生問題 {#if-something-goes-wrong}

- **無法從啟動畫面繼續，或應用程式無法開啟：**\ 請參閱[解決 LeapMux Desktop 問題](/docs/troubleshooting/desktop-app/)。
- **終端機找不到 `leapmux`：**\ 開啟新的終端機視窗。如果仍然找不到，請將安裝指令碼所顯示的資料夾加入 `PATH`。
- **`leapmux up` 無法啟動：**\ 請參閱[解決服務與容器問題](/docs/troubleshooting/services-and-containers/)。
