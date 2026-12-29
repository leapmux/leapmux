---
title: "Résoudre les problèmes d’authentification et de données"
description: "Mot de passe refusé, clé d’accès inopérante, échec d’un fournisseur d’identité, application sans accès, espaces de travail perdus ou Hub qui ne démarre pas."
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

Cette page vous aide lorsque vous ne pouvez pas vous connecter à votre compte, lorsqu’une application perd son accès ou lorsque des données sont absentes. Certaines solutions nécessitent l’intervention de l’administrateur du Hub. L’administrateur exécute les commandes `leapmux admin` sur n’importe quel ordinateur, comme l’indique la page [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/).

## Le Hub refuse mon mot de passe {#the-hub-refuses-my-password}

Le message est `invalid credentials`. Le Hub ne précise pas si c’est le nom d’utilisateur ou le mot de passe qui est incorrect.

1. Vérifiez le nom d’utilisateur. Il ne contient que des lettres minuscules, des chiffres et des traits d’union. Si vous vous êtes toujours connecté avec une clé d’accès ou un fournisseur d’identité, votre compte n’a peut-être pas de mot de passe. Connectez-vous de la même façon qu’auparavant.
2. Si la page affiche **Can't sign in?**, cliquez sur ce lien pour [récupérer votre compte](/docs/preferences/account/#recover-your-account) par e-mail.
3. Sinon, demandez un nouveau mot de passe à l’administrateur. L’administrateur exécute `leapmux admin user reset-password <user>`. Cette commande vous déconnecte partout et supprime vos clés d’accès.

Si le message est `too many attempts`, attendez pendant la durée indiquée.

Si aucun administrateur ne peut se connecter à son compte, utilisez [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password) sur l’hôte du Hub. Il n’est pas nécessaire d’arrêter le Hub.

## Je me connecte à mon compte, et la page d’authentification réapparaît {#after-i-sign-in-the-sign-in-page-appears-again}

Le paramètre `secure_cookies` est activé, mais vous avez ouvert le Hub avec `http://`. Le navigateur refuse le cookie. Ouvrez le Hub avec `https://`. S’il ne dispose pas de HTTPS, configurez un [proxy inverse](/docs/self-hosting/reverse-proxy/).

## LeapMux me demande de créer le premier administrateur {#leapmux-asks-me-to-create-the-first-administrator}

La page « Welcome to LeapMux » signifie que le Hub ne comporte aucun compte.

