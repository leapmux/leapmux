---
title: "作業系統權限"
description: "在 macOS、Linux 或 Windows 上，授予 LeapMux 所需的檔案與桌面存取權限。了解哪個程式需要權限，以及如何為背景服務設定權限。"
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

請在執行代理程式的電腦上授予權限。只用來顯示遠端工作空間的電腦不需要這些權限。

| 系統 | 檔案 | Computer Use（若已啟用） | 背景服務 |
| --- | --- | --- | --- |
| [macOS](#macos) | 執行 Worker 的程式需要「完全取用磁碟」（Full Disk Access）權限。 | LeapMux Computer Use 需要錄製螢幕與控制所有應用程式的權限。 | 若要在開機時啟動，請先授予 LeapMux Service 檔案存取權限。 |
| [Linux](#linux) | 帳號必須能存取檔案。 | 只有實體 X11 桌面需要鍵盤存取權限。 | 登入時啟動會使用您的帳號。若要在開機時啟動，安裝服務時需要使用 `sudo`。 |
| [Windows](#windows) | 通常不需要額外權限 | 請使用已登入的桌面。通常不需要額外權限。 | 登入時啟動會使用您的桌面。開機時啟動需要密碼，且沒有桌面可用。 |

單獨執行的 Hub 不會執行代理程式，因此不需要存取代理程式的檔案或螢幕。

## macOS {#macos}

請只將權限授予需要的程式。取得「完全取用磁碟」權限後，該程式本身及其啟動的代理程式與 shell 都可以讀取與變更整台 Mac 上受保護的檔案。

- 使用 **Solo** 或 Distributed 模式下的本機 Worker 時，請選擇 **LeapMux Desktop**。
- 使用 `leapmux` 命令以服務方式執行 Worker 時，請選擇 **LeapMux Service**。如果您使用這 2 個程式執行代理程式，請分別授予權限。
- 2 項選用的桌面權限都只能授予 **LeapMux Computer Use**。擁有控制權的代理程式可以回應系統提示與密碼提示。

### 2 個相似的對話方塊 {#two-similar-dialogs}

「完全取用磁碟」的名稱不變。在 macOS 27.3 與更新版本中，LeapMux Computer Use 的「輔助使用」（Accessibility）權限顯示為「覆蓋系統與App防護」（System & App Protection Override）。這 2 項權限互不包含。

| 權限 | 程式 | 最先選取的項目 | 最後按下的按鈕 |
| --- | --- | --- | --- |
| 完全取用磁碟 | LeapMux Desktop 或 LeapMux Service | 繞過系統防護（**Bypass System Protections**） | 開啟完全取用磁碟（**Turn On Full Disk Access**） |
| 覆蓋系統與App防護 | LeapMux Computer Use | 覆蓋系統防護（**Override System Protections**） | 允許覆蓋系統與App防護（**Allow System & App Protection Override**） |

如需這些警告的說明，請參閱 [Apple 的說明文件](https://support.apple.com/en-us/149699)。在 macOS 27.0 至 27.2 中，控制權限稱為「裝置控制和資料取用」（Device Control and Data Access）。在更早的版本中，請開啟「輔助使用」。如果 Mac 由組織管理，管理員可以控制這些設定。

### 完全取用磁碟（Full Disk Access） {#full-disk-access}

在 LeapMux Desktop 中，按一下 **Solo**。如果啟動畫面要求授予權限，請按一下 **Open System Settings**。如果使用服務，請使用命令輸出的路徑。這 2 種方式都會開啟「隱私權與安全性」（Privacy & Security）。

1. 開啟「完全取用磁碟」（**Full Disk Access**），然後按一下 **+**。
2. 在「應用程式」（Applications）資料夾中選擇 **LeapMux Desktop**。如果使用服務，請改按 `⇧⌘G`，輸入命令輸出的路徑，再按 `Return`。按一下「加入」（**Add**）。
3. 按一下「繞過系統防護」（**Bypass System Protections**）。請勿按「選擇檔案夾」（**Choose Folders**）。

{{< screenshot src="settings-fda-choice" alt="檔案存取對話方塊中有 Bypass System Protections 與 Choose Folders 兩個選項。" >}}

4. 向下捲動，讀完全部 3 則警告。按一下每則警告旁的 **OK**，再按一下「開啟完全取用磁碟」（**Turn On Full Disk Access**）。

{{< screenshot src="settings-fda-warnings" alt="啟用「完全取用磁碟」前顯示的 3 則警告。" >}}

輸入 Mac 密碼，然後按 `Return`。如果 macOS 詢問何時結束應用程式，請按一下 **Quit Later**。確認開關已啟用。

{{< screenshot src="settings-fda-granted" alt="已為 LeapMux Desktop 啟用「完全取用磁碟」。" >}}

如果您按了「選擇檔案夾」（**Choose Folders**），請在「檔案與檔案夾」（Files & Folders）中按一下「完成」（**Done**）。按一下 **Back** 即可返回「完全取用磁碟」。按一下 **+**，再次加入程式。

在啟動畫面上，您也可以在按一下 **Launch** 之前啟用 **Computer Use**。啟動時，LeapMux Desktop 會重新啟動 1 次。如果您按了 **Quit Now**，請重新開啟 LeapMux Desktop。取得「完全取用磁碟」權限後，**Solo** 就會直接啟動。

在 Distributed 模式下使用本機 Worker 時，請在授予檔案存取權限後結束 LeapMux Desktop，再重新開啟。

### Computer Use {#computer-use}

2 種 macOS 下載套件都包含 LeapMux Computer Use。如果您只使用命令，請在設定服務時同意啟用 Computer Use，或在本機終端機中[啟用 Computer Use](/docs/workspace/computer-setup/#turn-computer-use-on)。

每個 Worker 都會執行自己套件中的附屬應用程式。Worker 會將應用程式複製到自己的資料目錄。如果您在同一個目錄中交替使用 LeapMux Desktop 與服務，下一個啟動的 Worker 會更新該副本，使其與自己的套件一致。這 2 個副本在「系統設定」（System Settings）中共用相同的項目。

#### 錄製螢幕 {#record-the-screen}

1. 在 macOS 的對話方塊中，按一下 **Open System Settings**。如果沒有出現對話方塊，請開啟「隱私權與安全性 → 螢幕與系統錄音」（**Privacy & Security → Screen & System Audio Recording**）。較舊的版本稱此權限為「螢幕錄影」（Screen Recording）。

{{< screenshot src="settings-dialog" alt="LeapMux Computer Use 要求錄製螢幕的對話方塊。" >}}

2. 啟用 **LeapMux Computer Use**。如果 macOS 要求輸入密碼，請輸入 Mac 密碼，再按 `Return`。

3. 如果 macOS 詢問是否要結束並重新開啟應用程式，請選擇 **Quit & Reopen**。

當 macOS 詢問是否允許直接存取螢幕時，請按一下 **Allow**。為了檢查此權限，LeapMux Computer Use 會擷取 1 張螢幕截圖並立即捨棄。macOS 可能會針對每個 Worker 詢問 1 次，並在約 1 個月後再次詢問。請按一下 **Allow**，或讓擁有控制權的代理程式代為操作。

#### 控制所有應用程式 {#control-all-apps}

1. 在「隱私權與安全性」中，開啟「覆蓋系統與App防護」（**System & App Protection Override**）。

2. 按一下 **+**。在 **Recently Requested** 下方選擇 **LeapMux Computer Use**。圖示上有螢幕與火花。LeapMux Desktop 也可能出現在這裡。

{{< screenshot src="settings-recent" alt="Recently Requested 下方的 LeapMux Computer Use。" >}}

3. 按一下「覆蓋系統防護」（**Override System Protections**）。請勿按「選擇App」（**Choose Apps**）。如果您選擇了個別應用程式，請選取 LeapMux Computer Use，然後按一下 **−**。從步驟 2 重新開始。

{{< screenshot src="settings-choice" alt="選擇 Override System Protections 即可控制所有應用程式。" >}}

4. 向下捲動，讀完全部 5 則警告，並按一下每則警告旁的 **OK**。
5. 按一下「允許覆蓋系統與App防護」（**Allow System & App Protection Override**）。輸入 Mac 密碼，然後按 `Return`。

確認該項目顯示 **Control your entire Mac and all apps**。確認 Worker 正在執行，再執行 `leapmux daemon worker computer check`。查看輸出中是否有 `Physical mode: available`。

如果任一清單中沒有該項目，請執行 `leapmux daemon worker computer check`。在命令輸出的 Worker 資料目錄路徑末尾加上 `/LeapMux Computer Use.app`。按一下 **+**。如果出現選單，請選取 **Choose App…**。按 `⇧⌘G`，輸入路徑，再按 `Return`。按一下「加入」（**Add**）。在 Solo 模式下，預設路徑為 `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`。

## Linux {#linux}

如果 Worker 需要使用您的桌面、密碼儲存區或音訊，請選擇登入時啟動。在 Fedora 上，無論是在登入時還是開機時啟動，Worker 都不需要額外權限就能存取您家目錄中的檔案。在開機時啟動的 Worker 沒有桌面工作階段，也無法使用使用者匯流排。登入時連線到密碼儲存區並不會解鎖該儲存區。

虛擬桌面使用 Sway 或 Xvfb，不需要存取實體鍵盤。若要使用實體桌面，請在已登入使用者的 X11 工作階段中執行 Worker。安裝 Pango 與 Cairo 以顯示控制指示器。LeapMux 無法控制實體 Wayland 桌面。

LeapMux Computer Use 會讀取鍵盤輸入，以辨識[停止快速鍵](/docs/workspace/computer/#stop-control-at-the-machine)。帳號加入 `input` 群組後，以該帳號執行的程式就能讀取其他應用程式中的鍵盤輸入。只有在 Worker 無法讀取鍵盤輸入時，才請管理員將 Worker 的帳號加入該群組。

在本機執行 `leapmux daemon worker computer check`，查看適用於您帳號的命令。登出所有工作階段，然後重新登入。如果採用開機時啟動，請重新啟動電腦。再次執行檢查，查看輸出中是否有 `Physical mode: available`。即使執行中的 Worker 可以使用顯示器，SSH shell 也可能無法使用。請以執行中的 Worker 回報的結果為準。

### Ubuntu 上的瀏覽器分頁 {#browser-tabs-on-ubuntu}

Chrome for Testing 使用 AppArmor profile 來執行沙盒。LeapMux 瀏覽器目錄中，路徑符合該 profile 規則的其他程式也都可以建立使用者命名空間。請限制該目錄的寫入權限。

LeapMux Desktop 的 `.deb` 套件會安裝預設的 profile。如果採用其他安裝方式，請以 Worker 的帳號執行 `leapmux daemon worker browser setup`。如果您使用了 `browser install --dir`，請將同一個目錄傳給 `browser setup --dir`。核准前請先檢閱命令。如果您拒絕核准，或未在終端機中執行，設定程式會輸出這些命令。

移除 `.deb` 套件也會移除共用的預設 profile，即使該 profile 最初是使用命令安裝的也一樣。如果仍有 Worker 需要該 profile，請再次執行設定命令。

移除 profile 可能會導致瀏覽器無法啟動。若要移除此例外規則，請依序執行下列命令。如果使用自訂目錄，請將這 2 個命令中的路徑都換成設定程式輸出的路徑。

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

如需其他系統需求的說明，請參閱 [Worker 上的瀏覽器支援](/docs/self-hosting/worker-browser/)。

### 開機時的 SELinux {#selinux-at-boot}

在 Fedora 上，如果您有圖形工作階段，登入時啟動的服務可以從家目錄啟動。如果需要在開機時啟動服務，但服務啟動失敗並顯示 `203/EXEC`，請查看 SELinux 稽核記錄。如果 SELinux 阻止程式從家目錄執行，請在家目錄以外的位置安裝可信任的副本。

這 2 種方法都會取代 `/usr/local/bin/leapmux`。執行命令之前，請先檢查來源與目的地。

如果使用安裝指令碼，請在安裝與更新時執行相同的命令。

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

使用 Homebrew 時，每次升級後都要再次執行下列複製命令。

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

執行 `enable`、`start` 與 `restart` 時，請使用 `/usr/local/bin/leapmux`，並沿用相同的選項。

## Windows {#windows}

若要使用 Computer Use，請選擇登入時啟動，讓 Worker 在您已登入的桌面工作階段中執行。使用 Solo 模式時，請執行 `leapmux up --startup=login`。使用已註冊的 Worker 時，請執行 `leapmux daemon worker start --startup=login`。登入時啟動不需要帳號密碼，也不需要系統管理員核准。

您也可以在已登入的工作階段中開啟 LeapMux Desktop，或在前景執行 Worker。在前景執行時，請保持終端機開啟。

- 使用 Solo 模式時，請執行 `leapmux daemon solo run`。
- 使用已註冊的 Worker 時，請執行 `leapmux daemon worker run`。

{{< callout type="warning" >}}
您核准「開機時啟動」後，Windows 會授予所選帳號「以服務方式登入」（**Log on as a service**）的權限。即使您移除服務，該帳號仍會保有此權限。

如果您為他人核准「開機時啟動」，Windows 在設定期間會以完整的系統管理員權限執行對方的 LeapMux 副本。只有在您信任對方及其 LeapMux 副本時，才能核准該要求。
{{< /callout >}}

若要在沒有人操作電腦時執行工作，請選擇開機時啟動。這需要您的帳號密碼與系統管理員核准。Windows 服務會在 Session 0 中執行。該工作階段沒有互動式桌面，變更權限也無法讓服務取得互動式桌面。

如果「Windows 安全性」（Windows Security）封鎖寫入操作，請在「保護歷程記錄」中開啟存取受保護資料夾時遭到封鎖的記錄（**Protection history → Protected folder access blocked**）。查看 **App or process blocked**。請只允許您信任的程式。選擇「動作 → 在裝置上允許」（**Actions → Allow on device**），然後確認。允許 LeapMux 並不會一併允許代理程式另外執行的程式。

如果 Hub 接聽來自其他電腦的連線，「Windows 安全性」可能會要求網路存取權限。如果只在本機使用，請按一下 **Cancel**。如果要從遠端使用，請在「Show more」下方檢查程式與網路。請只允許需要使用的網路。
