---
title: "Mise à niveau, sauvegarde et désinstallation"
description: "Sauvegardez et restaurez un Hub LeapMux et ses Workers, installez une nouvelle version dans le bon ordre, revenez à l’ancienne et désinstallez une instance."
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

Cette page indique comment sauvegarder les données d’un Hub, comment installer une nouvelle version et comment désinstaller LeapMux d’un serveur. Pour LeapMux sur votre propre ordinateur, consultez les sections [Mettre à jour](/docs/getting-started/installation/#update) et [Désinstaller](/docs/getting-started/installation/#remove) de la page d’installation.

Les exemples utilisent un Hub qui s’exécute en tant que [service](/docs/self-hosting/services/), avec les répertoires par défaut et SQLite. Ouvrez une session avec le compte qui exécute le Hub, et non en tant que `root`. Pour Docker, consultez [la section consacrée aux conteneurs](#containers).

Si ce compte ne peut pas utiliser `sudo`, comme c’est le cas si vous avez suivi la page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/), exécutez chaque commande `sudo` de cette page avec un autre compte. Avec cet autre compte, exécutez aussi `sudo reboot` à la place de `leapmux daemon hub start` et de `leapmux daemon hub restart`. Le Hub [démarre alors avec le serveur](/docs/self-hosting/services/#everyday-commands).

## Sauvegarder un Hub {#back-up-a-hub}

La sauvegarde d’un Hub comporte deux éléments, et l’un est inutile sans l’autre :

- **La base de données** contient les comptes, les espaces de travail et les paramètres.
- **`encryption.key`** est la clé qui déchiffre la base de données. Sans elle, le Hub ne démarre pas.

Vous pouvez effectuer la sauvegarde pendant que le Hub s’exécute. Le programme en ligne de commande de SQLite crée une copie complète d’une base de données en cours d’utilisation. Installez-le d’abord, par exemple avec `sudo apt install sqlite3`.

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

Chiffrez le répertoire, et conservez-le sur une autre machine. Toute personne qui possède les deux fichiers peut lire tout ce que le Hub chiffre.

{{< callout type="warning" >}}
Ne copiez pas `hub.db` avec `cp` pendant que le Hub s’exécute. [D’autres fichiers de SQLite peuvent encore contenir des modifications](https://www.sqlite.org/howtocorrupt.html), et la copie peut être corrompue. Utilisez la commande ci-dessus, ou arrêtez d’abord le Hub.
{{< /callout >}}

- **PostgreSQL ou MySQL :** utilisez l’outil de la base de données, comme `pg_dump` ou `mysqldump`, et copiez `encryption.key` au même moment.
- **Un autre répertoire de données ou `encryption_key_path` :** utilisez les chemins de votre fichier de configuration. `leapmux recover db path --config <file>` affiche le chemin de la base de données SQLite.
- **Le fichier de configuration :** copiez aussi `~/.config/leapmux/hub/hub.yaml`, si vous en avez un.
- **`leapmux up` et le mode `dev` :** les fichiers se trouvent dans `~/.local/share/leapmux/solo/hub/` et `~/.local/share/leapmux/dev/hub/`.

## Sauvegarder un Worker {#back-up-a-worker}

Le Hub ne stocke pas les conversations de vos agents. Elles se trouvent sur chaque Worker, dans `~/.local/share/leapmux/worker/` :

| Fichier | Sans sauvegarde |
| --- | --- |
| `credentials.json` | Vous devez [enregistrer de nouveau la machine](/docs/machines/outbound-worker/), et elle devient un nouveau Worker |
| `worker.db` | Les conversations, la sortie des terminaux et les hôtes SSH enregistrés sont perdus. Si le compte n’a aucune autre machine, les titres de ses espaces de travail et sa mémoire partagée sont perdus eux aussi. |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

Protégez les deux fichiers. `credentials.json` permet de se faire passer pour ce Worker, et `worker.db` n’est pas chiffré. Vos dépôts et les données d’authentification de vos agents ne figurent pas dans cette sauvegarde.

Sous macOS, vous pouvez exclure `LeapMux Computer Use.app` de la sauvegarde d’un Worker. Au démarrage de l’application compagnon, le Worker la copie depuis LeapMux Desktop. La suppression du répertoire de données supprime la copie et conserve les [autorisations de macOS](/docs/workspace/computer-setup/#permissions-for-macos).

Certains Workers conservent ces fichiers dans un autre répertoire :

- **`leapmux up` et le mode `dev` :** `~/.local/share/leapmux/solo/worker/` et `~/.local/share/leapmux/dev/worker/`
- **Une machine à laquelle LeapMux se connecte via SSH :** `~/.local/share/leapmux/ssh-worker/hubs/<id>/` sur cette machine

## Restaurer un Hub {#restore-a-hub}

Vous pouvez effectuer la restauration sur le même serveur ou sur un nouveau. Sur un nouveau serveur, commencez par [installer LeapMux et écrire le fichier de configuration](/docs/guides/host-a-hub/). Ne créez pas d’administrateur, et ne démarrez pas le Hub.

1. Sur le même serveur, arrêtez le Hub, puis mettez les anciens fichiers de côté. Cette opération retire aussi `hub.db-wal` et `hub.db-shm`, qui appartiennent à l’ancienne base de données :

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. Copiez les deux fichiers d’une même sauvegarde dans le répertoire de données :

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Démarrez le Hub :

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. Connectez-vous à votre compte. Si le Hub a la même adresse qu’auparavant, ses Workers se reconnectent d’eux-mêmes en quelques minutes.

La sauvegarde d’un Hub ne contient ni les titres des espaces de travail ni la [mémoire partagée](/docs/workspace/shared-memory/). Ces données se trouvent sur les Workers. Après la restauration, ils se mettent mutuellement à jour par l’intermédiaire du Hub, et vous n’avez rien à faire. Si deux machines ont modifié la même entrée auparavant, la modification la plus récente l’emporte. Un espace de travail créé après la sauvegarde n’existe plus. Ses entrées restent dans la mémoire partagée, où vous pouvez les déplacer ou les supprimer.

Ne copiez que ces fichiers, et non le répertoire de données complet d’un autre compte. Le répertoire `lifecycle/` appartient au compte qui l’a créé, et un autre compte ne peut pas l’utiliser.

- **PostgreSQL ou MySQL :** chargez votre export avec l’outil de la base de données, et restaurez `encryption.key`.
- **Un Worker que vous avez enregistré après la sauvegarde :** le Hub restauré ne le connaît pas, et le refuse avec `HTTP 401`. [Supprimez son ancien enregistrement, puis enregistrez-le de nouveau](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).
- **`another Hub is already running` :** la sauvegarde date de moins de 30 secondes. Attendez, puis démarrez de nouveau le Hub.

Pour restaurer un Worker, arrêtez-le, mettez de côté les anciens fichiers `worker.db*`, copiez `credentials.json` et `worker.db` dans son répertoire de données, puis démarrez-le. N’utilisez jamais le même fichier `credentials.json` sur deux machines. Une autre machine du même compte met à jour les titres et la mémoire partagée : gardez-en donc une en ligne. Sans autre machine, c’est l’état de la sauvegarde qui fait foi.

## Mettre à niveau {#upgrade}

{{< callout type="warning" >}}
Sauvegardez d’abord le Hub et les Workers, et conservez l’ancien programme. Tant que LeapMux est en préversion, une nouvelle version peut modifier la structure de la base de données sans convertir les données existantes. L’ancien programme et la sauvegarde sont alors le seul moyen de revenir en arrière.
{{< /callout >}}

LeapMux ne garantit pas que des versions différentes fonctionnent ensemble. Mettez d’abord le Hub à niveau, puis tous ses Workers, sans laisser passer trop de temps. Le redémarrage du Hub n’arrête pas vos agents. Le redémarrage d’un Worker arrête les agents et les shells de cette machine. Les agents redémarrent ensuite, mais un tour interrompu par le redémarrage ne reprend pas.

Effectuez ces étapes sur le serveur du Hub, puis sur chaque Worker en remplaçant `hub` par `worker` :

1. Effectuez la sauvegarde, comme indiqué ci-dessus.
2. Conservez une copie de l’ancien programme :

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. Installez la nouvelle version de la même manière que précédemment. Avec le script d’installation et le répertoire `/usr/local/bin` :

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. Redémarrez le service. LeapMux met à jour sa base de données pendant le démarrage :

   ```bash
   leapmux daemon hub restart
   ```

   Si le compte ne peut pas utiliser `sudo`, exécutez plutôt `sudo reboot` avec un autre compte.

5. Pour le Hub, vérifiez les versions. `cli` désigne le programme de cette machine, et `hub` le Hub en cours d’exécution :

   ```bash
   leapmux version --hub https://hub.example.com
   ```

Rechargez ensuite les fenêtres de navigateur ouvertes. Dans la section **Workers**, un indicateur signale chaque machine dont la version diffère de celle du Hub.

### Lorsque le chemin du programme change {#when-the-program-has-a-new-path}

Le service mémorise le chemin complet du programme. Avec le script d’installation et avec Homebrew, ce chemin reste le même, et un redémarrage suffit. Le chemin change lorsque vous extrayez la nouvelle version dans un autre répertoire.

`start`, `restart` et `leapmux up` comparent le programme enregistré à celui que vous exécutez :

- **Le programme enregistré n’existe plus :** LeapMux le signale, présente le service modifié et demande une confirmation. Saisissez `y`. Le service exécute alors le programme que vous avez utilisé pour cette commande. Un démarrage à l’ouverture de session ou avec le système ne peut pas effectuer cette modification : exécutez donc `restart` immédiatement après la mise à niveau.
- **Le programme enregistré existe encore :** le service le conserve, afin qu’une version de test ne prenne jamais le contrôle de votre service. LeapMux affiche les deux chemins, ainsi que la commande qui permet de changer de programme.

Pour changer de programme, arrêtez le service, puis exécutez `enable` et `start` avec le nouveau programme. Par exemple, si la nouvelle version se trouve dans `/opt/leapmux-new` :

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### Autres machines {#other-machines}

- **Machines via SSH :** ouvrez le menu de la machine dans la section **Workers**. Consultez la page [Vos machines (Workers)](/docs/machines/workers/).
- **LeapMux Desktop :** installez la nouvelle version de l’application. Consultez la page [Installer LeapMux](/docs/getting-started/installation/).

## Revenir à l’ancienne version {#go-back-to-the-old-version}

Si la nouvelle version ne fonctionne pas, remettez en place l’ancien programme et la sauvegarde :

1. Arrêtez le service avec `leapmux daemon hub stop`.
2. Remettez en place l’ancien programme :

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   Avec un autre compte que celui du Hub, écrivez le chemin complet de la copie, par exemple `/home/leapmux/leapmux-old`.

3. [Restaurez la sauvegarde](#restore-a-hub), car l’ancien programme peut échouer avec une base de données qu’une version plus récente a déjà modifiée. Vous perdez toutes les modifications effectuées depuis la sauvegarde.

Ne comptez pas pouvoir télécharger de nouveau l’ancienne version : seules les trois préversions les plus récentes restent disponibles.

## Conteneurs {#containers}

Une nouvelle version nécessite un nouveau conteneur. Un redémarrage, y compris depuis l’application, conserve l’ancienne image. Les noms sont ceux de la page [Exécuter dans un conteneur](/docs/self-hosting/containers/).

Sauvegardez le Hub. Docker peut copier des fichiers depuis un conteneur arrêté. Pour un Worker, écrivez `worker` à la place de `hub` dans le chemin et dans le nom :

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

Effectuez la mise à niveau avec le même volume :

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

La première commande conserve l’ancienne image sous le nom `leapmux-old`, afin que vous puissiez y revenir.

Exécutez ensuite de nouveau la commande `docker run` du Hub, avec les mêmes options. Avec Compose, exécutez plutôt `docker compose pull` et `docker compose up -d`. Pour [votre propre image](/docs/self-hosting/containers/#add-a-coding-agent), exécutez `docker build --pull -t my-leapmux .` à la place de `docker pull`.

Pour effectuer une restauration, copiez les deux fichiers dans un nouveau volume, ici `leapmux-restored`. Démarrez ensuite le Hub avec ce volume :

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## Désinstaller LeapMux d’un serveur {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
L’étape 4 supprime les comptes, les espaces de travail, les clés et les conversations de cette instance. Sans sauvegarde, cette action est irréversible.
{{< /callout >}}

1. Notez le chemin affiché après `Full log:`. Vous en aurez besoin à l’étape 4 :

   ```bash
   leapmux daemon hub status
   ```

2. Arrêtez LeapMux :

   ```bash
   leapmux daemon hub stop
   ```

   Pour un Worker, utilisez `worker` à la place de `hub` dans chaque commande. Après l’arrêt, supprimez-le aussi de son Hub avec `leapmux daemon worker deregister`.

3. Supprimez le service :

   ```bash
   leapmux daemon hub disable
   ```

   Un service qui démarre avec l’ordinateur nécessite `sudo` pour cette étape. Si le compte ne dispose pas de ce droit, exécutez d’abord `sudo usermod -aG sudo leapmux` avec un autre compte. Ouvrez ensuite une nouvelle session avec le compte du Hub, car une session ouverte conserve ses anciens droits.

4. Supprimez le répertoire de données et le répertoire d’état. Par défaut, il s’agit de `~/.local/share/leapmux/<mode>` et de `~/.local/state/leapmux/<mode>`. Si vous avez choisi un autre répertoire de données, le répertoire d’état est celui qui se trouve au-dessus de `logs/` dans le chemin de l’étape 1.
5. Si aucune autre instance ne les utilise, supprimez les fichiers de configuration dans `~/.config/leapmux`, les téléchargements dans `~/.cache/leapmux`, et le programme : `sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`.

Pour un conteneur, exécutez `docker rm -f leapmux-hub`, puis `docker volume rm leapmux-hub` pour supprimer les données.

## Pages associées {#related}

- [Chiffrement et données](/docs/security/encryption-and-data/) : le contenu de chaque fichier, et la manière de changer la clé.
- [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/) : LeapMux ne démarre pas après une mise à niveau.
- [Récupérer l’accès](/docs/self-hosting/recover/) : personne ne peut se connecter à son compte.
