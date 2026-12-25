---
title: "Compte et applications connectées"
description: "Connectez-vous à LeapMux, ajoutez une clé d’accès, changez de mot de passe ou d’adresse e-mail, récupérez un compte et contrôlez l’accès des applications."
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

Cette page explique comment vous connecter, comment protéger et récupérer votre compte, et comment contrôler les applications qui peuvent l’utiliser.

Un compte est privé. Personne d’autre ne peut ouvrir vos espaces de travail, vos agents ou vos terminaux, et vous ne pouvez pas les partager avec un autre compte.

## Le compte que vous utilisez {#which-account-you-use}

| Mode d’exécution de LeapMux | Votre compte | Authentification |
| --- | --- | --- |
| LeapMux Desktop en mode Solo | `solo`, qui existe dès le départ | Aucune authentification n’est nécessaire. |
| Un navigateur avec `leapmux up` | `solo`, qui existe dès le départ | Vous choisissez le mot de passe lors de la première visite. |
| Un Hub que quelqu’un gère pour une équipe | Votre propre compte | Vous utilisez un mot de passe, une clé d’accès ou un fournisseur comme GitHub. |

Un Hub est le serveur qui relie vos navigateurs à vos machines.

En mode Solo, **Preferences → Account** affiche uniquement **Password**, **Recovery Key** et **Sessions**. Les sections de cette page sur l’adresse e-mail, les clés d’accès et la récupération d’un compte concernent un Hub destiné à une équipe. Si vous oubliez le mot de passe du compte `solo`, consultez la page [Récupérer l’accès](/docs/self-hosting/recover/).

## Se connecter {#sign-in}

{{< screenshot src="login-page" alt="La page d’authentification avec le choix entre Password et Passkey, le champ Username, le champ Password et le bouton d’authentification" caption="La page d’authentification d’un Hub." >}}

1. Ouvrez l’adresse de votre Hub.
2. Choisissez **Password** ou **Passkey**. Lorsque votre Hub propose un fournisseur, comme GitHub ou Google, vous pouvez plutôt utiliser son bouton en haut de la page.
3. Avec un mot de passe, saisissez votre nom d’utilisateur et votre mot de passe, puis cliquez sur **Sign In**. Avec une clé d’accès, cliquez sur **Sign In with Passkey**, puis choisissez la clé d’accès dans votre navigateur. Vous n’avez alors pas besoin de nom d’utilisateur, car une clé d’accès appartient à un seul compte.

Dans LeapMux Desktop, cliquez sur **Sign In with Your Browser**. Votre navigateur web s’ouvre pour l’authentification, puis vous revenez à l’application.

