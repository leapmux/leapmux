---
title: "Sign-in Providers"
description: "Let people sign in to your LeapMux Hub with GitHub, Google, Apple, or your company account (OpenID Connect), and keep the client secret up to date."
type: docs
weight: 9
---

This page shows how to add a provider, such as GitHub or your company account, so that people sign in to your Hub without a LeapMux password. Solo mode has one account and no providers.

## Before you start

- The Hub has an address with HTTPS, and the setting `public_url` holds that address. The provider sends people back to it. See [Reverse Proxy](/docs/self-hosting/reverse-proxy/).
- You are an administrator, and your `leapmux` command is [signed in with administrator permissions](/docs/self-hosting/admin-cli/#sign-in). You need `admin:settings`. Preferences has no page for providers.
- You can register an application at the provider.

**Decide who can create an account.** By default, a person needs an account that already exists. If each person at the provider can have a new account, open sign-up:

```bash
leapmux admin settings set signup_enabled true
```

With sign-up closed, a provider works only for people who already have an account with the same verified email address. See [Accounts and email addresses](#accounts-and-email-addresses).

## Add a provider

The provider needs the callback address of LeapMux, and that address contains an ID that LeapMux creates. So you first create the application with a temporary callback address, and correct it at the end.

1. Register an application at the provider. Choose a web application. If the form requires a callback address, enter `https://hub.example.com/` for now.
2. Copy the client ID and the client secret from the provider.
3. Add the provider to your Hub with the command for its type. Replace the values.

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
{{< tab name="Company account (OIDC)" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. Copy the ID that the command prints.
5. At the provider, set the callback address to this value, with your host name and the ID:

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. Open the sign-in page of your Hub in a private browser window. It shows a button for the provider. Click it, and sign in as a person who has an account on the Hub, or as a new person if sign-up is open.

The provider works immediately, without a restart of the Hub.

For Google, Apple, and OIDC, the Hub first reads `<issuer-url>/.well-known/openid-configuration`. So the Hub needs access to that address, also later.

### The four types

| `--type` | For | Default name | Default scopes | Trusts the email address |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | Yes |
| `google` | Google | `Google` | `openid profile email` | Yes |
| `apple` | Sign in with Apple | `Apple` | `openid name email` | Yes |
| `oidc` | Every other OpenID Connect provider, such as Okta, Keycloak, or Auth0 | You must set `--name` | `openid profile email` | You must set `--trust-email` |

You can add several providers of one type. Each one has its own ID, its own button, and its own callback address. If you set `--scopes`, keep the scope for the email address.

The Hub refuses a sign-in without a verified email address. An OpenID Connect provider must therefore send the claim `email_verified` with the value `true`, also with `--trust-email=false`. Not every company provider sends this claim, so check it first.

[`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add) lists every flag.

### Sign in with Apple

- **Use `--type apple`, not `oidc`.** Apple sends its answer as a form (`response_mode=form_post`), and only this type asks for that by default. For another provider that needs a form, add `--response-mode form_post`.
- **HTTPS is required.** The browser sends the cookie for this kind of answer only over HTTPS.
- **The client secret expires.** Apple uses a token (JWT) that you sign yourself with ES256, and it is valid for at most 6 months. Before it expires, [replace the secret](#replace-a-client-secret).

## Accounts and email addresses

`--trust-email` decides whether LeapMux believes the email address from the provider:

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| The person has an account with the same verified address | The Hub links the provider to that account, and signs the person in. | The Hub does not link the account. |
| The person is new, and sign-up is open | The person chooses a username. The address of the new account counts as verified. | The person chooses a username. If the Hub can send email, the person must confirm the address. |
| The person is new, and sign-up is closed | The Hub refuses the sign-in. | The Hub refuses the sign-in. |

{{< callout type="warning" >}}
Use `--trust-email=true` only for a provider that really checks email addresses, such as the one of your own company. With a provider that does not, or where everybody can create an organization, a stranger can enter the address of another person and get into that account.
{{< /callout >}}

A signed-in person cannot add a provider in Preferences. **Preferences → Account → Linked accounts** shows the links and can only remove them.

## Manage providers

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

A disabled provider has no button, and nobody can sign in with it. The links stay, so `enable` brings everything back.

### Replace a client secret

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

The new secret works immediately. The ID, the callback address, and all links stay.

### Change another value

You can change only the secret, and turn the provider on and off. For another value, such as the name, the scopes, or `--trust-email`, remove the provider and add it again. It then has a new ID, so also change the callback address at the provider.

### Remove a provider

{{< callout type="warning" >}}
This deletes every link between an account and the provider. A new provider with the same settings does not bring the links back.
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

The Hub refuses when a person has no other way to sign in. Give each of these people a password first, with [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password). With `--force`, the command removes the provider anyway, and these people are locked out until they recover their account or you reset their password.

## If something goes wrong

### The provider shows an error about the redirect address

The callback address at the provider differs from the one that the Hub sends. Compare the scheme, the host, the port, and the ID. `leapmux admin idp list` prints the ID.

If the address starts with `http://localhost`, the Hub does not know its public address. Set `public_url`, then try again:

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add` says "issuer validation failed"

The Hub cannot read the configuration of the provider. Check `--issuer-url`, and check that the Hub can reach this address:

```bash
curl https://login.example.com/.well-known/openid-configuration
```

For Google and Apple, leave out `--issuer-url`.

### The page says "sign-up is disabled; no existing account linked to this identity"

No account has the verified email address of this person, and sign-up is closed. Do one of these. For the last two, the provider needs `--trust-email=true`, and the Hub then links the account at the next sign-in.

- **For every new person:** Open sign-up with `leapmux admin settings set signup_enabled true`.
- **For one new person:** Create an account with `leapmux admin user create <username> --email <address> --email-verified`.
- **For an account without an email address,** such as the first administrator from `leapmux recover create-admin`: Add the address with `leapmux admin user update <user> --email <address> --email-verified true`.

### The page says that the provider did not return an email address

The scope for the email address is missing, or the provider does not report a verified address for this person. Keep `user:email` for GitHub, and `openid email` for the other types. An OpenID Connect provider must also send the claim `email_verified` with the value `true`.

### Sign in with Apple stopped after some months

The client secret expired. Sign a new token, and [replace the secret](#replace-a-client-secret).

### Every sign-in with a provider fails after a change of the encryption key

The running Hub does not know the new key. Restart the Hub. [Rotate the encryption key](/docs/security/encryption-and-data/#rotate-the-encryption-key) has the correct order.

## Related

- [Account and Connected Apps](/docs/preferences/account/) shows the sign-in from the side of the user.
- [Administer a Running Hub](/docs/self-hosting/admin-cli/) has the commands for accounts and settings.
- [App Authorization](/docs/self-hosting/app-authorization/) covers the other direction: programs that use an account of your Hub.
