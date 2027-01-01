---
title: "Chiffrement et données"
description: "Les données stockées sur le Hub, sur un Worker et dans le navigateur, ce que LeapMux chiffre, la protection du fichier de clés et le renouvellement des clés."
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

Cette page répertorie les données que LeapMux stocke sur un disque, indique comment chaque élément est protégé et montre comment changer les clés d’un Hub. Pour les données qui transitent par le Hub, consultez la page [Modèle de confiance](/docs/security/trust-model/).

## Emplacement des données {#where-data-is-stored}

### Sur le Hub {#on-the-hub}

Le Hub stocke ses données dans une seule base de données. Par défaut, il s’agit du fichier `hub.db` de son répertoire de données. Le Hub chiffre une partie des données. La clé se trouve dans un fichier distinct, `encryption.key`. Le chiffrement est donc utile lorsqu’une personne copie uniquement la base de données. Il est inutile lorsqu’elle copie le répertoire de données complet.

**Données chiffrées avec `encryption.key` :**

- Hachages des mots de passe, clés publiques des clés d’accès et préférences des comptes
- Adresse IP et navigateur de chaque session
- Historique des modifications de la disposition
- Fournisseurs d’identité avec leurs secrets client, et applications enregistrées
- Noms et autorisations des identifiants d’application
- Tous les paramètres du Hub

Le Hub hache les mots de passe avec Argon2id avant de chiffrer leur hachage.

**Données chiffrées par vos machines,** que le Hub ne peut donc pas déchiffrer, même avec `encryption.key`. Le Hub les supprime au bout de {{< duration account-store-retention >}}, [à une exception près](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) :

- Chaque modification d’un titre d’espace de travail ou de la [mémoire partagée](/docs/workspace/shared-memory/), jusqu’à ce que toutes vos machines l’aient reçue
- Une copie complète pour une machine qui en attend une, avec tous les titres, toutes les entrées et leurs versions antérieures

