---
title: "Exécuter des commandes sur une autre machine"
description: "Exécutez un programme sur une autre machine, obtenez sa sortie et son code de sortie, échangez des fichiers et utilisez une machine joignable en SSH seulement."
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

Vous pouvez exécuter un programme sur chacune de vos machines depuis un seul shell. Les commandes de cette page ne nécessitent ni port ouvert ni ouverture de session sur l’autre machine, car elles utilisent la même connexion chiffrée que l’application. Une machine qui exécute des agents pour vous s’appelle un Worker.

Les exemples utilisent un Worker nommé `build-box`. `leapmux worker list` affiche les noms de vos Workers.

## Exécuter un programme {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

Vous voyez la sortie pendant que le programme s’exécute. Lorsque le programme prend fin, `leapmux worker exec` se termine avec le même code de sortie : un script échoue donc lorsque les tests échouent.

- Placez toutes les options de `leapmux` avant `--`. Tout ce qui suit constitue le programme et ses arguments. Vous pouvez omettre le nom du Worker pour utiliser le Worker par défaut.
- `--dir` attend un chemin complet sur le Worker, ou un chemin commençant par `~/` entre guillemets afin que le Worker le développe (`--dir '~/app'`). Sans cette option, le programme démarre dans votre dossier personnel sur le Worker.
- `--timeout 20m` arrête le programme au bout de 20 minutes, et la commande se termine avec le code 6. Sans cette option, aucune limite ne s’applique. La valeur maximale est de 24 heures.
- `--env NAME=value` définit une variable, et `--stdin` envoie votre entrée standard au programme.

LeapMux démarre directement le programme, sans shell. Pour utiliser `&&`, un pipe ou `*`, passez `--shell` (ou `--shell=<shell>`) avec une seule chaîne de commande après `--`. Lorsque le Worker ne trouve pas un programme comme `npm`, démarrez directement un shell de connexion tel que `bash -lc` afin qu’il lise le profil de votre compte :

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

Votre propre shell traite les signes `<` et `>` placés en dehors des guillemets. Cette commande envoie le fichier local `data` au Worker et écrit le résultat dans `data.gz` sur votre ordinateur :

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

Le programme ne dispose pas de terminal : il ne peut donc pas vous poser de question. Pour un programme qui a besoin d’un terminal, ouvrez un shell avec `leapmux worker shell name:build-box`, ou un [onglet de terminal](/docs/workspace/terminals/).

### Distinguer l’échec du programme d’un échec de la connexion {#tell-a-failed-program-from-a-failed-connection}

Un programme peut se terminer avec un code que `leapmux` utilise pour ses propres erreurs. Par exemple, 7 signifie aussi que le Worker n’est pas disponible. Lorsqu’un script doit faire la différence, enregistrez un rapport :

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

Le fichier ne doit pas exister au préalable. Après l’exécution, il contient `data` avec le code de sortie du programme, ou `error` avec la raison pour laquelle LeapMux n’a pas pu l’exécuter.

Avec `--json`, la commande affiche des enregistrements. La sortie du programme est encodée en base64, et le champ `.data.exit_code` du dernier enregistrement contient le code de sortie. La commande elle-même se termine alors avec le code 1 pour tout programme qui a échoué.

## Copier des fichiers {#copy-files}

Indiquez d’abord la source, puis la destination exacte. Le chemin sur le Worker doit être un chemin complet :

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| Option | Effet |
| --- | --- |
| `-r` | Copie un dossier. La destination ne doit pas exister. |
| `--mkdir` | Crée les dossiers parents manquants de la destination |
| `--overwrite` | Remplace un fichier existant. Sans cette option, la commande se termine avec le code 5. |
| `--dry-run` | Vérifie les deux chemins et ne copie rien. La commande lit l’intégralité de la source pour en déterminer la taille. |

- Une copie peut contenir au maximum 2 Gio et 100 000 fichiers et dossiers. Les deux machines doivent disposer d’espace libre pour une copie temporaire.
- LeapMux ne copie pas les liens symboliques. Un dossier qui en contient un fait échouer la commande.
- Utilisez `-` à la place du chemin local pour lire l’entrée standard ou pour écrire sur la sortie standard.
- Une copie qui dure plus de quelques secondes affiche sa progression sur la sortie d’erreur standard. Passez `-q` pour la masquer.

Pour copier du code source, `git push` et `git fetch` sont souvent plus simples.

## Utiliser une machine via SSH {#use-a-machine-over-ssh}

Si vous pouvez accéder à une machine avec `ssh`, vous pouvez l’utiliser dans les mêmes commandes, même si LeapMux ne s’y est jamais exécuté. Remplacez `gpu-box` par un hôte de votre configuration SSH ou par `user@host` :

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

