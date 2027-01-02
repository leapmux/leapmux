---
title: "Onglets"
description: "Changez d’onglet, renommez, fermez, rouvrez et déplacez les onglets d’un espace de travail, et retrouvez un onglet qui a disparu."
type: docs
weight: 3
source_blob: 6e6fa239f3be1ef846ae0225719944796c15dd61
---

Un onglet affiche un élément, par exemple une conversation avec un agent ou un fichier. Cette page explique comment passer d’un onglet à l’autre dans un espace de travail, et comment fermer, rouvrir et déplacer des onglets. Pour en ouvrir un nouveau, consultez la page [Ouvrir un onglet](/docs/workspace/open-a-tab/).

Les onglets se trouvent dans des tuiles. Une tuile est une zone rectangulaire de la fenêtre dotée de sa propre barre d’onglets, et elle affiche un seul onglet à la fois. Pour voir plusieurs onglets en même temps, [divisez la tuile](/docs/workspace/layout/).

## Types d’onglets {#types-of-tabs}

| Type | Contenu affiché |
| --- | --- |
| Agent | [Une conversation avec un agent de programmation](/docs/agents/chat/) |
| Terminal | [Un shell](/docs/workspace/terminals/) |
| Navigateur | [Une page web en direct que vous et vos agents utilisez](/docs/workspace/browser/) |
| Computer | [Un bureau que vous et vos agents utilisez](/docs/workspace/computer/) |
| Fichier | [Un fichier ou son diff Git, en lecture seule](/docs/workspace/files-and-diffs/) |
| Image | Une image issue de la réponse d’un agent |
| Artefact | [Une version d’un rapport, d’un diagramme ou d’un fichier](/docs/workspace/artifacts/) |
| Artifact Group (groupe d’artefacts) | [Un dossier d’artefacts liés](/docs/workspace/artifact-groups/) |
| Artifacts Library | [Tous vos artefacts](/docs/workspace/artifacts/) |
| Utilisation (Usage) | [Les tokens, les coûts et les limites](/docs/agents/usage/). Un espace de travail en contient un au maximum. |
| Side Chats (discussions parallèles) | [Vos questions en marge des conversations de vos agents](/docs/agents/side-chats/#find-a-side-chat-again). Un espace de travail en contient un au maximum. |
| Memory (mémoire) | [Les entrées, les instructions et les rôles partagés](/docs/workspace/shared-memory/). Un espace de travail en contient un au maximum. |
| Automatisation | [Les exécutions, la configuration et les versions d’une automatisation enregistrée](/docs/automations/runs/) |
| Previous Attempt (tentative précédente) | [La conversation qui précède le changement d’agent, en lecture seule](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| Overview (vue d’ensemble) | [Le travail en cours et l’activité récente](/docs/workspace/attention/#open-overview). Un espace de travail en contient un au maximum. |
| Search (recherche) | [Une recherche et ses résultats](/docs/workspace/search/#compare-searches). Vous pouvez comparer plusieurs recherches dans des tuiles distinctes. |

Dans LeapMux, la page [Préférences](/docs/preferences/settings/) s’ouvre dans un onglet de la fenêtre actuelle. Sur un écran large, cet onglet reste visible à côté de l’espace de travail même lorsque vous changez d’espace de travail.

## Changer d’onglet {#switch-between-tabs}

- **Dans la même tuile :** cliquez sur l’onglet. Les raccourcis `⇧⌘[` et `⇧⌘]` / `Ctrl+Shift+[` et `Ctrl+Shift+]` permettent de passer à l’onglet précédent et à l’onglet suivant. Dans LeapMux Desktop, `Ctrl+Shift+Tab` et `Ctrl+Tab` ont le même effet.
- **Revenir en arrière et avancer dans l’historique :** appuyez sur `⌘[` et `⌘]` sous macOS, ou sur `Alt+←` et `Alt+→` sous Windows et Linux, ou utilisez **Go Back** et **Go Forward** dans la barre de titre. Consultez la section [Revenir en arrière et avancer](#navigate-back-and-forward).
- **Dans une autre tuile ou un autre espace de travail :** cliquez sur l’onglet dans la barre latérale gauche.
- **Sur un téléphone :** appuyez sur le nom de l’onglet actuel en haut de l’écran pour voir les onglets de cette tuile. Pour un onglet d’une autre tuile, ouvrez la barre latérale gauche.

Lorsqu’une barre d’onglets contient plus d’onglets qu’elle ne peut en afficher, faites-la défiler avec la molette de la souris.

Dans la barre d’onglets, l’onglet sélectionné est souligné. Une coche indique l’onglet actuel dans la barre latérale et dans la liste des onglets sur un téléphone.

Un point sur un onglet signale un élément que vous n’avez pas encore vu. Ce point disparaît lorsque vous ouvrez l’onglet.

Un script ou un agent peut [afficher un état sur son onglet](/docs/cli/inside-a-tab/). S’il indique un pourcentage, le badge se remplit à mesure que le travail avance. Sur un téléphone, appuyez sur le nom de l’onglet pour voir le pourcentage que représente l’anneau.

Survolez le titre d’un onglet ou son badge d’état pour voir le titre complet, l’état et la progression. Vous pouvez aussi voir si l’onglet est épinglé et combien d’onglets enfants directs il possède.

Pour un agent, survolez l’icône, le titre ou le badge d’état de son onglet dans la barre d’onglets, la liste des onglets ou la barre latérale. **Agent Info** affiche les détails de la session et le badge d’état, le cas échéant, sans changer d’onglet. Déplacez le pointeur sur la carte et cliquez sur le bouton de copie à côté de la valeur souhaitée.

Lorsqu’un [onglet enfant](/docs/workspace/open-a-tab/#open-a-child-tab) utilise un autre checkout ou un autre dossier que l’onglet parent, la barre latérale affiche une icône de branche ou de dossier avant le titre de l’onglet enfant. Survolez l’icône pour voir l’emplacement. Si l’espace de travail n’est pas archivé, cliquez sur l’icône pour ouvrir le menu de cet emplacement.

## Revenir en arrière et avancer {#navigate-back-and-forward}

LeapMux conserve l’historique de vos déplacements dans vos espaces de travail, vos onglets et les vues à l’intérieur des onglets, afin que vous puissiez revenir en arrière et avancer.

### Reculer et avancer {#step-back-and-forward}

- **Clavier :** appuyez sur `⌘[` et `⌘]` sous macOS, ou sur `Alt+←` et `Alt+→` sous Windows et Linux. Sous macOS, `⌘←` et `⌘→` permettent aussi de reculer et d’avancer en dehors des champs de texte, des éditeurs et des terminaux, tandis que `⌃-` et `⌃⇧-` fonctionnent partout. Les touches matérielles `BrowserBack` et `BrowserForward` fonctionnent partout, sauf lorsque vous utilisez LeapMux dans Firefox.
- **Souris :** cliquez sur les boutons latéraux Précédent et Suivant de votre souris.
- **Barre de titre et menu :** cliquez sur **Go Back** et **Go Forward** dans la barre de titre. Dans LeapMux Desktop sous macOS, le menu **Go** de la barre de menus propose les mêmes commandes.
- **Sur un téléphone :** ouvrez le menu en haut à gauche pour accéder à **Go Back**, **Go Forward** et **Navigation History…**, ou utilisez les flèches **Go Back** et **Go Forward** en haut de la liste des onglets.

### Accéder à un endroit précédent {#jump-to-an-earlier-place}

Faites un clic droit ou maintenez le clic sur **Go Back** ou **Go Forward** dans la barre de titre pour ouvrir **Navigation History**, puis cliquez sur une entrée pour y accéder directement. Les entrées plus récentes apparaissent au-dessus du séparateur, l’entrée actuelle porte une coche, et les entrées plus anciennes apparaissent en dessous. Lorsque la liste contient plus de 8 entrées, un champ de filtre s’affiche en haut.

{{< screenshot src="navigation-history-popover" alt="La barre de titre avec les flèches Go Back et Go Forward à côté de la liste Navigation History ouverte, qui affiche Test shell au-dessus du séparateur, backoff.go avec les lignes L12-L16 coché comme entrée actuelle, ainsi que Check retries et Telemetry en dessous." caption="Faites un clic droit ou maintenez le clic sur Go Back ou Go Forward dans la barre de titre pour accéder à n’importe quelle entrée récente." >}}

Vous pouvez aussi ouvrir la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⌘K` / `Ctrl+K`, ou deux appuis sur `Shift`) et choisir une entrée sous **Navigation History**, juste en dessous des éléments qui requièrent votre attention. Pour ouvrir la liste **Navigation History** au clavier, attribuez un raccourci à **Show Navigation History…** dans **Preferences → Keyboard Shortcuts**.

{{< screenshot src="command-palette-navigation-history" alt="La palette de commandes affichant la section Navigation History en haut avec backoff.go dans Payments #L12-L16 mis en surbrillance, suivi de Check retries et Telemetry, au-dessus de Workspaces and tabs et Commands." caption="Les emplacements récemment consultés apparaissent en haut de la palette de commandes, avec leur espace de travail et leur position dans l’onglet." >}}

### Ce que l’historique restaure {#what-history-restores}

- **Espaces de travail, onglets et brouillons :** reculer ou avancer change d’espace de travail, ouvre les brouillons et donne le focus à l’onglet consulté. Lorsque l’onglet cible est déjà visible dans une autre tuile de la fenêtre divisée, LeapMux donne le focus à cette tuile et affiche brièvement un contour en surbrillance autour d’elle.
- **Emplacements à l’intérieur des onglets :** l’historique restaure votre position dans un onglet, notamment la position de défilement et les déplacements dans une discussion, les emplacements de fichiers (chemins, lignes sélectionnées, diffs et positions de défilement), les fichiers d’un groupe d’artefacts, les vues d’utilisation et la discussion parallèle sélectionnée. Pour revenir uniquement à l’endroit où vous étiez avant de commencer à vous déplacer dans la discussion actuelle, utilisez **Go Back in Chat** (`⌥⌘B` / `Ctrl+Alt+B`).
- **Onglets de navigateur :** lorsqu’un [onglet de navigateur](/docs/workspace/browser/) a le focus, reculer ou avancer parcourt d’abord l’historique propre à cette page web. Une fois que la page atteint le début ou la fin de son historique, le déplacement suivant passe à votre historique LeapMux.

### Propre à chaque fenêtre {#local-to-each-window}

L’historique de navigation reste propre à chaque fenêtre et à chaque profil de navigateur web, et n’est pas synchronisé entre vos appareils. LeapMux conserve jusqu’à 100 entrées en mémoire et enregistre les 50 dernières d’un rechargement de page à l’autre dans cette fenêtre.

## Notifications des onglets {#tab-notifications}

Faites un clic droit sur l’onglet d’un agent ou d’un terminal et ouvrez **Notifications** pour choisir comment LeapMux vous alerte pour cet onglet :

- **Normal :** active le point d’activité non lue, la [liste des nouveautés](/docs/workspace/attention/), le son de fin de tour et les alertes de bureau pour les terminaux. Les onglets que vous ouvrez dans l’application démarrent dans ce mode, y compris les onglets enfants.
- **Delegated to Parent :** disponible sur un [onglet enfant](/docs/workspace/open-a-tab/#open-a-child-tab). Ce mode désactive le point d’activité non lue, la liste des nouveautés, le son de fin de tour et les alertes de bureau des terminaux tant que l’onglet parent est actif. Si l’onglet enfant a une demande d’approbation ou une question en attente et que le parent s’arrête ou reste inactif, LeapMux la fait remonter jusqu’à vous. Si vous envoyez un message ou saisissez du texte dans l’onglet, il revient au mode **Normal**. Il revient aussi au mode **Normal** si vous le déplacez au premier niveau ou vers un autre espace de travail sans son parent.
- **Muted :** désactive toutes les notifications de l’onglet, y compris les demandes d’approbation et les messages `leapmux notify` envoyés par cet onglet, jusqu’à ce que vous changiez de nouveau de mode. Une [carte d’examen ou une question sur la mémoire partagée, les rôles ou les paramètres par défaut au démarrage](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults) et une [exécution d’automatisation](/docs/automations/runs/#notifications-and-attention) en attente s’affichent tout de même dans la liste, car vous seul pouvez les examiner ou y répondre.

Un onglet en sourdine affiche une cloche barrée à côté de son titre dans la barre latérale et dans la barre d’onglets. Un onglet délégué affiche une flèche de retour à côté de son titre.

## Renommer un onglet {#rename-a-tab}

Double-cliquez sur l’onglet d’un agent ou d’un terminal, saisissez un nom et appuyez sur `Enter`. Les autres onglets tirent leur nom de ce qu’ils affichent : vous ne pouvez donc pas les renommer.

Un nouvel onglet d’agent a un nom généré, comme `Agent Gabe`. Lorsque l’agent enregistre un plan, l’onglet prend le titre du plan. LeapMux ne modifie jamais un nom que vous avez saisi.

## Épingler un onglet {#pin-a-tab}

Épinglez un onglet pour le garder en tête de sa liste et le protéger contre la fermeture. Faites un clic droit sur l’onglet dans la barre d’onglets ou la barre latérale gauche, puis choisissez **Pin Tab**. Vous pouvez aussi attribuer un raccourci à **Toggle Pin Tab** dans **Preferences → Keyboard Shortcuts**.

- **Ordre :** dans l’ordre manuel, épingler un onglet le place en dernier parmi les onglets épinglés du même niveau. Un tri automatique continue de s’appliquer au sein de chaque ensemble d’onglets.
- **Tuiles étroites :** les tuiles normales conservent le titre complet de l’onglet à côté de l’icône d’épingle. Les tuiles étroites n’affichant que des icônes montrent à la fois l’icône de l’onglet et l’icône d’épingle.
- **Protection contre la fermeture :** les onglets épinglés masquent **×**, ignorent le clic du bouton central et `Delete`, et désactivent **Close** dans le menu de l’onglet. LeapMux refuse aussi de fermer un onglet parent, une tuile, une fenêtre flottante ou un worktree tant qu’un onglet à l’intérieur est épinglé, et le [nettoyage automatique des automatisations](/docs/automations/runs/#cleanup-of-old-runs) conserve une exécution dont un onglet est épinglé. **Close All Viewers** ignore les onglets de visionneuse épinglés. Lorsque vous supprimez un espace de travail, ses onglets épinglés se ferment aussi.
- **Déplacer des onglets :** utilisez **Move to Tile**, faites glisser la ligne de l’onglet dans la barre latérale vers un autre espace de travail, ou choisissez **Move Tabs** lorsque vous fermez une tuile. L’onglet reste épinglé dans la nouvelle tuile.

Pour désépingler un onglet, faites un clic droit dessus et choisissez **Unpin Tab**, ou appuyez sur votre raccourci pour **Toggle Pin Tab**. Vous pouvez de nouveau fermer l’onglet. Dans l’ordre manuel, il se place au début des onglets non épinglés.

Vous ne pouvez ni épingler ni désépingler un onglet d’un espace de travail archivé. Désarchivez d’abord l’espace de travail.

## Fermer un onglet {#close-a-tab}

Cliquez sur **×** dans l’onglet, ou cliquez sur l’onglet avec le bouton central de la souris. Vous pouvez aussi appuyer sur `⌘W` / `Ctrl+W`, mais un navigateur web peut utiliser ce raccourci pour fermer sa propre page.

Lorsque l’onglet se ferme, son agent ou son shell s’arrête. Vos fichiers restent sur le disque. Le bureau virtuel d’un onglet Computer prend fin avec son onglet. Ses applications s’arrêtent aussi, et vous perdez leur travail non enregistré.

LeapMux vous demande d’abord confirmation dans les cas suivants :

| Boîte de dialogue | Quand elle s’ouvre |
| --- | --- |
| **Close Tab** | L’agent travaille encore, ou le terminal exécute encore un programme. Ou un onglet Computer a un bureau virtuel ou un enregistrement. |
| **Close Last Tab** | L’onglet est le dernier d’un worktree, ou d’une branche contenant du travail que vous risquez de perdre. Consultez la section [Fermer le dernier onglet d’un checkout](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout). |
| **Close Tabs** | L’onglet a des [onglets enfants](/docs/workspace/open-a-tab/#open-a-child-tab), ou vous fermez une tuile qui contient des onglets. |

{{< screenshot src="busy-tab-close-dialog" alt="Boîte de dialogue Close Tab avec le texte « This agent is still working. Closing the tab stops it. » et les boutons Cancel et Close Anyway" caption="LeapMux demande confirmation avant d’arrêter un agent qui travaille." >}}

Dans les deux premières boîtes de dialogue, **Close Anyway** nécessite un second clic de confirmation, afin que vous ne fermiez pas un onglet par accident.

Vous ne pouvez pas fermer un onglet d’un espace de travail archivé. Désarchivez d’abord l’espace de travail.

## Rouvrir un onglet fermé {#reopen-a-closed-tab}

Utilisez l’une des méthodes suivantes pour rouvrir l’onglet que vous avez fermé en dernier :

- Ouvrez le menu de la flèche de la barre d’onglets et choisissez **Reopen Closed Tab**.
- Faites un clic droit sur un onglet et choisissez **Reopen Closed Tab**.
- Appuyez sur `⇧⌘T` / `Ctrl+Shift+T`. Un navigateur web se réserve ce raccourci : utilisez plutôt un menu dans ce cas.
- Cliquez sur **Undo** dans le message qui s’affiche pendant 5 secondes après la fermeture d’un onglet. LeapMux n’affiche ce message que lorsqu’il a fermé l’onglet sans boîte de dialogue.

Recommencez pour rouvrir l’onglet que vous avez fermé avant celui-ci. Chaque navigateur conserve sa propre liste : les 20 derniers onglets fermés de chaque espace de travail, pendant 30 jours au maximum.

| Onglet fermé | Ce que vous récupérez |
| --- | --- |
| Agent | La conversation, dans le même dossier |
| Agent d’une [exécution d’automatisation](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends) terminée | La conversation. Le programme d’agent démarre lorsque vous envoyez un message. |
| Agent sans conversation | Un brouillon avec les mêmes paramètres |
| Terminal | Un nouveau shell dans le même dossier, sans l’ancienne sortie |
| Navigateur | La même adresse |
| Fichier, image ou artefact | La même vue |
| Groupe d’artefacts | La galerie du groupe |
| Memory ou Overview | La vue avec sa sélection initiale |
| Automatisation | Les exécutions de l’automatisation enregistrée |
| Previous Attempt | La même conversation, si elle est encore disponible |
| Search | Une nouvelle recherche avec une requête vide |
| Parent avec ses onglets enfants | Tous ces onglets, dans le même groupe |

LeapMux ne peut pas rouvrir un onglet lorsque sa machine est hors ligne. La liste ne contient pas les onglets dont vous avez supprimé le worktree en les fermant.

## Déplacer un onglet {#move-a-tab}

La barre latérale définit l’ordre. Lisez-la de haut en bas, y compris les onglets enfants des groupes repliés. Chaque tuile affiche ses propres onglets dans cet ordre, avec tous ses onglets épinglés en premier. Un onglet enfant épinglé peut donc apparaître avant son parent dans la barre d’onglets. La liste sur un téléphone utilise le même ordre.

Les brouillons restent à côté des onglets depuis lesquels vous les avez ouverts. Ils n’ont pas de ligne dans la barre latérale. Lorsqu’un brouillon ouvre un onglet, le nouvel onglet dispose de sa propre ligne dans la barre latérale.

| Votre objectif | Procédure |
| --- | --- |
| Changer l’ordre | [Choisissez Manual pour Tabs](/docs/workspace/workspaces/#arrange-the-rows). Faites glisser une ligne de la barre latérale vers le bord supérieur ou inférieur d’une autre ligne sous le même parent ou dans le même emplacement. Gardez les onglets épinglés et non épinglés séparés. |
| Déplacer un parent et ses onglets enfants dans la liste | Faites glisser le parent. Le trait d’insertion après un autre parent s’affiche sous tous les onglets enfants de ce parent. |
| Faire d’un onglet un onglet enfant | Déposez-le au milieu de la ligne d’un agent ou d’un terminal lorsque **Make Child of** et le titre s’affichent. |
| Déplacer vers une autre tuile ou une fenêtre flottante | Faites un clic droit sur l’onglet, choisissez **Move to Tile**, puis sélectionnez une destination d’après sa position et son onglet actuel. Pour ajouter une destination, [divisez d’abord une tuile](/docs/workspace/layout/). L’ordre dans la barre latérale ne change pas. |
| Déplacer vers un autre espace de travail | Faites glisser la ligne de l’onglet dans la barre latérale sur cet espace de travail. Vérifiez ensuite les liens avec les onglets parents. |

Sur un téléphone, appuyez sur l’onglet actuel en haut de l’écran et choisissez **Arrange in Sidebar**. Faites glisser la poignée à droite. Maintenez le doigt sur un onglet pour ouvrir son menu. Au clavier, placez le focus sur une ligne de la barre latérale et appuyez sur `⌥↑` ou `⌥↓` / `Alt+↑` ou `Alt+↓`. Appuyez sur `Esc` pour annuler un glisser-déposer.

### Déplacer un checkout dans son propre espace de travail {#move-a-checkout-to-its-own-workspace}

Attribuez à un checkout son propre espace de travail lorsqu’un même espace de travail contient deux travaux distincts. Ouvrez le menu **`⋯`** du checkout dans la barre latérale, puis choisissez l’une des commandes suivantes :

- **Move Checkout to New Workspace** déplace tous les onglets du checkout dans un nouvel espace de travail et ouvre celui-ci. Le titre est le nom de la branche, ou celui du dossier du dépôt si le checkout est sur la branche par défaut ou n’est sur aucune branche.
- **Archive Checkout Tabs…** déplace aussi les onglets, puis archive le nouvel espace de travail. Les agents et les terminaux de ces onglets s’arrêtent.

Le menu ne contient ces commandes que lorsque l’espace de travail a aussi des onglets à un autre emplacement. Si LeapMux ne peut pas déplacer un onglet, un message indique combien d’onglets n’ont pas été déplacés. Le nouvel espace de travail s’ouvre alors, et LeapMux ne l’archive pas.

En ligne de commande, `leapmux workspace move-checkout <workspace> <path>` déplace les onglets d’un checkout. Ajoutez `--archive` pour archiver le nouvel espace de travail.

## En cas de problème {#if-something-goes-wrong}

### L’ordre a changé {#the-order-changed}

LeapMux affiche un déplacement avant que le Hub ne le confirme. Si le Hub refuse un déplacement, LeapMux rétablit l’ordre et conserve les déplacements ultérieurs qui restent valables. Si « The order changed » (l’ordre a changé) s’affiche, vérifiez les lignes et déplacez de nouveau l’onglet.

Si le Hub n’a pas confirmé un déplacement, vérifiez l’ordre actuel avant de réessayer. Pour le déplacement d’un checkout, vérifiez les deux espaces de travail et les liens avec les onglets parents. LeapMux laisse le nouvel espace de travail ouvert lorsqu’il ne peut pas confirmer chaque modification.

Vous pouvez continuer à modifier un brouillon pendant que LeapMux vérifie sa tuile (consultez la section [Brouillons](/docs/workspace/open-a-tab/#drafts)).

### Un emplacement n’a pas de poignée {#a-location-has-no-grip}

Votre appareil demande au Worker, par le canal chiffré, d’identifier chaque checkout ou dossier. Le Hub stocke l’ordre par ID et n’a pas besoin des chemins. Si le Worker est hors ligne, vous ne pouvez déplacer que les emplacements que cet appareil connaît déjà. Démarrez le Worker pour identifier les autres. Pour une épingle qui affiche toujours un avertissement, consultez la section [Un emplacement épinglé affiche un avertissement](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning).

### Un onglet a disparu {#a-tab-is-gone}

Vérifiez les causes suivantes, dans cet ordre :

1. **L’onglet se trouve dans un autre espace de travail.** Cherchez-le sous les autres espaces de travail dans la barre latérale gauche.
2. **L’onglet se trouve dans une autre tuile ou dans une fenêtre flottante.** Cliquez sur la ligne de l’onglet dans la barre latérale pour y accéder.
3. **Vous avez fermé l’onglet.** Choisissez **Reopen Closed Tab** sur l’appareil où vous l’avez fermé. Si un agent ou un script a fermé l’onglet, il ne figure pas dans la liste. Démarrez un nouvel agent dans le même dossier et [reprenez la session de l’onglet fermé](/docs/agents/restart-and-fork/).
4. **L’espace de travail est archivé.** Cherchez l’espace de travail dans la section **Archived**, et désarchivez-le.

### La machine d’un onglet est hors ligne {#the-machine-of-a-tab-is-offline}

Vous pouvez fermer l’onglet. LeapMux ne vous demande alors rien, car il ne peut vérifier ni l’agent ni les fichiers. L’agent ou le shell s’arrête lorsque la machine se connecte de nouveau.

## Pages associées {#related}

- [Tuiles et fenêtres flottantes](/docs/workspace/layout/) : affichez plusieurs onglets en même temps.
- [Ouvrir un onglet](/docs/workspace/open-a-tab/) : le lanceur, le dossier d’un nouvel onglet, les onglets enfants et les brouillons.
- [Commandes des espaces de travail et des onglets](/docs/reference/commands/workspaces-and-tabs/) : déplacez et fermez des onglets depuis un script.