La section [Comment LeapMux protège les titres des espaces de travail](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indique les limites de ce chiffrement.

**Données stockées uniquement sous forme de condensat,** afin que personne ne puisse retrouver le secret. Le condensat est un HMAC-SHA256 calculé avec le pepper de `encryption.key` :

- Secrets de session, identifiants d’application, jetons de délégation et codes d’autorisation
- Identifiants de Worker et clés d’enregistrement
- Secrets des applications Confidential

**Données non chiffrées,** car le Hub recherche, trie ou vérifie ces valeurs :

- Noms d’utilisateur, noms d’affichage, adresses e-mail et identités auprès des fournisseurs associés
- ID, horodatages, compteurs et clés publiques des Workers
- Disposition actuelle : type, Worker et emplacement de chaque onglet, vue des onglets de fichier et d’artefact, et taille des tuiles et des fenêtres
- ID et numéro de version de chaque titre et de chaque objet de la mémoire partagée. Le Hub les conserve sans limite de durée, même après une suppression.

Les codes d’appareil, les codes des nouveaux Workers et les authentifications inachevées n’existent qu’en mémoire, et ils disparaissent au redémarrage du Hub.

Deux secrets à usage unique ont un condensat sans pepper (SHA-256) : le lien de récupération de compte et une clé d’enregistrement qu’un Worker a déjà utilisée. Tous deux sont de longues valeurs aléatoires.

### Sur un Worker {#on-a-worker}

| Données | Fichier | Protection |
| --- | --- | --- |
| Conversations, discussions parallèles avec le texte que vous avez sélectionné et les étapes qui ont mené à chaque réponse, sortie des terminaux, artefacts, enregistrements des worktrees, données d’utilisation, liste des machines SSH, titres de **tous** vos espaces de travail et totalité de la mémoire partagée | `worker.db` dans le répertoire de données | Non chiffrés. Seul le compte du Worker peut lire le fichier (mode `0600`). |
| La clé du Worker et ses identifiants d’accès au Hub | `credentials.json` dans le répertoire de données | Non chiffrés, mode `0600`. Traitez ce fichier comme un mot de passe. |
| Les mêmes secrets, tant qu’un enregistrement n’est pas terminé | `pending-registration.json` dans le répertoire d’état | Non chiffrés, mode `0600`. LeapMux supprime le fichier lorsque l’enregistrement est terminé ou lorsque le Hub refuse l’enregistrement. |

Le Worker supprime une [discussion parallèle](/docs/agents/side-chats/#find-a-side-chat-again) 30 jours après sa dernière question.

Les conversations, les discussions parallèles et la sortie des terminaux peuvent contenir du code source et des mots de passe. Activez le chiffrement de disque du système d’exploitation sur chaque Worker. Chaque Worker contient aussi les titres et la mémoire partagée de l’ensemble de votre compte, comme l’explique la section [Où LeapMux conserve la mémoire et les titres](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).

Une machine sur laquelle LeapMux a démarré un Worker via SSH stocke les mêmes fichiers sous `~/.local/share/leapmux/ssh-worker/`. La liste des machines SSH contient des adresses, des options et les chemins des fichiers de clés. Elle ne contient jamais de clé privée, de phrase secrète ni de mot de passe.

### Sur votre ordinateur {#on-your-computer}

| Données | Emplacement | Protection |
| --- | --- | --- |
| Les identifiants de connexion de la commande `leapmux` | Un fichier par Hub dans le [répertoire d’état de la commande](/docs/reference/cli-reference/) | Non chiffrés, mode `0600`. Traitez ce fichier comme un mot de passe. |
| Les mots de passe et les phrases secrètes SSH que vous avez choisi d’enregistrer dans LeapMux Desktop | Le trousseau de mots de passe du système d’exploitation : trousseau de macOS (macOS Keychain), Gestionnaire d’identification de Windows (Windows Credential Manager) ou Secret Service sous Linux | Protégés par le système d’exploitation. Sans un tel trousseau, LeapMux n’enregistre rien. |
| Les machines SSH que la commande `leapmux` utilise sans Hub | `ssh-hosts.json` dans le [répertoire de configuration de la commande](/docs/reference/cli-reference/) | Non chiffrées, mode `0600`. Le fichier ne contient ni clé ni mot de passe. |
| Les paramètres de LeapMux Desktop et un index des mots de passe SSH enregistrés | Deux fichiers JSON avec le mode `0600` | Non chiffrés. Ils ne contiennent ni mot de passe ni texte d’une invite SSH. |
| Les [fichiers journaux de LeapMux Desktop](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | Le dossier `desktop/logs` du [répertoire d’état](/docs/reference/cli-reference/#files-and-directories) | Non chiffrés, mode `0600`. LeapMux n’y écrit ni mot de passe, ni jeton, ni texte d’une discussion. |

### Dans le navigateur {#in-the-browser}

Votre navigateur web et LeapMux Desktop conservent des données afin que l’application s’ouvre rapidement. Ces données ne sont pas chiffrées. Chaque compte a ses propres données.

| Données | Durée de conservation sans utilisation |
| --- | --- |
| Messages et code que vous avez consultés | 7 jours, ou jusqu’à ce que votre session prenne fin ou qu’un autre compte se connecte |
| Messages que vous avez rédigés sans les envoyer | 7 jours |
| Titres des onglets et des espaces de travail, dépôts de vos espaces de travail, onglets fermés, brouillons de nouveaux onglets, noms des Workers, dossiers que vous avez ouverts et chiffres d’utilisation | 30 jours |
| Clés de vos Workers et paramètres de ce navigateur | 1 an |

Lorsque votre session prend fin ou qu’un autre compte se connecte, LeapMux supprime les messages et le code que vous avez consultés. Les autres entrées restent en place jusqu’à la fin de leur durée de conservation. LeapMux ne peut supprimer des données que lorsqu’il est ouvert. Dans un navigateur où vous n’ouvrez plus jamais LeapMux, toutes les données sont donc conservées plus longtemps.

### Supprimer les données à la déconnexion de votre compte {#delete-the-data-when-you-log-out}

Lorsque vous choisissez **Log Out…**, LeapMux vous demande ce qu’il doit faire des données restantes. Cochez **Also delete this data from this browser** avant de quitter un ordinateur partagé. Dans LeapMux Desktop, la case à cocher est **Also delete this data from this app**.

- **Ce que LeapMux supprime :** toutes les données de votre compte qui figurent dans le tableau, sauf celles de la dernière ligne. Vous ne pouvez pas récupérer un message non envoyé.
- **Ce qui est conservé :** les clés de vos Workers, car elles protègent votre prochaine connexion, et les paramètres de ce navigateur. Si vous avez épinglé ou désépinglé un checkout et que le Hub n’a pas encore confirmé cette modification, elle est aussi conservée. Les données des autres comptes et des autres Hubs ne changent pas.
- **Les autres onglets de votre navigateur :** tous les autres onglets de ce navigateur ouverts avec le même compte se déconnectent et suppriment leurs données eux aussi.
- **Si la suppression échoue :** LeapMux vous déconnecte tout de même, et un message indique que les données sont toujours présentes.

Avec **Don't ask again**, LeapMux applique votre choix à toutes les déconnexions suivantes sur cet appareil. Pour modifier ce choix, ouvrez **Preferences → Advanced → When you log out**.

LeapMux vous pose la question uniquement lorsque vous choisissez de vous déconnecter. Lorsqu’une session expire, ou que vous y mettez fin depuis un autre appareil, LeapMux supprime uniquement les messages et le code que vous avez consultés.

Pour supprimer aussi les clés de vos Workers et les paramètres, effacez les données de site du Hub dans le navigateur. Pour LeapMux Desktop, supprimez les dossiers de sa fenêtre, que répertorie la section [Désinstaller](/docs/getting-started/installation/#remove).

## Le fichier de clés du Hub {#the-key-file-of-the-hub}

`encryption.key` est un fichier texte qui contient deux types de secrets :

- **Des clés de chiffrement,** chacune avec un numéro de version. Le Hub chiffre les nouvelles données avec la version la plus élevée. Il conserve les versions antérieures pour lire les données plus anciennes.
- **Le pepper,** un secret unique pour tous les condensats d’identifiants.

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

Le Hub crée le fichier lors de son premier démarrage, dans son répertoire de données, avec le mode `0600`. En mode Solo et en mode dev, il s’agit du répertoire `hub/` situé dans le répertoire de données. Pour stocker le fichier à un autre emplacement, définissez `encryption_key_path` dans le fichier de configuration. La variable d’environnement `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` et, pour `leapmux daemon hub`, l’option `--encryption-key-path` ont le même effet. Préférez le fichier de configuration : les [commandes de récupération](/docs/self-hosting/recover/) le lisent, et elles ne disposent pas de cette option.

{{< callout type="warning" >}}
Toute personne qui possède `encryption.key` et la base de données peut lire tout ce que le Hub chiffre. Toute personne qui perd `encryption.key` perd définitivement ces données. Conservez une copie des deux, ensemble, en lieu sûr. La page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) contient les commandes.
{{< /callout >}}

LeapMux chiffre avec XChaCha20-Poly1305. Chaque valeur chiffrée est liée à sa table, à sa colonne et à sa ligne : personne ne peut donc la déplacer à un autre endroit de la base de données sans que ce déplacement soit détecté.

## Renouveler la clé de chiffrement {#rotate-the-encryption-key}

Renouvelez la clé lorsque vos règles de sécurité l’exigent, ou au départ d’une personne qui pouvait lire le fichier. Les utilisateurs ne remarquent que les deux brefs redémarrages : les sessions, les Workers et les identifiants continuent de fonctionner. L’ancienne clé permet toujours de lire chaque copie de la base de données antérieure au renouvellement.

Exécutez les commandes sur l’hôte du Hub, avec le compte qui exécute le Hub. La section [Sélectionner le Hub](/docs/self-hosting/recover/#select-the-hub) indique si vous devez ajouter `--config` ou `--data-dir` à chaque commande `leapmux recover`. En mode Solo, ajoutez toujours `--data-dir`, et redémarrez avec `leapmux daemon solo restart`, ou quittez LeapMux Desktop puis rouvrez-le.

{{% steps %}}

### Générer une nouvelle version active de la clé {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

La commande affiche le nouveau numéro de version, par exemple `Added encryption key version 2.`

### Redémarrer le Hub {#restart-the-hub}

```bash
leapmux daemon hub restart
```

Le Hub ne lit le fichier de clés qu’à son démarrage. N’omettez pas cette étape. Si vous effectuez d’abord l’étape suivante, le Hub en cours d’exécution ne peut pas lire les données que cette étape écrit, et les requêtes échouent jusqu’à ce que vous le redémarriez.

### Chiffrer de nouveau les lignes persistantes existantes {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

La commande migre toutes les données des anciennes versions vers la nouvelle. Si elle s’arrête avant la fin, exécutez-la de nouveau. Elle traite alors les données restantes.

### Supprimer la version de clé mise hors service (facultatif) {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

La commande refuse de supprimer une version qui protège encore des données. Une sauvegarde plus ancienne a toujours besoin de l’ancienne clé : conservez donc le fichier `encryption.key` de cette sauvegarde à côté de sa base de données.

{{% /steps %}}

## Invalider tous les identifiants à la fois {#end-every-credential-at-once}

Renouvelez le pepper lorsqu’une personne a pu copier `encryption.key` ou la base de données. Tous les condensats deviennent invalides, et tous les identifiants cessent donc de fonctionner.

{{< callout type="warning" >}}
Cette opération est irréversible. Après le redémarrage, tous les navigateurs sont déconnectés, tous les Workers sont refusés, et tous les identifiants d’application, jetons de délégation, secrets d’application et clés d’enregistrement sont invalides.
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

Rétablissez ensuite tous les accès :

1. Connectez-vous de nouveau, dans le navigateur et avec `leapmux auth login`, et demandez à vos utilisateurs de faire de même. Les mots de passe et les clés d’accès fonctionnent toujours.
2. Enregistrez de nouveau chaque Worker. Supprimez son ancienne entrée avec `leapmux admin worker deregister <worker>`, puis arrêtez le Worker. Lorsqu’un compte n’a que cette machine, ajoutez `--remove-only-copy`. Les titres de ses espaces de travail et sa mémoire partagée reviennent avec la machine : conservez donc le fichier `worker.db` de celle-ci. Supprimez `credentials.json` sur sa machine et [enregistrez de nouveau le Worker](/docs/machines/outbound-worker/). Il obtient un nouvel ID. Le Worker du mode Solo et celui de LeapMux Desktop effectuent cette opération d’eux-mêmes.
3. Émettez de nouveaux jetons pour vos scripts avec [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script).
4. Enregistrez de nouveau chaque application Confidential, car son secret est invalide.

Si une personne a pu copier le fichier de clés, [renouvelez aussi la clé de chiffrement](#rotate-the-encryption-key). Un nouveau pepper ne change rien à ce que l’ancienne clé de chiffrement permet de lire.

## Si vous avez perdu le fichier de clés {#if-you-lost-the-key-file}

Le Hub ne démarre jamais avec une clé manquante ou erronée lorsque sa base de données contient déjà des données chiffrées. Il ne crée jamais non plus de nouveau fichier de clés pour une telle base de données. La page [Résoudre les problèmes d’authentification et de données](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) présente les messages et la marche à suivre.

- **Vous avez une sauvegarde :** restaurez `encryption.key` et la base de données à partir de la même sauvegarde.
- **Vous n’avez aucune copie de la clé :** les données chiffrées sont perdues. Déplacez l’ancienne base de données vers un autre emplacement, démarrez le Hub avec une base de données vide, créez de nouveau les comptes et enregistrez de nouveau chaque Worker.

## Pages associées {#related}

- La page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) contient les commandes de sauvegarde et de restauration.
- La page [Récupérer l’accès](/docs/self-hosting/recover/) répertorie chaque commande hors ligne et explique comment elle trouve le Hub.
- La page [Mettre fin à un accès](/docs/security/end-access/) montre comment n’invalider qu’un seul jeu d’identifiants plutôt que tous.
