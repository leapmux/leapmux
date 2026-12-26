---
title: "Utiliser la ligne de commande"
description: "Obtenez la commande leapmux, connectez-vous et contrôlez agents, terminaux et fichiers depuis un shell : cible, lecture de la sortie et actions refusées."
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

La commande `leapmux` fait dans un shell ce que vous faites dans l’application : elle démarre des agents, envoie des messages, ouvre des terminaux et montre ce que fait chacun d’eux. `lmx` en est le nom court.

## Obtenir la commande {#get-the-command}

| Où l’utiliser | Que faire |
| --- | --- |
| Dans un onglet de LeapMux | Rien. La commande est disponible et déjà authentifiée. |
| Dans votre propre terminal, avec LeapMux Desktop sous macOS | Ouvrez **Preferences → Developer Tools**, puis activez **Terminal**. Consultez la page [Configurer les outils de développement](/docs/cli/developer-tools/). |
| Dans votre propre terminal, avec LeapMux Desktop sous Windows ou installé à partir du paquet `.deb` | Rien. Le programme d’installation a ajouté la commande. |
| Sur tout autre ordinateur | [Installez la commande `leapmux`](/docs/getting-started/installation/). |

Pour vérifier que votre shell trouve la commande, exécutez `leapmux --version`.

La version `.AppImage` de LeapMux Desktop ne contient pas la commande, et ses onglets n’en disposent donc pas non plus. La page [Installer LeapMux](/docs/getting-started/installation/) indique ce qu’il faut faire dans ce cas.

## Se connecter {#sign-in}

Vous n’avez pas besoin de vous connecter lorsque vous utilisez un onglet dans LeapMux, ou lorsque LeapMux s’exécute sur le même ordinateur, c’est-à-dire dans LeapMux Desktop en mode Solo ou avec `leapmux up`.

Pour un Hub situé sur une autre machine, connectez-vous une seule fois. Remplacez l’adresse par celle de votre Hub :

```sh
leapmux auth login --hub https://hub.example.com
```

Votre navigateur s’ouvre et vous demande d’approuver la commande. Sur une machine sans navigateur, ajoutez `--device-code`. La commande affiche alors une adresse, que vous pouvez ouvrir sur un autre appareil, et un code.

- **Durée :** l’authentification se renouvelle d’elle-même lorsque vous l’utilisez. Elle expire après {{< duration refresh-token >}} sans utilisation, et au plus tard après {{< duration absolute-cap >}}.
- **Étendue :** elle permet tout ce que vous pouvez faire, sauf l’administration du Hub et la configuration des outils de développement. Pour autoriser moins d’actions, indiquez la liste des autorisations, par exemple `--scope "file:read git:read"`. La page [Autorisation des applications](/docs/self-hosting/app-authorization/) les explique toutes.
- **Une seule authentification par Hub :** une nouvelle authentification auprès du même Hub invalide l’ancienne. Pour conserver les deux, définissez la variable `LEAPMUX_CONTROL_CONFIG_DIR` sur un nouveau dossier dans chaque commande qui utilise la seconde.
- **Plusieurs Hubs :** `leapmux auth list` affiche vos authentifications, `leapmux auth use <url>` sélectionne le Hub par défaut, et `leapmux auth logout` invalide une authentification.

Pour une tâche qui s’exécute sans vous, utilisez un jeton. La page [Exécuter des agents depuis la CI](/docs/guides/run-in-ci/) indique comment procéder.

## Exécuter vos premières commandes {#run-your-first-commands}

Ces commandes démarrent un agent, lui confient une tâche, puis le ferment. Exécutez-les dans un onglet de LeapMux, ou dans votre propre terminal sur l’ordinateur qui exécute LeapMux. Placez-vous d’abord dans le dossier d’un projet :

1. Affichez vos espaces de travail et leurs onglets :

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   Les huit caractères placés devant un onglet sont le début de son ID.

