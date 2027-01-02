---
title: "Fichiers et diffs"
description: "Voyez ce qu’un agent a modifié, comparez les versions d’un fichier, renvoyez des lignes à l’agent avec un commentaire et prévisualisez Markdown, images et HTML."
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

La section **Files** de la barre latérale droite affiche le dossier de l’onglet actif, sur la machine où cet onglet s’exécute. Utilisez-la pour voir ce qu’un agent a modifié, pour lire un fichier et pour renvoyer des lignes à l’agent avec un commentaire.

Vous ne pouvez pas modifier de fichier ici. Demandez-le à un agent, ou utilisez un éditeur dans un [onglet de terminal](/docs/workspace/terminals/).

## Voir ce qu’un agent a modifié {#see-what-an-agent-changed}

1. Sélectionnez l’onglet de l’agent. **Files** affiche alors le dossier de cet agent.
2. Choisissez **Changes** en haut de la section. La liste affiche chaque fichier qui diffère du dernier commit, ainsi que chaque nouveau fichier.
3. Cliquez sur un fichier. Il s’ouvre dans un onglet sous forme de diff entre le dernier commit (`HEAD`) et le fichier sur le disque.
4. Cliquez sur **Split** pour voir les deux versions côte à côte, ou sur **Unified** pour les voir dans une seule colonne. **Preferences → Appearance → Diff view** définit la présentation des prochains diffs que vous ouvrez.

{{< screenshot src="file-browser-diff" alt="La section Files avec le filtre Changes, qui répertorie trois fichiers modifiés avec le nombre de lignes ajoutées et supprimées. Un diff de backoff.go est ouvert à côté." caption="Le filtre Changes répertorie les fichiers qui diffèrent du dernier commit. Un clic ouvre le diff." >}}

Le diff suit le fichier : lorsque l’agent modifie de nouveau le fichier, l’onglet ouvert affiche la nouvelle version.

Pour relire une modification du début à la fin, commit compris, consultez la page [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/).

### Modifications indexées et non indexées {#staged-and-unstaged-changes}

Le filtre que vous choisissez en haut de la section détermine ce qu’un clic ouvre. **Branch** et **Changes** affichent le nombre de fichiers en temps réel :

| Filtre | Fichiers de la liste | Ce qu’un clic ouvre |
| --- | --- | --- |
| **All** | Tous les fichiers | Le fichier tel qu’il est sur le disque |
| **Branch** | Les fichiers qui diffèrent de la branche de base : commits, modifications non validées et nouveaux fichiers | La version qui a servi de point de départ à la branche, comparée au fichier sur le disque |
| **Changes** | Les fichiers contenant des modifications non validées et les nouveaux fichiers | `HEAD` comparé au fichier sur le disque |

Lorsque le dépôt contient des modifications indexées, **Changes** affiche les boutons **All**, **Staged** et **Unstaged** sous la barre de filtres. **Staged** n’affiche que les fichiers indexés et ouvre `HEAD` comparé à la copie indexée ; **Unstaged** n’affiche que les fichiers non indexés et ouvre `HEAD` comparé au fichier sur le disque.

Dans l’onglet, **Base** affiche la version qui a servi de point de départ à la branche, **HEAD** affiche la dernière version validée, et **Working** affiche le fichier sur le disque.

Lorsqu’un fichier contient à la fois des modifications indexées et non indexées, deux autres boutons apparaissent. **vs Working** compare `HEAD` au fichier sur le disque. **vs Staged** compare `HEAD` à la copie indexée, c’est-à-dire au contenu du prochain commit.

{{< screenshot src="file-browser-split-diff" alt="Un diff dans la vue Split. La barre d’outils au-dessus affiche Base, HEAD, Working, Unified, Split, vs Working, vs Staged et Mark Viewed." caption="Les boutons au-dessus d’un fichier permettent de choisir la version, la présentation et la comparaison." >}}

### Toutes les modifications d’une branche {#everything-that-a-branch-changes}

