---
title: "設定 Computer Use"
description: "安裝附屬應用程式、授予權限，並為 Worker 啟用 Computer Use，讓您與代理程式可以在分頁中開啟其桌面。"
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

本頁說明如何為[電腦分頁](/docs/workspace/computer/)準備 Worker 的機器。請在每台執行 Worker 的機器上各設定 1 次。

每個 Worker 預設都停用 Computer Use。只有在 Worker 的機器上執行命令，或在 LeapMux Desktop 中變更設定，才能啟用 Computer Use。

## 需要的項目 {#what-you-need}

Computer Use 需要在 Worker 的機器上安裝第二個程式 **LeapMux Computer Use**。這個附屬應用程式負責擷取螢幕並執行輸入。桌面應用程式與命令的下載套件都包含此應用程式。容器映像不包含此應用程式。

- **macOS：**\ 需要 macOS 14 或更新版本，並授予 LeapMux Computer Use [2 項權限](/docs/getting-started/operating-system-permissions/#computer-use)。
- **Windows：**\ 在已登入使用者的桌面工作階段中執行 Worker。若要在背景執行 Worker，請選擇[登入時啟動](/docs/getting-started/operating-system-permissions/#windows)。
- **Linux：**\ 若要使用隔離的桌面，請安裝 `sway` 或 `Xvfb`。若要使用已登入使用者的桌面，則需要 X11 工作階段，還需要 Pango 與 Cairo 來繪製控制指示器。[停止快速鍵](/docs/getting-started/operating-system-permissions/#linux)需要讀取鍵盤輸入的權限。LeapMux Computer Use 需要 2.39 或更新版本的 glibc，例如 Ubuntu 24.04 與 Debian 13 中的版本。

LeapMux 絕不安裝具有更高權限的服務，也絕不切換到其他使用者的工作階段。

LeapMux 透過 SSH 啟動的 Worker 只會取得 `leapmux` 程式。若要在未安裝 LeapMux Desktop 的 Mac 上使用 Computer Use，請安裝[完整的命令套件](/docs/getting-started/installation/#install-the-leapmux-command)，並執行該套件的 Worker。在 Linux 上，請在該機器上安裝套件，再執行下列命令：

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### macOS 所需的權限 {#permissions-for-macos}

依照 [macOS 的設定步驟](/docs/getting-started/operating-system-permissions/#computer-use)授予 **LeapMux Computer Use** 所需的權限。確認 Worker 正在執行，再執行 `leapmux daemon worker computer check`。

### Linux 適用的程式 {#programs-for-linux}

下列每個程式各提供一項功能。缺少某個程式時，電腦分頁的其他功能仍可使用。

| 程式 | 桌面 | 功能 |
| --- | --- | --- |
| `wmctrl` | X11 與 `Xvfb` | 移動、調整大小、聚焦與關閉視窗 |
| `xclip` | X11 與 `Xvfb` | 使用剪貼簿 |
| `parec` | X11 | 播放桌面的聲音 |
| `wl-copy`、`wl-paste` | `sway` | 使用剪貼簿 |
| `Xwayland` | `sway` | 執行 X11 應用程式 |
| `gtk-launch` | 所有桌面 | 開啟已安裝的應用程式 |
| `dbus-daemon` 與 `at-spi2-core` 套件 | `sway` 與 `Xvfb` | 讀取應用程式的按鈕與欄位 |

snap 套件無法在虛擬桌面上啟動。在 Ubuntu 上，Firefox 與 Chromium 都是 snap 套件，因此請為虛擬桌面安裝其他瀏覽器套件，例如 Google Chrome。

在實體桌面上，啟動 Qt 應用程式時請設定變數 `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`。若沒有此變數，只有在螢幕助讀程式執行期間，代理程式才能讀取這些應用程式的按鈕與欄位。

## 啟用 Computer Use {#turn-computer-use-on}

Computer Use 有兩種模式。在 `observe` 模式中，您與代理程式可以檢視桌面、擷取螢幕畫面，並讀取桌面上的文字。在 `control` 模式中，您與代理程式還可以使用滑鼠與鍵盤。

{{< callout type="warning" >}}
**`control` 模式會將桌面交給代理程式使用。** 擁有控制權的代理程式可以使用每個已開啟的應用程式，並沿用您在其中的登入狀態。代理程式也可以回應系統的密碼提示與系統管理員權限提示。如果代理程式知道您的密碼，就可以解鎖螢幕。請僅在您能接受這一點的機器上啟用此模式。
{{< /callout >}}

在啟動器或電腦分頁中檢閱命令，然後按一下 **Run in Terminal**，即可在此 Worker 上執行該命令，或按一下 **Copy** 後自行執行。終端機會在頁面旁的浮動視窗中開啟，命令完成後，頁面會自動重新檢查。在手機上，終端機則會在同一個 tile 中開啟。

若要在 Worker 機器的 shell 中選擇模式，請執行下列其中一個命令：

```bash
# 檢視並控制桌面
leapmux daemon worker computer enable --mode control

# 或僅檢視桌面、擷取螢幕畫面並讀取其中的文字
leapmux daemon worker computer enable --mode observe
```

此命令會變更在這台機器上執行的 Worker 的原則，並輸出該 Worker 的資料目錄。如果有多個 Worker 正在執行，此命令不會變更任何內容，而會列出這些 Worker。此時請加上目標 Worker 的 `--data-dir` 再次執行。

如果 Worker 已停止並使用自己的資料目錄，或者 Worker 執行時使用不同的 `XDG_STATE_HOME`，請在本頁的每個 `leapmux daemon worker computer` 命令加上 `--data-dir`。若未加上，命令可能會變更另一個 Worker。

檢查原則、附屬應用程式與缺少的項目：

```bash
leapmux daemon worker computer check
```

如果 Worker 正在執行，此命令會顯示 Worker 回報的結果。否則，此命令會顯示從此 shell 啟動的 Worker 會偵測到的結果。以其他方式啟動的 Worker 可能會有不同的結果。

在任何機器上檢查您的線上 Worker 的權限與視訊編碼器：

```bash
leapmux doctor --computer
```

現在可以[開啟電腦分頁](/docs/workspace/computer/#open-a-computer-tab)。如果仍有缺少的項目，分頁會顯示出來：

{{< screenshot src="computer-setup-card" alt="電腦分頁中的 macOS Computer Use setup 卡片。LeapMux Computer Use 已安裝並正在執行，且已取得錄製螢幕的權限。控制所有應用程式的權限旁有叉號，下方的文字說明操作步驟。" caption="逐一修正有叉號的項目，然後按一下 Check Again。" >}}

## 停用 Computer Use {#turn-computer-use-off}

此命令會在這台機器上找到的每個 Worker 中停用 Computer Use，並立即結束工作階段：

```bash
leapmux daemon worker computer disable
```

加上 `--data-dir` 時，此命令只會變更使用該資料目錄的 Worker。

在 macOS 上，停用 Computer Use 後，Worker 的資料目錄中仍會保留 LeapMux Computer Use 的副本。「系統設定」（System Settings）中的權限也會保留。若要撤銷存取權限，請在該處停用這些權限。

如果某個 Worker 未接受變更，或此命令無法得知有哪些 Worker 正在執行，此命令仍會變更其他 Worker。接著，此命令會顯示每個問題，並以結束代碼 `1` 結束。在此情況下，Computer Use 可能仍處於啟用狀態。請重新啟動變更失敗的 Worker。如果輸出中沒有顯示某個 Worker，請加上該 Worker 的 `--data-dir` 再次執行此命令。

## Linux Worker 上的視訊 {#video-on-a-linux-worker}

LeapMux 會使用機器的硬體編碼器（VA-API 或 NVENC）。如果機器沒有硬體編碼器，Worker 會下載固定版本的 Cisco OpenH264 程式庫。若要改為繼續使用 JPEG，請禁止下載：

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

若要重新允許下載，請使用 `--allow-openh264-download=true`。未加上 `--mode` 時，此命令會保留您先前選擇的模式。

## 相關頁面 {#related}

- [電腦分頁](/docs/workspace/computer/)：開啟桌面、共用控制權與錄製。
- [您的機器（Worker）](/docs/machines/workers/)：新增另一台機器。
