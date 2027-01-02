---
title: "Télécharger LeapMux"
description: "Téléchargez LeapMux Desktop pour macOS, Windows ou Linux, ou installez la commande leapmux : script d’installation, Homebrew, archive ou conteneur."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## Installer depuis une archive {#install-from-an-archive}

Une archive contient la commande `leapmux` pour un seul système. Les archives pour Linux et Windows contiennent aussi `leapmux-computer-use`, dont les onglets Computer ont besoin. Conservez les deux programmes dans le même dossier. Utilisez une archive sous Windows, ou lorsque vous ne pouvez pas utiliser le script d’installation. Téléchargez le fichier correspondant à votre système dans la liste ci-dessus. Dans les commandes ci-dessous, remplacez `<version>`, `<os>` et `<arch>` par les parties correspondantes du nom du fichier.

{{< tabs >}}
{{< tab name="macOS et Linux" selected=true >}}
1. Dans le dossier où vous avez téléchargé l’archive, extrayez-la, puis accédez au dossier extrait :

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. Démarrez LeapMux :

   ```sh
   ./leapmux up
   ```

3. Répondez aux deux questions. Saisissez `y` à la deuxième : si vous appuyez uniquement sur Entrée, le démarrage est annulé.
4. Ouvrez `http://127.0.0.1:4327` dans votre navigateur et définissez un mot de passe.

LeapMux démarre toujours depuis ce dossier : conservez-le. Pour arrêter LeapMux, exécutez `./leapmux down`.
{{< /tab >}}
{{< tab name="Windows" >}}
1. Dans le dossier où vous avez téléchargé l’archive, extrayez-la, puis accédez au dossier extrait :

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. Démarrez LeapMux :

   ```powershell
   .\leapmux.exe up
   ```

3. Répondez aux deux questions. Saisissez `y` à la deuxième : si vous appuyez uniquement sur Entrée, le démarrage est annulé. LeapMux demande aussi le mot de passe de votre compte Windows, car Windows en a besoin pour démarrer LeapMux en arrière-plan.
4. Ouvrez `http://127.0.0.1:4327` dans votre navigateur et définissez un mot de passe.

LeapMux démarre toujours depuis ce dossier : conservez-le. Pour arrêter LeapMux, exécutez `.\leapmux.exe down`.
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
Sur un ordinateur sans navigateur, vous pouvez télécharger l’archive avec la GitHub CLI. Affichez d’abord la liste des versions :

```sh
gh release list --repo leapmux/leapmux
```

Téléchargez ensuite l’archive d’une version. Remplacez `<tag>` par un tag de la liste :

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

Pour un autre système, terminez le motif par `linux_arm64.tar.gz`, `darwin_arm64.tar.gz` ou `windows_amd64.zip`.
{{< /tab >}}
{{< /tabs >}}

## Exécuter dans un conteneur {#run-in-a-container}

Cette commande exécute LeapMux dans un seul conteneur, pour cet ordinateur uniquement :

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

Ouvrez `http://127.0.0.1:4327` et créez le compte administrateur. La première personne qui ouvre une nouvelle installation obtient ce compte : créez-le donc avant d’autoriser d’autres ordinateurs à se connecter.

L’image ne contient aucun agent de programmation : LeapMux affiche donc « No agents available » (aucun agent disponible) jusqu’à ce que vous en ajoutiez un. La page [Exécuter dans un conteneur](/docs/self-hosting/containers/) explique comment procéder, et traite aussi des mises à jour, de l’utilisateur du conteneur et d’un serveur pour une équipe.

## Étapes suivantes {#next-steps}

- [Démarrage rapide](/docs/getting-started/quick-start/) : exécutez deux agents côte à côte en cinq minutes environ.
- [Installer LeapMux](/docs/getting-started/installation/) : découvrez les prérequis, le premier lancement et la façon de mettre à jour et de désinstaller LeapMux.
- [Agents pris en charge](/agents/) : découvrez ce qui fonctionne avec chacun des {{< agent-provider-count >}} agents de programmation.