Choisissez **Branch** lorsqu’un agent valide son travail dans des commits. Le texte au-dessus de la liste indique le nombre de fichiers et la branche de base, par exemple **4 changed since main**. Cliquez dessus pour [choisir une autre branche de base](/docs/guides/review-a-change/#choose-the-base-branch).

- **Mark Viewed**, au-dessus d’un diff, marque un fichier que vous avez lu. Ce marquage vaut pour le contenu actuel du fichier. Après la modification suivante, l’onglet du fichier indique **Changed since last review**, et **Since Last Review** n’affiche que cette modification.
- **Branch** et **Changes** s’ouvrent tous deux en **Tree View** et partagent le sélecteur **Tree View** / **Flat List**. Dans **Branch**, **Sort By → Review Risk** trie les fichiers pour une relecture : d’abord les schémas de base de données et les définitions d’API, puis les fichiers de build et les fichiers de verrouillage (lock files), puis le code source, les tests et la documentation.
- **Comment**, dans la barre d’outils d’une sélection, permet d’écrire un brouillon de commentaire en Markdown avec des pièces jointes facultatives sur les diffs (y compris sur des lignes supprimées et ajoutées ensemble), les fichiers source, le Markdown mis en forme, les aperçus HTML, les artefacts, les messages de discussion ou la sortie des terminaux. Les commentaires sur le code et les diffs s’affichent directement sous les lignes commentées ; les commentaires sur le texte mis en forme, les artefacts et les messages de discussion apparaissent en surbrillance avec une épingle. Un commentaire sur la sortie d’un terminal n’apparaît que dans **Drafts**. Ouvrez **Drafts** dans la barre de titre ou sous un fichier pour filtrer vos brouillons, y accéder directement, les modifier ou les envoyer à l’agent de votre choix. Un commentaire sur des lignes s’affiche dans chaque vue qui contient la version de ces lignes. Par exemple, un commentaire sur une ligne ajoutée d’un diff avec le fichier sur le disque s’affiche aussi dans **Working**. L’éditeur d’un commentaire que vous n’avez pas enregistré suit la même règle et conserve son texte. Lorsque les lignes d’un commentaire ne contiennent plus le texte que vous avez commenté, par exemple après une modification par l’agent, le commentaire reste à la même ligne et affiche **Anchor moved** et le texte que vous avez commenté. Tant que le fichier est ouvert, **Drafts** affiche le même badge. Lorsqu’une vue ne peut pas afficher un commentaire, la barre sous le fichier en indique la raison : **1 comment in another version**, **1 comment on a line not shown here** ou **1 comment past the shown part**. Un commentaire non enregistré y apparaît sous la forme **1 unsaved comment**. Cliquez-y sur **Show** pour accéder au commentaire.

Vos marquages de fichiers vus appartiennent à la branche, et vos brouillons de commentaires restent liés à l’espace de travail dans tous les onglets — y compris dans les dossiers hors Git et les checkouts ayant une HEAD détachée. Vous les voyez sur tous vos appareils, et `leapmux git review` utilise les mêmes commentaires de branche et marquages. Une modification faite sur un autre appareil ou en ligne de commande s’affiche immédiatement. Marquer un fichier comme vu exige toujours une branche extraite : **Mark Viewed** reste donc désactivé lorsque la HEAD est détachée.

{{< screenshot src="branch-review-comments" alt="La section Files avec le filtre Branch affichant 3 changed since main et 1 of 3 viewed, à côté d’un diff de backoff.go avec Mark Viewed, un brouillon de commentaire de relecture aux lignes 18-19 et le bouton Send 2 Comments." caption="Branch répertorie tous les fichiers modifiés sur la branche, suit les marques Viewed et met en attente les brouillons de commentaires de relecture pour les envoyer ensemble." >}}

## Envoyer des lignes à un agent {#send-lines-to-an-agent}

1. Faites glisser le pointeur sur les numéros de ligne d’un fichier ou d’un diff pour sélectionner des lignes entières. Vous pouvez aussi sélectionner une partie du texte.
2. Cliquez sur **Quote** dans la petite barre d’outils qui apparaît. Placez d’abord le pointeur sur le bouton pour voir quel agent reçoit les lignes.
3. Le composer, la zone de saisie des messages située sous la discussion, contient désormais le chemin, les numéros de ligne et les lignes. Écrivez votre commentaire en dessous et envoyez le message.

LeapMux choisit un agent affiché à l’écran qui travaille dans le même checkout, c’est-à-dire dans la même copie du dépôt. À défaut, il choisit l’agent que vous avez utilisé en dernier.

**Paste into Chat**, dans la même barre d’outils, insère le même texte sans marques de citation. **Copy** le place dans votre presse-papiers.

Pour poser une question sur les lignes sans envoyer de message à l’agent, cliquez sur **Ask in Side Chat…**. La [discussion parallèle](/docs/agents/side-chats/) s’ouvre sous les lignes.

{{< screenshot src="side-chat-inline" alt="Un diff d’un fichier Go avec une discussion parallèle sous deux lignes ajoutées. Elle affiche deux questions avec leurs réponses et le champ pour une question complémentaire." >}}

Pour faire référence à un fichier entier, ouvrez son menu **`⋯`** et choisissez **Mention in Chat**. Cette commande ajoute le chemin à votre message, par exemple `@src/app.ts`.

## Trouver un fichier {#find-a-file}

Saisissez du texte dans le champ de recherche au-dessus de la liste des fichiers pour filtrer par nom de fichier ou par chemin dans **All**, **Branch** ou **Changes**. Dans **All**, la recherche trouve aussi les fichiers correspondants dans les dossiers fermés ; appuyez sur `Escape` pour effacer le filtre.

LeapMux relit le dossier chaque fois qu’un agent termine un tour. Pour le relire à un autre moment, cliquez sur **Refresh** (`⌘R` / `Ctrl+R`).

Les icônes de l’en-tête de la section offrent les autres fonctions :

- **Locate Active File** affiche le fichier de l’onglet actif dans l’arborescence.
- **Collapse All** ferme tous les dossiers.
- **Hide Hidden Files** et **Show Hidden Files** (`⇧⌘H` / `Ctrl+Shift+H`) masquent et affichent les fichiers comme `.env`. LeapMux les affiche par défaut.
- **Sort By** trie les fichiers par nom, date de modification, taille, type ou (dans **Branch**) **Review Risk**.
- **Tree View** et **Flat List** basculent la présentation de **Branch** et **Changes** et conservent votre choix dans les deux onglets.

Un agent peut avoir [plusieurs dossiers](/docs/agents/start-an-agent/). Un menu au-dessus de l’arborescence permet alors de choisir le dossier que **Files** affiche.

La couleur d’une icône indique l’état d’un fichier. Le vert signale un fichier nouveau ou indexé, l’ambre un fichier modifié et le rouge un conflit de fusion. Les nombres à côté d’un nom comptent les modifications : `+16 -9 *1` signifie 16 lignes ajoutées, 9 lignes supprimées et 1 nouveau fichier.

Un dossier de plus de 256 entrées n’affiche que les 256 premières dans l’ordre des noms.

### Actions sur un fichier ou un dossier {#actions-on-a-file-or-a-folder}

Le menu **`⋯`** d’une ligne propose les actions suivantes :

- **Mention in Chat** ajoute le chemin à votre message destiné à un agent.
- **Open as Child Tab…** ouvre le fichier sous un autre onglet dans la barre latérale.
- **Open a Terminal Tab Here** démarre un shell dans le dossier.
- **Copy Path** et **Copy Relative Path** copient le chemin.
- **Download** enregistre le fichier sur votre appareil. LeapMux Desktop propose à la place **Save As…** et **Save to Downloads**.

{{< screenshot src="file-context-menu" alt="Le menu d’un fichier dans la section Files, avec sa taille et sa date de modification, Mention in Chat, Open as Child Tab, Copy Path, Copy Relative Path et Download." caption="Le menu d’un fichier affiche aussi sa taille et l’heure de sa dernière modification." >}}

## Lire un fichier {#read-a-file}

| Type | Affichage | Limite |
| --- | --- | --- |
| Texte et code | Le texte avec les numéros de ligne et les couleurs | Le premier Mio, et au maximum 16 384 lignes |
| Markdown | **Rendered View**, **Side-by-Side View** ou **Source View** | Le premier Mio |
| Image | L’image, que vous pouvez agrandir et déplacer | 5,25 Mio |
| SVG | L’image, le code source ou les deux | 5,25 Mio |
| HTML | **Preview** ou **Source** | 10 Mio pour l’aperçu |
| Tout autre fichier | Un bouton de téléchargement, et **Show Anyway** pour les octets | |

LeapMux coupe les lignes après 1 000 caractères. Un bouton à l’endroit de la coupure affiche le reste de la ligne.

{{< screenshot src="file-viewer-markdown" alt="Un fichier README dans la vue côte à côte, avec le texte mis en forme à gauche et le code source Markdown à droite. Trois icônes en haut à droite permettent de changer de vue." caption="Pour un fichier Markdown ou SVG, trois icônes permettent d’afficher la vue mise en forme, les deux vues ou le code source." >}}

Dans **Rendered View** et **Side-by-Side View**, un long fichier Markdown comportant au moins deux titres affiche un panneau flottant **Contents** en haut à droite. Il met en évidence votre section actuelle pendant le défilement, et un clic permet d’accéder directement à ce titre. Dans un volet large, le panneau s’ouvre déplié ; **Minimize Table of Contents** le replie en un bouton icône **Show Table of Contents** et mémorise votre choix pour les autres fichiers. Dans un volet étroit, il s’ouvre réduit.

Pour zoomer sur une image, maintenez la touche `⌘` ou `Ctrl` enfoncée et tournez la molette de la souris, ou pincez l’image. Faites-la glisser pour la déplacer.

### Fichiers HTML {#html-files}

Un fichier HTML s’ouvre comme une page sans scripts. Cliquez sur **Run Preview** pour exécuter un script simple dans un aperçu isolé. Lorsque le fichier change, LeapMux arrête le script et affiche la nouvelle version.

L’aperçu ne prend en charge qu’une partie du HTML et du CSS. Pour voir la page complète, cliquez sur l’icône de globe, **Open in Offline Browser Tab**. La page s’exécute alors dans un véritable navigateur sans connexion réseau. Il s’agit d’une copie faite à cet instant, qui ne suit pas les modifications ultérieures. Pour une page qui a besoin d’un serveur, ouvrez votre serveur de développement dans un [onglet de navigateur](/docs/workspace/browser/).

## Conserver une version d’un fichier {#keep-a-version-of-a-file}

**Save as Artifact**, en haut d’un fichier, enregistre le contenu sous forme d’[artefact](/docs/workspace/artifacts/). Un artefact conserve chaque version que vous enregistrez, même après la modification ou la disparition du fichier. Dans un diff, cliquez d’abord sur **Working** ou sur **HEAD**, car LeapMux enregistre une version du fichier et non le diff.

## En cas de problème {#if-something-goes-wrong}

- **Les filtres sont absents :** le dossier ne se trouve pas dans un dépôt Git. Si vous avez choisi le dossier dans un lanceur sans avoir encore ouvert l’onglet, cliquez d’abord sur **Refresh**.
- **Vous ne voyez pas vos dernières modifications :** cliquez sur **Refresh**.
- **Vous souhaitez lire la copie indexée comme un fichier :** aucun bouton ne l’affiche. Exécutez `leapmux file open <path> --view-mode staged` dans un onglet de terminal.
- **Un fichier a disparu alors que son onglet était ouvert :** laissez l’onglet ouvert. Il affiche de nouveau le fichier lorsque celui-ci réapparaît.
- **Vous avez besoin d’un fichier du dossier Scratch d’un agent que vous avez fermé :** cliquez sur **New Agent**, ouvrez le menu du dossier et choisissez **Previous Scratch Folders**. Choisissez le dossier et ouvrez l’agent. **Files** affiche alors ce dossier.

## Pages associées {#related}

- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : du diff au commit.
- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : l’emplacement des modifications de chaque agent, et la manière de les pousser.
- [Artefacts](/docs/workspace/artifacts/) : enregistrez, comparez et citez des résultats.
