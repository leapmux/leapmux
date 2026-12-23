---
title: "選擇部署方式"
description: "決定如何執行 LeapMux：在一台電腦上使用桌面應用程式或 leapmux up、透過 SSH 新增更多機器、為防火牆後方的機器架設 Hub，或為團隊架設 Hub。"
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

本頁協助您決定如何執行 LeapMux。如果不確定，請先在一台電腦上使用 LeapMux Desktop，之後可以再新增更多機器。

| 您的情況 | 部署方式 | 需要安裝的項目 | 登入 |
| --- | --- | --- | --- |
| 在一台電腦上工作 | [LeapMux Desktop](#one-computer)，並選取 **Solo** | 桌面應用程式 | 不需要 |
| 應用程式未開啟時，代理程式也必須能執行，或您偏好使用網頁瀏覽器 | [`leapmux up`](#one-computer) | `leapmux` 命令 | 一組密碼 |
| 程式碼位於可以透過 SSH 連線的機器上 | 上述兩種方式之一，再加上 [SSH](#more-machines) | 其他機器上只需要程式開發代理程式 | 不需要，或一組密碼 |
| 程式碼位於另一台機器上，而該機器沒有開放的 SSH 連接埠，或執行 Windows | [一個 Hub，以及每台機器上各一個 Worker](#more-machines) | 伺服器與每台機器上的 `leapmux` 命令 | 一個帳號 |
| 多人使用 LeapMux | [供團隊使用的 Hub](#a-team) | 伺服器與每台機器上的 `leapmux` 命令 | 每人一個帳號 |

Hub 是負責處理登入並傳遞訊息的伺服器。Worker 是在一台機器上執行代理程式的程式。如需兩者的說明，請參閱 [LeapMux 的運作方式](/docs/getting-started/how-it-works/)。Solo 模式會一起執行 Hub 與一個 Worker，因此不需要另行設定。

## 單一電腦 {#one-computer}

LeapMux Desktop 與 `leapmux up` 都使用 Solo 模式。兩者顯示相同的介面，差別在於執行方式：

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| 顯示位置 | 專屬的視窗 | 網頁瀏覽器 |
| 關閉視窗時 | LeapMux 會結束，除非您啟用系統匣圖示（在 macOS 上為選單列圖示） | LeapMux 繼續執行 |
| 登出電腦時 | LeapMux 停止 | LeapMux 停止；使用 `--startup=boot` 時則繼續執行 |
| 網路 | 不開放任何網路連接埠 | 接聽 `127.0.0.1:4327`，僅供這台電腦使用 |
| 密碼 | 無 | 第一次開啟時設定 |

如果是您平常工作的電腦，請選擇 LeapMux Desktop。如果電腦在無人登入時也必須執行代理程式（例如家用伺服器），請選擇 `leapmux up`。如需兩者的詳細比較，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

兩者將資料儲存在同一個資料夾中，因此包含相同的 workspace，而且同一時間只能執行其中一個。執行 `leapmux up` 之前，請先結束 LeapMux Desktop。若要透過桌面視窗使用 `leapmux up`，請在啟動畫面上選取 **Distributed**，然後輸入 `http://127.0.0.1:4327`。

`leapmux up` 會安裝一項服務，這項服務會在您每次登入時或電腦開機時再次啟動。如果之後只想使用 LeapMux Desktop，請先[移除這項服務](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up)。

如需這兩種方式的安裝說明，請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

## 更多機器 {#more-machines}

代理程式會在存放程式碼的機器上執行。請在該機器上安裝程式開發代理程式，並在該處登入代理程式。LeapMux 不會從您的電腦複製代理程式。

新增機器的方式有兩種：

| | [透過 SSH](/docs/machines/ssh-hosts/) | [透過主動向外連線](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| 需要的條件 | 您的電腦可以透過 SSH 連線至該機器 | 該機器可以連線至您的 Hub。[新增網路位址](/docs/machines/phone-and-other-devices/)之後，Solo 部署方式也適用。 |
| LeapMux 的安裝方式 | LeapMux 自動安裝 | 您自行安裝 `leapmux` 命令 |
| 是否需要伺服器上的 Hub | 否 | 只有在您自己的電腦關機時仍要使用該機器，才需要 |
| 支援的系統 | Linux（x64、ARM64）、macOS（Apple 晶片） | Linux、macOS（Apple 晶片）、Windows |
| 機器上開放的連接埠 | SSH | 無 |
| 您的電腦進入睡眠時 | 代理程式繼續執行，電腦喚醒後即可再次連線 | 代理程式繼續執行。如果 Hub 位於伺服器上，則可以從任何其他裝置連線。 |

如果您已經使用 `ssh` 連線至該機器，請選擇 SSH。這種方式適用於 LeapMux Desktop 與 `leapmux up`。

如果機器位於防火牆或家用路由器後方、執行 Windows，或您必須在自己的電腦關機時也能連線至該機器，請選擇主動向外連線。該機器會連線至下列其中一種 Hub：

- **伺服器上的 Hub：**\ 您可以隨時從任何裝置使用該機器。如需從頭到尾的架設步驟，請參閱[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)。
- **您自己的電腦上以 Solo 模式執行的 LeapMux：**\ 該機器必須能夠連線至您電腦的網路位址，例如位於同一個家用網路或 VPN 中。請先[新增該位址](/docs/machines/phone-and-other-devices/)。只有當 LeapMux 在您的電腦上執行時，才能使用該機器。

LeapMux Desktop 連線至 Hub 時，也可以在您自己的電腦上執行代理程式。請在 **Preferences → Desktop** 中啟用 **Run local Worker on this device**。

## 手機或第二台電腦 {#a-phone-or-a-second-computer}

開啟同一個 Hub 的所有裝置都會顯示相同的 workspace。

- **使用 Solo 部署方式：**\ 設定密碼，並讓 LeapMux 接聽一個網路位址。如需步驟與安全性規則，請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。
- **使用伺服器上的 Hub：**\ 在裝置的瀏覽器中開啟 Hub 的位址，然後登入。

## 團隊 {#a-team}

在伺服器上執行一個 Hub。每個人都有自己的帳號，並新增自己使用的機器。LeapMux 會將各個帳號分開：沒有人能看到其他人的 workspace、代理程式或終端機，也沒有任何方式可以共用這些項目。

1. 從[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/) 開始。
2. 在其他人開始使用之前，完成[正式環境檢查清單](/docs/self-hosting/production-checklist/)。

新的 Hub 沒有任何內容。Solo 部署方式中的 workspace 不會移至新的 Hub。

若用於測試，或希望以單一容器執行所有元件，可以使用 `dev` 模式。此模式會一起執行 Hub 與一個 Worker，並提供帳號與登入功能。請參閱[執行模式](/docs/self-hosting/run-modes/)。

## 後續步驟 {#next-steps}

- [安裝 LeapMux](/docs/getting-started/installation/)：取得桌面應用程式或 `leapmux` 命令。
- [透過 SSH 新增機器](/docs/machines/ssh-hosts/)：在可以使用 `ssh` 連線的機器上執行代理程式。
- [在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)：為自己或團隊執行 Hub。
