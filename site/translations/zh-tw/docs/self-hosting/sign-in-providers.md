---
title: "登入提供者"
description: "讓使用者以 GitHub、Google、Apple 或公司帳號（OpenID Connect）登入您的 LeapMux Hub，並讓用戶端密鑰保持最新。"
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

本頁說明如何新增提供者，例如 GitHub 或公司帳號，讓使用者不需要 LeapMux 密碼就能登入您的 Hub。Solo 模式只有一個帳號，且沒有提供者。

## 開始之前 {#before-you-start}

- Hub 有使用 HTTPS 的位址，且 `public_url` 設定為該位址。提供者會將使用者導回此位址。請參閱[反向代理](/docs/self-hosting/reverse-proxy/)。
- 您是管理員，且您的 `leapmux` 命令[已使用管理員權限登入](/docs/self-hosting/admin-cli/#sign-in)。您需要 `admin:settings`。Preferences 中沒有提供者的頁面。
- 您可以在提供者端註冊應用程式。

**決定誰可以建立帳號。**\ 預設情況下，使用者必須已有帳號。如果允許提供者端的每個人都取得新帳號，請開放註冊帳號：

```bash
leapmux admin settings set signup_enabled true
```

未開放註冊帳號時，只有在 Hub 上已有帳號，且該帳號已驗證的電子郵件地址與提供者端相同的使用者，才能透過提供者登入。請參閱[帳號與電子郵件地址](#accounts-and-email-addresses)。

## 新增提供者 {#add-a-provider}

提供者需要 LeapMux 的回呼位址，而該位址包含由 LeapMux 建立的 ID。因此，您要先以暫時的回呼位址建立應用程式，最後再更正該位址。

1. 在提供者端註冊應用程式。選擇網頁應用程式。如果表單要求填寫回呼位址，請先輸入 `https://hub.example.com/`。
2. 從提供者複製用戶端 ID 與用戶端密鑰。
3. 使用對應類型的命令，將提供者新增至您的 Hub。請替換其中的值。

{{< tabs >}}
{{< tab name="GitHub" >}}
```bash
leapmux admin idp add --type github \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Google" >}}
```bash
leapmux admin idp add --type google \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Apple" >}}
```bash
leapmux admin idp add --type apple \
  --client-id <services-id> --client-secret <signed-jwt>
```
{{< /tab >}}
{{< tab name="公司帳號（OIDC）" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. 複製命令顯示的 ID。
5. 在提供者端，將回呼位址設為下列值，並使用您的主機名稱與該 ID：

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. 在瀏覽器的無痕視窗中，開啟您的 Hub 的登入頁面。頁面會顯示該提供者的按鈕。按一下該按鈕，並以在 Hub 上已有帳號的使用者登入；如果已開放註冊帳號，也可以使用新使用者登入。

提供者會立即生效，不需要重新啟動 Hub。

對於 Google、Apple 與 OIDC，Hub 會先讀取 `<issuer-url>/.well-known/openid-configuration`。因此，Hub 必須能夠存取該位址，之後也一樣。

### 4 種類型 {#the-four-types}

| `--type` | 適用對象 | 預設名稱 | 預設範圍（scope） | 是否信任電子郵件地址 |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | 是 |
| `google` | Google | `Google` | `openid profile email` | 是 |
| `apple` | 使用 Apple 登入 | `Apple` | `openid name email` | 是 |
| `oidc` | 其他所有 OpenID Connect 提供者，例如 Okta、Keycloak 或 Auth0 | 您必須設定 `--name` | `openid profile email` | 您必須設定 `--trust-email` |

您可以新增多個相同類型的提供者。每個提供者都有自己的 ID、按鈕與回呼位址。如果您設定 `--scopes`，請保留用於取得電子郵件地址的範圍（scope）。

如果沒有已驗證的電子郵件地址，Hub 會拒絕登入。因此，OpenID Connect 提供者必須傳送值為 `true` 的宣告（claim）`email_verified`，即使使用 `--trust-email=false` 也一樣。並非所有公司的提供者都會傳送此宣告，因此請先確認。

如需所有旗標的清單，請參閱 [`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add)。

### 使用 Apple 登入 {#sign-in-with-apple}

- **請使用 `--type apple`，而不是 `oidc`。**\ Apple 會以表單形式傳送回應（`response_mode=form_post`），而只有此類型預設會要求這種形式。對於其他需要表單的提供者，請加入 `--response-mode form_post`。
- **必須使用 HTTPS。**\ 對於這種回應，瀏覽器只會透過 HTTPS 傳送 cookie。
- **用戶端密鑰會過期。**\ Apple 使用由您自行以 ES256 簽署的權杖（JWT），有效期間最多 6 個月。請在過期之前[更換密鑰](#replace-a-client-secret)。

## 帳號與電子郵件地址 {#accounts-and-email-addresses}

`--trust-email` 決定 LeapMux 是否信任來自提供者的電子郵件地址：

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| 使用者已有帳號，且已驗證的地址相同 | Hub 會將提供者連結至該帳號，並讓使用者登入。 | Hub 不會連結該帳號。 |
| 新使用者，且已開放註冊帳號 | 使用者選擇使用者名稱。新帳號的地址會視為已驗證。 | 使用者選擇使用者名稱。如果 Hub 可以傳送電子郵件，使用者必須確認地址。 |
| 新使用者，且未開放註冊帳號 | Hub 會拒絕登入。 | Hub 會拒絕登入。 |

{{< callout type="warning" >}}
只有在提供者確實會檢查電子郵件地址時，才使用 `--trust-email=true`，例如您自己公司的提供者。如果提供者不會檢查，或任何人都可以在提供者端建立組織，陌生人就可以輸入其他人的地址，並登入對方的帳號。
{{< /callout >}}

已登入的使用者無法在 Preferences 中新增提供者。**Preferences → Account → Linked accounts** 會顯示連結，且只能移除連結。

## 管理提供者 {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

已停用的提供者沒有按鈕，也沒有人可以使用該提供者登入。連結會保留，因此執行 `enable` 後，一切都會恢復原狀。

### 更換用戶端密鑰 {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

新的密鑰會立即生效。ID、回呼位址與所有連結都會保留。

### 變更其他值 {#change-another-value}

您只能變更密鑰，以及啟用或停用提供者。若要變更其他值，例如名稱、範圍或 `--trust-email`，請先移除提供者，再新增一次。之後，提供者會有新的 ID，因此也請變更提供者端的回呼位址。

### 移除提供者 {#remove-a-provider}

{{< callout type="warning" >}}
這項操作會刪除帳號與該提供者之間的所有連結。即使以相同的設定建立新的提供者，也無法恢復這些連結。
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

如果有使用者沒有其他登入方式，Hub 會拒絕執行。請先使用 [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password) 為這些使用者逐一設定密碼。如果使用 `--force`，此命令仍會移除提供者，而這些使用者將無法登入，直到他們復原自己的帳號，或由您重設密碼為止。

## 如果發生問題 {#if-something-goes-wrong}

### 提供者顯示重新導向位址的錯誤 {#the-provider-shows-an-error-about-the-redirect-address}

提供者端的回呼位址與 Hub 傳送的回呼位址不同。請比較通訊協定、主機、連接埠與 ID。`leapmux admin idp list` 會顯示 ID。

如果位址以 `http://localhost` 開頭，表示 Hub 不知道自己的公開位址。請設定 `public_url`，然後再試一次：

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add` 顯示「issuer validation failed」 {#add-says-issuer-validation-failed}

Hub 無法讀取提供者的設定。請檢查 `--issuer-url`，並確認 Hub 可以存取此位址：

```bash
curl https://login.example.com/.well-known/openid-configuration
```

對於 Google 與 Apple，請省略 `--issuer-url`。

### 頁面顯示「sign-up is disabled; no existing account linked to this identity」 {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

沒有任何帳號擁有此使用者的已驗證電子郵件地址，且未開放註冊帳號。請採取下列其中一種做法。後兩種做法需要提供者使用 `--trust-email=true`，Hub 會在下次登入時連結帳號。

- **適用於所有新使用者：**\ 使用 `leapmux admin settings set signup_enabled true` 開放註冊帳號。
- **適用於單一新使用者：**\ 使用 `leapmux admin user create <username> --email <address> --email-verified` 建立帳號。
- **適用於沒有電子郵件地址的帳號，**\ 例如使用 `leapmux recover create-admin` 建立的第一位管理員：使用 `leapmux admin user update <user> --email <address> --email-verified true` 加入地址。

### 頁面顯示提供者未傳回電子郵件地址 {#the-page-says-that-the-provider-did-not-return-an-email-address}

缺少用於取得電子郵件地址的範圍（scope），或提供者未回報此使用者的已驗證地址。請為 GitHub 保留 `user:email`，並為其他類型保留 `openid email`。OpenID Connect 提供者還必須傳送值為 `true` 的宣告 `email_verified`。

### 「使用 Apple 登入」在數個月後停止運作 {#sign-in-with-apple-stopped-after-some-months}

用戶端密鑰已過期。請簽署新的權杖，然後[更換密鑰](#replace-a-client-secret)。

### 變更加密金鑰後，無法透過任何提供者登入 {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

執行中的 Hub 不知道新的金鑰。請重新啟動 Hub。如需正確的順序，請參閱[輪替加密金鑰](/docs/security/encryption-and-data/#rotate-the-encryption-key)。

## 相關頁面 {#related}

- [帳號與已連結的應用程式](/docs/preferences/account/)：從使用者的角度說明登入。
- [管理執行中的 Hub](/docs/self-hosting/admin-cli/)：帳號與設定的命令。
- [應用程式授權](/docs/self-hosting/app-authorization/)：說明相反的方向，也就是使用您 Hub 上帳號的程式。
