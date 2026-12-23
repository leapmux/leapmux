---
title: "Exécuter dans un conteneur"
description: "Hub ou Worker LeapMux avec Docker ou Compose : créez d’abord l’administrateur, ajoutez un agent à l’image, conservez les données et définissez l’utilisateur."
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

Cette page indique comment exécuter [un Hub, un Worker ou les deux](/docs/self-hosting/run-modes/) dans un conteneur. Les images sont publiques et disponibles pour x64 et ARM64 : `{{< container-image >}}`.

Prenez d’abord connaissance des points suivants :

- **Les images ne contiennent aucun agent de programmation.** Un conteneur avec un Worker nécessite [une image personnalisée](#add-a-coding-agent) qui en ajoute un.
- **La première personne qui ouvre un nouveau Hub en devient l’administrateur.** Les étapes ci-dessous créent donc l’administrateur avant de démarrer le Hub.
- **Le volume contient tout ce qui doit être conservé :** la base de données, les clés et les identifiants de connexion de vos agents. Sans lui, un nouveau conteneur démarre vide.

## Exécuter un Hub {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. Créez l’administrateur. Remplacez `alice`. La commande demande un mot de passe et affiche `Created administrator "alice"` :

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. Démarrez le Hub avec le même volume :

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. Créez le fichier `compose.yaml` :

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. Créez l’administrateur. Remplacez `alice`. La commande demande un mot de passe :

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Démarrez le Hub :

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

Ouvrez ensuite `http://localhost:4327` sur la même machine, puis connectez-vous à votre compte. Dans les options ci-dessus, l’adresse `127.0.0.1` garde le port fermé aux autres machines. Pour accéder au Hub depuis celles-ci, placez devant lui [un proxy inverse](/docs/self-hosting/reverse-proxy/) avec HTTPS, et conservez `127.0.0.1`. Le Hub voit alors le proxy à [une adresse du réseau Docker](/docs/self-hosting/reverse-proxy/#other-setups), et vous devez déclarer cette adresse comme proxy de confiance.

L’option `--stop-timeout 180` laisse trois minutes à LeapMux pour enregistrer ses données. Par défaut, Docker force l’arrêt d’un conteneur au bout de 10 secondes.

## Ajouter un agent de programmation {#add-a-coding-agent}

Un Worker démarre les agents qu’il trouve dans son propre conteneur. Dans les images officielles, le launcher affiche donc « No agents available » (aucun agent disponible). Construisez une image qui ajoute votre agent. Ce `Dockerfile` ajoute Codex :

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- Ajoutez de la même manière les compilateurs et les outils de vos projets.
- Installez les programmes dans des répertoires du système, comme le fait ici `npm install -g`. Le volume recouvre le dossier personnel : une nouvelle image ne peut donc pas y mettre à jour un programme.
- Conservez la dernière ligne. Grâce à elle, LeapMux et vos agents ne s’exécutent pas en tant que `root`.
- Un agent qui ne prend pas en charge Alpine Linux nécessite `{{< container-image ubuntu >}}` et `apt-get`.

## Exécuter un Hub et un Worker ensemble {#run-a-hub-and-a-worker-together}

Le mode `dev` exécute les deux dans un seul conteneur, avec des comptes et une authentification. Utilisez l’image `my-leapmux` de la section précédente.

1. Créez l’administrateur. Dans ce mode, le Hub conserve ses données dans `dev/hub` :

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. Démarrez le conteneur :

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. Ouvrez `http://localhost:4327`, puis connectez-vous à votre compte. Ouvrez un onglet de terminal et, depuis ce terminal, connectez-vous à votre compte dans l’agent, par exemple avec `codex login --device-auth`. Le volume conserve cette authentification.

En mode `dev`, toute personne qui peut ouvrir l’adresse peut créer un compte. Pour l’empêcher, désactivez **Open sign-up** dans **Preferences → Administration → Sign-Up & Access**.

N’utilisez pas le mode `solo` dans un conteneur. LeapMux écoute alors sur `127.0.0.1` à l’intérieur du conteneur, et le port publié ne répond donc pas.

## Exécuter un Worker {#run-a-worker}

Un Worker se connecte à votre Hub : son conteneur ne publie donc aucun port.

1. Dans LeapMux, cliquez sur **+** dans la section **Workers**. Laissez la boîte de dialogue ouverte, car elle contient la clé d’enregistrement.
2. Enregistrez le Worker dans un conteneur temporaire. Copiez l’adresse et la clé depuis la boîte de dialogue :

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. Démarrez le Worker avec le même volume :

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

Le Worker apparaît dans la section **Workers** avec un point vert.

## Choisir une image {#choose-an-image}

| Image | Contenu |
| --- | --- |
| `{{< container-image >}}` | Alpine Linux avec Git, Bash et Zsh |
| `{{< container-image ubuntu >}}` | Ubuntu avec les mêmes outils |
| `{{< container-image browser >}}` | Alpine Linux avec un navigateur, environ 1 Go de plus |
| `{{< container-image ubuntu-browser >}}` | Ubuntu avec un navigateur, environ 1 Go de plus |

- **Pour les onglets de navigateur,** utilisez une image avec un navigateur sur le Worker. Le navigateur s’y exécute sans sa sandbox, car un conteneur ordinaire ne peut pas utiliser cette sandbox. Une page malveillante peut alors agir avec le compte `leapmux` dans le conteneur. Consultez la page [Navigateur sur un Worker](/docs/self-hosting/worker-browser/).
- **`dev`** est le build le plus récent de la branche de développement. Il change souvent.
- **Les versions stables** reçoivent aussi les tags `latest`, `<version>` et `<major>`. Pour une autre image du tableau, ajoutez son suffixe, comme dans `latest-ubuntu`. En production, utilisez le tag `<version>`, afin qu’une mise à niveau n’ait lieu que lorsque vous le décidez. Avant la première version stable, seul `dev` existe.

## Configurer le conteneur {#configure-the-container}

La variable `LEAPMUX_MODE` est obligatoire. Sa valeur est `hub`, `worker` ou `dev`. Toutes les autres options et tous les fichiers sont les mêmes que sur un hôte. Définissez une option de l’une de ces manières :

- **Sous forme de variable :** par exemple `-e LEAPMUX_HUB_LOG_LEVEL=debug`. Le préfixe est `LEAPMUX_HUB_` pour `hub` et `dev`, et `LEAPMUX_WORKER_` pour `worker`. Une variable ne peut pas définir une option `storage`.
- **Dans le fichier de configuration :** par exemple `/home/leapmux/.config/leapmux/hub/hub.yaml` dans le volume. Utilisez le fichier pour l’adresse d’une base de données externe.

Pour utiliser un fichier de configuration de l’hôte, ajoutez cette option à `docker run` :

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
Avec une base de données externe, ajoutez `--config /home/leapmux/.config/leapmux/hub/hub.yaml` à `create-admin`, et fournissez à ce conteneur le même fichier de configuration. Sans ce fichier, la commande crée le compte dans un fichier SQLite. Le Hub n’a alors aucun administrateur, et la première personne qui l’ouvre devient administrateur.
{{< /callout >}}

Conservez le volume même avec une base de données externe, car il contient le fichier `encryption.key`. Si vous préférez plusieurs volumes, montez-en un sur chacun de ces chemins :

| Chemin | Contenu |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | Bases de données, clés de chiffrement et identité d’un Worker |
| `/home/leapmux/.local/state/leapmux` | Journaux, enregistrements inachevés et clés d’autres Workers |
| `/home/leapmux/.config/leapmux` | Fichiers de configuration |
| `/home/leapmux/.cache/leapmux` | Téléchargements que LeapMux peut refaire |

Les identifiants de connexion d’un agent se trouvent en dehors de ces chemins, par exemple dans `/home/leapmux/.codex`. Pour un Worker, un seul volume monté sur `/home/leapmux` est plus simple.

## Utiliser un conteneur en cours d’exécution {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

Arrêtez, démarrez et redémarrez LeapMux avec Docker. Les commandes `leapmux daemon <mode> start`, `restart` et `enable` installent un service du système d’exploitation, et un conteneur n’en a pas.

Vous pouvez redémarrer un Worker dans l’application avec **Restart Worker…**. Cette action n’installe pas de nouvelle image. La page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) décrit la mise à niveau et la sauvegarde d’un conteneur.

Un programme comme Kubernetes peut interroger `/livez` et `/readyz` sur le port 4327. Consultez la section [Points de terminaison de contrôle d’état](/docs/self-hosting/configuration-reference/#health-endpoints). Définissez `terminationGracePeriodSeconds: 180` pour accorder le même délai de trois minutes.

## Choisir l’utilisateur du conteneur {#choose-the-user-of-the-container}

LeapMux s’exécute sous le compte `leapmux`, avec l’UID 1000 et le GID 1000. Avec des volumes nommés, vous n’avez rien à faire.

Ce point est important lorsque vous montez un répertoire de l’hôte, comme votre code source. Les agents doivent alors modifier des fichiers qui vous appartiennent. Vous avez deux possibilités :

- **Votre répertoire appartient à l’UID 1000 :** montez-le. C’est l’UID du premier compte sur la plupart des machines Linux. `id -u` affiche votre UID.
- **Votre répertoire appartient à un autre UID :** démarrez le conteneur en tant que `root`, et indiquez vos ID à LeapMux. LeapMux adopte ces ID avant de démarrer :

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

Avec la deuxième possibilité, respectez ces règles :

- **Utilisez les mêmes options pour chaque conteneur qui accède au volume,** y compris pour `create-admin` et `register`.
- **Commencez avec un nouveau volume.** LeapMux lie ses données à l’UID qui les a créées, et les refuse sous un autre UID.
- **Ajoutez `--user leapmux` à `docker exec`,** car `docker exec` s’exécute en tant que `root` dans ce conteneur.
- **N’utilisez pas de système de fichiers racine en lecture seule.** LeapMux écrit les nouveaux ID dans `/etc/passwd` et `/etc/group`.
- **Choisissez un UID que l’image n’utilise pas.** Par exemple, 65534 appartient à `nobody`.

N’utilisez pas `--user 1001:1001` (ou un autre UID) seul. L’image ne contient aucun compte correspondant : LeapMux ne trouve donc pas de dossier personnel, et le conteneur s’arrête.

{{< callout type="warning" >}}
Avec `--user root` et sans `LEAPMUX_UID` ni `LEAPMUX_GID`, LeapMux et tous les agents s’exécutent en tant que `root` dans le conteneur. Ils peuvent modifier tous les fichiers d’un répertoire monté. Si un agent a réellement besoin de ces droits, montez le volume sur `/root`, car LeapMux y conserve alors ses fichiers.
{{< /callout >}}

## Restreindre les droits du conteneur {#restrict-the-container}

Certaines plateformes retirent des droits à un conteneur. LeapMux nécessite alors d’autres options. Si plusieurs lignes s’appliquent, combinez-les :

| Vous utilisez | Ajoutez |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`. Dans Kubernetes, l’équivalent est `allowPrivilegeEscalation: false`. |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` et `--tmpfs /tmp` |
| `--cap-drop ALL`, et `LEAPMUX_UID` ou `LEAPMUX_GID` | `--cap-add` pour `CHOWN`, `SETUID` et `SETGID`. Les images Ubuntu nécessitent aussi `DAC_READ_SEARCH`. |
| `--cap-drop ALL`, et LeapMux s’exécute en tant que `root` | `--cap-add CHOWN` |

Les images indiquent leur utilisateur sous forme de nombre : Kubernetes accepte donc `runAsNonRoot: true` sans `runAsUser`.

Si votre propre image démarre LeapMux au moyen d’un script, n’y utilisez pas `#!/command/with-contenv`. Cette ligne redonne à `HOME` la valeur `/root`, et LeapMux ne peut alors plus écrire ses fichiers.

## En cas de problème {#if-something-goes-wrong}

Exécutez d’abord `docker logs <container>`. La page [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/) explique les messages.

## Pages associées {#related}

- [Liste de contrôle pour la production](/docs/self-hosting/production-checklist/) : ce qu’exige un Hub destiné à une équipe.
- [Gérer les Workers](/docs/self-hosting/managing-workers/) : l’enregistrement à l’aide d’un script, et les fichiers d’un Worker.
- [Configuration](/docs/self-hosting/configuration/) : les options, les adresses et les bases de données.
