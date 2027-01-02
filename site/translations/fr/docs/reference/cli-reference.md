---
title: "Référence de la CLI"
description: "Les règles communes à toutes les commandes leapmux : noms courts, options globales, codes de sortie, choix du Hub, variables d’environnement et fichiers."
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

Cette page rassemble les informations valables pour toutes les commandes `leapmux`. Pour les arguments et les options d’une commande précise, consultez la page [Référence des commandes](/docs/reference/commands/). Pour découvrir la commande, commencez par la page [Utiliser la ligne de commande](/docs/cli/cli-guide/).

## Groupes de commandes de premier niveau et options globales {#top-level-command-groups-and-global-flags}

`leapmux --help` affiche les mêmes groupes :

| Groupe | Commandes | Référence |
|---|---|---|
| Daily Work | `tree`, `digest`, `search`, `show`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `computer`, `events`, `notify`, `notification`, `usage`, `memory`, `role`, `automation` | [Espaces de travail et onglets](/docs/reference/commands/workspaces-and-tabs/), [recherche](/docs/reference/commands/search/), [agents](/docs/reference/commands/agents/), [artefacts](/docs/reference/commands/artifacts/), [terminaux](/docs/reference/commands/terminals/), [navigateur](/docs/reference/commands/browser/), [Computer](/docs/reference/commands/computer/), [événements](/docs/reference/commands/workers-and-events/), [utilisation](/docs/reference/commands/usage/), [mémoire partagée et rôles](/docs/reference/commands/memory/), [automatisations](/docs/reference/commands/automations/) |
| Files & Git | `file`, `git`, `worktree` | [Git et fichiers](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [Disposition et fenêtres](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel`, `setup` | [Authentification et session](/docs/reference/commands/auth-and-session/), [Workers](/docs/reference/commands/workers-and-events/), [outils de développement](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [Admin](/docs/reference/commands/admin/), [rpc](/docs/reference/commands/auth-and-session/), [recover](/docs/reference/commands/recover/) |
| Meta | `guide`, `skill`, `version`, `commands`, `completion`, `help` | [Outils de développement](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`, `up`, `down` | [Daemon](/docs/reference/commands/daemon/) |

`up` est l’abréviation de `daemon solo start`, et `down` celle de `daemon solo stop`. `rpc` appelle une procédure du Hub ou d’un Worker qui n’a pas de commande dédiée. Cette commande n’effectue aucune des [vérifications de sécurité](/docs/cli/cli-guide/#what-a-command-refuses) des autres commandes.

Un programme peut lire les mêmes informations : `leapmux commands [prefix] --json` affiche chaque commande avec ses arguments, ses options et des exemples. `--compact` omet les descriptions, les exemples et les options facultatives. `leapmux guide` affiche un guide destiné aux agents de programmation.

### Options globales {#global-flags}

| Option | Valeur par défaut | Effet |
|---|---|---|
| `--hub <url>` | Voir [Ordre de résolution du Hub](#hub-resolution-order) | Utilise ce Hub |
| `--ssh <target>` | Aucune | Utilise cette machine [via SSH](/docs/cli/remote-commands/) : un hôte enregistré, un hôte de `~/.ssh/config`, `user@host[:port]` ou `ssh://…` |
| `--via-worker <worker>` | Choisie par la commande | Sélectionne le Worker qui exécute `ssh` |
| `--json` | Désactivée | Affiche une ligne de JSON pour chaque résultat |
| `--format <format>` | `text` | `text`, `json`, `ndjson` ou `tsv` |
| `-q`, `--quiet` | Désactivée | N’affiche que les ID, un par ligne |
| `--fields <names>` | Tous | N’affiche que ces colonnes ou ces champs, séparés par des virgules |
| `--no-header` | Désactivée | Omet la ligne d’en-tête d’un tableau |
| `-w`, `--wide` | Désactivée | Affiche les ID complets et les valeurs longues |
| `--color <when>` | `auto` | `auto`, `always` ou `never` |
| `-v`, `--version` | | Affiche la version du programme. Seule la commande `leapmux` elle-même accepte cette option. |

Ne combinez pas `--quiet` avec `--json` ou `--format`. Quelques commandes refusent certaines de ces options. La page [Référence des commandes](/docs/reference/commands/) les répertorie.

`leapmux version` affiche aussi la version du Hub et celle du Worker.

### Noms courts {#short-names}

Ces noms ne changent pas : un script peut donc les utiliser. Un nom que vous abrégez vous-même, comme `works` pour `workspace`, peut correspondre à deux commandes dans une version ultérieure.

| Nom court | Commande |
|---|---|
| `lmx` | `leapmux` |
| `ag`, `term`, `br`, `cu` | `agent`, `terminal`, `browser`, `computer` |
| `ws`, `wt`, `wk`, `win` | `workspace`, `worktree`, `worker`, `window` |
| `ev`, `notif`, `tun`, `ctx` | `events`, `notification`, `tunnel`, `context` |
| `pref`, `prefs`, `skills` | `settings`, `settings`, `skill` |
| `overview`, `ps` | `tree` |
| `ls`, `mv`, `cat` | `list`, `move`, `read` |
| `rm` | `close`, `delete` ou `remove`, selon celle dont dispose le groupe |
| `new` | `create` |
| `agent req`, `agent msg`, `agent q` | `agent requests`, `agent messages`, `agent queue` |
| `file grep`, `file find` | `file search`, `file glob` |
| `tunnel fwd`, `tunnel nc` | `tunnel forward`, `tunnel connect` |

### Durées {#durations}

Une option comme `--timeout` accepte `ms`, `s`, `m` et `h`, par exemple `90s` ou `1h30m`. Les commandes `daemon` et les fichiers de configuration acceptent aussi `d` et `w`, et un nombre sans unité y désigne des secondes.

## Codes de sortie {#exit-codes}

Toutes les commandes utilisent ces codes de sortie. Avec `--json`, une commande qui échoue affiche `{"error": …}` sur la sortie standard, avec les champs `code`, `message`, `hints` et `retryable`.

| Code de sortie | `code` dans l’erreur | Signification | Que faire |
|---|---|---|---|
| 0 | | Réussite | Continuez. |
| 1 | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | Le Hub, le Worker ou une vérification a refusé la requête, ou une opération y a échoué. | Lisez le message. Pour `conflict`, examinez l’état actuel. Un `--request-id` déjà utilisé avec un autre message provoque aussi `conflict`. |
| 2 | `usage` | La ligne de commande est incorrecte, ou un choix obligatoire est absent. LeapMux n’a rien envoyé. | Corrigez la commande. |
| 3 | `not_logged_in`, `permission_denied` | Aucune authentification valide, ou une autorisation manquante | Connectez-vous à nouveau à votre compte, ou utilisez un jeton qui dispose de plus d’autorisations. |
| 4 | `not_found`, `ambiguous_target` | Aucun objet ne correspond, ou plusieurs correspondent. | Utilisez l’ID. |
| 5 | `self_target_refused`, `tab_busy_refused` | La commande fermerait l’onglet dans lequel elle s’exécute, ou arrêterait un travail en cours. | Attendez, ou ajoutez l’option indiquée dans le message. |
| 5 | `agent_waiting` | L’agent attend une réponse : votre message n’a donc pas été envoyé. | Exécutez `leapmux agent requests`. |
| 5 | `browser_refused` | Le Worker a refusé une commande `browser`. | Lisez la raison dans le message. |
| 5 | `computer_refused` | Le Worker a refusé une commande `computer`. | Lisez la raison dans le message. |
| 5 | `conflict` | `git branch delete` ou `worktree remove` : la suppression ferait perdre des commits ou des modifications non validées. | Conservez ce travail, ou vérifiez-le et ajoutez `--force`. |
| 5 | `conflict` | `file put` ou `file get` : la destination existe. `worker exec` : le fichier d’état existe. `worktree preview` ou `verify` : un checkout a changé, ou `--allow-transfer` est absent. `worktree overlap --fail-on conflict` : la commande n’a pas pu tester chaque fusion. `worktree forget` : l’exécution peut encore être active. | Choisissez un autre fichier, ou prenez la décision que demande le message. |
| 6 | `timeout`, `not_found`, `conflict`, ou aucune erreur | Une attente a pris fin avant que sa condition soit remplie. Avec `not_found`, l’onglet s’est fermé, ou quelqu’un a supprimé le message. Avec `conflict`, aucune réponse ne correspondait au schéma. | Examinez l’agent ou le terminal. |
| 7 | `worker_offline`, `unavailable` | Le Hub ou le Worker n’est pas disponible actuellement. `retryable` a la valeur `true`. | Réessayez plus tard. |
| 7 | | `worktree overlap`, `verify` ou `cancel` : le résultat ne couvre pas tous les checkouts ou toutes les machines. | Examinez la couverture dans le résultat. |
| 8 | | `daemon <mode> status` uniquement : le service est arrêté. | |
| 130 | | Vous avez appuyé sur `Ctrl+C`. Dans ce cas, `leapmux events` se termine avec le code 0. | |

Deux commandes renvoient d’autres codes :

- `worker exec` se termine avec le code du programme qu’elle a exécuté. Avec `--json`, elle se termine avec le code 1 lorsque le programme a échoué.
- `daemon <mode> status` se termine avec le code 0 lorsque le service est en cours d’exécution, même si un Worker n’a actuellement aucune connexion à son Hub. Elle se termine avec le code 1 lorsque le service a échoué ou ne répond pas.

Une commande `browser` se termine aussi avec le code 7 pendant que le Worker télécharge son navigateur, et lorsque le Worker ne dispose d’aucun navigateur qui fonctionne.

## Ordre de résolution du Hub {#hub-resolution-order}

Une commande utilise la première de ces sources qui existe :

| Ordre | Source | Remarques |
|---|---|---|
| 1 | `--hub <url>` | Également dans un onglet. `browser`, `computer`, `artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise` avec des fichiers ou un manifeste et `artifact group create` refusent cette option dans un onglet, et `admin` ne s’y exécute pas. |
| 2 | L’onglet | `LEAPMUX_CONTROL_SOCK` relie une commande exécutée dans un onglet à son Worker. |
| 3 | `LEAPMUX_HUB` | |
| 4 | Le Hub enregistré | Vous l’enregistrez avec `leapmux context use --hub <url>` ou `leapmux auth use <url>`. |
| 5 | La seule authentification | Utilisée lorsque cet ordinateur possède exactement une authentification enregistrée. |
| 6 | LeapMux sur cet ordinateur | Utilisé uniquement lorsqu’aucune authentification n’est enregistrée. La commande recherche un mode en cours d’exécution : `solo`, puis `dev`, puis `hub`. |

La dernière source est désactivée lorsque `LEAPMUX_CONTROL_CONFIG_DIR` ou `LEAPMUX_CONTROL_STATE_DIR` est définie.

Si aucune source ne convient, la commande échoue avec le message « no Hub selected » (aucun Hub sélectionné). Avec `--ssh`, de nombreuses commandes [fonctionnent alors sans Hub](/docs/cli/remote-commands/#without-a-hub).

## Ordre de résolution du Worker {#worker-resolution-order}

Une commande qui s’exécute sur un seul Worker utilise le premier de ces éléments :

1. L’argument `<worker>`, `--worker` ou `--ssh`
2. `LEAPMUX_SSH`
3. Le Worker de l’onglet
4. La machine que vous avez enregistrée avec `leapmux context use --ssh <host>` ou `leapmux context use --worker <worker>`
5. Votre seul Worker en ligne

`file put` et `file get` nécessitent toujours `--worker` ou `--ssh`. Pour `leapmux agent open --role <role>`, si le rôle est un rôle du compte dont tous les agents n’autorisent qu’un seul Worker précis et que vous n’indiquez ni `--worker` ni `--ssh`, la commande utilise ce Worker (les rôles de dépôt ne modifient pas le Worker sélectionné). Sans `--worker` ni `--ssh`, `agent search`, `usage` et les [commandes de recherche d’artefacts ou de groupes](/docs/workspace/artifacts/#read-from-another-worker) interrogent tous vos Workers en ligne.

## Services locaux {#local-services}

`leapmux daemon <mode>` contrôle LeapMux sur cet ordinateur. Le mode est `solo`, `hub`, `worker` ou `dev`. La page [Modes d’exécution](/docs/self-hosting/run-modes/) les compare, et la page [Exécuter en tant que service](/docs/self-hosting/services/) explique les étapes. Les [commandes daemon](/docs/reference/commands/daemon/) et les [commandes recover](/docs/reference/commands/recover/) disposent de pages qui décrivent toutes les options.

| Commande | Effet |
|---|---|
| `daemon <mode> start` | Installe le service s’il n’existe pas, le démarre et attend qu’il soit prêt |
| `daemon <mode> stop` | Arrête le service et attend qu’il soit arrêté |
| `daemon <mode> restart` | L’arrête et le démarre à nouveau en tant que service |
| `daemon <mode> status` | Affiche l’état, l’adresse et le dernier échec |
| `daemon <mode> logs` | Affiche le journal du dernier démarrage. `-f` le suit en continu. |
| `daemon <mode> enable` | Installe le service pour un démarrage à l’ouverture de session ou avec le système, sans le démarrer |
| `daemon <mode> disable` | Supprime le service. Arrêtez-le d’abord. |
| `daemon <mode> run` | S’exécute au premier plan, sans service, pour un conteneur |
| `daemon worker register` | Enregistre cet ordinateur comme Worker, sans démarrer celui-ci |
| `daemon worker deregister` | Annule l’enregistrement du Worker de cet ordinateur, une fois celui-ci arrêté |
| `daemon worker cross-worker-pins` | Répertorie et supprime les clés d’autres Workers enregistrées par ce Worker |
| `daemon worker browser` | Installe et vérifie le navigateur utilisé par les onglets de navigateur |
| `daemon worker computer` | Installe et vérifie le programme utilisé par les [onglets Computer](/docs/workspace/computer-setup/), et active ou désactive Computer Use |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json` affiche une seule ligne `{"data": <report>}`. Une valeur indisponible est `null`.

| Champ | Valeur |
|---|---|
| `instance_id`, `mode` | Texte |
| `execution` | `service` ou `foreground` |
| `startup` | `login` ou `boot` |
| `configured` | `true` lorsque le service correspond à ses paramètres enregistrés |
| `process` | `state`, `pid` et `started_at`. L’état est `starting`, `running`, `stopping`, `stopped`, `failed` ou `unresponsive`. |
| `readiness` | `starting`, `ready`, `ready_for_setup` ou `failed` |
| `url` | L’adresse à ouvrir dans un navigateur. `null` pour un Worker, pour un service arrêté et en l’absence d’adresse TCP |
| `registration` | `state`, `worker_id` et `hub_url`. L’état est `not_applicable`, `unregistered`, `pending`, `registered` ou `invalid`. |
| `worker_key_sha256` | Le [condensat de la clé](/docs/machines/workers/#when-the-key-of-a-machine-changed) du Worker, y compris pour le Worker des modes `solo` et `dev` |
| `connection` | `state` et `last_error`. L’état est `not_applicable`, `pending_setup`, `connecting`, `connected` ou `disconnected`. |
| `attempt` | Le dernier démarrage : `id`, `started_at`, `ended_at`, `exit_code`, `error` et `log_path` |
| `diagnostics` | Une liste d’extraits du journal, chacun avec `kind`, `title`, `body` et `source` |

### Trois commandes qui annulent l’enregistrement d’un Worker {#three-commands-that-deregister-a-worker}

| Commande | Worker concerné | Où l’exécuter |
|---|---|---|
| `leapmux daemon worker deregister` | Le Worker de cet ordinateur | Sur cet ordinateur, après avoir arrêté le Worker. Elle supprime aussi les identifiants enregistrés et conserve les conversations. |
| `leapmux worker deregister <worker>` | L’un de vos Workers | N’importe où, avec votre propre authentification |
| `leapmux admin worker deregister <worker>` | Le Worker de n’importe quel utilisateur | En dehors d’un onglet, en tant qu’administrateur |

## Variables d’environnement {#environment-variables}

### Variables que vous définissez pour une commande {#variables-that-you-set-for-a-command}

| Variable | Effet |
|---|---|
| `LEAPMUX_HUB` | Le Hub, lorsque vous n’indiquez pas `--hub` et que la commande ne s’exécute pas dans un onglet |
| `LEAPMUX_SSH` | La machine SSH, lorsque vous n’indiquez ni `--ssh` ni `--worker` |
| `LEAPMUX_CONTROL_CONFIG_DIR` | Le dossier de [tous les fichiers de la commande](#files-of-the-leapmux-command) : les valeurs par défaut enregistrées, les authentifications et les clés |
| `LEAPMUX_CONTROL_STATE_DIR` | Le dossier des authentifications et des clés uniquement |
| `LEAPMUX_CONTROL_NO_PROMPT` | Avec n’importe quelle valeur, la commande ne pose jamais de question et n’affiche aucune animation de progression. Elle échoue lorsqu’elle a besoin d’une réponse. Un onglet d’agent et `CI=true` ont le même effet. |
| `LEAPMUX_FOCUS_NEW` | `1` affiche immédiatement chaque nouvel onglet, et `0` l’ouvre en arrière-plan. `--focus` et `--no-focus` sont prioritaires. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | Avec n’importe quelle valeur, le programme `leapmux` lancé dans un onglet exécute lui-même chaque commande. Sans cette variable, un programme d’une autre version transmet la commande à la version de l’onglet. |
| `NO_COLOR`, `CLICOLOR_FORCE` | Désactivent ou activent les couleurs lorsque `--color` a la valeur `auto` |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Déplacent les [dossiers de LeapMux](#files-and-directories). Chaque valeur doit être un chemin complet. |
| `LEAPMUX_RUNTIME_DIR` | Le dossier des sockets. Définissez un chemin court lorsque LeapMux signale que le chemin d’un socket est trop long. |

**Pour séparer un script de votre propre authentification, définissez uniquement `LEAPMUX_CONTROL_CONFIG_DIR`, avec un nouveau dossier.** `LEAPMUX_CONTROL_STATE_DIR` ne suffit pas : la commande lit alors encore votre propre `context.json`. Si vous y avez enregistré un Hub, la commande utilise ce Hub, et non celui de la nouvelle authentification.

### Variables dans un onglet {#variables-in-a-tab}

LeapMux définit ces variables dans chaque agent et chaque terminal. Lisez-les, mais ne les définissez pas.

| Variable | Définie dans | Valeur |
|---|---|---|
| `LEAPMUX_DIR` | Tous | [Le dossier des fichiers temporaires](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | Tous | Le socket auquel `leapmux` se connecte |
| `LEAPMUX_CONTROL_TOKEN` | Tous | Les identifiants de cet onglet |
| `LEAPMUX_CONTROL_USER_ID` | Tous | Votre ID d’utilisateur |
| `LEAPMUX_CONTROL_WORKER_ID` | Tous | Le Worker de l’onglet |
| `LEAPMUX_CONTROL_CLI` | Tous, sauf avec le fichier `.AppImage` | Le chemin complet du programme `leapmux` qui correspond au Worker |
| `LEAPMUX_CONTROL_WORKING_DIR` | Tous | Le dossier dans lequel l’onglet a démarré |
| `LEAPMUX_CONTROL_TAB_ID`, `LEAPMUX_CONTROL_TAB_TYPE` | Tous, sauf les terminaux Quake | L’ID de l’onglet, et `agent` ou `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminaux | L’ID du terminal |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agents | L’agent, qui est aussi la valeur par défaut de `--provider` |

Un onglet ne reçoit jamais les valeurs de l’onglet qui l’a ouvert.

### Variables d’un Worker {#variables-of-a-worker}

Un Worker lit ces variables à son démarrage. La page [Exécuter en tant que service](/docs/self-hosting/services/) montre comment définir des variables pour un service.

| Variable | Effet |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`, `LEAPMUX_SHELLS` | Sélectionnent les [shells des onglets de terminal](/docs/workspace/terminals/) |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | Le modèle d’un nouvel agent lorsque vous n’en choisissez aucun. `<AGENT>` est `CLAUDE`, `CODEX`, `COPILOT`, `ANTIGRAVITY`, `GROK`, `MUSE`, `DEVIN`, `OPENCODE`, `COMMANDCODE`, `PI`, `OHMYPI`, `HERMES`, `ZCODE`, `QODER` ou `DEEPSEEK_HARNESS`. |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | Le niveau d’effort d’un nouvel agent lorsque vous n’en choisissez aucun, pour les mêmes agents. Pour Claude Code, cette variable ne fonctionne que si vous définissez ou choisissez aussi un modèle. |
| `LEAPMUX_ZCODE_SCRIPT`, `LEAPMUX_ZCODE_NODE` | Le chemin de `zcode.cjs`, et le binaire Node.js qui l’exécute, lorsque LeapMux ne trouve pas ZCode |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | Le chemin complet d’un dossier qui contient une authentification GitHub CLI. `leapmux worktree inspect --verbose` l’utilise pour lire les pull requests et leurs vérifications. Le Worker n’utilise aucune autre authentification GitHub à cette fin. |

Le programme qui exécute `ssh`, c’est-à-dire un Worker ou la commande `leapmux`, lit aussi ces variables :

| Variable | Effet |
|---|---|
| `LEAPMUX_SSH_CONFIG` | Un autre fichier à la place de `~/.ssh/config` |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Un autre fichier pour les clés d’hôte connues |
| `LEAPMUX_SSH_WORKER_BINARY` | Un programme `leapmux` de cet ordinateur à copier sur la machine SSH |
| `LEAPMUX_RELEASES_URL` | L’adresse HTTPS des fichiers des versions publiées. La valeur par défaut est `https://leapmux.dev/releases`. |
| `LEAPMUX_CHANNEL` | `default`, `stable` ou `prerelease`. Un build de développement utilise `prerelease`, et une version publiée utilise `default`. |

La plupart des options d’un Hub ou d’un Worker possèdent aussi une variable qui commence par `LEAPMUX_HUB_` ou `LEAPMUX_WORKER_`. Une option dont le nom contient un point, comme `storage.type`, n’en possède aucune. La page [Référence de configuration](/docs/self-hosting/configuration-reference/) répertorie toutes les options. Un conteneur lit également [`LEAPMUX_MODE`](/docs/self-hosting/containers/).

## Fichiers et répertoires {#files-and-directories}

Pour votre compte du système d’exploitation, LeapMux conserve ses fichiers dans cinq dossiers :

| Dossier | macOS et Linux | Windows | Variable `XDG_*` |
|---|---|---|---|
| Configuration (config) | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| Données (data) | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| État (state) | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| Cache | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| Exécution (runtime) | `/tmp/leapmux-<uid>` | Un sous-dossier du dossier temporaire | `$XDG_RUNTIME_DIR/leapmux` |

### Fichiers d’un Hub et d’un Worker {#files-of-a-hub-and-a-worker}

`<mode>` est `solo`, `hub`, `worker` ou `dev`. `<data>` est le dossier de données du mode. En mode `solo` et `dev`, le dossier de données et le dossier d’état contiennent chacun un dossier `hub` et un dossier `worker` avec les fichiers de ces deux composants.

| Fichier | Contenu |
|---|---|
| `<config>/<mode>/<mode>.yaml` | Vos options. LeapMux fonctionne aussi sans ce fichier. |
| `<data>/` | Par défaut, le dossier `<mode>` dans le dossier de données de votre compte. `--data-dir` en sélectionne un autre. |
| `<data>/hub.db` | La base de données d’un Hub qui utilise SQLite |
| `<data>/encryption.key` | Le fichier de clés d’un Hub. Gardez-le secret. |
| `<data>/worker.db` | Les conversations, les files d’attente et les terminaux d’un Worker, les titres de tous vos espaces de travail et la mémoire partagée |
| `<data>/credentials.json` | L’enregistrement d’un Worker, avec ses clés privées. Gardez-le secret. |
| `<data>/lifecycle/` | Les verrous et l’état du service en cours d’exécution. Ne modifiez pas ce contenu. |
| `<state>/<mode>/service.yaml` | Les paramètres enregistrés du service |
| `<state>/<mode>/logs/` | Les journaux du démarrage actuel et des dix démarrages précédents |
| `<state>/<mode>/pending-registration.json` | Un enregistrement inachevé, avec des clés privées. LeapMux supprime ce fichier lorsque l’enregistrement réussit ou lorsque le Hub refuse l’enregistrement. |
| `<state>/<mode>/cross-worker-pins.json` | Les clés d’autres Workers auxquelles ce Worker fait confiance |
| `<state>/worker-directories/` | L’emplacement du répertoire de données de chaque Worker de cet ordinateur. `leapmux daemon worker computer` s’en sert pour trouver les Workers. |
| `<data>/hub.db.setup.lock`, `<data>/worker.db.setup.lock` | Des fichiers vides. Grâce à eux, un seul programme à la fois crée ou met à jour la base de données. |
| `<runtime>/…/hub.sock`, `endpoints.json` | Le socket local d’un service en cours d’exécution, et ses adresses |

Lorsque vous sélectionnez un dossier de données situé en dehors du dossier de données de votre compte, l’état se trouve dans `<state>/instances/<id>/`. Un script doit lire l’état avec `status --json` et non à partir de ces fichiers.

En mode Solo, LeapMux Desktop utilise les fichiers du mode `solo`, mais écrit [ses propres journaux](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) dans `<state>/desktop/logs/`.

### Fichiers de la commande `leapmux` {#files-of-the-leapmux-command}

| Fichier | Contenu |
|---|---|
| `<config>/control/context.json` | Les valeurs que `leapmux context use` enregistre |
| `<config>/control/ssh-hosts.json` | Les machines SSH auxquelles la commande se connecte elle-même |
| `<state>/control/credentials/<hub>.json` | Vos identifiants pour un Hub. Gardez ce fichier secret. |
| `<state>/control/<hub>/pins.json` | Les clés des Workers auxquelles la commande fait confiance |

`LEAPMUX_CONTROL_CONFIG_DIR` remplace les deux dossiers, `<config>/control` et `<state>/control`. `LEAPMUX_CONTROL_STATE_DIR` ne remplace que `<state>/control`, même lorsque vous définissez les deux variables.

### Téléchargements {#downloads}

`<cache>/browser/chrome/` contient le navigateur utilisé par les onglets de navigateur, et `<cache>/ssh-binaries/` contient des programmes pour les machines SSH. Vous pouvez supprimer les deux dossiers. LeapMux télécharge à nouveau leur contenu.

`<cache>/computer/` contient le programme utilisé par les onglets Computer. Si vous le supprimez, réinstallez-le avec `leapmux daemon worker computer install`.

Pour une sauvegarde, consultez la page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/).

## Pages associées {#related}

- [Référence des commandes](/docs/reference/commands/) : les arguments et les options de chaque commande.
- [Référence de configuration](/docs/self-hosting/configuration-reference/) : les options d’un Hub et d’un Worker.
- [Attendre des agents, des terminaux et des événements](/docs/cli/waits-and-events/) : utilisez les codes de sortie dans un script.
