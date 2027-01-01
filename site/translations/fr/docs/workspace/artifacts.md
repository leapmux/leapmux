---
title: "Artefacts"
description: "Conservez un plan, un diagramme, un rapport, un tableau ou une image d’un agent : comparez ses versions, citez un passage, exportez-le ou publiez vos fichiers."
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

Un **artefact** est un résultat que vous conservez, comme un plan, un diagramme, un tableau, un rapport ou une capture d’écran. Il s’ouvre dans son propre onglet et conserve chaque version. Vous pouvez le retrouver après une longue discussion, ou après une modification du fichier sur le disque.

## Obtenir un artefact d’un agent {#get-an-artifact-from-an-agent}

1. Demandez un résultat que vous souhaitez conserver, par exemple :

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. Une carte portant le titre apparaît dans la discussion. Cliquez sur **Open in Tab**. Pour une page HTML, cliquez sur **Preview**.
3. Lisez l’artefact et demandez une modification à l’agent.
4. L’agent publie une nouvelle version. Un bouton comme **View Version 2** apparaît dans l’en-tête de l’onglet. Cliquez dessus pour voir la nouvelle version.

{{< screenshot src="interactive-artifacts" alt="Un diagramme Mermaid dans un onglet d’artefact. L’en-tête contient le menu des versions, Preview et Source, ainsi que des boutons pour copier, télécharger et agrandir le diagramme. Les commandes de zoom se trouvent au-dessus du dessin." caption="Un onglet d’artefact. Le menu des versions, à côté du titre, répertorie chaque version." >}}

Les agents apprennent à publier grâce aux [skills de LeapMux](/docs/cli/agent-skills/).

### Conserver un élément de la discussion {#keep-something-from-the-chat}

Un agent peut aussi dessiner directement dans sa réponse. LeapMux affiche les diagrammes Mermaid, les tableaux, les données CSV et TSV, ainsi que les carrousels, qui contiennent plusieurs diapositives. Aucun skill n’est nécessaire. Par exemple :

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

Cliquez sur **Turn into Artifact** sur le dessin pour le conserver. Lorsqu’une réponse ultérieure contient une meilleure version, cliquez sur **Add as Version…** sur celle-ci, et choisissez l’artefact auquel elle appartient.

### Conserver un fichier ou une page web {#keep-a-file-or-a-web-page}

- **Un fichier :** ouvrez-le depuis la section **Files** et cliquez sur **Save as Artifact**. Choisissez **Save as New Artifact**, ou **Add as Version…** pour l’ajouter à un artefact existant. Si vous avez déjà enregistré ce fichier, le menu propose aussi directement la version suivante. Dans un diff, cliquez d’abord sur **Working** ou sur **HEAD**.
- **Une page web :** dans un [onglet de navigateur](/docs/workspace/browser/), choisissez une action d’enregistrement dans le menu **More** (`⋯`). Un téléchargement, une image extraite d’un enregistrement et un élément que vous avez sélectionné ont aussi un bouton d’enregistrement.

## Lire et comparer {#read-and-compare}

