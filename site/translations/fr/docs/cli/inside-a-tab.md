---
title: "Commandes dans un onglet"
description: "Ce qu’un onglet LeapMux fournit à un agent ou un script (commande leapmux, authentification, dossier de fichiers temporaires) et ce qu’il ne peut pas faire."
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

Un agent ou un script qui s’exécute dans un onglet de LeapMux peut utiliser la commande `leapmux` sans aucune configuration. Cette page explique ce qu’un onglet fournit à une commande, ce qu’il refuse et comment un script vous informe de son travail.

## Ce qu’un onglet fournit à une commande {#what-a-tab-gives-to-a-command}

- **La commande :** `leapmux` et `lmx` figurent dans le `PATH`, dans la version qui correspond à la machine. Seule la version `.AppImage` de LeapMux Desktop ne les contient pas.
- **Une authentification :** le Worker détient un seul jeu d’identifiants, rattaché à votre compte, pour tous ses onglets. Ces identifiants donnent accès à tous vos espaces de travail et à toutes vos machines, et pas seulement à cet onglet. Ils cessent d’être valables à la fermeture du dernier agent ou terminal du Worker.
- **Des valeurs par défaut :** `self` désigne l’onglet lui-même. Un nouvel agent ou un nouveau terminal s’ouvre à côté, sur la même machine et dans le même dossier.
- **Un dossier pour les fichiers temporaires :** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) contient son chemin.

Pour savoir au nom de quel onglet une commande agit, exécutez :

```sh
leapmux whoami
```

