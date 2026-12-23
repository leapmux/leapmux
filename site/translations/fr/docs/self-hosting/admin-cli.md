---
title: "Administrer un Hub en cours d’exécution"
description: "Administrez un Hub LeapMux avec leapmux admin : paramètres, comptes, réinitialisation d’un mot de passe, fin d’un accès et jeton pour un script."
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

Cette page présente les tâches courantes d’un administrateur. Elles utilisent toutes `leapmux admin`, qui agit sur un Hub en cours d’exécution depuis n’importe quel ordinateur.

L’application propose une partie de ces tâches : **Preferences → Administration** permet de modifier les paramètres du Hub et ses [applications disponibles sur tout le Hub](/docs/self-hosting/app-authorization/). Les comptes, les sessions, les Workers d’autres personnes, les jetons et les fournisseurs d’identité nécessitent les commandes de cette page.

Si le Hub ne démarre pas ou si aucun administrateur ne peut se connecter à son compte, consultez plutôt la page [Récupérer l’accès](/docs/self-hosting/recover/). Pour créer le premier administrateur d’un nouveau Hub, consultez la section [Créer le premier administrateur](/docs/self-hosting/recover/#create-the-first-administrator).

## Se connecter {#sign-in}

Ignorez cette section sur l’ordinateur qui exécute LeapMux en mode Solo. Les commandes n’y nécessitent aucune authentification.

{{< callout type="warning" >}}
Lorsque vous vous authentifiez de nouveau, les nouveaux identifiants remplacent ceux qui sont enregistrés pour le même Hub, ainsi que leurs autorisations. Si vous vous connectez avec les seules autorisations `admin:`, vos autres commandes `leapmux` cessent de fonctionner. Conservez donc les identifiants d’administrateur dans un dossier distinct, comme indiqué ici.
{{< /callout >}}

1. Dans un shell situé hors de LeapMux, créez une deuxième commande, avec ses propres paramètres et sa propre authentification. Pour conserver cette commande, ajoutez la ligne au fichier de démarrage de votre shell :

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. Connectez-vous avec les autorisations dont vous avez besoin. Votre navigateur web s’ouvre pour que vous confirmiez l’opération :

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. Vérifiez le résultat :

   ```bash
   leapmux-admin admin user list
   ```

   La première commande d’administration ouvre de nouveau votre navigateur, car l’administration nécessite une [élévation de privilèges](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Dans le navigateur, cliquez sur **Verify**. La commande affiche ensuite la liste des comptes.

Sur un ordinateur sans navigateur web, ajoutez `--device-code` à l’étape 2. La commande affiche alors une adresse et un code à utiliser dans le navigateur d’un autre appareil.

La suite de cette page utilise `leapmux admin`. Si vous avez créé la deuxième commande, utilisez `leapmux-admin admin`.

`leapmux admin` refuse de s’exécuter dans un onglet de LeapMux, afin qu’un agent n’administre pas le Hub par accident. N’enregistrez pas d’identifiants d’administrateur sous un compte qui exécute des agents, car un agent peut lire les fichiers de ce compte.

## Modifier un paramètre {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

Un paramètre qui comporte plusieurs champs s’écrit en JSON. `set` ne modifie que les champs que vous indiquez :

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

Définissez un secret avec `set-secret`. Le Hub le chiffre, et aucune commande ne l’affiche ensuite :

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` rétablit la valeur par défaut. La réponse de chaque commande indique si la modification prend effet immédiatement (`hot`) ou après un redémarrage (`restart`). La page [Référence de configuration](/docs/self-hosting/configuration-reference/) répertorie toutes les clés.

## Créer un compte {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

La commande demande un mot de passe. Communiquez-le à la personne concernée, et demandez-lui de le modifier sous **Preferences → Account**.

- Si le Hub envoie des e-mails, ajoutez `--email-verified` lorsque vous savez que l’adresse est correcte. Sinon, la personne doit la confirmer lors de sa première connexion à son compte.
- Pour créer un autre administrateur, ajoutez `--admin`.

Au lieu d’utiliser ce mot de passe, les utilisateurs peuvent aussi se connecter avec un [fournisseur d’identité](/docs/self-hosting/sign-in-providers/), comme GitHub.

## Modifier un compte {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Un Hub conserve toujours au moins un administrateur. Il refuse de retirer ses droits au dernier. Pour retirer vos propres droits d’administrateur, ajoutez `--force`.

## Réinitialiser un mot de passe {#reset-a-password}

{{< callout type="warning" >}}
Cette opération met fin à toutes les sessions de la personne, invalide tous ses identifiants d’application et supprime toutes ses clés d’accès. Si vous réinitialisez votre propre mot de passe, votre propre session prend fin elle aussi.
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

La commande demande le nouveau mot de passe. Les Workers de la personne restent connectés, car ils ont leurs propres identifiants.

## Mettre fin à un accès {#end-access}

| Tâche | Commande |
| --- | --- |
| Mettre fin à une session | `leapmux admin session revoke <session>` |
| Mettre fin à toutes les sessions d’une personne et invalider tous ses identifiants d’application | `leapmux admin session revoke-user alice` |
| Invalider un jeu d’identifiants d’application ou un jeton de service | `leapmux admin api-token revoke <token>` |
| Invalider un jeton de délégation, qui sert d’identifiants aux onglets d’un Worker | `leapmux admin delegation-token revoke <token>` |
| Supprimer un Worker | `leapmux admin worker deregister <worker>` |
| Annuler une clé d’enregistrement inutilisée | `leapmux admin worker reg-key revoke <key>` |
| Supprimer un compte | `leapmux admin user delete alice` |

Pour trouver l’ID, utilisez la commande `list` du même groupe, par exemple `leapmux admin session list --user alice`.

`user delete` supprime aussi les espaces de travail de la personne et retire tous ses Workers du Hub. Les fichiers présents sur ces machines sont conservés. Pour supprimer un administrateur, ajoutez `--force`.

En cas de vol, suivez les étapes de la section [Un appareil a été volé](/docs/security/end-access/#a-device-was-stolen).

## Émettre un jeton pour un script {#issue-a-token-for-a-script}

Un script, comme un job de CI, ne peut pas se connecter à un compte au moyen d’un navigateur. Un administrateur émet un jeton pour ce script avec `leapmux admin api-token issue`.

La section [Créer un jeton](/docs/guides/run-in-ci/#1-create-a-token) de la page « Exécuter des agents depuis la CI » contient les commandes. Elles conviennent à tout script si vous modifiez le compte, le nom et les autorisations. Elles utilisent des identifiants distincts, car `leapmux-admin` ne dispose que d’autorisations `admin:`, et des identifiants ne permettent pas d’émettre un jeton doté de plus d’autorisations qu’eux-mêmes.

Les règles suivantes s’appliquent :

- **Compte :** un jeton ne donne accès qu’aux Workers et aux espaces de travail de son propre compte. Un nouveau compte, comme `ci-bot`, n’a aucun Worker : son jeton ne donne donc accès à rien. Enregistrez d’abord un Worker avec ce compte.
- **Durée de vie :** définissez toujours `--ttl`, la durée de vie en secondes. Le jeton ne se renouvelle pas de lui-même. Si le mot de passe du compte change, le jeton n’est plus valide. Sans `--ttl`, il reste valide aussi longtemps que votre propre session peut encore durer, soit {{< duration absolute-cap >}} au maximum. En mode Solo uniquement, un jeton sans `--ttl` est valide pendant {{< duration access-token >}} et dispose d’un jeton d’actualisation pour l’[API OAuth](/docs/reference/oauth-api/#refresh-a-token).
- **Autorisations :** n’accordez que ce dont le script a besoin. La page [Autorisation des applications](/docs/self-hosting/app-authorization/) décrit chaque autorisation. Sans `--scope`, le jeton reçoit toutes les autorisations, sauf les autorisations `admin:` et `worker:setup`.
- **Utilisation :** le script se connecte avec `leapmux auth login --hub <url> --with-token`. Cette commande lit le jeton sur l’entrée standard.
- **Fin :** le script ne doit pas exécuter `leapmux auth logout`, car cette commande invalide le jeton sur le Hub.
- **Administration :** ne prévoyez pas de commandes `leapmux admin` dans un script. Elles nécessitent une élévation, qu’une personne doit confirmer dans un navigateur. Le Hub refuse [six d’entre elles](/docs/security/authentication/#elevation-on-the-command-line) pour tout jeton de service.

Lorsque le Hub peut envoyer des e-mails, le propriétaire du compte reçoit un message pour chaque nouveau jeton.

## Consulter les Workers et le réseau {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` affiche les Workers de tous les utilisateurs. L’état `active` signifie que le Worker est enregistré. La colonne `ONLINE` indique s’il est actuellement connecté, et `LAST SEEN` indique l’heure de sa dernière connexion.
- `network status` affiche chaque adresse sur laquelle le Hub écoute, l’origine de cette adresse, et une erreur si le Hub n’a pas pu l’ouvrir.

## Modifier le captcha et les limitations de débit {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` accepte `altcha` (la valeur par défaut), `recaptcha_v3` et `turnstile`. Un changement de fournisseur active aussi le captcha. Si vous omettez `--provider`, `set` modifie les valeurs du fournisseur actuel et n’active pas le captcha.

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set` n’active pas une limite que vous avez désactivée. Utilisez pour cela `leapmux admin rate-limit enable <operation>`. La page [Référence de configuration](/docs/self-hosting/configuration-reference/) indique ce que compte chaque limite.

## Comment écrire un ID {#how-to-write-an-id}

- **Un utilisateur :** le nom d’utilisateur, l’ID, ou au moins les 4 premiers caractères de l’ID. `username:<name>` et `id:<id>` n’acceptent chacun qu’une seule de ces formes.
- **Une application, un fournisseur d’identité ou un jeton d’API :** l’ID, au moins ses 4 premiers caractères, ou le nom.
- **Un Worker, une session, une clé d’enregistrement ou un jeton de délégation :** l’ID, ou au moins ses 4 premiers caractères. Un nom n’est pas accepté ici.

## Pages associées {#related}

- La page [`leapmux admin`](/docs/reference/commands/admin/) répertorie toutes les commandes et options.
- La page [Récupérer l’accès](/docs/self-hosting/recover/) fournit des commandes qui fonctionnent sans Hub en cours d’exécution.
- La page [Authentification et élévation de privilèges](/docs/security/authentication/) explique pourquoi une commande ouvre le navigateur.
- La page [Gérer les Workers](/docs/self-hosting/managing-workers/) indique comment enregistrer un Worker à l’aide d’un script, et comment en supprimer un.
