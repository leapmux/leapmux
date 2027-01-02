---
title: "Autorisation des applications"
description: "Enregistrez une application qui demande un accès à votre Hub LeapMux, limitez ses autorisations, portez-vous-en garant et mettez-la hors service si nécessaire."
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

Cette page indique à un administrateur comment enregistrer une application pour tous les utilisateurs du Hub, comment la limiter et comment mettre fin à son accès. Une application est un programme qui utilise le compte d’une personne une fois que cette personne l’a autorisé. La commande `leapmux` et LeapMux Desktop fonctionnent aussi de cette manière.

- Pour autoriser ou déconnecter une application pour votre propre compte, consultez la page [Compte et applications connectées](/docs/preferences/account/#connected-apps).
- Pour écrire une application, consultez la page [Créer une application qui utilise LeapMux](/docs/guides/build-an-app/).
- Pour permettre aux utilisateurs de se connecter avec GitHub ou le compte d’une entreprise, consultez la page [Fournisseurs d’identité](/docs/self-hosting/sign-in-providers/).

## Qui peut enregistrer une application {#who-can-register-an-app}

| Enregistrement | Qui peut le créer | Qui peut voir et autoriser l’application |
| --- | --- | --- |
| Privé | Tout utilisateur, dans **Preferences → Apps** | Uniquement la personne qui l’a enregistrée |
| Valable pour tout le Hub | Les administrateurs, dans **Preferences → Administration → Hub-Wide Apps** | Tous les utilisateurs du Hub |

Pour une autre personne, une application privée n’existe pas. Le Hub ne la répertorie pas, et un lien vers elle affiche le même message que pour une application inconnue.

## Enregistrer une application pour tous les utilisateurs {#register-an-app-for-everybody}

1. Ouvrez **Preferences → Administration → Hub-Wide Apps**, puis cliquez sur **Register a Hub-Wide App**.
2. Saisissez le nom que les utilisateurs voient lorsque l’application demande un accès.
3. Saisissez les adresses de redirection, une par ligne. Le Hub ne renvoie les utilisateurs que vers ces adresses. La page [API OAuth](/docs/reference/oauth-api/#redirect-addresses) en donne les règles.
4. Choisissez le type. **Public** convient à un programme que les utilisateurs installent. **Confidential** convient à un serveur capable de garder un secret.
5. Choisissez les autorisations que l’application peut demander. Lorsqu’une autorisation en inclut une autre, le formulaire sélectionne aussi cette autre autorisation et la verrouille. Pour retirer cette dernière, décochez d’abord l’autorisation qui l’inclut.
6. Cliquez sur **Register**. Pour une application Confidential, copiez immédiatement le secret, puis cliquez sur **Done**. Le Hub ne peut plus afficher ce secret ensuite.

L’application apparaît dans la liste avec son ID client. Communiquez cet ID au développeur. Pour modifier l’application par la suite, cliquez sur **Edit** à côté de l’application.

La même opération avec une commande :

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="La catégorie Apps des préférences : une liste vide d’applications connectées, et trois applications intégrées sous App registrations. Chaque application affiche ses badges, son ID client, ses autorisations et des boutons." caption="Chaque enregistrement affiche ses autorisations et indique si un administrateur se porte garant de l’application." >}}

## Autorisations {#permissions}

Une autorisation fait partie à la fois de l’enregistrement et du consentement de chaque personne. L’enregistrement constitue la limite supérieure. La personne voit les autorisations que l’application demande, et les accorde toutes ou n’en accorde aucune.

