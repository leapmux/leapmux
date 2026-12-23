---
title: "Récupérer l’accès"
description: "Avec leapmux recover, créez le premier administrateur d’un Hub LeapMux, réinitialisez un mot de passe et réparez les clés ou la base de données."
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover` vous permet de réparer un Hub sans vous authentifier. Utilisez cette commande pour créer le premier administrateur, ou lorsqu’aucun administrateur ne peut se connecter à son compte. Tant que le Hub est en cours d’exécution et qu’un administrateur peut se connecter, utilisez plutôt [`leapmux admin`](/docs/self-hosting/admin-cli/).

Les commandes ouvrent directement la base de données et le fichier de clés. Exécutez-les sur l’hôte du Hub, avec le compte du système d’exploitation qui exécute le Hub. Toute personne qui peut utiliser ce compte contrôle le Hub : limitez donc l’accès à ce compte.

## Sélectionner le Hub {#select-the-hub}

Chaque commande doit trouver la bonne base de données. Cela dépend de la manière dont le Hub s’exécute :

| Le Hub | À ajouter à chaque commande |
| --- | --- |
| `leapmux daemon hub` avec le répertoire de données par défaut et la base de données par défaut, SQLite | Rien |
| `leapmux daemon hub` avec un fichier de configuration qui définit `data_dir`, `storage` ou `encryption_key_path` | `--config <file>` |
| `leapmux daemon hub` avec son propre `--data-dir` | Le même `--data-dir` |
| `leapmux up`, ou LeapMux Desktop en mode Solo | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **Sans `--config`,** une commande ouvre `hub.db` et `encryption.key` dans le répertoire de données. Elle s’arrête lorsque le fichier de configuration par défaut, comme `~/.config/leapmux/hub/hub.yaml`, ou une variable `LEAPMUX_HUB_` sélectionne une autre base de données, un autre fichier de clés ou un autre répertoire de données. Le message contient la commande exacte à exécuter à la place. Un fichier de configuration qui ne définit que d’autres options, comme `listen`, n’arrête aucune commande.
- **Avec `--config`,** une commande lit le fichier et les variables `LEAPMUX_HUB_`, comme le fait le Hub. C’est le seul moyen d’accéder à un Hub qui utilise PostgreSQL, MySQL ou un autre serveur de base de données. Pour le mode Solo et le mode dev, ajoutez aussi `--data-dir`, car, dans ces modes, le Hub conserve ses fichiers dans `hub/`.

Une commande ne connaît ni un fichier de configuration situé à un autre endroit, ni les options de stockage que vous avez passées à `leapmux daemon hub start`. Indiquez-lui ce fichier avec `--config`, ou écrivez d’abord les options dans un fichier de configuration.

{{< callout type="warning" >}}
En mode Solo et en mode dev, le Hub conserve ses fichiers dans le répertoire `hub/`, à l’intérieur du répertoire de données.

Le répertoire situé au-dessus, sans `/hub`, n’est pas le bon. Si vous l’indiquez, la commande s’arrête, et son message contient la commande exacte à exécuter à la place.
{{< /callout >}}

## Créer le premier administrateur {#create-the-first-administrator}

Effectuez cette opération sur un nouveau Hub avant que d’autres personnes puissent y accéder. Sinon, la première personne qui ouvre le Hub en devient l’administrateur.

```bash
leapmux recover create-admin alice
```

La commande demande un mot de passe, puis affiche `Created administrator "alice"` ainsi que la base de données qui contient le compte. Elle fonctionne avant le premier démarrage du Hub, et aussi pendant que le Hub s’exécute. Connectez-vous ensuite avec ce compte dans le navigateur.

- Dans un script, fournissez le mot de passe sur l’entrée standard avec `--password-stdin`. Un mot de passe indiqué dans `--password` est visible par les autres utilisateurs de la machine.
- La commande refuse de s’exécuter lorsqu’un administrateur existe. Créez les autres comptes avec [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account).

## Réinitialiser un mot de passe {#reset-a-password}

{{< callout type="warning" >}}
Cette opération supprime toutes les clés d’accès du compte, met fin à toutes les sessions et invalide tous les identifiants d’application.
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

La commande demande le nouveau mot de passe. Il n’est pas nécessaire d’arrêter le Hub. Un Hub en cours d’exécution met fin aux anciennes sessions en quelques secondes.

Le compte du mode Solo porte le nom `solo` :

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## Toutes les commandes {#all-commands}

| Commande | Le Hub peut être en cours d’exécution | Effet |
| --- | --- | --- |
| `create-admin <username>` | Oui | Crée le premier administrateur. |
| `reset-password <user>` | Oui | Définit un nouveau mot de passe, et met fin à tous les accès du compte. |
| `encryption-key rotate` | Oui. Redémarrez-le après la commande. | Ajoute une nouvelle version de clé à `encryption.key`. |
| `encryption-key reencrypt` | Oui, mais uniquement après le redémarrage qui suit `rotate` | Fait passer toutes les données à la version de clé la plus récente. |
| `encryption-key remove <version>` | Oui. Redémarrez-le après la commande. | Supprime une ancienne version de clé qui ne protège aucune donnée. |
| `encryption-key rotate-pepper --yes` | Oui. La commande prend effet au prochain redémarrage. | Rend inutilisables tous les identifiants du Hub. |
| `db path` | Oui | Affiche le chemin du fichier SQLite. Affiche ce chemin même lorsque le Hub utilise une autre base de données. |
| `db version` | Oui | Affiche la version actuelle et la version la plus récente du schéma de la base de données. |
| `db migrate` | Arrêtez-le d’abord | Met à jour le schéma vers la version la plus récente. Le Hub effectue lui-même cette opération à chaque démarrage : vous avez donc rarement besoin de cette commande. |

Les sections [Renouveler la clé de chiffrement](/docs/security/encryption-and-data/#rotate-the-encryption-key) et [Invalider tous les identifiants à la fois](/docs/security/encryption-and-data/#end-every-credential-at-once) décrivent les procédures complètes des commandes relatives aux clés. La page [`leapmux recover`](/docs/reference/commands/recover/) répertorie toutes les options.

{{< callout type="warning" >}}
`leapmux recover db migrate --to <version>` avec une version plus ancienne revient à ce schéma et peut supprimer des données. `--to 0` supprime toutes les tables. La commande refuse ces deux opérations tant que vous n’ajoutez pas `--yes`. Effectuez d’abord une [sauvegarde](/docs/self-hosting/upgrade-backup-remove/).
{{< /callout >}}

## En cas de problème {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...` :** le Hub utilise une autre base de données que cette commande. Exécutez la commande indiquée dans le message.
- **`encryption key file ... is missing, but the database already contains encrypted data` :** `create-admin` ne crée jamais de nouvelle clé pour une base de données existante. [Restaurez le fichier de clés](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`no encryption key file at ...` :** la commande cherche dans le mauvais répertoire, ou le Hub n’a jamais démarré. Vérifiez le répertoire dans la section [Sélectionner le Hub](#select-the-hub).
- **`verify keyring` :** le fichier de clés ne correspond pas à cette base de données. Consultez la section [Le Hub ne démarre pas après une restauration](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`an administrator already exists` :** utilisez `reset-password` pour cet administrateur.

## Pages associées {#related}

- La page [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/) présente les tâches courantes.
- La page [Chiffrement et données](/docs/security/encryption-and-data/) décrit le fichier de clés.
- La page [Résoudre les problèmes d’authentification et de données](/docs/troubleshooting/auth-and-data/) vous aide lorsqu’une authentification échoue.
