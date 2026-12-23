---
title: "Fournisseurs d’identité"
description: "Permettez l’authentification sur votre Hub LeapMux avec GitHub, Google, Apple ou un compte d’entreprise (OpenID Connect), et maintenez le secret client à jour."
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

Cette page indique comment ajouter un fournisseur, comme GitHub ou le compte de votre entreprise, afin que les utilisateurs se connectent à votre Hub sans mot de passe LeapMux. Le mode Solo comporte un seul compte et aucun fournisseur.

## Avant de commencer {#before-you-start}

- Le Hub a une adresse HTTPS, et le paramètre `public_url` contient cette adresse. Le fournisseur y renvoie les utilisateurs. Consultez la page [Proxy inverse](/docs/self-hosting/reverse-proxy/).
- Vous êtes administrateur, et votre commande `leapmux` est [authentifiée avec des autorisations d’administrateur](/docs/self-hosting/admin-cli/#sign-in). Vous avez besoin de `admin:settings`. Les préférences ne comportent aucune page pour les fournisseurs.
- Vous pouvez enregistrer une application auprès du fournisseur.

**Décidez qui peut créer un compte.** Par défaut, une personne a besoin d’un compte qui existe déjà. Si toute personne qui a un compte chez le fournisseur doit pouvoir obtenir un nouveau compte, ouvrez l’inscription :

```bash
leapmux admin settings set signup_enabled true
```

Lorsque l’inscription est fermée, un fournisseur ne fonctionne que pour les personnes qui ont déjà un compte avec la même adresse e-mail vérifiée. Consultez la section [Comptes et adresses e-mail](#accounts-and-email-addresses).

## Ajouter un fournisseur {#add-a-provider}

Le fournisseur a besoin de l’adresse de rappel (callback) de LeapMux, et cette adresse contient un ID que LeapMux crée. Vous créez donc d’abord l’application avec une adresse de rappel provisoire, puis vous la corrigez à la fin.

1. Enregistrez une application auprès du fournisseur. Choisissez une application web. Si le formulaire exige une adresse de rappel, saisissez `https://hub.example.com/` pour l’instant.
2. Copiez l’ID client et le secret client depuis le site du fournisseur.
3. Ajoutez le fournisseur à votre Hub avec la commande qui correspond à son type. Remplacez les valeurs.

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
{{< tab name="Compte d’entreprise (OIDC)" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. Copiez l’ID que la commande affiche.
5. Chez le fournisseur, définissez l’adresse de rappel sur cette valeur, avec votre nom d’hôte et l’ID :

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. Ouvrez la page d’authentification de votre Hub dans une fenêtre de navigation privée. Elle affiche un bouton pour le fournisseur. Cliquez dessus, et connectez-vous avec l’identité d’une personne qui a un compte sur le Hub, ou d’une nouvelle personne si l’inscription est ouverte.

Le fournisseur fonctionne immédiatement, sans redémarrage du Hub.

Pour Google, Apple et OIDC, le Hub lit d’abord `<issuer-url>/.well-known/openid-configuration`. Le Hub doit donc avoir accès à cette adresse, y compris par la suite.

### Les quatre types {#the-four-types}

| `--type` | Destiné à | Nom par défaut | Scopes par défaut | Fait confiance à l’adresse e-mail |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | Oui |
| `google` | Google | `Google` | `openid profile email` | Oui |
| `apple` | Connexion avec Apple | `Apple` | `openid name email` | Oui |
| `oidc` | Tout autre fournisseur OpenID Connect, comme Okta, Keycloak ou Auth0 | Vous devez définir `--name` | `openid profile email` | Vous devez définir `--trust-email` |

Vous pouvez ajouter plusieurs fournisseurs d’un même type. Chacun a son propre ID, son propre bouton et sa propre adresse de rappel. Si vous définissez `--scopes`, conservez le scope de l’adresse e-mail.

Le Hub refuse les authentifications sans adresse e-mail vérifiée. Un fournisseur OpenID Connect doit donc envoyer la revendication (claim) `email_verified` avec la valeur `true`, même avec `--trust-email=false`. Les fournisseurs d’entreprise n’envoient pas tous cette revendication : vérifiez-le d’abord.

La page [`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add) répertorie toutes les options.

### Connexion avec Apple {#sign-in-with-apple}

- **Utilisez `--type apple`, et non `oidc`.** Apple envoie sa réponse sous forme de formulaire (`response_mode=form_post`), et seul ce type la demande ainsi par défaut. Pour un autre fournisseur qui a besoin d’un formulaire, ajoutez `--response-mode form_post`.
- **HTTPS est obligatoire.** Le navigateur n’envoie le cookie associé à ce type de réponse que par HTTPS.
- **Le secret client expire.** Apple utilise un jeton (JWT) que vous signez vous-même avec ES256, et qui est valide pendant 6 mois au maximum. Avant son expiration, [remplacez le secret](#replace-a-client-secret).

## Comptes et adresses e-mail {#accounts-and-email-addresses}

`--trust-email` détermine si LeapMux fait confiance à l’adresse e-mail transmise par le fournisseur :

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| La personne a un compte avec la même adresse vérifiée | Le Hub associe le fournisseur à ce compte, et connecte la personne. | Le Hub n’associe pas le compte. |
| La personne est nouvelle, et l’inscription est ouverte | La personne choisit un nom d’utilisateur. L’adresse du nouveau compte est considérée comme vérifiée. | La personne choisit un nom d’utilisateur. Si le Hub peut envoyer des e-mails, la personne doit confirmer l’adresse. |
| La personne est nouvelle, et l’inscription est fermée | Le Hub refuse l’authentification. | Le Hub refuse l’authentification. |

{{< callout type="warning" >}}
N’utilisez `--trust-email=true` que pour un fournisseur qui vérifie réellement les adresses e-mail, comme celui de votre propre entreprise. Avec un fournisseur qui ne les vérifie pas, ou chez lequel tout le monde peut créer une organisation, un inconnu peut saisir l’adresse d’une autre personne et accéder au compte de celle-ci.
{{< /callout >}}

Une personne connectée à son compte ne peut pas ajouter de fournisseur dans les préférences. **Preferences → Account → Linked accounts** affiche les associations et permet uniquement de les supprimer.

## Gérer les fournisseurs {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

Un fournisseur désactivé n’a pas de bouton, et personne ne peut l’utiliser pour se connecter. Les associations sont conservées : `enable` rétablit donc l’ensemble.

### Remplacer un secret client {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

Le nouveau secret fonctionne immédiatement. L’ID, l’adresse de rappel et toutes les associations sont conservés.

### Modifier une autre valeur {#change-another-value}

Vous pouvez uniquement modifier le secret, et activer ou désactiver le fournisseur. Pour une autre valeur, comme le nom, les scopes ou `--trust-email`, supprimez le fournisseur et ajoutez-le de nouveau. Il reçoit alors un nouvel ID : modifiez donc aussi l’adresse de rappel chez le fournisseur.

### Supprimer un fournisseur {#remove-a-provider}

{{< callout type="warning" >}}
Cette opération supprime toutes les associations entre un compte et le fournisseur. Un nouveau fournisseur avec les mêmes paramètres ne rétablit pas ces associations.
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

Le Hub refuse l’opération lorsqu’une personne n’a aucun autre moyen de se connecter. Attribuez d’abord un mot de passe à chacune de ces personnes, avec [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password). Avec `--force`, la commande supprime tout de même le fournisseur, et ces personnes n’ont plus accès à leur compte jusqu’à ce qu’elles le récupèrent ou que vous réinitialisiez leur mot de passe.

## En cas de problème {#if-something-goes-wrong}

### Le fournisseur affiche une erreur à propos de l’adresse de redirection {#the-provider-shows-an-error-about-the-redirect-address}

L’adresse de rappel définie chez le fournisseur diffère de celle que le Hub envoie. Comparez le schéma, l’hôte, le port et l’ID. `leapmux admin idp list` affiche l’ID.

Si l’adresse commence par `http://localhost`, le Hub ne connaît pas son adresse publique. Définissez `public_url`, puis réessayez :

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add` affiche « issuer validation failed » {#add-says-issuer-validation-failed}

Le Hub ne peut pas lire la configuration du fournisseur. Vérifiez `--issuer-url`, et vérifiez que le Hub peut accéder à cette adresse :

```bash
curl https://login.example.com/.well-known/openid-configuration
```

Pour Google et Apple, omettez `--issuer-url`.

### La page affiche « sign-up is disabled; no existing account linked to this identity » {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

Aucun compte ne possède l’adresse e-mail vérifiée de cette personne, et l’inscription est fermée. Choisissez l’une des solutions suivantes. Pour les deux dernières, le fournisseur doit être configuré avec `--trust-email=true`, et le Hub associe alors le compte à la prochaine authentification.

- **Pour toute nouvelle personne :** ouvrez l’inscription avec `leapmux admin settings set signup_enabled true`.
- **Pour une seule nouvelle personne :** créez un compte avec `leapmux admin user create <username> --email <address> --email-verified`.
- **Pour un compte sans adresse e-mail,** comme celui du premier administrateur créé par `leapmux recover create-admin` : ajoutez l’adresse avec `leapmux admin user update <user> --email <address> --email-verified true`.

### La page indique que le fournisseur n’a pas renvoyé d’adresse e-mail {#the-page-says-that-the-provider-did-not-return-an-email-address}

Le scope de l’adresse e-mail est absent, ou le fournisseur ne transmet pas d’adresse vérifiée pour cette personne. Conservez `user:email` pour GitHub, et `openid email` pour les autres types. Un fournisseur OpenID Connect doit aussi envoyer la revendication `email_verified` avec la valeur `true`.

### La connexion avec Apple ne fonctionne plus après quelques mois {#sign-in-with-apple-stopped-after-some-months}

Le secret client a expiré. Signez un nouveau jeton, puis [remplacez le secret](#replace-a-client-secret).

### Toute authentification avec un fournisseur échoue après un changement de la clé de chiffrement {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

Le Hub en cours d’exécution ne connaît pas la nouvelle clé. Redémarrez le Hub. La section [Renouveler la clé de chiffrement](/docs/security/encryption-and-data/#rotate-the-encryption-key) indique l’ordre correct.

## Pages associées {#related}

- La page [Compte et applications connectées](/docs/preferences/account/) présente l’authentification du point de vue de l’utilisateur.
- La page [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/) contient les commandes relatives aux comptes et aux paramètres.
- La page [Autorisation des applications](/docs/self-hosting/app-authorization/) traite du cas inverse : les programmes qui utilisent un compte de votre Hub.
