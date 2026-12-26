---
title: "使用手機或其他電腦"
description: "透過家用網路或私人 VPN，從手機、平板電腦或第二台電腦開啟在您的電腦上執行的 LeapMux。"
type: docs
weight: 6
source_blob: 9352ad9186fb7ea578a2d6d05a33d5ada2138726
---

您可以從手機、平板電腦或第二台電腦，開啟在您的電腦上執行的 LeapMux。您會看到相同的工作空間，也可以從該裝置回應代理程式。

下列步驟適用於您自己電腦上的 LeapMux：Solo 模式的 LeapMux Desktop，或 `leapmux up`。如果您已經使用伺服器上的 Hub，請在另一部裝置的瀏覽器中開啟該 Hub 的位址並登入。

如果 `leapmux up` 是在伺服器上執行，不需要新增其他位址，就能從您自己的電腦開啟 LeapMux。請在您自己的電腦上執行 `ssh -L 4327:127.0.0.1:4327 <user>@<server>`，然後在該電腦上開啟 `http://127.0.0.1:4327`。

{{< video-clip src="phone-agent" alt="手機瀏覽器中的 LeapMux 動畫示範：代理程式詢問要使用哪一種 jitter 策略，使用者點按兩次回答，代理程式隨即編輯程式碼、建置模組，並在回答的最後附上 backoff 的示意圖" caption="在手機上回答代理程式的問題，並追蹤其工作。" >}}

## 開始之前 {#before-you-start}

- LeapMux 必須在您的電腦上持續執行，且電腦必須處於喚醒狀態。請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。
- 兩部裝置位於同一個網路，可以是您的家用網路，或 Tailscale、WireGuard 等私人 VPN。使用 VPN 時，另一部裝置可以位於任何地方。

{{< callout type="warning" >}}
任何登入此位址的人，都可以在您的電腦上執行命令。此位址使用純 HTTP，在您登入時不會加密您的密碼。請只在您信任的網路中進行此操作。在其他任何網路中，請使用私人 VPN 或 [HTTPS](#use-https)。
{{< /callout >}}

## 讓其他裝置可以連線至 LeapMux {#make-leapmux-reachable}

請在執行 LeapMux 的電腦上進行下列步驟。

1. 開啟 **Preferences → Administration → Network Access**。在網頁瀏覽器中，如果看到 **Unlock Administration…**，請先按一下該按鈕並輸入您的密碼。
2. 在 **Additional addresses** 下方，按一下 **+ Add Address**。
3. 在新增的項目中，開啟 **All interfaces** 選單，然後選取您電腦的一個位址：
   - 若使用家用網路，請選取 Wi-Fi 或乙太網路的位址，例如 `192.168.1.20`。
   - 若使用 VPN，請選取 VPN 的位址，例如 Tailscale 的 `100.101.102.103`。如此一來，只有 VPN 中的裝置可以連線至 LeapMux。
4. 保留連接埠 `4327`。
5. 如果面板顯示 **Sign-in password for the “solo” account**，請輸入新密碼兩次。
6. 按一下 **Apply**。該位址隨即會顯示在 **TCP listeners** 下方。

選取 **All interfaces** 時，可以從電腦加入的每個網路連線至 LeapMux。在您會帶到其他地方的筆記型電腦上，請勿選取此選項。

每個網頁瀏覽器都會要求輸入此密碼，包括該電腦本身的瀏覽器。只有 LeapMux Desktop 的視窗不會要求。

## 在另一部裝置上開啟 LeapMux {#open-leapmux-on-the-other-device}

1. 開啟手機的瀏覽器，並輸入完整的位址，例如 `http://192.168.1.20:4327`。請連同 `http://` 一起輸入，因為許多瀏覽器會先嘗試 HTTPS。
2. 以使用者名稱 `solo` 與您的密碼登入。

您會看到自己的工作空間。新的分頁、訊息或變更後的版面配置，會立即顯示在兩部裝置上。

在第二台電腦上，請在網頁瀏覽器中使用相同的位址。您也可以使用 LeapMux Desktop：在啟動畫面上選取 **Distributed**，在 **Hub URL** 中輸入該位址，然後按一下 **Connect**。接著使用瀏覽器登入。

## 手機上的差異 {#what-is-different-on-a-phone}

視窗寬度小於 768 像素時，LeapMux 會使用手機版面配置。大多數平板電腦會顯示一般的版面配置。

- **一次顯示一個 tile：**\ 分割、網格與浮動視窗會保留在電腦上。點按頂端目前分頁的名稱，即可選取同一個 tile 的其他分頁。
- **側邊欄：**\ 向右滑動可以開啟工作空間清單，其中列出其他 tile 的分頁。向左滑動可以開啟檔案清單。頂端的按鈕具有相同的作用。
- **選單：**\ 長按分頁或項目，即可開啟其選單。
- **終端機按鍵：**\ 螢幕鍵盤在終端機中開啟時，鍵盤上方的按鍵列會提供 `Esc`、`Tab`、`^C`、僅對下一個按鍵生效的 `Ctrl` 與 `Alt`、方向鍵，以及常用的 shell 符號（`|`、`/`、`-`、`~`）。點按終端機時，鍵盤會保持開啟。若要關閉鍵盤，請點按位於按鍵列右端的 **Hide Keyboard**。
- **通知：**\ LeapMux 不會傳送推播通知。請開啟頁面，查看哪些代理程式正在等待您。

## 使用 HTTPS {#use-https}

私人 VPN 本身就會加密連線，因此在 VPN 中不需要使用 HTTPS。

若要使用 HTTPS 位址，請在 LeapMux 前面設置網頁伺服器。請參閱[反向代理](/docs/self-hosting/reverse-proxy/)。如果您想從任何地方連線至 LeapMux，或與其他人共用，請[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)。

## 停止開放存取 {#stop-the-access}

再次開啟 **Preferences → Administration → Network Access**。按一下位址旁邊的 **×**，然後按一下 **Apply**。

## 如果發生問題 {#if-something-goes-wrong}

- **手機無法開啟頁面：**\ 檢查電腦是否處於喚醒狀態、兩部裝置是否位於同一個網路，以及位址是否以 `http://` 開頭。電腦上的防火牆必須允許連接埠 `4327` 的傳入連線。
- **位址顯示「bind failed」：**\ 電腦已不再使用此位址。路由器可能隨時為電腦指派新的位址。請移除該項目，並新增目前的位址。在路由器的設定中使用固定位址，可以避免此問題。
- **頁面顯示「Set a Password to Continue」：**\ `solo` 帳號尚未設定密碼。請立即設定密碼，因為第一個開啟頁面的人就可以設定密碼。
- **無法複製：**\ 部分瀏覽器不允許未使用 HTTPS 的頁面存取剪貼簿。

## 相關頁面 {#related}

- [哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)：在您離開時讓代理程式持續執行。
- [權限與核准](/docs/agents/permissions/)：回答代理程式的問題。
- [信任模型](/docs/security/trust-model/)：誰可以在不輸入密碼的情況下控制 LeapMux。