LeapMux transmet ces informations dans des variables d’environnement, comme `LEAPMUX_CONTROL_TAB_ID`. La page [Référence de la CLI](/docs/reference/cli-reference/#variables-in-a-tab) les répertorie. Ne les définissez pas vous-même.

Un [terminal Quake](/docs/workspace/terminals/#quake-terminal) appartient à un dossier et non à un onglet. Dans ce terminal, `self` désigne le terminal ou la machine. Une commande destinée à un onglet ou à un agent a besoin d’une cible.

## Ce qu’un onglet ne peut pas faire {#what-a-tab-cannot-do}

Les identifiants des onglets autorisent moins d’actions que votre propre authentification :

- **Administration :** `leapmux admin` ne s’exécute pas dans un onglet.
- **Espaces de travail :** un onglet ne peut ni créer, ni renommer, ni archiver, ni supprimer un espace de travail ordinaire. La création, la modification ou la suppression d’une [automatisation](/docs/automations/) crée, renomme ou supprime son propre espace de travail par l’intermédiaire du Worker.
- **Votre compte :** `leapmux settings`, `leapmux auth`, `leapmux worker rename`, `leapmux worker deregister`, `leapmux worker key` et `leapmux worker email-instructions` n’utilisent pas les identifiants des onglets. Ces commandes fonctionnent là où LeapMux s’exécute en mode Solo. Sur une autre machine, il faut d’abord exécuter `leapmux auth login`. Les agents de cette machine peuvent ensuite utiliser eux aussi cette authentification.
- **Un autre Hub :** `leapmux browser` et chaque commande qui publie un artefact refusent `--hub`, car elles agissent pour cet onglet. Il s’agit de `leapmux artifact publish`, `leapmux artifact revise`, `leapmux artifact group publish`, `leapmux artifact group revise` avec des fichiers ou un manifeste et `leapmux artifact group create`. Avec `--hub`, les autres commandes utilisent votre propre authentification.
- **Machines SSH :** seules les commandes `leapmux ssh list` et `leapmux ssh get` fonctionnent. Une commande avec `--ssh` peut utiliser les machines qui sont déjà connectées.
- **Ses propres autorisations :** un agent ne peut pas répondre à ses propres questions ni à ses propres demandes d’approbation. Il peut modifier son propre modèle et son propre niveau d’effort, mais pas ses autorisations. Il ne peut s’envoyer aucune commande slash, sauf `/clear` et `/compact`. Un terminal, un agent ou une automatisation qu’il a ouvert ou modifié ne peut pas non plus contourner ces limites à sa place. En revanche, un agent peut faire tout cela pour un autre agent, sauf pour celui qui l’a ouvert.
- **Les règles de la mémoire partagée :** un agent peut lire la [mémoire partagée](/docs/workspace/shared-memory/) et modifier les entrées, les rôles, les instructions, les paramètres de la mémoire et les paramètres par défaut au démarrage. Les modifications d’entrées à fort impact ainsi que toute modification des rôles, des instructions, des paramètres de la mémoire ou des paramètres par défaut au démarrage s’appliquent immédiatement et publient une carte d’examen dans [Onglets qui ont besoin de vous](/docs/workspace/attention/), même lorsque la mémoire partagée est désactivée. Un agent ne peut ni retirer ni reporter une carte d’examen, ni répondre aux questions liées à un changement de dépôt distant ou à une correspondance de fichier, ni associer des dépôts, ni importer des notes.
- **Lui-même :** un onglet ne peut se fermer ou redémarrer lui-même qu’avec `--allow-self`.

La page [Modèle de confiance](/docs/security/trust-model/) explique à quoi ces identifiants donnent accès.

## Conserver les fichiers temporaires dans LEAPMUX_DIR {#keep-scratch-files-in-leapmux_dir}

Dans chaque agent et chaque terminal, la variable `LEAPMUX_DIR` contient le chemin du dossier `.leapmux` situé à la racine du dépôt. En dehors d’un dépôt, ce dossier se trouve dans le dossier de travail. Chaque worktree possède le sien.

Écrivez un fichier dans le sous-dossier `tmp` de ce dossier, puis transmettez le chemin à une commande :

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **Écrivez `${LEAPMUX_DIR:?}` avec `:?` :** la commande s’arrête alors lorsque la variable est vide. Sans ce contrôle, `"$LEAPMUX_DIR/tmp"` devient `/tmp`, que tous les programmes de la machine partagent.
- **Donnez à un autre agent le chemin complet, et non la variable :** la variable `LEAPMUX_DIR` d’un agent situé dans un autre worktree a une autre valeur. L’argument de `--file` ne pose pas de problème, car c’est votre propre shell qui lit le fichier.
- **En dehors de LeapMux :** définissez vous-même la variable dans le dossier du dépôt :

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

LeapMux utilise lui-même ces dossiers :

| Dossier | Contenu | Ignoré par Git |
| --- | --- | --- |
| `plans` | Une copie de chaque plan d’un agent | Oui |
| `uploads` | Les pièces jointes que LeapMux enregistre pour un agent | Oui |
| `ledgers` | Les notes que les agents tiennent à jour pendant une longue tâche | Oui |
| `tmp` | Les fichiers temporaires | Oui |
| `conf` | Paramètres d’équipe validés dans Git, comme `roles.yaml` pour les [rôles de dépôt](/docs/workspace/shared-memory/#share-roles-in-a-repository) | Non |

LeapMux ajoute les quatre premiers à `.git/info/exclude`, une liste de fichiers ignorés qui n’existe que dans votre copie du dépôt. Votre fichier `.gitignore` ne change pas.

## Ouvrir des onglets enfants {#open-child-tabs}

Un onglet enfant s’affiche sous son parent dans la barre latérale et se ferme avec lui. Un agent qui démarre des agents auxiliaires utilise cette possibilité, afin que vous voyiez quels onglets vont ensemble :

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- Sans `--child`, un nouvel onglet n’a pas de parent. Cela vaut aussi pour un onglet ouvert par un agent.
- `--parent <tab>` sélectionne un autre parent. Cette option fonctionne aussi dans un shell en dehors de LeapMux. Seul un agent ou un terminal peut être un parent.
- Un onglet que vous ouvrez avec `--child` ou `--parent` démarre avec `--attention delegated`, ce qui empêche ses alertes d’apparaître dans les notifications de l’utilisateur tant que le parent le supervise. Indiquez `--attention normal` pour notifier directement l’utilisateur, ou `--attention muted` pour désactiver toutes les notifications de l’onglet.
- `leapmux tab set-parent <tab> <parent>` place un onglet ouvert sous un autre ; `leapmux tab set-parent <tab> --top-level` l’en retire et rétablit le mode `normal` pour un onglet délégué. Les deux onglets doivent se trouver dans le même espace de travail.
- `leapmux tab set-attention <tab> <normal|delegated|muted>` modifie le mode de notification d’un onglet ouvert.

Un onglet enfant peut utiliser un autre dossier, un autre worktree ou une autre machine.

## Informer l’utilisateur {#tell-the-user-what-happens}

Attribuez une clé distincte à chaque script avec `--key`. L’onglet affiche l’entrée la plus récente. Si vous définissez un nouvel état avec la même clé, vous remplacez toute l’entrée. Si vous effacez cette entrée et qu’il en reste d’autres, l’onglet affiche la plus récente d’entre elles.

Dans cet exemple, le script indique sa progression, signale un échec, puis efface sa propre entrée.

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

Les tons disponibles sont `neutral`, `success`, `warning` et `error`. Si vous omettez `--progress`, le pourcentage disparaît de l’entrée. L’entrée est conservée jusqu’à ce que vous la remplaciez ou l’effaciez, que l’onglet se ferme ou que son Worker s’arrête.

Pour [afficher les étapes clés dans vos propres skills](/docs/cli/agent-skills/#show-milestones-in-your-own-skills), transmettez à votre agent le guide intégré qu’affiche la commande `leapmux guide tab-status`.

Envoyez une notification à chaque fenêtre LeapMux ouverte. Lorsque la fenêtre est masquée, vous recevez aussi une notification de bureau, si vous avez activé **Desktop notifications** :

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

Si LeapMux identifie l’onglet d’agent ou de terminal qui a envoyé la notification, cliquez sur le bouton de la notification pour ouvrir cet onglet. Pour ouvrir une autre destination, utilisez `--tab <tab>` ou `--workspace <workspace>`.

Placez un onglet au premier plan dans chaque fenêtre ouverte avec `leapmux tab reveal <tab>`.

Pour remettre un rapport ou un fichier à l’utilisateur, publiez un [artefact](/docs/workspace/artifacts/).

## En cas de problème {#if-something-goes-wrong}

- **Le shell ne trouve pas `leapmux` :** la machine exécute la version `.AppImage`, ou le profil de votre shell a remplacé le `PATH`. Dans le second cas, exécutez `"$LEAPMUX_CONTROL_CLI"`, qui contient le chemin complet de la commande.
- **Un autre `leapmux` s’exécute en premier :** cela ne pose aucun problème. Lorsque votre profil place une autre version en tête du `PATH`, ce programme transmet la commande à la version de l’onglet. Définissez `LEAPMUX_NO_CONTROL_HANDOFF=1` pour empêcher ce comportement.
- **« no Hub selected » :** la commande exige [votre propre authentification](#what-a-tab-cannot-do).
- **« not allowed for delegation tokens » :** les identifiants des onglets n’autorisent pas cette commande. Exécutez-la dans un shell en dehors de LeapMux, ou effectuez l’action dans l’application.

## Pages associées {#related}

- [Attendre des agents, des terminaux et des événements](/docs/cli/waits-and-events/) : permettez à un script ou à un agent d’attendre d’autres agents.
- [Laisser un agent utiliser le navigateur](/docs/cli/agent-browser/) : ouvrez et vérifiez une page depuis un onglet.
- [Ouvrir un onglet](/docs/workspace/open-a-tab/#open-a-child-tab) : onglets parents et onglets enfants dans l’application.