Vous restez connecté tant que vous utilisez LeapMux au moins une fois tous les 7 jours. L’administrateur du Hub peut modifier cette durée. Vous pouvez aussi [déconnecter un autre appareil](#sign-out-another-device).

Pour vous déconnecter, cliquez sur le bouton **Menu** (☰) et choisissez **Log Out…**. LeapMux vous demande s’il doit aussi [supprimer vos données de ce navigateur](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out), ce qui est utile sur un ordinateur partagé. Un message non envoyé n’existe que dans ce navigateur : la suppression entraîne donc sa perte.

### Créer un compte {#create-an-account}

Le lien **Sign Up** apparaît sur la page d’authentification uniquement lorsque l’administrateur l’autorise. Sinon, demandez un compte à l’administrateur.

- **Nom d’utilisateur :** de 1 à 32 caractères. Utilisez les lettres de `a` à `z`, les chiffres de `0` à `9`, et des traits d’union simples entre ces caractères. Les noms `solo` et `admin` sont réservés.
- **Mot de passe :** de 8 à 128 caractères. Les espaces sont autorisés : une phrase convient donc bien. Les lettres hors ASCII, comme `é`, ne sont pas autorisées.

Lorsque le Hub peut envoyer des e-mails, il vous envoie un code de 6 caractères. Saisissez le code, ou cliquez sur le lien dans l’e-mail. Jusque-là, vous ne pouvez pas utiliser LeapMux. Le code fonctionne pendant 30 minutes et tolère 5 saisies erronées. Pour en obtenir un nouveau, cliquez sur **Resend Code** après une minute.

## Ajouter une clé d’accès {#add-a-passkey}

Une clé d’accès vous permet de vous connecter avec votre empreinte digitale, votre visage ou une clé de sécurité au lieu d’un mot de passe.

1. Ouvrez **Preferences → Account** dans votre navigateur web.
2. Sous **Passkeys**, cliquez sur **Add Passkey**.
3. Donnez un nom à la clé d’accès, comme `Work laptop`, puis cliquez sur **Continue**.
4. Suivez les instructions de votre navigateur. La nouvelle clé d’accès apparaît ensuite dans la liste.

Lorsque vous vous connectez, votre navigateur affiche le nom d’utilisateur à côté de chaque clé d’accès. S’il ne propose pas votre clé d’accès, consultez la section [Mon navigateur ne propose pas ma clé d’accès](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey).

Les clés d’accès fonctionnent uniquement dans un navigateur web, et uniquement lorsque l’adresse du Hub comporte un nom d’hôte et utilise HTTPS. Une adresse comme `https://192.168.1.20` ne permet pas d’utiliser des clés d’accès. `http://localhost` le permet. Dans LeapMux Desktop, cliquez sur **Open in Browser** pour continuer dans votre navigateur.

**Disable Passkey Sign-In** supprime toutes vos clés d’accès. Lorsque vous supprimez votre dernière clé d’accès et que vous n’avez pas de mot de passe, LeapMux vous demande d’abord de définir un mot de passe.

## Modifier votre mot de passe, votre adresse e-mail ou votre nom {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="La catégorie Account de Preferences. Un bandeau en haut indique que la session est vérifiée et comporte un bouton End Now. En dessous se trouvent les sections Profile et Email." caption="Preferences → Account sur un Hub avec authentification." >}}

Ouvrez **Preferences → Account**.

- **Profile :** modifiez votre nom d’utilisateur ou votre nom d’affichage, puis cliquez sur **Save Profile**.
- **Email :** saisissez la nouvelle adresse et cliquez sur **Change Email**. Lorsque le Hub peut envoyer des e-mails, votre ancienne adresse reste en place jusqu’à ce que vous confirmiez la nouvelle. L’adresse d’un administrateur change immédiatement : [confirmez-la](#confirm-your-email-address) donc ensuite.
- **Password :** saisissez le nouveau mot de passe et cliquez sur **Change Password**. Si votre compte n’a pas encore de mot de passe, le bouton est **Set Password**. Ce navigateur reste connecté. Tous vos autres navigateurs et toutes vos autres applications de bureau sont déconnectés, et chaque application connectée doit redemander l’accès.
- **Linked accounts :** consultez les fournisseurs avec lesquels vous vous connectez, et cliquez sur **Unlink** pour en retirer un. Vous ne pouvez pas retirer votre seul moyen de vous connecter : définissez donc d’abord un mot de passe. Vous ne pouvez pas ajouter de fournisseur ici.

LeapMux vous demande de confirmer votre identité avant une modification sensible. Il ne vous le redemande pas pendant {{< duration elevation-window >}}. Cliquez sur **End Now** en haut de la page pour mettre fin plus tôt à cette période, par exemple sur un ordinateur partagé. La page [Authentification et élévation de privilèges](/docs/security/authentication/) donne les règles exactes.

### Confirmer votre adresse e-mail {#confirm-your-email-address}

Vous ne pouvez récupérer votre compte qu’au moyen d’une adresse confirmée. **Preferences → Account** affiche `verified` ou `unverified` à côté de votre adresse. Lorsque `unverified` s’affiche et que le Hub peut envoyer des e-mails, confirmez l’adresse :

1. Dans LeapMux Desktop, cliquez sur **Open in Browser** sous l’adresse. Dans un navigateur web, passez à l’étape 2.
2. Cliquez sur **Resend Code**. Le Hub envoie un code à l’adresse.
3. Si **Enter the Code** s’affiche, cliquez dessus. Saisissez ensuite le code, puis cliquez sur **Verify**.

## Sauvegarder votre clé de récupération {#save-your-recovery-key}

Vos appareils chiffrent les titres de vos espaces de travail, et le Hub ne stocke que les titres chiffrés. Lorsque vous vous connectez à votre compte sur un nouvel appareil, celui-ci obtient auprès de l’un de vos Workers la clé des titres, qui permet de les lire. La clé de récupération (Recovery Key) est une copie de la clé des titres, à utiliser lorsqu’aucun Worker n’est disponible.

1. Ouvrez **Preferences → Account**.
2. Sous **Recovery Key**, cliquez sur **Download Recovery Key**. Votre navigateur enregistre le fichier `leapmux-recovery-key.txt`.
3. Conservez le fichier en lieu sûr, par exemple dans un gestionnaire de mots de passe. LeapMux ne peut pas le restaurer.

La clé de récupération ne donne accès qu’aux titres. Ce n’est pas un mot de passe : elle ne permet donc à personne de se connecter à votre compte, et elle ne permet pas non plus de [récupérer votre compte](#recover-your-account). En revanche, toute personne qui possède le fichier et les données du Hub peut lire vos titres.

**Download Recovery Key** est désactivé tant que votre compte n’a pas d’espace de travail. Ce bouton est aussi désactivé sur un appareil qui ne possède pas la clé des titres actuelle.

Lorsque vous supprimez un Worker et qu’il en reste un autre, l’un de vos appareils crée une [nouvelle clé des titres](/docs/self-hosting/managing-workers/#remove-a-worker), afin que le Worker supprimé ne puisse pas lire les nouveaux titres. Le navigateur avec lequel vous avez téléchargé la clé de récupération affiche alors un avis au-dessus des boutons. Téléchargez de nouveau la clé de récupération, et supprimez l’ancien fichier.

### Un appareil ne peut pas lire les titres {#a-device-cannot-read-the-titles}

Lorsqu’un appareil ne possède pas la clé des titres, la barre latérale affiche **Locked workspace** à la place du titre, ainsi qu’un avis au-dessus de la liste. Vous pouvez tout de même ouvrir ces espaces de travail et utiliser leurs onglets. Vous ne pouvez ni créer ni renommer un espace de travail sur cet appareil.

- **Démarrez l’un de vos Workers.** L’appareil obtient la clé des titres auprès de ce Worker, et les titres apparaissent.
- **Aucun Worker ne peut démarrer :** cliquez sur **Import Recovery Key…** dans l’avis. Copiez la ligne complète de votre fichier dans le champ, puis cliquez sur **Import**.
- **Vous avez aussi perdu la clé de récupération :** cliquez sur **Start Over…**. LeapMux crée une nouvelle clé des titres, et vous pouvez de nouveau créer et renommer des espaces de travail.

{{< callout type="warning" >}}
Après **Start Over**, vous ne pouvez plus lire les titres de vos espaces de travail existants, sauf si un Worker qui possède encore l’ancienne clé des titres se connecte de nouveau. Les espaces de travail et leurs onglets sont conservés, et vous pouvez renommer ces espaces de travail.
{{< /callout >}}

L’avis peut aussi indiquer que votre appareil possède une ancienne clé des titres. Dans ce cas, un autre appareil a créé une nouvelle clé des titres, par exemple après la suppression d’un Worker, ou vous avez importé une ancienne clé de récupération. Démarrez un Worker, ou importez votre clé de récupération actuelle.

En ligne de commande, `leapmux workspace recovery-key export --output <file>` écrit la clé de récupération dans un fichier, et `leapmux workspace recovery-key import <file>` lit ce fichier. `leapmux workspace recovery-key start-over --yes` a le même effet que **Start Over…**.

## Déconnecter un autre appareil {#sign-out-another-device}

Ouvrez **Preferences → Account**. **Sessions** affiche chaque navigateur et chaque LeapMux Desktop connecté à votre compte. Pour chacun, vous voyez la date de la dernière utilisation, celle de l’authentification, celle à laquelle la session prend fin si vous ne l’utilisez plus, et l’adresse depuis laquelle il s’est connecté. La mention **This session** indique la session que vous utilisez actuellement.

- **Sign Out** met fin à une seule session.
- **Sign Out All Others** met fin à toutes les sessions, sauf celle que vous utilisez. Vos applications connectées conservent leur accès.

Après votre confirmation, la session prend fin immédiatement. LeapMux ne demande pas votre mot de passe ici. Les agents de vos autres machines continuent de s’exécuter. En ligne de commande, `leapmux auth sessions` affiche la liste, et `leapmux auth revoke-session <session>` met fin à une session.

Une personne qui possède votre mot de passe, ou une clé d’accès sur cet appareil, peut se connecter de nouveau. Si un appareil a été volé, suivez les étapes de la page [Mettre fin à un accès](/docs/security/end-access/).

En mode Solo, la liste affiche les navigateurs et les téléphones qui se sont connectés par le réseau. LeapMux Desktop sur le même ordinateur ne figure pas dans la liste, car il ne nécessite aucune authentification.

## Récupérer votre compte {#recover-your-account}

Vous pouvez récupérer votre compte après avoir perdu votre mot de passe, votre clé d’accès ou votre fournisseur. Le Hub doit pouvoir envoyer des e-mails, et votre compte doit avoir une adresse avec la mention `verified` dans **Preferences → Account**. Si la mention est `unverified`, [confirmez l’adresse](#confirm-your-email-address) dès maintenant.

{{< callout type="warning" >}}
Une récupération supprime toutes vos clés d’accès, déconnecte tous vos navigateurs et met fin à l’accès de toutes les applications connectées. Si vous choisissez une nouvelle clé d’accès au lieu d’un nouveau mot de passe, la récupération supprime aussi votre ancien mot de passe. Les fournisseurs associés sont conservés.
{{< /callout >}}

1. Sur la page d’authentification, cliquez sur **Can't sign in?**.
2. Saisissez votre adresse e-mail ou votre nom d’utilisateur, puis cliquez sur **Send Recovery Link**.
3. Ouvrez le lien contenu dans l’e-mail dans un délai d’une heure. Le lien ne fonctionne qu’une seule fois.
4. Définissez un nouveau mot de passe, ou ajoutez une nouvelle clé d’accès.

La page affiche le même message lorsqu’aucun compte ne correspond : vérifiez donc l’orthographe si aucun e-mail n’arrive. Lorsque le lien **Can't sign in?** n’existe pas, ou que votre adresse n’est pas confirmée, demandez à l’administrateur de réinitialiser votre mot de passe.

## Applications connectées {#connected-apps}

Une application connectée est un programme qui peut utiliser votre compte sans votre mot de passe, comme la commande `leapmux` après `leapmux auth login`. Une application obtient uniquement les autorisations que vous accordez, y compris en mode Solo. LeapMux Desktop n’est pas une application connectée, car il s’authentifie comme un navigateur.

### Décider d’autoriser ou non une application {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="La page Authorize an unverified app? pour une application nommée Deploy Bot. Elle affiche un avertissement rouge, le compte, l’adresse de redirection de l’application et une liste d’autorisations avec des coches. Les boutons sont Deny et Allow." caption="Les autorisations cochées sont celles que l’application demande." >}}

Lorsqu’un programme demande l’accès, votre Hub affiche cette page dans le navigateur. Vérifiez trois points avant de cliquer sur **Allow**. Lorsque le programme vous donne un code à saisir, la page a pour titre « Authorize an app », et le bouton est **Authorize**.

1. **Êtes-vous à l’origine de cette demande ?** Si ce n’est pas le cas, cliquez sur **Deny**. Le titre « Authorize an unverified app? » signifie qu’aucun administrateur n’a vérifié l’application.
2. **Le compte est-il le vôtre ?** Vérifiez aussi que vous connaissez l’adresse de redirection de l’application.
3. **L’application a-t-elle besoin de ces autorisations ?** Celles du tableau ci-dessous donnent à une application le contrôle de vos machines.

| Autorisation | Ce que l’application peut faire |
| --- | --- |
| `terminal:write` | Ouvrir des terminaux et exécuter n’importe quelle commande. Cette autorisation inclut `terminal:read` et `worker:exec`. |
| `worker:exec` | Exécuter n’importe quel programme sans terminal. |
| `agent:write` | Envoyer des prompts à vos agents et répondre à leurs demandes d’approbation. Un agent peut alors exécuter des commandes pour l’application. |
| `file:write` | Créer et remplacer des fichiers. Cette autorisation inclut `file:read`. |
| `browser:write` | Agir dans vos onglets de navigateur et en prendre le contrôle. |
| `tunnel:open` | Accéder à n’importe quel service du réseau de votre machine. |

Une application dotée de l’autorisation `account:write` peut modifier votre profil et les paramètres de votre compte. Elle peut aussi changer votre mot de passe, mais uniquement lorsque vous confirmez cette action dans le navigateur. Consultez la section [Ce qu’une application ne peut jamais faire](/docs/security/authentication/#what-an-app-can-never-do).

Les autorisations qui commencent par `admin:` contrôlent l’ensemble du Hub. Seul un administrateur peut les accorder.

Lorsque votre adresse e-mail est confirmée, le Hub vous envoie un e-mail chaque fois qu’une application obtient un accès.

### Mettre fin à l’accès d’une application {#end-the-access-of-an-app}

Ouvrez **Preferences → Apps**. **Connected apps** affiche chaque application et, en dessous, les machines sur lesquelles elle s’exécute. Pour chaque machine, vous voyez un nom, les autorisations, la dernière utilisation et la date à laquelle vous l’avez ajoutée. La commande `leapmux` utilise comme nom celui du système d’exploitation, sauf si vous avez exécuté `leapmux auth login` avec `--device-name`. Lorsque deux machines portent le même nom, les dates permettent de les distinguer.

- **Revoke** met fin à l’accès depuis une seule machine. L’application continue de fonctionner sur vos autres machines.
- **Disconnect** met fin à l’accès de l’application depuis toutes les machines.

Une boîte de dialogue vous demande confirmation, puis l’accès prend fin immédiatement. LeapMux ne demande pas votre mot de passe ici. `leapmux auth credentials` affiche la même liste dans un terminal.

Si vous avez perdu un appareil, cela ne suffit pas, car son navigateur [reste connecté](#sign-out-another-device). La page [Mettre fin à un accès](/docs/security/end-access/) décrit les étapes à suivre pour un appareil volé.

### Enregistrer votre propre application {#register-your-own-app}

Vous enregistrez une application lorsque vous écrivez un programme qui demande à d’autres personnes l’accès à leur compte LeapMux. Un script que vous écrivez pour vous-même ne nécessite aucun enregistrement : utilisez la commande `leapmux`.

{{< screenshot src="preferences-apps" alt="La catégorie Apps de Preferences avec une liste vide d’applications connectées, et trois applications intégrées avec leurs autorisations sous App registrations" caption="Preferences → Apps, du point de vue d’un administrateur." >}}

1. Ouvrez **Preferences → Apps**.
2. Sous **App registrations**, cliquez sur **Register an App**.
3. Saisissez un nom, les adresses de redirection exactes que l’application peut utiliser et les autorisations qu’elle peut demander. Lorsqu’une autorisation en inclut une autre, le formulaire sélectionne les deux.
4. Choisissez le type de l’application. **Public** convient à un programme que les utilisateurs installent. **Confidential** convient à un serveur capable de garder un secret.
5. Cliquez sur **Register**. Pour une application Confidential, copiez le secret immédiatement. Le Hub ne peut pas l’afficher de nouveau.

Vous seul pouvez voir et utiliser l’application. Un administrateur peut enregistrer une application pour tous les utilisateurs du Hub.

Vous pouvez modifier les autorisations plus tard. LeapMux retire immédiatement une autorisation supprimée, et il redemande l’accord de chaque utilisateur avant d’en accorder une nouvelle. **Retire** met l’application hors service et met fin à tous ses accès.

La page [Créer une application qui utilise LeapMux](/docs/guides/build-an-app/) présente la suite, à commencer par le premier appel au Hub.

## Pages associées {#related}

- La page [Utiliser la ligne de commande](/docs/cli/cli-guide/) explique comment vous connecter depuis un terminal.
- La page [Authentification et élévation de privilèges](/docs/security/authentication/) explique combien de temps vous restez connecté.
- La page [Autorisation des applications](/docs/self-hosting/app-authorization/) explique aux administrateurs les règles relatives aux applications.