2. Démarrez un agent en lui donnant un titre :

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   L’agent s’ouvre dans un onglet de l’application. Dans votre propre terminal, ajoutez `--workspace <title>` si vous avez [plusieurs espaces de travail](#where-a-new-tab-opens).

3. Envoyez-lui un message et attendez la réponse :

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   La commande affiche la dernière réponse de l’agent. Si l’agent a d’abord besoin de votre approbation, la commande s’arrête avec le code de sortie 6. Répondez à l’agent dans l’application ou avec [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve).

4. Fermez l’agent. `--worktree keep` laisse vos fichiers et votre branche tels quels :

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` explique chaque commande avec des exemples, et la page [Référence des commandes](/docs/reference/commands/) contient le même texte.

## Choisir une cible {#choose-a-target}

Un argument tel que `<agent>`, `<terminal>`, `<workspace>` ou `<worker>` accepte l’une de ces formes :

| Forme | Exemple | Sélection |
| --- | --- | --- |
| ID, ou début d’un ID | `87a1` | L’objet qui porte cet ID. Indiquez au moins 4 caractères. |
| Titre ou nom | `tests` | L’onglet, l’espace de travail ou le Worker qui porte ce titre ou ce nom. La casse n’a pas d’importance. |
| `id:`, `title:` ou `name:` | `name:build-box` | Uniquement un ID, le titre exact d’un onglet ou d’un espace de travail, ou le nom exact d’un Worker. Utilisez cette forme dans un script. |
| `ssh:<host>` | `ssh:gpu-box` | Une machine [via SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) |
| `self` | `self` | Dans un onglet : l’onglet lui-même, ou sa tuile, son espace de travail ou son Worker |
| `parent`, `children` | `children` | Dans l’onglet d’un agent : l’agent qui l’a démarré, ou les agents qu’il a démarrés |

Lorsqu’un titre correspond à plusieurs onglets, la commande ne modifie rien et en affiche la liste. Utilisez l’ID, ou ajoutez `--workspace <workspace>`.

### Emplacement d’un nouvel onglet {#where-a-new-tab-opens}

Si vous exécutez la commande dans un onglet, le nouvel agent ou le nouveau terminal s’ouvre à côté de cet onglet, sur la même machine et dans le même dossier. Dans votre propre terminal, indiquez à la commande où l’ouvrir :

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- Vous pouvez omettre `--worker` lorsqu’un seul de vos Workers est en ligne, et `--workspace` lorsque vous n’avez qu’un seul espace de travail.
- Vous pouvez omettre `--dir` lorsque vous utilisez l’instance LeapMux de cet ordinateur sans indiquer `--worker`. L’onglet s’ouvre alors dans le dossier actuel de votre shell.
- Placez entre guillemets un chemin qui commence par `~`. Sinon, votre shell remplace `~` par votre dossier personnel local, qui n’est pas le bon sur une autre machine.
- L’application passe au nouvel onglet lorsque vous saisissez vous-même la commande. Une commande lancée par un script ou un agent l’ouvre en arrière-plan. `--focus` et `--no-focus` modifient ce comportement.

Pour éviter de répéter les mêmes options dans chaque commande, enregistrez-les avec `leapmux context use --worker build-box --workspace Shop`. `leapmux context show` affiche les valeurs enregistrées, et `leapmux context clear` les supprime. Une commande exécutée dans un onglet utilise à la place l’espace de travail et la machine de cet onglet.

## Lire la sortie {#read-the-output}

| Option | Sortie |
| --- | --- |
| Aucune | Tableaux et texte lisibles par un humain |
| `-q` | Uniquement les ID, un par ligne |
| `--json` | Une ligne `{"data": …}`, ou `{"error": …}` après un échec |
| `--format ndjson` | Du JSON sans l’objet `data` englobant, un objet par ligne |
| `--format tsv` | Des colonnes séparées par des tabulations |

Avec `--json`, le résultat et l’erreur sont tous deux envoyés sur la sortie standard. Cet exemple affiche les titres de tous les agents qui travaillent en ce moment :

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

Un script peut aussi utiliser le code de sortie. La page [Référence de la CLI](/docs/reference/cli-reference/#exit-codes) répertorie chaque code et indique ce qu’il faut faire.

## Ce qu’une commande refuse {#what-a-command-refuses}

Cinq contrôles protègent votre travail contre une commande erronée. Le message d’erreur vous indique l’option à ajouter ou la commande à exécuter d’abord :

| Effet de la commande | Code de sortie | Pour l’exécuter quand même |
| --- | --- | --- |
| Fermer l’onglet, la tuile, la fenêtre ou l’espace de travail où elle s’exécute | 5 | `--allow-self` |
| Fermer ou redémarrer un onglet où une tâche est en cours | 5 | `--allow-busy` |
| Fermer un onglet épinglé, seul ou avec son onglet parent, sa tuile ou sa fenêtre | 1 | Exécutez d’abord `leapmux tab unpin <tab>` |
| Fermer le dernier onglet d’un worktree, ou d’une branche dont certaines modifications n’existent nulle part ailleurs | 2 | `--worktree keep`, `push` ou `discard` |
| Supprimer des commits qui n’existent nulle part ailleurs, ou un worktree qui contient des modifications non validées | 5, ou 2 pour `--worktree discard` | `--force` |

- `keep` laisse les fichiers et la branche tels quels. `push` pousse d’abord le dernier commit de la branche. Il ne valide pas vos modifications dans un commit : elles restent dans les fichiers. `discard` supprime le worktree et sa branche. La page [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/) explique ce choix.
- `git branch delete`, `worktree remove` et `--worktree discard` affichent l’ID du commit sur lequel pointait la branche supprimée, ainsi que la commande qui restaure cette branche.
- Lorsque vous fermez un onglet, ses onglets enfants se ferment avec lui, y compris sur d’autres machines. Une commande qui ferme aussi des onglets enfants n’accepte que `--worktree keep`.

Dans un onglet, une commande qui se limite à la lecture utilise l’onglet lui-même lorsque vous n’indiquez aucune cible. Une commande qui modifie un agent, un terminal, un onglet, une tuile ou un espace de travail a toujours besoin d’une cible.

## En cas de problème {#if-something-goes-wrong}

Exécutez `leapmux doctor`. Cette commande vérifie les services locaux, le Hub, votre authentification et vos Workers.

- **« no Hub selected » :** la commande ne sait pas quel Hub utiliser. Indiquez `--hub <url>`, ou connectez-vous. La section [Ordre de résolution du Hub](/docs/reference/cli-reference/#hub-resolution-order) répertorie les emplacements où elle effectue sa recherche. Dans un onglet, [quelques commandes](/docs/cli/inside-a-tab/#what-a-tab-cannot-do) exigent votre propre authentification.
- **La commande n’affiche pas l’instance LeapMux de votre propre ordinateur :** une fois que vous êtes connecté à un Hub, la commande utilise ce Hub. Pour votre propre ordinateur, exécutez la commande dans un onglet de cet ordinateur, ou déconnectez-vous du Hub avec `leapmux auth logout`.
- **La commande refuse la clé d’un Worker :** [vérifiez la clé](/docs/machines/workers/#when-the-key-of-a-machine-changed) avant de l’accepter.
- **Un message qui commence par `-` échoue, car il est pris pour une option inconnue :** placez `--` devant le message, comme dans `leapmux agent send tests -- "-v is the verbose flag"`.

## Pages associées {#related}

- [Configurer les outils de développement](/docs/cli/developer-tools/) : installez la commande, sa complétion et les skills sur chaque machine.
- [Attendre des agents, des terminaux et des événements](/docs/cli/waits-and-events/) : l’étape suivante pour un script.
- [Accéder à un service d’une autre machine](/docs/machines/tunnels/) : ouvrez un port d’une autre machine avec `leapmux tunnel`.
- [Référence de la CLI](/docs/reference/cli-reference/) : noms courts, codes de sortie, variables et fichiers.