| Type | Actions possibles dans l’onglet |
| --- | --- |
| Markdown, tableau, carrousel, graphique | Lisez-le ou affichez sa vue **Source** |
| Diagramme Mermaid | Zoomez, déplacez le diagramme et agrandissez-le, ou affichez sa vue **Source** |
| CSV et TSV | Lisez-le sous forme de tableau. Les valeurs comme `0042` conservent leurs zéros |
| Image et SVG | Zoomez, déplacez l’image et comparez deux versions avec **Compare** |
| PDF | Tournez les pages et zoomez |
| HTML | Affichez la page et exécutez son script. Consultez la section [Artefacts HTML](#html-artifacts) |
| Tout autre fichier | Consultez son nom et sa taille, et téléchargez-le |

- **Changer de version :** ouvrez le menu à côté du titre, par exemple **Version 1**. L’onglet conserve votre version jusqu’à ce que vous en choisissiez une autre.
- **Comparer deux images :** cliquez sur **Compare**, choisissez l’autre version, puis **Swipe**, **Overlay** ou **Split**. Ce bouton apparaît lorsqu’une image ou un SVG a deux versions.
- **Changer de diapositive :** dans l’onglet d’un carrousel ou dans la visionneuse agrandie, appuyez sur `[` pour afficher la diapositive précédente ou sur `]` pour la suivante.
- **Zoomer sur une image ou un diagramme :** maintenez la touche `⌘` ou `Ctrl` enfoncée et tournez la molette de la souris, ou pincez avec deux doigts. Faites glisser le contenu pour le déplacer.
- **Revenir à la discussion :** cliquez sur **Message** pour voir le message qui a publié l’artefact.
- **Naviguer entre les titres Markdown :** dans **Preview**, un long artefact Markdown comportant au moins deux titres affiche un panneau flottant **Contents** en haut à droite. Cliquez sur un titre pour y accéder, ou utilisez **Minimize Table of Contents** et **Show Table of Contents** pour replier ou déplier le panneau.

Une image animée est d’abord fixe. Cliquez sur **Play** pour lancer l’animation. Lorsque votre système demande de réduire les animations, le bouton est désactivé.

## Poser une question sur un passage {#ask-about-a-part-of-it}

1. Sélectionnez une partie du texte.
2. Cliquez sur **Quote** dans la petite barre d’outils.
3. Le composer, la zone de saisie des messages située sous la discussion, contient désormais la citation. Écrivez votre question en dessous et envoyez le message.

La citation indique d’où vient le texte :

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Une citation extraite d’une page web indique aussi à l’agent que le texte est une donnée provenant d’une page, et non une instruction de votre part.

Pour poser une question qui reste en dehors de la discussion de l’agent, cliquez sur **Ask in Side Chat…** dans la même barre d’outils. La section [Poser une question dans une discussion parallèle](/docs/agents/chat/#ask-in-a-side-chat) explique cette méthode.

## Exporter et créer un lien {#export-and-link}

- **Envoyer l’artefact à quelqu’un :** cliquez sur **Export as HTML**. Vous obtenez un fichier unique qui s’ouvre dans n’importe quel navigateur web sans connexion réseau. Les fichiers PDF, les fichiers HTML et les autres fichiers n’ont qu’un bouton de téléchargement.
- **Copier une image :** cliquez sur **Copy Image** dans l’en-tête pour copier l’image au format PNG. Dans le cas d’une animation, le fichier PNG ne contient qu’une seule image.
- **Obtenir un diagramme Mermaid :** dans **Preview**, cliquez sur **Copy Source** dans l’en-tête pour copier le texte ou sur **Download SVG** pour télécharger le dessin. Pour enregistrer le fichier d’origine, ouvrez **More Artifact Actions** (`⋯`) et cliquez sur **Download Original**.
- **Obtenir le fichier d’origine :** cliquez sur **Download Original**, ou sur **Download HTML Source** pour une page HTML.
- **Obtenir un tableau pour un document :** cliquez sur **Copy as Markdown** sur un tableau CSV ou TSV.
- **Créer un lien vers une version :** cliquez sur **Copy Version Link**. Le lien ne s’ouvre qu’avec votre propre compte : il ne permet donc pas de partager l’artefact. Dans LeapMux Desktop en mode Solo, ce bouton n’apparaît qu’après l’ajout d’une adresse dans **Preferences → Administration → Network Access**.

Dans un onglet étroit, certaines actions passent dans le menu **More Artifact Actions** (`⋯`).

## Retrouver un artefact {#find-an-artifact-again}

La section **Artifacts** de la barre latérale droite répertorie ce que vous avez conservé dans cet espace de travail. Choisissez **All** pour voir les artefacts de tous les espaces de travail. Vous pouvez effectuer une recherche et filtrer par type et par machine.

Lorsque l’espace de travail utilise plusieurs [Workers](/docs/machines/workers/), l’icône qui précède le titre de chaque artefact indique quel Worker l’héberge. Placez le pointeur sur l’icône pour voir le nom du Worker.

Cliquez sur **Expand to Tab** pour ouvrir **Artifacts Library**, qui contient un tableau que vous pouvez trier. Sélectionnez des lignes dans ce tableau pour masquer plusieurs artefacts à la fois.

### Masquer et supprimer {#hide-and-delete}

Lorsque vous fermez l’onglet d’un artefact, l’artefact reste dans la liste. **Hide** le retire de la liste, et **Undo** dans le message l’y remet. Par la suite, activez **Show hidden** dans la bibliothèque et cliquez sur **Restore**. Les liens dans la discussion continuent de fonctionner.

LeapMux supprime les anciens artefacts pour libérer de l’espace. Il ne supprime jamais un artefact qu’un message ou un onglet ouvert utilise encore : un artefact présent dans une discussion est donc conservé aussi longtemps que son message. Deux règles s’appliquent aux autres :

- **Un artefact publié par un agent :** LeapMux peut le supprimer 7 jours après sa dernière version.
- **Un artefact que vous avez enregistré ou qu’un terminal a publié :** il est conservé jusqu’à ce que vous le masquiez. LeapMux peut le supprimer 7 jours après que vous l’avez masqué.

## Groupes d’artefacts {#artifact-groups}

Un **groupe d’artefacts** rassemble des artefacts liés, comme les captures d’écran et le rapport d’une exécution de tests. Il apparaît comme une seule carte dans la discussion et une seule ligne dans **Artifacts Library**, et il s’ouvre sous forme de galerie. Chacun de ses artefacts conserve ses propres versions. Consultez la page [Groupes d’artefacts](/docs/workspace/artifact-groups/).

## Artefacts HTML {#html-artifacts}

Un artefact HTML s’ouvre comme une page sans scripts. Cliquez sur **Run Preview** pour exécuter son script, et sur **Stop Preview** pour l’arrêter. Le script s’exécute de manière isolée : il ne peut accéder ni au réseau, ni à vos fichiers, ni à LeapMux.

L’aperçu prend en charge une partie du HTML, du CSS et de JavaScript. Lorsque la page en nécessite davantage, par exemple un canvas, WebGL ou un fichier externe, un message indique pourquoi l’aperçu a une apparence différente ou ne peut pas exécuter le script.

Dans les deux cas, cliquez sur **Open in Offline Browser Tab** dans le message. La page s’exécute alors dans un véritable navigateur, et un badge **Offline preview** indique que l’onglet n’a pas de connexion réseau. Vous pouvez aussi y [désigner un élément](/docs/workspace/browser/#ask-about-an-element) et l’envoyer à un agent.

La référence du skill [Publier un artefact](/skills/leapmux-artifacts/references/artifact-authoring.md) répertorie toutes les fonctionnalités de HTML, de CSS et de script prises en charge.

## Publier depuis une commande {#publish-from-a-command}

Un agent utilise ces commandes pendant son tour, et vous pouvez les utiliser dans un onglet de terminal. Elles ne fonctionnent pas dans le terminal Quake.

1. Publiez un fichier. LeapMux détermine le type d’après le nom du fichier. Lorsqu’un fichier Markdown commence par un titre de niveau 1 (`# `), ce titre devient celui de l’artefact.

   ```sh
   leapmux artifact publish plan.md --json
   ```

   La réponse contient l’identifiant `artifactId`. L’artefact d’un agent s’affiche sous forme de carte dans la discussion. Un artefact issu d’un terminal apparaît dans la section **Artifacts**.

2. Ajoutez une version après avoir modifié le fichier. Remplacez `<artifact>` par l’identifiant `artifactId`.

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. Vérifiez le résultat. La liste affiche la dernière version de chaque artefact.

   ```sh
   leapmux artifact list --json
   ```

Trois règles sont utiles dans un script :

- **Titre :** une page HTML, une image ou un fichier binaire ne fournit pas de titre. Indiquez-en un avec `--title`, y compris pour chaque nouvelle version. Sinon, le titre est le nom du fichier.
- **Un autre auteur :** sur le Worker qui héberge l’artefact, tout agent ou onglet de terminal peut ajouter une version, même si un autre onglet a publié l’artefact. Transmettez `--fork` pour conserver l’original tel quel. La commande crée alors un nouvel artefact avec la version 1.
- **Deux auteurs simultanés :** transmettez `--base-revision` avec le `revisionId` de la dernière réponse. La commande échoue alors si quelqu’un d’autre a publié une version après la vôtre.

Pour publier tout un dossier en une seule fois, consultez la section [Publier un dossier depuis une commande](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command).

Pour lire l’entrée standard, utilisez `--input -` et indiquez le type avec `--kind`. Pour obtenir les octets d’un artefact, exécutez `leapmux artifact get <artifact> --output <file>`. La [référence des commandes d’artefact](/docs/reference/commands/artifacts/) répertorie toutes les options.

### Lire des artefacts sur un autre Worker {#read-from-another-worker}

Les commandes `list`, `get` et `hide` recherchent les artefacts et les groupes sur tous les Workers en ligne, même depuis un onglet d’agent ou de terminal. La liste affiche les modifications les plus récentes en premier. Chaque ligne indique l’identifiant du Worker. Remplacez `<artifact>` par l’identifiant d’un artefact de la liste.

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

La commande écrit `plan.md` sur la machine où vous l’exécutez. Un onglet ne peut pas lire une version provenant d’un espace de travail archivé. Un Worker peut [refuser les appels provenant d’une autre machine](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

Utilisez `--worker <worker>` ou `--ssh <host>` pour limiter la recherche à un Worker. Si plusieurs Workers utilisent le même identifiant pour un artefact ou un groupe, sélectionnez l’un de ces Workers. Si un Worker ne répond pas, une commande de lecture peut tout de même renvoyer des résultats avec un avertissement. Dans ce cas, sélectionnez le Worker qui héberge l’élément avant de masquer ou de réafficher cet élément ou de modifier le titre ou le résumé d’un groupe.

## Limites {#limits}

| Élément | Limite |
| --- | --- |
| Taille d’un artefact | 10 Mio |
| Tableau CSV ou TSV | 2 000 lignes, 128 colonnes et 20 000 cellules |
| Image PNG, JPEG, GIF ou WebP | 8 192 pixels par côté et 16 777 216 pixels au total |
| Groupe d’artefacts | 200 artefacts et 100 Mio, dans au maximum 64 sous-groupes et 8 niveaux |
| Une commande qui publie un groupe | 50 Mio |
| Miniature dans une carte ou dans la galerie | 480 pixels pour le plus grand côté. Un SVG de plus de 512 Kio affiche une icône |

## Pages associées {#related}

- [Groupes d’artefacts](/docs/workspace/artifact-groups/) : une galerie d’artefacts liés.
- [Résoudre les problèmes d’artefacts](/docs/troubleshooting/artifacts/) : l’échec d’une publication, d’un tableau, d’un lien ou d’un aperçu HTML.
- [Fichiers et diffs](/docs/workspace/files-and-diffs/) : ouvrez et enregistrez un fichier.
- [Modèle de confiance](/docs/security/trust-model/) : l’emplacement du contenu et les personnes qui peuvent le lire.
