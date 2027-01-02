---
title: "Recherche"
description: "Recherchez dans vos discussions, code, artefacts, mémoire partagée, brouillons et automatisations sur vos machines, ou du texte dans tout onglet."
type: docs
weight: 15
source_blob: 8c4f9f535b000a303dcc45ad2cd082d78f7925ce
---

LeapMux indexe vos discussions, vos artefacts et le code de vos espaces de travail sur chaque Worker, et recherche directement dans la mémoire partagée, les brouillons de commentaires de relecture et les automatisations sur chaque Worker. Cette page explique comment ouvrir la recherche globale, ancrer le panneau de recherche à côté de vos tuiles, rechercher du texte dans un onglet, écrire des filtres de requête et gérer les index locaux.

## Ouvrir la recherche globale {#open-global-search}

Appuyez sur `⇧⌘F` sous macOS ou sur `Ctrl+Shift+F` sous Windows et Linux pour ouvrir **Global Search**. Sous Windows et Linux, un terminal qui a le focus utilise plutôt `Ctrl+Shift+F` pour la recherche dans le terminal.

Vous pouvez aussi ouvrir **Global Search** de deux autres façons :

- Ouvrez la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⇧⌘P` / `Ctrl+Shift+P`), saisissez un texte quelconque et sélectionnez **Search Everything for “…”**.
- Sur un téléphone ou un écran étroit, appuyez sur le bouton **Search** dans la barre supérieure.

**Global Search** démarre dans la portée **This workspace**. Basculez le sélecteur de portée sur **Everywhere** pour rechercher dans tous les espaces de travail et sur tous les Workers en ligne.

- Utilisez les onglets de domaine (**All**, **Chats**, **Files**, **Artifacts**, **Memory**, **Reviews**, **Automations**) pour vous concentrer sur un seul type de résultat. **Chats** inclut les tentatives antérieures des onglets ouverts après basculement, portant l’étiquette **Earlier attempt**, et **Reviews** recherche dans les brouillons de commentaires sur les fichiers, les diffs, les citations, les artefacts, les discussions, les terminaux et les noms de fichiers des pièces jointes.
- Filtrez par Worker ou basculez entre **Best match** et **Newest** à l’aide des menus situés à côté du sélecteur de portée.
- Utilisez `↑` et `↓` pour parcourir les résultats et examiner le panneau d’aperçu.
- Appuyez sur `Enter` pour ouvrir le résultat sélectionné. Appuyez sur `⌘Enter` / `Ctrl+Enter` ou cliquez sur **Dock Search** pour déplacer les résultats dans un panneau ancré à côté de vos tuiles.

### Comparer des recherches {#compare-searches}

Dans Global Search ou dans le panneau ancré, cliquez sur **Open in Tab** pour copier la requête et ses filtres dans un onglet Search. Répétez l’opération avec une autre requête et placez les onglets dans des tuiles distinctes. Chaque onglet conserve ses propres résultats et sa propre sélection. Le rechargement de la fenêtre efface les requêtes et les résultats.

### Ancrer la recherche à côté de vos tuiles {#dock-search-beside-your-tiles}

Le panneau **Search** ancré reste local à la fenêtre actuelle et ne modifie pas la disposition sur vos autres appareils.

- Faites glisser la bordure de séparation à côté du panneau ancré pour le redimensionner.
- Cliquez sur **Previous** et **Next** (ou appuyez sur `Shift+F4` et `F4`) pour passer d’un résultat à l’autre tout en gardant le fichier, la discussion ou l’artefact actif ouvert à côté de la liste.
- Cliquez sur **Close** pour masquer le panneau ancré.

## Rechercher dans un onglet {#find-inside-one-tab}

Appuyez sur `⌘F` sous macOS ou sur `Ctrl+F` sous Windows et Linux pour ouvrir la barre **Find** dans l’onglet actif. Sous Windows et Linux, un terminal qui a le focus reçoit `Ctrl+F` directement ; appuyez sur `Ctrl+Shift+F` pour ouvrir **Find** dans ce terminal.

Chaque type d’onglet dispose de sa propre barre de recherche et de ses options de correspondance (**Case**, **Whole Word** et **Regex**) :

- **Discussions :** recherche dans l’historique complet de la discussion sur le Worker, y compris dans les messages qui ne sont pas encore chargés dans la vue déroulante et dans les sorties d’outils repliées. Des repères de correspondance apparaissent sur le rail de défilement, et un clic sur **Search Everywhere** transmet votre requête à **Global Search**.
- **Fichiers :** recherche dans l’intégralité du fichier sur le Worker et met en évidence les correspondances visibles. Pour les fichiers de plus de 1 Mio, accéder à une correspondance éloignée charge une fenêtre numérotée autour de cette correspondance sans télécharger tout le fichier.
- **Artefacts :** recherche dans les aperçus affichés ainsi que dans les vues source de texte ou de code, y compris le texte UTF-8 valide stocké dans des artefacts binaires. Ouvrir une version antérieure depuis **Global Search** garde cette version exacte épinglée au lieu de passer à la dernière version.
- **Terminaux :** recherche dans l’historique de défilement et le tampon visible du terminal actif sans retirer le focus du champ de recherche.

## Syntaxe de requête {#query-syntax}

Les mots simples recherchent dans tous les domaines indexés. Ajoutez des opérateurs pour affiner la requête :

| Opérateur | Exemple | Ce qui correspond |
| --- | --- | --- |
| `"..."` | `"connection refused"` | Expression exacte |
| `-term` | `oauth -mock` | Exclut les documents qui contiennent `term` |
| `type:` | `type:chat`, `type:code`, `type:artifact` | Un seul domaine (`chat`, `code`, `artifact`, `memory`, `review`, `automation`) |
| `in:` / `part:` | `in:tool_output`, `part:prompt` | Parties précises de l’historique d’une discussion (`prompt`, `reply`, `thinking`, `plan`, `tool_call`, `tool_output`, `error`, `notification`) |
| `is:closed` | `retryDelay is:closed` | Inclut les historiques d’agents fermés conservés pendant la période de rétention de 7 jours |
| `is:archived` | `migration is:archived` | Inclut les espaces de travail et les onglets archivés |
| `versions:all` | `design versions:all` | Recherche dans toutes les versions antérieures des artefacts, et pas seulement dans la dernière version |
| `path:` | `path:backend/internal/` | Fichiers correspondant à ce chemin ou à ce motif glob |
| `lang:` | `lang:go` | Fichiers écrits dans ce langage |

Pour limiter les résultats à un seul Worker, utilisez le menu **All Workers** situé à côté du sélecteur de portée. Les mots qui contiennent des deux-points isolés, comme `http://localhost:4327` ou `std::vector`, restent des termes de recherche littéraux.