- **Une autorisation n’ajoute jamais de droit.** Une application ne peut faire que ce que peut faire la personne qui l’autorise.
- **Une limite plus stricte prend effet immédiatement.** Lorsque vous retirez une autorisation d’un enregistrement, tous les identifiants existants la perdent dès la requête suivante. Lorsque vous l’ajoutez de nouveau, les identifiants qui en disposaient la retrouvent.
- **Les autorisations qui commencent par `admin:` nécessitent un administrateur** des deux côtés : un pour enregistrer l’application, et un pour l’autoriser.
- **Certaines actions sont impossibles pour une application, quelle que soit l’autorisation.** La section [Ce qu’une application ne peut jamais faire](/docs/security/authentication/#what-an-app-can-never-do) les répertorie.

Ce tableau contient le texte qu’une personne lit lorsque l’application demande un accès. La plupart de ces autorisations agissent sur un Worker, par l’intermédiaire du canal chiffré. La page [Créer une application qui utilise LeapMux](/docs/guides/build-an-app/#what-works-over-https) indique celles qu’une application peut utiliser avec une requête HTTPS ordinaire.

| Autorisation | Texte de la page de consentement | Inclut |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator. (Lire votre profil : votre nom d’utilisateur, votre adresse e-mail et votre éventuel statut d’administrateur.) | |
| `account:write` | Change your profile and your account settings, including your password. (Modifier votre profil et les paramètres de votre compte, y compris votre mot de passe.) | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout. (Lire vos espaces de travail, vos onglets et votre disposition.) | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal. (Créer, renommer, déplacer et fermer vos espaces de travail et vos onglets. La fermeture d’un onglet arrête son agent ou son terminal.) | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one. (Répertorier vos Workers, avec leurs informations système et leurs machines SSH, et se connecter à l’un d’eux.) | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join. (Renommer vos Workers, annuler leur enregistrement et gérer les clés qui permettent à une machine de rejoindre le Hub.) | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers. (Inspecter et mettre à jour les outils en ligne de commande, les fichiers de démarrage du shell et les skills d’agents sur vos Workers.) | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal. (Exécuter des commandes arbitraires sur vos machines sans ouvrir de terminal.) | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them. (Lire les sessions de vos agents de programmation, y compris tous les messages qu’elles contiennent.) | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests. (Envoyer des prompts à vos agents de programmation et répondre à leurs demandes d’autorisation.) | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles. (Lire la mémoire partagée de vos agents, y compris ses instructions et ses rôles.) | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines. (Modifier la mémoire partagée de vos agents, y compris les instructions que tous les agents suivent sur toutes vos machines.) | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs. (Lire vos automatisations, leurs événements et leurs exécutions.) | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected. (Créer et modifier des automatisations. Elles démarrent des agents et exécutent des commandes sur vos machines ultérieurement, même lorsque cette application n’est pas connectée.) | `automation:read`, `worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints. (Démarrer vos automatisations via leurs points de terminaison Doorbell.) | |
| `automation:deposit` | Send sealed events to your automations. (Envoyer des événements scellés à vos automatisations.) | |
| `artifact:read` | Read your saved artifacts and their revision history. (Lire vos artefacts enregistrés et l’historique de leurs révisions.) | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs. (Publier, réviser, lier, masquer ou restaurer vos artefacts enregistrés, et ouvrir ou fermer les onglets qui les affichent.) | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions. (Lire la sortie de vos sessions de terminal.) | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands. (Ouvrir et contrôler vos sessions de terminal, y compris l’exécution de commandes arbitraires.) | `terminal:read`, `worker:exec` |
| `file:read` | Browse and read files on your machines. (Parcourir et lire les fichiers de vos machines.) | `worker:read` |
| `file:write` | Create and replace files on your machines. (Créer et remplacer des fichiers sur vos machines.) | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history. (Lire l’état Git de vos dépôts : statut, branches, diffs et historique.) | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories. (Créer des commits, pousser, et créer ou supprimer des branches dans vos dépôts.) | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach. (Ouvrir des connexions réseau depuis l’intérieur de votre réseau privé vers toute adresse que celui-ci peut atteindre.) | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests. (Voir les pages de vos onglets de navigateur, y compris leur texte, leurs captures d’écran, les messages de la console et les requêtes réseau.) | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them. (Prendre le contrôle de vos onglets de navigateur, y ouvrir des pages, cliquer, saisir du texte, téléverser des fichiers et exécuter des scripts.) | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers. (Voir les écrans de votre bureau, les métadonnées des fenêtres et d’accessibilité, les enregistrements et les journaux d’audit de Computer Use sur les Workers ayant activé cette fonctionnalité.) | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers. (Cliquer, saisir du texte, démarrer des programmes et contrôler des applications sur les Workers ayant activé cette fonctionnalité.) | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit. (Modifier les paramètres de politique de Computer Use, comme les restrictions de mode et le raccourci d’arrêt, dans la limite de votre activation locale.) | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential. (Lire les données d’administration de ce Hub : tous les comptes, paramètres, Workers et identifiants.) | |
| `admin:users` | Administer every account on this hub, including resetting passwords. (Administrer tous les comptes de ce Hub, y compris la réinitialisation des mots de passe.) | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers. (Modifier les paramètres de ce Hub, y compris sa politique de sécurité et ses fournisseurs d’identité.) | `admin:read` |
| `admin:workers` | Administer every worker on this hub. (Administrer tous les Workers de ce Hub.) | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations. (Enregistrer et modifier les applications du Hub, s’en porter garant, les mettre hors service et supprimer leur enregistrement.) | `admin:read` |

`worker:exec`, `terminal:write`, `agent:write`, `automation:write`, `file:write`, `browser:write`, `computer:write`, `computer:admin` et `worker:setup` permettent à une application d’agir sur une machine avec les droits du compte du Worker. `file:write` en fait partie, car une application peut écrire un fichier que votre shell exécute. `automation:write` peut aussi démarrer des agents et exécuter des commandes après la déconnexion de l’application. `computer:read`, `computer:write` et `computer:admin` ne font jamais partie de l’ensemble d’autorisations par défaut et nécessitent une activation locale explicite sur la machine du Worker. Pour une application qui se contente d’exécuter des commandes, choisissez `worker:exec`, car cette autorisation ne donne pas accès aux terminaux. `memory:write` n’exécute rien directement, mais vos agents suivent les instructions qu’une telle application écrit.

Deux actions dans un [onglet de navigateur](/docs/cli/agent-browser/) nécessitent une deuxième autorisation : `file:read` pour téléverser un fichier du Worker, et `tunnel:open` pour utiliser le réseau d’un autre Worker.

## Se porter garant d’une application {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="La page Authorize an unverified app? pour une application nommée Deploy Bot. Elle affiche un avertissement rouge, le compte, l’adresse de retour de l’application, et une liste d’autorisations cochées. Les boutons sont Deny et Allow." caption="Ce que voit un utilisateur lorsque personne ne s’est porté garant de l’application." >}}

Tout nouvel enregistrement est non vérifié. La page de consentement affiche alors un avertissement, et n’affiche pas l’icône de l’application. Lorsque vous savez qui gère l’application et ce qu’elle fait, cliquez sur **Vouch** à côté de l’application, ou exécutez :

```bash
leapmux admin app verify <client-id>
```

L’avertissement disparaît, et la liste des applications indique qui s’est porté garant. Pour revenir sur cette décision, cliquez sur **Withdraw Vouch**, ou exécutez `leapmux admin app unverify <client-id>`.

## Permettre à une application de demander une élévation de privilèges {#let-an-app-ask-for-elevation}

Une action sensible nécessite une [élévation de privilèges](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) : une personne prouve de nouveau son identité dans un navigateur. Par défaut, une nouvelle application ne peut pas la demander. Si une application de confiance en a besoin, cliquez sur **Allow Step-Up**, ou exécutez :

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
Une fois que l’utilisateur a confirmé son identité, l’application peut utiliser toutes ses autorisations pour des actions sensibles pendant {{< duration elevation-window >}}. Chaque utilisation prolonge cette durée, jusqu’à {{< duration elevation-cap >}} au total. Associée à `account:write`, l’élévation permet aussi de modifier le mot de passe.
{{< /callout >}}

**Refuse Step-Up**, ou `leapmux admin app deny-elevation <client-id>`, retire cette possibilité à l’application. Une élévation en cours prend également fin à la requête suivante de l’application.

## Mettre fin à l’accès d’une application {#end-an-app}

- **Retire** met fin à l’enregistrement et invalide tous ses identifiants, pour toutes les personnes du Hub. Utilisez cette action lorsque vous ne faites plus confiance à une application. Elle ne nécessite pas d’élévation, et vous pouvez donc l’effectuer immédiatement.

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete** supprime complètement un enregistrement. Cette action n’est possible qu’au moyen d’une commande, et uniquement pour une application qui n’a jamais obtenu d’identifiants :

  ```bash
  leapmux admin app delete <client-id>
  ```

Vous ne pouvez ni mettre hors service, ni supprimer, ni modifier les trois applications intégrées : la commande `leapmux`, LeapMux Desktop, et l’application qui détient les jetons émis par `leapmux admin api-token issue`. Vous pouvez seulement choisir si elles peuvent demander une élévation.

## Permettre aux applications de s’enregistrer elles-mêmes {#let-apps-register-themselves}

Certains programmes s’enregistrent eux-mêmes auprès du Hub (RFC 7591). Cette possibilité est désactivée, car toute personne qui peut accéder au Hub pourrait alors créer une application dont le nom semble digne de confiance. Si vous en avez besoin, activez-la :

```bash
leapmux admin settings set open_app_registration true
```

Une application qui s’enregistre elle-même est visible par tous. Elle est d’abord non vérifiée, elle ne peut pas demander d’autorisation `admin:`, et elle ne peut pas demander d’élévation tant qu’un administrateur ne l’a pas permis.

## Mode Solo {#solo-mode}

En mode Solo également, une application n’obtient que les autorisations que vous accordez. En revanche, un programme qui s’exécute sous votre compte du système d’exploitation, sur le même ordinateur, n’a besoin d’aucune autorisation. Il dispose d’un [accès complet](/docs/security/trust-model/#solo-mode).

## Pages associées {#related}

- La page [API OAuth](/docs/reference/oauth-api/) spécifie les requêtes et les réponses.
- La page [Authentification et élévation de privilèges](/docs/security/authentication/) décrit les durées de vie, et la page [Mettre fin à un accès](/docs/security/end-access/) indique comment mettre fin à un accès.
- La page [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register) répertorie toutes les options.