Lors de la première utilisation, LeapMux copie son programme sur la machine. La page [Ajouter une machine via SSH](/docs/machines/ssh-hosts/) indique quels systèmes sont compatibles.

- Une commande qui accepte `--worker` accepte aussi `--worker ssh:gpu-box`.
- Pour utiliser la machine dans chaque commande, définissez `LEAPMUX_SSH=gpu-box`, ou exécutez `leapmux context use --ssh gpu-box`. Une option `--worker` présente dans la commande est prioritaire.
- Dans un script, SSH ne peut pas vous interroger au sujet d’une clé d’hôte inconnue. Vérifiez la clé et enregistrez-la une fois pour toutes : `leapmux ssh trust gpu-box`. Avec `--yes`, la commande ne demande pas de confirmation.
- Si votre Hub exige une authentification, LeapMux peut vous demander de [prouver votre identité](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) lors de la première connexion d’une machine. Un script ne peut pas fournir cette preuve : connectez donc la machine une fois avant l’exécution du script.

### Point de départ de la connexion SSH {#where-the-ssh-connection-starts}

| Votre situation | Ce qui exécute `ssh` |
| --- | --- |
| L’un de vos Workers peut exécuter `ssh`, par exemple votre propre ordinateur en mode Solo | Ce Worker. Si vous en avez plusieurs, sélectionnez-en un avec `--via-worker`. |
| Vous utilisez un Hub, mais aucun Worker de ce type n’est en ligne | L’ordinateur sur lequel vous saisissez la commande, jusqu’à la fin de celle-ci |
| Vous n’utilisez aucun Hub | L’ordinateur sur lequel vous saisissez la commande, jusqu’à la fin de celle-ci |
| Vous êtes dans un onglet de LeapMux | La commande n’établit aucune connexion. Elle ne peut utiliser que les machines déjà connectées. |

Lorsque l’ordinateur sur lequel vous saisissez la commande exécute `ssh`, chaque commande établit une nouvelle connexion. Pour que la machine reste connectée, exécutez `leapmux ssh bridge gpu-box` dans une autre fenêtre de terminal. Si la machine peut accéder elle-même au Hub, `leapmux ssh connect gpu-box` la connecte sans fenêtre ouverte.

### Sans Hub {#without-a-hub}

Si vous ne vous êtes jamais connecté à un Hub et que LeapMux ne s’exécute pas sur votre ordinateur, `--ssh` fonctionne tout de même. La commande démarre une instance temporaire et privée de LeapMux pour cette seule exécution. À la fin, elle supprime tout ce qu’elle a placé sur l’autre machine, à l’exception de son programme.

Ces commandes fonctionnent dans ce cas :

- `worker exec`, `worker shell`, `worker ping` et `worker info`
- `file list`, `read`, `search`, `put` et `get`
- `git` et `worktree`, sauf pour les instantanés et leurs vérifications
- `tunnel`, `usage`, `terminal shells` et `skill list`
- `agent open --wait`, `terminal open --wait`, `agent providers` et `agent sessions`

Les autres commandes, comme `tree`, `workspace`, `tab` ou `agent open` sans `--wait`, ont besoin d’une instance de LeapMux qui reste active. Démarrez-la d’abord avec `leapmux up`.

## En cas de problème {#if-something-goes-wrong}

- **La connexion est coupée pendant `worker exec` :** le Worker arrête le programme immédiatement, et vous ne savez pas si le programme est allé jusqu’au bout. Vérifiez l’état de la machine avant d’exécuter de nouveau une commande qui modifie quelque chose.
- **Un programme continue de s’exécuter après la fin de la commande ou après `Ctrl+C` :** LeapMux arrête le programme et les programmes que celui-ci a démarrés. Sous macOS et Linux, un programme qui se détache, comme un service en arrière-plan, peut subsister. Ne démarrez pas de services de cette façon.
- **Une copie prend fin sans résultat :** examinez la destination avant de répéter la commande.
- **`--ssh` échoue parce que votre Hub ne répond pas :** après une authentification, la commande utilise toujours ce Hub. Pour travailler [sans Hub](#without-a-hub) le temps d’une commande, attribuez à `LEAPMUX_CONTROL_CONFIG_DIR` le chemin d’un nouveau dossier vide.
- **SSH ne connaît pas la clé de la machine, ou la clé a changé :** consultez la page [Ajouter une machine via SSH](/docs/machines/ssh-hosts/).

## Pages associées {#related}

- [Vérifier le travail mené en parallèle avant de fusionner](/docs/guides/verify-parallel-work/) : testez les modifications combinées sur une autre machine.
- [Accéder à un service d’une autre machine](/docs/machines/tunnels/) : utilisez un port d’une machine distante.
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) et [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put) : toutes les options.