### Recherche multilingue et recherche de code {#multilingual-and-code-search}

LeapMux segmente et lemmatise le texte dans neuf langues : anglais, allemand, espagnol, français, portugais, coréen, japonais, chinois simplifié et chinois traditionnel. Il découpe aussi les identifiants camelCase et snake_case : une requête pour `retry` trouve donc `retryDelay` et `retry_delay`, et les requêtes mixtes comme `연결 retryDelay` fonctionnent sans syntaxe supplémentaire.

## Gérer les index et la confidentialité {#manage-indexes-and-privacy}

Chaque Worker crée et conserve ses propres index de recherche locaux (`search.db` et `search-code.db`) dans son répertoire de données. Le Hub ne voit jamais vos requêtes de recherche, vos résultats ni le contenu de vos index. Consultez la page [Modèle de confiance](/docs/security/trust-model/) pour connaître les garanties de stockage et d’effacement.

Ouvrez **Preferences → Search** pour vérifier l’état des index, ajuster les quotas disque par Worker, mettre en pause ou reprendre l’indexation en arrière-plan, oublier un dossier indexé, reconstruire un index ou effacer toutes les données de recherche locales sur un Worker.

Vous pouvez exécuter les mêmes recherches et commandes de gestion des index depuis la ligne de commande avec `leapmux search`. Consultez les [commandes search](/docs/reference/commands/search/).