- **Le Hub est nouveau :** remplissez le formulaire. Ce compte est celui de l’administrateur : créez-le donc avant que d’autres personnes puissent accéder au Hub.
- **Le Hub comportait déjà des comptes :** il a démarré avec un répertoire de données vide. Ne créez pas de compte. Consultez la section [Mes espaces de travail et mes comptes ont disparu après un redémarrage](#my-workspaces-and-accounts-are-gone-after-a-restart).

## Je ne peux pas créer de compte {#i-cannot-create-an-account}

La page d’authentification ne comporte pas de lien **Sign Up**, ou la page affiche « Sign-up disabled ». L’inscription est désactivée par défaut. L’administrateur effectue l’une de ces opérations :

- Créer un compte pour vous : `leapmux admin user create <username>`.
- Ouvrir l’inscription à tout le monde : `leapmux admin settings set signup_enabled true`.

## LeapMux affiche uniquement « Verify Your Email » {#leapmux-shows-only-verify-your-email}

Le Hub envoie des e-mails : vous devez donc confirmer votre adresse avant de pouvoir utiliser LeapMux.

1. Recherchez l’e-mail, y compris dans le dossier des courriers indésirables. Le code est valable 30 minutes et permet 5 tentatives.
2. Saisissez le code, ou cliquez sur le lien contenu dans l’e-mail.
3. Si l’e-mail n’arrive pas, cliquez sur **Resend Code** au bout d’une minute. S’il n’arrive toujours pas, prévenez l’administrateur. Les paramètres d’e-mail du Hub sont peut-être incorrects.

L’administrateur peut aussi confirmer l’adresse : `leapmux admin user update <user> --email-verified true`.

## L’option de clé d’accès est absente ou désactivée {#the-passkey-option-is-missing-or-disabled}

| Ce que vous voyez | Raison | Solution |
| --- | --- | --- |
| **Passkey** est désactivé et mentionne une page sécurisée | L’adresse commence par `http://`. | Ouvrez le Hub avec `https://`, ou à l’adresse `http://localhost`. |
| **Passkey** est absent, ou le message est `origin is not allowed for passkey ceremonies` | Vous avez ouvert le Hub à une autre adresse que celle de `public_url`. | Ouvrez le Hub à cette adresse. Si le paramètre est incorrect, l’administrateur le corrige : `leapmux admin settings set public_url https://hub.example.com`. |
| **Passkey** est absent, et l’adresse est une adresse IP | Les clés d’accès nécessitent un nom d’hôte, et `127.0.0.1` est aussi une adresse IP. | Attribuez un nom d’hôte au Hub. Sur votre propre ordinateur, utilisez `http://localhost:<port>`. |
| **Passkey** est absent dans LeapMux Desktop | L’application de bureau ne peut pas utiliser de clés d’accès. | Cliquez sur **Sign In with Your Browser**. |
| **Passkey** est absent en mode Solo | Le mode Solo ne propose qu’un mot de passe. | Utilisez le mot de passe. |

## Mon navigateur ne propose pas ma clé d’accès {#my-browser-does-not-offer-my-passkey}

Vous cliquez sur **Sign In with Passkey**, mais votre navigateur n’affiche aucune clé d’accès pour le Hub, ou n’affiche pas celle de votre compte.

- **La clé d’accès se trouve sur un autre appareil.** Dans la fenêtre de votre navigateur, choisissez un autre appareil, comme votre téléphone ou votre clé de sécurité.
- **La clé d’accès a été créée sur cet appareil ou sur cette clé de sécurité.** Il peut s’agir d’une clé d’accès que le navigateur ne trouve qu’après la saisie d’un nom d’utilisateur, et LeapMux n’en demande pas. [Créez-la de nouveau](#create-a-passkey-again).

Si vous n’avez aucun autre moyen de vous connecter, utilisez **Can't sign in?** sur la page d’authentification, ou demandez à l’administrateur de réinitialiser votre mot de passe. Ces deux solutions suppriment vos clés d’accès.

### Créer de nouveau une clé d’accès {#create-a-passkey-again}

1. Connectez-vous d’une autre façon, par exemple avec votre mot de passe.
2. Ouvrez **Preferences → Account**. Sous **Passkeys**, cliquez sur **Remove** à côté de l’ancienne clé d’accès. S’il s’agit de votre seule clé d’accès et que vous n’avez pas de mot de passe, LeapMux vous demande à cette étape de définir un nouveau mot de passe.
3. Cliquez sur **Add Passkey**, puis suivez les instructions de votre navigateur.

Si vous omettez l’étape 2, LeapMux affiche « This device or security key already has a passkey for your account ».

Lorsque LeapMux affiche « This device or security key cannot create the passkey », l’appareil ne peut pas stocker de clé d’accès, ou il ne demande ni code PIN, ni empreinte digitale, ni reconnaissance faciale. Définissez un code PIN pour la clé de sécurité, ou utilisez un autre appareil.

## Ma clé d’accès ne fonctionne plus {#my-passkey-does-not-work-any-more}

Si le message est `the Hub did not accept this passkey`, commencez par réessayer. Le Hub vous accorde cinq minutes pour choisir la clé d’accès. Si le message réapparaît, votre compte ne possède plus cette clé d’accès. Supprimez-la dans le gestionnaire de clés d’accès de votre navigateur ou de votre appareil, afin que le navigateur ne la propose plus.

La récupération du compte et la réinitialisation du mot de passe par un administrateur suppriment toutes les clés d’accès. Connectez-vous avec le nouveau mot de passe, puis [ajoutez de nouveau la clé d’accès](/docs/preferences/account/#add-a-passkey).

Si vous avez perdu l’appareil qui contient votre unique clé d’accès, utilisez **Can't sign in?** sur la page d’authentification, ou demandez à l’administrateur de réinitialiser votre mot de passe.

## L’authentification avec GitHub, Google ou un autre fournisseur échoue {#a-sign-in-with-github-google-or-another-provider-fails}

| Ce que vous voyez | Solution |
| --- | --- |
| Le bouton du fournisseur est absent | L’administrateur consulte la liste qu’affiche `leapmux admin idp list`. Le fournisseur est peut-être désactivé, ou personne ne l’a ajouté. |
| `sign-up is disabled; no existing account linked to this identity` | Vous n’avez aucun compte associé à cette identité. L’administrateur [en crée ou en associe un](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong). |
| `invalid or expired signup token` sur **Complete Sign Up** | Vous disposez de cinq minutes pour choisir un nom d’utilisateur. Recommencez depuis la page d’authentification. |
| `a different browser started this sign-in` | Terminez l’authentification dans le navigateur où vous l’avez commencée. |
| Une page d’erreur du fournisseur concernant l’adresse de redirection | L’administrateur corrige [l’adresse de rappel (callback)](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address). |

Un redémarrage du Hub met fin à toutes les authentifications inachevées. Recommencez depuis la page d’authentification.

## LeapMux me demande sans cesse de confirmer mon identité {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMux demande cette confirmation avant une action sensible, et une réponse reste valable {{< duration elevation-window >}}. S’il n’accepte aucune réponse, votre compte ne dispose d’aucun moyen de confirmer votre identité.

- **« This account has nothing to verify with yet » :** déconnectez-vous, puis reconnectez-vous à votre compte. Dans un délai de {{< duration fresh-authentication-window >}}, ouvrez **Preferences → Account** et définissez un mot de passe. Votre adresse e-mail doit être vérifiée, ou un fournisseur d’identité doit être associé à votre compte.
- **« Your passkey is the only thing this account can verify with » :** la page que vous avez ouverte ne peut pas utiliser de clés d’accès. Suivez les indications du tableau de la section [L’option de clé d’accès est absente ou désactivée](#the-passkey-option-is-missing-or-disabled). Un fournisseur d’identité associé n’est d’aucune aide tant que vous possédez une clé d’accès.

## `leapmux auth login` ouvre une page qui ne se charge pas {#leapmux-auth-login-opens-a-page-that-does-not-load}

Le navigateur de cet ordinateur doit pouvoir accéder à l’adresse que vous avez indiquée avec `--hub`. Ouvrez cette adresse dans le navigateur. Si la page ne s’y charge pas non plus, vérifiez l’adresse et votre VPN.

Si l’ordinateur n’a pas de navigateur, connectez-vous à l’aide d’un code, que vous saisissez dans un navigateur sur un autre appareil :

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

Si l’adresse affichée pour la page de saisie du code est incorrecte, par exemple `http://localhost:4327/oauth/device`, le Hub ne connaît pas son adresse publique. L’administrateur la corrige, ce qui aide aussi les autres applications qui ne trouvent pas le Hub :

```bash
leapmux admin settings set public_url https://hub.example.com
```

## Une application ou une commande n’a pas l’autorisation nécessaire {#an-app-or-a-command-has-no-permission}

Le message est `this app was not granted the ... permission` ou `permission_denied`.

**Pour la commande `leapmux`,** connectez-vous de nouveau et indiquez toutes les autorisations dont vous avez besoin. La nouvelle authentification remplace l’ancienne : indiquez donc aussi les autorisations que vous aviez déjà. `leapmux auth status` les affiche.

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**Pour une autre application,** consultez ses autorisations dans **Preferences → Apps → Connected apps**. Recommencez ensuite l’authentification de l’application et accordez l’autorisation manquante.

- Une autorisation qui commence par `admin:` n’a aucun effet pour un compte qui n’est pas administrateur.
- `the application owner disabled identity verification for this credential` signifie que cette application n’a pas le droit d’effectuer des actions sensibles. Le propriétaire de l’application peut [lui accorder ce droit](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation). Dans le cas d’une application disponible sur tout le Hub, il s’agit d’un administrateur.
- `this credential cannot verify your identity` signifie qu’une application, un jeton destiné à un script ou un onglet n’a pas le droit d’effectuer cette action. Effectuez-la dans votre navigateur, ou dans un terminal en dehors de LeapMux après `leapmux auth login`.
- Une commande exécutée dans un onglet de LeapMux [dispose de moins de droits](/docs/cli/inside-a-tab/) que la même commande dans votre propre terminal.

## Une application a perdu son accès (`invalid_grant`) {#an-app-lost-its-access-invalid_grant}

Autorisez de nouveau l’application. Le texte qui suit `invalid_grant` vous indique la raison :

| Texte | Raison |
| --- | --- |
| `token revoked` | Quelqu’un a déconnecté l’application, un administrateur l’a mise hors service, le mot de passe du compte a changé, ou l’application n’a pas renouvelé son accès pendant {{< duration refresh-token >}}. |
| `refresh reuse detected; token revoked` | Deux programmes ont utilisé les mêmes identifiants, par exemple un fichier d’identifiants copié. Si vous ne l’avez pas copié, quelqu’un d’autre l’a fait. Authentifiez-vous séparément sur chaque ordinateur. |
| `this credential reached its maximum lifetime` | L’accès existe depuis {{< duration absolute-cap >}}. |
| `code expired or already consumed` | L’authentification a duré plus de {{< duration authorization-code-ttl >}}, ou un programme a utilisé le code deux fois. |

## Une application ne peut pas s’enregistrer elle-même (`403`) {#an-app-cannot-register-itself-403}

`/oauth/register` répond `403`, car le Hub ne permet pas aux programmes de s’enregistrer eux-mêmes. [Enregistrez l’application vous-même](/docs/preferences/account/#register-your-own-app), ou demandez à l’administrateur de [permettre aux applications de s’enregistrer elles-mêmes](/docs/self-hosting/app-authorization/#let-apps-register-themselves).

## Mes espaces de travail et mes comptes ont disparu après un redémarrage {#my-workspaces-and-accounts-are-gone-after-a-restart}

Le Hub a démarré avec un autre répertoire de données, ou un conteneur a perdu ses données. Souvent, les anciennes données existent toujours.

1. Arrêtez le Hub et ne créez pas de comptes dans le Hub vide.
2. Trouvez le répertoire de données que le Hub utilise actuellement. `leapmux daemon hub status` affiche des commandes qui contiennent ce répertoire après `--data-dir`. Pour un conteneur, `docker inspect <container>` affiche les volumes.
3. Démarrez de nouveau le Hub avec l’ancien répertoire : le même `--data-dir`, le même fichier de configuration ou le même volume.

Un conteneur ne conserve ses données que sur un volume. La page [Exécuter dans un conteneur](/docs/self-hosting/containers/) indique quels chemins en nécessitent un. Les conversations et les terminaux se trouvent sur le Worker : un Worker dans un conteneur a donc aussi besoin d’un volume.

## Le Hub ne démarre pas après une restauration {#the-hub-does-not-start-after-a-restore}

Le journal du Hub indique la raison :

- `encryption key file ... is missing, but the database already contains encrypted data` : le fichier `encryption.key` n’est pas à sa place.
- `verify keyring: ...` : le fichier `encryption.key` ne correspond pas à cette base de données.
- `another Hub is already running` : la sauvegarde date de moins de 30 secondes. Patientez, puis démarrez de nouveau le Hub.

Pour les deux premiers messages, restaurez le bon fichier de clés. Le Hub n’a pas modifié les données chiffrées.

1. Récupérez `encryption.key` dans la même sauvegarde que la base de données.
2. Placez ce fichier dans le répertoire de données du Hub, ou à l’emplacement indiqué par `encryption_key_path`. En mode Solo, il s’agit du répertoire `hub/` à l’intérieur du répertoire de données.
3. Démarrez le Hub.

**S’il n’existe aucune copie de la clé,** personne ne peut lire les données chiffrées de cette base de données, et le Hub ne démarre pas avec cette base. Déplacez l’ancienne base de données et démarrez le Hub avec une base vide. Créez de nouveau les comptes. Pour chaque Worker, arrêtez-le, supprimez `credentials.json` dans son répertoire de données et [enregistrez-le de nouveau](/docs/machines/outbound-worker/). Les anciens espaces de travail et les anciens onglets ne réapparaissent pas, pas plus que la mémoire partagée des anciens comptes. Un utilisateur qui possède [un fichier exporté de la mémoire](/docs/workspace/shared-memory/#keep-a-backup) peut l’importer.

## Le stockage local du navigateur ou de l’application est corrompu {#local-browser-or-app-storage-is-corrupted}

Lorsque le stockage local IndexedDB est corrompu, les paramètres propres à cet appareil, les brouillons ou le contenu mis en cache peuvent ne plus se charger. Vos espaces de travail du Hub, vos agents en cours d’exécution et vos terminaux restent intacts.

Cette opération supprime les données uniquement locales de tous les comptes présents dans ce navigateur ou dans LeapMux Desktop, notamment les brouillons de messages non envoyés, les brouillons d’onglets, l’historique des onglets fermés, les paramètres personnalisés sur cet appareil, la disposition de la barre latérale et les associations d’utilisation entre Workers. Le titre d’un nouvel espace de travail est perdu lui aussi si aucun Worker ne l’a encore. LeapMux relit les autres titres depuis vos Workers.

1. Cliquez sur le bouton **Menu** (☰) et choisissez **Troubleshooting…** (sous macOS dans LeapMux Desktop, vous pouvez aussi ouvrir **LeapMux Desktop → Troubleshooting…**).
2. Laissez **Also delete trusted Worker keys** décoché, sauf si le stockage des clés de Workers de confiance est lui-même endommagé. Cocher cette option supprime les clés de Workers de confiance, ce qui amène LeapMux à faire de nouveau confiance à chaque Worker lors du premier contact.
3. Cliquez sur **Reset Local Storage**, puis cliquez de nouveau pour confirmer.

LeapMux supprime ses bases de données IndexedDB locales et recharge la fenêtre. Si un autre onglet ou une autre fenêtre bloque la suppression, fermez les autres onglets LeapMux et réessayez.

## Pages associées {#related}

- La page [Compte et applications connectées](/docs/preferences/account/) présente la procédure normale pour chacune de ces tâches.
- La page [Récupérer l’accès](/docs/self-hosting/recover/) décrit une procédure qui fonctionne sans authentification.
- La page [Chiffrement et données](/docs/security/encryption-and-data/) explique le rôle de `encryption.key`.
- La page [Dépannage](/docs/troubleshooting/) présente les autres symptômes et indique comment signaler un problème.
