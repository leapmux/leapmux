---
title: "Raccourcis clavier"
description: "Les raccourcis de LeapMux pour macOS, Windows et Linux, ceux que le navigateur web se réserve, les raccourcis d’envoi et la modification d’un raccourci."
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

Cette page répertorie les raccourcis clavier de LeapMux et explique comment les modifier. Dans LeapMux, un bouton ou un élément de menu affiche aussi son raccourci actuel.

## Les raccourcis à apprendre en premier {#learn-these-first}

| Votre objectif | macOS | Windows / Linux |
| --- | --- | --- |
| Ouvrir un nouvel agent | `⌘N` | `Ctrl+N` |
| Ouvrir un nouveau terminal | `⌘T` | `Ctrl+T` |
| Ouvrir ou fermer un shell rapide par-dessus n’importe quel onglet | ``⌃` `` | ``Ctrl+` `` |
| Passer au prochain onglet qui requiert votre attention | `⌘J` | `Ctrl+J` |
| Rechercher des onglets, des fichiers et des commandes | `⌘K` | `Ctrl+K` |
| Envoyer un message, même pendant que l’agent travaille | `⌘Enter` | `Ctrl+Enter` |
| Diviser la tuile en deux colonnes | `⇧⌘\` | `Ctrl+Shift+\` |

Sous macOS, `⌘` correspond à Commande, `⇧` à Majuscule, `⌥` à Option et `⌃` à Contrôle.

## Les raccourcis que le navigateur web se réserve {#keys-that-a-web-browser-keeps-for-itself}

Lorsque vous utilisez LeapMux dans un navigateur web, celui-ci traite lui-même certains raccourcis et ne les transmet jamais à LeapMux. Les raccourcis exacts dépendent du navigateur. Chrome et Edge se réservent tous les raccourcis suivants :

| Raccourci | Effet dans le navigateur | Solution dans LeapMux |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | Ouvre une fenêtre du navigateur | Le bouton **New Agent** dans la barre d’onglets |
| `⌘T` / `Ctrl+T` | Ouvre un onglet du navigateur | Le bouton **New Terminal** dans la barre d’onglets |
| `⌘W` / `Ctrl+W` | Ferme l’onglet du navigateur qui affiche LeapMux | Le **×** de l’onglet LeapMux |
| `⇧⌘T` / `Ctrl+Shift+T` | Rouvre un onglet du navigateur | **Reopen Closed Tab** dans le menu contextuel d’un onglet |
| `⇧⌘N` / `Ctrl+Shift+N` | Ouvre une fenêtre privée | **Reopen Closed Tab** dans le menu contextuel d’un onglet |
| `Ctrl+PageUp`, `Ctrl+PageDown` (Windows et Linux) | Change d’onglet dans le navigateur | `Ctrl+Shift+[`, `Ctrl+Shift+]` |

Pour disposer de tous les raccourcis, choisissez l’une des solutions suivantes :

- Utilisez LeapMux Desktop.
- Dans Chrome ou Edge, installez LeapMux en tant qu’application depuis le menu du navigateur. Le navigateur transmet ces raccourcis à LeapMux dans la fenêtre d’une application installée.
- [Attribuez un autre raccourci à la commande](#change-a-shortcut).

## Tout trouver avec la palette de commandes {#find-anything-with-the-command-palette}

La palette de commandes est un champ de recherche unique pour tout ce que vous pouvez ouvrir. Appuyez sur `⌘K` / `Ctrl+K`, ou appuyez rapidement deux fois sur `Shift`. Ce raccourci est prioritaire même dans un terminal ou un onglet de navigateur. Dans un terminal, vous pouvez aussi appuyer deux fois sur Shift.

Saisissez quelques lettres, sélectionnez un résultat avec `↑` et `↓`, puis appuyez sur `Enter`. La palette recherche parmi les éléments suivants :

- Les demandes d’approbation et les questions qui attendent votre réponse, dans tous les espaces de travail. Un tel résultat ouvre l’onglet et affiche la demande, sans jamais y répondre.
- Votre historique de navigation récent, juste sous les demandes qui attendent votre réponse.
- Vos espaces de travail et vos onglets ouverts, y compris les onglets au-delà du neuvième.
- Les fichiers que la branche active modifie.
- Les entrées de la [mémoire partagée](/docs/workspace/shared-memory/), dès que vous avez saisi au moins un mot.
- Les skills et les commandes de l’agent cible.
- Les [paramètres](/docs/agents/chat/#change-the-settings-during-a-session) de l’agent ou du brouillon cible, dès que vous avez saisi au moins une lettre. `opus` ou `xhigh` trouve l’option elle-même. `model` trouve **Switch Model…**, qui ouvre la liste des modèles. Appuyez sur `Esc` pour revenir de cette liste à votre recherche.
- Les commandes de LeapMux. Le résultat affiche aussi le raccourci de la commande.

Commencez votre recherche par un préfixe pour affiner la liste :

- `/` recherche uniquement les skills, les commandes et les paramètres de l’agent cible. Cliquez sur **Change…** pour choisir un autre agent cible ou un brouillon. Appuyez sur `Enter` pour préparer un skill dans le composer, ou appuyez sur `⌘Enter` / `Ctrl+Enter` (ou cliquez sur **Run**) pour l’exécuter ou le placer dans la file d’attente immédiatement. Les commandes intégrées comme `/compact` et `/clear` s’exécutent immédiatement avec `Enter` lorsque l’agent actif ne travaille pas et que son composer est vide.
- `>` recherche uniquement les commandes de LeapMux et les paramètres de l’agent cible.
- `@` recherche uniquement les espaces de travail, les onglets, la mémoire partagée et les fichiers modifiés de la branche.

Si un autre outil utilise un double appui sur `Shift`, ouvrez **Preferences → Keyboard Shortcuts** et désactivez **Open the command palette with Shift Shift**. Ce changement ne concerne que l’appareil que vous utilisez.

## Envoyer un message {#send-a-message}

Le composer est la zone de saisie des messages, située sous une discussion. Avec les paramètres par défaut, il utilise les raccourcis suivants :

| Raccourci | Effet |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | Envoie le message. Pendant que l’agent travaille, le message est envoyé dans le tour en cours. |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | Envoie le message dans la file d’attente. L’agent le lit après le tour en cours. |
| `Enter` | Commence une nouvelle ligne. |

Deux interrupteurs du menu **+** du composer changent ces raccourcis. Le premier est **Send with ⌘⏎** sous macOS et **Send with Ctrl+⏎** sous Windows et Linux. Le second est **Send and Steer**, qui détermine si le raccourci principal envoie le message dans le tour en cours.

| Send with ⌘⏎ | Send and Steer | Dans le tour en cours | Dans la file d’attente | Nouvelle ligne |
| --- | --- | --- | --- | --- |
| Activé | Activé | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| Activé | Désactivé | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| Désactivé | Activé | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| Désactivé | Désactivé | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

Le bouton **Send** a le même effet que le raccourci principal.

Il arrive qu’un agent ne puisse pas lire de message pendant son tour. Lorsque **Send and Steer** est activé, le message attend alors dans la file d’attente. Lorsque cette option est désactivée, la combinaison avec `⌥` / `Alt` a le même effet que [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer), et ce message est le prochain que l’agent lira.

### Envoyer immédiatement un message en attente {#send-a-waiting-message-now}

Lorsque le composer est vide, `⌘Enter` / `Ctrl+Enter` agit sur la file d’attente. Cette combinaison relance la file d’attente si elle est en pause. Elle insère aussi un message dans le tour en cours : le premier message que l’agent peut recevoir à ce moment-là. Si ce message affiche [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) et non **Steer**, la combinaison a le même effet que ce bouton.

Lorsque la file d’attente attend que vous vous connectiez de nouveau au compte de l’agent, la même combinaison ouvre la boîte de dialogue **Recover Login**. Elle ne confirme rien dans cette boîte de dialogue.

## Tous les raccourcis par défaut {#all-default-shortcuts}

Les actions répertoriées dans **Preferences → Keyboard Shortcuts** portent ici le même nom. « Unbound » signifie que l’action n’a aucun raccourci tant que vous ne lui en attribuez pas un.

{{< table-filter placeholder="Filtrer les raccourcis par action, touche ou section..." class="lm-table-filter--shortcuts" >}}

### Application et espaces de travail {#app-and-workspaces}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | Sous Windows et Linux, un terminal qui a le focus reçoit ce raccourci à la place. |
| Command Palette | `⌘K` | `Ctrl+K` | [Recherche des onglets, des fichiers et des commandes](#find-anything-with-the-command-palette). Un double appui sur `Shift` a le même effet. |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | Ouvre [Global Search](/docs/workspace/search/). Sous Windows et Linux, un terminal qui a le focus utilise plutôt `Ctrl+Shift+F` pour la recherche dans le terminal. Un lanceur pouvant être agrandi utilise ce raccourci pour activer ou désactiver l’affichage agrandi. |
| Find in Active Pane | `⌘F` | `Ctrl+F` | Ouvre la [barre de recherche](/docs/workspace/search/#find-inside-one-tab) dans la discussion, le fichier, l’artefact ou le terminal actif. Sous Windows et Linux, un terminal qui a le focus reçoit `Ctrl+F` à la place. |
| Next Search Result | `F4` | `F4` | Passe au résultat suivant dans Global Search. |
| Previous Search Result | `⇧F4` | `Shift+F4` | Passe au résultat précédent dans Global Search. |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | Ouvre le lanceur. Le premier onglet crée l’espace de travail. |
| New Scratch Agent | Unbound | Unbound | Ouvre le lanceur avec un [dossier Scratch](/docs/agents/start-an-agent/#work-without-a-project). |
| New Scratch Terminal | Unbound | Unbound | Fait de même pour un terminal. |
| New Automation… | Unbound | Unbound | Ouvre le formulaire permettant de créer une nouvelle [automatisation](/docs/automations/). |
| Open Side Chats | Unbound | Unbound | Ouvre la liste de vos [discussions parallèles](/docs/agents/side-chats/#find-a-side-chat-again). |
| Open Memory | Unbound | Unbound | Ouvre la [mémoire partagée](/docs/workspace/shared-memory/). |
| Fermer un menu, une recherche ou une boîte de dialogue | `Esc` | `Esc` | Ferme un seul de ces éléments à la fois. Vous ne pouvez pas modifier cette touche. |

### Onglets {#tabs}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | Ouvre le lanceur avec [le dossier de l’onglet actuel](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). |
| New Terminal | `⌘T` | `Ctrl+T` | Fait de même pour un terminal. |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | Ouvre le formulaire de création d’un onglet de navigateur. |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | Ouvre le formulaire de création d’un [onglet Computer](/docs/workspace/computer/). |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T` ou `⇧⌘N` | `Ctrl+Shift+T` ou `Ctrl+Shift+N` | |
| Switch to Tab 1 à 9 | `⌘1` à `⌘9` | `Ctrl+1` à `Ctrl+9`, ou `Alt+1` à `Alt+9` | Compte les onglets dans l’ordre affiché dans la tuile qui a le focus, brouillons compris. Les chiffres du pavé numérique ne fonctionnent pas ici. |
| Previous Tab | `⇧⌘[` ou `⌘PageUp` | `Ctrl+Shift+[` ou `Ctrl+PageUp` | Dans LeapMux Desktop, `Ctrl+Shift+Tab` passe aussi à l’onglet précédent. |
| Next Tab | `⇧⌘]` ou `⌘PageDown` | `Ctrl+Shift+]` ou `Ctrl+PageDown` | Dans LeapMux Desktop, `Ctrl+Tab` passe aussi à l’onglet suivant. |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | Recherche dans tous les espaces de travail. Les questions et les demandes d’approbation passent en premier. Sous Windows ou Linux, si un terminal a le focus, appuyez sur `Ctrl+Shift+J`. |
| Toggle Floating Tab | Unbound | Unbound | Déplace l’onglet dans une fenêtre flottante, ou le ramène dans la fenêtre principale. |
| Locate Active Tab | Unbound | Unbound | Affiche l’onglet actuel dans la barre latérale. |
| Toggle Pin Tab | Unbound | Unbound | Épingle ou désépingle l’onglet actif. |

### Navigation {#navigation}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Go Back | `⌘[`, `⌘←`, `⌃-` ou `BrowserBack` | `Alt+←` ou `BrowserBack` | Recule dans les onglets, les espaces de travail et les endroits consultés à l’intérieur des onglets. Sous macOS, `⌘←` fonctionne en dehors des champs de texte, des éditeurs et des terminaux. |
| Go Forward | `⌘]`, `⌘→`, `⌃⇧-` ou `BrowserForward` | `Alt+→` ou `BrowserForward` | Avance dans l’historique de navigation. Sous macOS, `⌘→` fonctionne en dehors des champs de texte, des éditeurs et des terminaux. |
| Show Navigation History… | Unbound | Unbound | Ouvre la liste de l’historique de navigation. Faites un clic droit ou maintenez le clic sur **Go Back** ou **Go Forward** dans la barre de titre pour l’ouvrir à la souris. |

`BrowserBack` et `BrowserForward` fonctionnent partout, sauf lorsque vous utilisez LeapMux dans Firefox. Les boutons Précédent et Suivant de la souris fonctionnent sur toutes les plateformes. Sous Windows et Linux, `Ctrl+[` et `Ctrl+]` sont transmis au terminal qui a le focus. Consultez la section [Revenir en arrière et avancer](/docs/workspace/tabs/#navigate-back-and-forward) pour savoir ce que l’historique de navigation restaure.

### Lanceur {#launcher}

Ces raccourcis fonctionnent dans le lanceur, le formulaire qui ouvre un agent, un terminal, un onglet de navigateur ou un onglet Computer.

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Ouvrir l’onglet | `⌘Enter` | `Ctrl+Enter` | |
| Ouvrir l’onglet et garder le lanceur ouvert | `⌥⌘Enter` | `Ctrl+Alt+Enter` | Pour les agents et les terminaux. L’onglet s’ouvre en arrière-plan. |
| Commencer une nouvelle ligne dans la première commande d’un terminal | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R` ou `F5` | `Ctrl+R` ou `F5` | Actualise les machines, les agents, les modèles, les branches et les fichiers. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | Agrandit le lanceur d’une petite tuile. |
| Fermer le lanceur | `Esc` | `Esc` | Si vous avez saisi quelque chose, LeapMux affiche **Undo** pendant quelques secondes. |

### Disposition et affichage {#layout-and-view}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | Crée deux lignes. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | Crée deux colonnes. |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | Affiche les agents au travail, les éléments qui requièrent votre attention et le résumé. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | Pour les onglets d’agent et de terminal. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | Pour les onglets d’agent et de terminal. |

### Barre d’onglets et liste des espaces de travail {#tab-bar-and-workspace-list}

Ces touches fonctionnent lorsque la barre d’onglets ou une ligne de la barre latérale gauche a le focus. Vous ne pouvez pas les modifier.

| Élément qui a le focus | Touche | Effet |
| --- | --- | --- |
| Un onglet | `←`, `→`, `Home`, `End` | Déplace le focus vers un autre onglet. `Enter` ouvre cet onglet. |
| Un onglet | `Delete` | Ferme l’onglet. |
| Un espace de travail | `Space`, `→`, `←` | Ouvre ou ferme la liste de ses onglets. |
| Un espace de travail, un checkout, un dossier ou un onglet dans la barre latérale | `⌥↑` / `Alt+↑`, `⌥↓` / `Alt+↓` | Déplace la ligne d’un rang vers le haut ou vers le bas dans l’[ordre manuel](/docs/workspace/workspaces/#arrange-the-rows). |
| Un espace de travail | `F2` | Renomme l’espace de travail. |
| Un espace de travail | `Shift+F10` | Ouvre le menu de l’espace de travail. |

### Fichiers {#files}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` ou `F5` | `Ctrl+R` ou `F5` | Un onglet de navigateur qui a le focus reçoit ces raccourcis à la place. Un terminal qui a le focus reçoit `F5`, ainsi que `Ctrl+R` sous Windows et Linux. |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | Affiche ou masque les fichiers dont le nom commence par un point. |

### Discussion {#chat}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | Ouvre le [sélecteur](/docs/agents/chat/#send-a-message) dans une discussion ou un brouillon de nouvel agent. Vous pouvez aussi choisir **Insert Emoji** dans la palette de commandes ou sélectionner `/emoji` dans le menu d’autocomplétion des commandes slash. |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | Ouvre le même sélecteur sur **Unicode**. Vous pouvez aussi choisir **Insert Unicode Character** dans la palette de commandes ou sélectionner `/unicode` dans le menu d’autocomplétion des commandes slash. |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Uniquement lorsque le composer est vide. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | Un tour qui attend votre réponse, qui a été arrêté ou qui a échoué. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | Revient à l’endroit où vous étiez avant de commencer à vous déplacer dans la discussion. |
| Send Message | Unbound | Unbound | Ajoute un raccourci supplémentaire qui envoie un message. |

### Terminal {#terminal}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | Utilise Contrôle sous macOS également, car macOS utilise ``⌘` `` pour changer de fenêtre. |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | Ouvre la barre de recherche du terminal. Sous Windows et Linux, `Ctrl+F` reste attribué au shell. |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | Envoie `Ctrl+K` au programme dans le terminal. Sous macOS, appuyez directement sur `Ctrl+K`. |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### Onglets de navigateur {#browser-tabs}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | Active ou désactive le sélecteur d’éléments dans un onglet de navigateur qui a le focus. |

### Onglets Computer {#computer-tabs}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | Active ou désactive Point & Ask dans un [onglet Computer](/docs/workspace/computer/) qui a le focus. |

### LeapMux Desktop {#leapmux-desktop}

| Action | macOS | Windows / Linux | Remarques |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [Ouvre le dossier de l’onglet dans votre éditeur](/docs/preferences/settings/#open-a-folder-in-your-editor). |
| Zoom In | `⌘=` ou `⌘Num+` | `Ctrl+=` ou `Ctrl+Num+` | |
| Zoom Out | `⌘-` ou `⌘Num-` | `Ctrl+-` ou `Ctrl+Num-` | |
| Actual Size | `⌘0` ou `⌘Num0` | `Ctrl+0` ou `Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I` ou `F12` | `Ctrl+Alt+I` ou `F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### Modification du texte dans le composer {#text-editing-in-the-composer}

Vous ne pouvez pas modifier ces raccourcis.

| Position du curseur | Raccourci | Effet |
| --- | --- | --- |
| N’importe quel texte | `⌘E` / `Ctrl+E` | Active ou désactive le format de code en ligne. |
| Texte sélectionné ou curseur dans un lien | `⇧⌘K` / `Ctrl+Shift+K` | Ajoute un lien à la sélection ou modifie le lien actuel. |
| Le bord d’un passage de code en ligne | `←`, `→` | Fait entrer le curseur dans le code ou l’en fait sortir. La position du curseur indique de quel côté vous écrivez. |
| N’importe quel texte | `Shift+Tab` | Active ou désactive le mode Plan, lorsque l’agent le prend en charge. |
| La fin d’une mise en forme que vous venez de saisir, comme du texte en gras ou un lien | `Backspace`, ou `⌘Z` / `Ctrl+Z` | Rétablit les caractères que vous avez saisis. |
| Un menu d’autocomplétion ouvert (`/`, `$`, `@`, `:`, `&`) | `↑`, `↓`, `Tab`, `Enter`, `Esc` | Parcourt les correspondances, accepte l’élément mis en surbrillance ou ferme le menu. Lorsque vous acceptez un paramètre de l’agent, comme `/model opus`, il s’applique immédiatement. |
| Un menu de mentions avec des onglets de catégorie ou un menu d’émojis | `⌥←`, `⌥→` / `Alt+←`, `Alt+→` | Change la catégorie des mentions ou la couleur de peau de l’émoji. |
| Une mention sélectionnée dans le composer | `Shift+F10` | Affiche les actions disponibles pour la mention. |
| Juste après le remplacement automatique d’un émoji (`:laugh:`) ou d’une entité HTML (`&middot;`) | `Backspace` | Rétablit en une étape le texte littéral du code court ou de l’entité. |
| Un élément de liste, une citation ou un bloc de code | `Tab` | Ajoute un niveau de retrait. |
| Le début d’un élément de liste ou d’une citation | `Backspace` | Supprime un niveau de retrait. |
| Un titre | `Tab` | Rend le titre plus petit d’un niveau. |
| Le début d’un titre | `Backspace` | Rend le titre plus grand d’un niveau. Un titre de niveau 1 devient un paragraphe normal. |
| Un tableau | `Tab` | Passe à la cellule suivante. Dans la dernière cellule, la touche ajoute une ligne. |
| Un élément de liste vide | `Enter` | Déplace l’élément d’un niveau vers l’extérieur de la liste. Au milieu d’une liste, cela divise la liste en deux. |
| La première ou la dernière ligne d’un bloc de code ou d’un tableau | `↑`, `↓` | Déplace le curseur vers le texte situé au-dessus ou au-dessous. S’il n’y a pas de ligne où saisir du texte à cet endroit, la touche en ajoute une, qui disparaît si vous la laissez vide. |
| Un bloc de code vide | `Backspace` | Transforme le bloc en paragraphe normal. |

Pour accepter une suggestion d’émoji ou de caractère (`:` et `&`), appuyez sur `↑` ou `↓` avant d’appuyer sur `Enter`. Sinon, `Enter` conserve sa fonction habituelle.

## Modifier un raccourci {#change-a-shortcut}

1. Ouvrez **Preferences → Keyboard Shortcuts**.
2. Trouvez la ligne de la commande et cliquez sur son raccourci dans la colonne **Binding**. Le bouton affiche **Press Keys…**.
3. Appuyez sur la nouvelle combinaison de touches. Pour annuler, appuyez sur `Esc`.

LeapMux enregistre immédiatement le nouveau raccourci, pour tous les appareils de votre compte. La colonne **Source** passe de « Default » à « Custom ».

{{< screenshot src="preferences-keyboard-shortcuts" alt="La catégorie Keyboard Shortcuts de Preferences : un tableau avec les colonnes Command, Binding et Source" caption="Dans la colonne Binding, cliquez sur un raccourci pour le modifier, sur le × à côté pour le supprimer, ou sur le + pour ajouter un autre raccourci." >}}

- **Pour ajouter un deuxième raccourci :** cliquez sur le **+** après le dernier raccourci, puis appuyez sur la nouvelle combinaison. La commande conserve ses autres raccourcis.
- **Lorsqu’une commande a deux raccourcis :** chaque raccourci a son propre bouton. Votre nouveau raccourci remplace uniquement celui sur lequel vous avez cliqué.
- **Pour supprimer un raccourci :** cliquez sur le **×** à côté. Les autres raccourcis de la commande sont conservés. Une commande sans raccourci affiche « Unbound ». Cliquez sur ce bouton pour attribuer de nouveau un raccourci à la commande.
- **Pour revenir en arrière :** cliquez sur **Reset** dans la ligne. La commande retrouve tous ses raccourcis par défaut.
- **Lorsqu’une autre commande utilise la combinaison :** LeapMux refuse celle-ci et affiche cette commande, mais uniquement lorsque les deux commandes ont la même [condition](#limit-a-shortcut-to-one-situation). Lorsque les conditions diffèrent, LeapMux accepte la combinaison, et le raccourci peut encore exécuter l’autre commande. Dans ce cas, choisissez une autre combinaison.
- **Lorsque la combinaison ne contient ni `⌘`, ni `Ctrl`, ni `⌥` / `Alt`, ni `⇧` :** elle ne fonctionne pas lorsque le curseur se trouve dans un champ de texte. Les touches `F1` à `F12` y fonctionnent toujours.

## Utiliser deux touches successives ou définir une condition {#use-two-keys-in-sequence-or-set-a-condition}

Le tableau de Preferences enregistre une seule combinaison par raccourci. Pour attribuer à une commande une séquence de deux touches, ou pour [limiter un raccourci à une seule situation](#limit-a-shortcut-to-one-situation), définissez le paramètre `keybindings` avec la [commande `leapmux`](/docs/cli/cli-guide/).

{{< callout type="warning" >}}
`settings set` remplace la liste complète de vos raccourcis personnalisés. Exécutez d’abord `leapmux settings get keybindings --json`, et copiez chaque entrée que vous voulez conserver.
{{< /callout >}}

Cet exemple attribue une séquence à une commande, ajoute un deuxième raccourci à une autre commande et supprime le raccourci d’une troisième :

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` est un ID du [tableau ci-dessous](#command-ids).
- `key` contient la combinaison. `$mod` correspond à Commande sous macOS et à Ctrl sous Windows et Linux. Un espace sépare les deux étapes d’une séquence. Effectuez la deuxième étape en moins d’une seconde.
- Les entrées d’une commande remplacent tous ses raccourcis par défaut. Écrivez une entrée pour chaque raccourci que la commande doit avoir, y compris pour un raccourci par défaut que vous voulez conserver. Une seule entrée avec une valeur `key` vide laisse la commande sans raccourci.

Écrivez les lettres en minuscules, et désignez les touches suivantes par leur nom : `Comma`, `Backslash`, `BracketLeft`, `BracketRight`, `ArrowUp`, `PageUp`, `Numpad0` pour un chiffre du pavé numérique, et `grave` pour la touche située sous `Esc`. La liste peut contenir 200 entrées. LeapMux ignore une entrée pour `Escape`.

### Limiter un raccourci à une seule situation {#limit-a-shortcut-to-one-situation}

Une entrée peut comporter une condition dans `when`, comme `"when": "activeTabType == \"terminal\" && !dialogOpen"`. Sans `when`, l’entrée utilise la condition par défaut de sa commande. Vous pouvez utiliser `&&`, `||`, `!`, `==`, `!=` et des parenthèses.

| Nom | Valeur |
| --- | --- |
| `activeTabType` | `"agent"`, `"terminal"`, `"browser"`, `"computer"`, `"file"`, `"image"`, `"artifact"`, `"artifact-group"`, `"artifacts"` ou `"usage"` |
| `platform` | `"mac"`, `"windows"` ou `"linux"` |
| `isDesktop` | Vrai dans LeapMux Desktop |
| `dialogOpen` | Vrai lorsqu’une boîte de dialogue est ouverte |
| `sidebarVisible` | Vrai lorsque la barre latérale gauche est ouverte |
| `draftTabActive` | Vrai lorsque l’onglet actuel est un lanceur |
| `launcherExpandable` | Vrai lorsque le lanceur peut ouvrir son affichage agrandi |
| `inputFocused` | Vrai lorsque le curseur se trouve dans n’importe quel champ de texte |
| `editorFocused` | Vrai lorsque le curseur se trouve dans un éditeur Markdown |
| `chatInputFocused` | Vrai lorsque le curseur se trouve dans le composer |
| `chatInputEmpty` | Vrai lorsque le composer est vide |
| `terminalFocused` | Vrai lorsqu’un terminal a le focus |
| `browserFocused` | Vrai lorsque la page d’un onglet de navigateur a le focus |
| `browserPaneFocused` | Vrai lorsqu’une partie quelconque d’un onglet de navigateur a le focus, comme sa barre d’outils |
| `computerPaneFocused` | Vrai lorsqu’une partie quelconque d’un onglet Computer a le focus, comme sa barre d’outils |

### ID des commandes {#command-ids}

| Groupe | ID |
| --- | --- |
| Application et espaces de travail | `app.openPreferences`, `app.openUsage`, `app.commandPalette`, `app.openGlobalSearch`, `app.findInPane`, `app.searchNextResult`, `app.searchPreviousResult`, `app.newWorkspace`, `app.newScratchAgent`, `app.newScratchTerminal`, `app.newAutomation` |
| Onglets | `app.newAgent`, `app.newTerminal`, `app.configureBrowserTab`, `app.configureComputerTab`, `app.closeActiveTab`, `app.reopenClosedTab`, `app.switchToTab1` à `app.switchToTab9`, `app.previousTab`, `app.nextTab`, `app.nextAttentionTab`, `app.toggleFloatingTab`, `app.locateActiveTab`, `app.togglePinTab` |
| Navigation | `app.goBack`, `app.goForward`, `app.showNavigationHistory` |
| Lanceur | `app.refreshNewTab`, `app.toggleLauncherFullView` |
| Disposition et affichage | `app.splitTileHorizontal`, `app.splitTileVertical`, `app.toggleLeftSidebar`, `app.toggleRightSidebar`, `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` |
| Fichiers | `app.refreshDirectoryTree`, `app.toggleHiddenFiles` |
| Discussion | `chat.insertEmoji`, `chat.insertUnicode`, `chat.sendMessage`, `chat.advanceInputQueue`, `chat.previousPrompt`, `chat.nextPrompt`, `chat.previousAttention`, `chat.nextAttention`, `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` |
| Terminal | `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake`, `terminal.find`, `terminal.sendCtrlK`, `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` |
| Onglets de navigateur | `browser.selectElement` |
| Onglets Computer | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`, `app.zoomInWebview`, `app.zoomOutWebview`, `app.resetWebviewZoom`, `app.openWebInspector`, `app.quit` |

## Si un raccourci ne fait rien ou s’exécute par accident {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **Le navigateur web a intercepté le raccourci.** Consultez la section [Les raccourcis que le navigateur web se réserve](#keys-that-a-web-browser-keeps-for-itself).
- **Vous avez appuyé sur `AltGr`.** `AltGr` permet de saisir un caractère, comme `€` : LeapMux n’exécute donc aucun raccourci avec cette touche. Pour un raccourci avec `Ctrl+Alt`, appuyez sur `Ctrl` et sur la touche `Alt` de gauche.
- **Une méthode de saisie est active.** LeapMux n’exécute aucun raccourci pendant que vous composez du texte chinois, japonais, coréen ou autre. La touche `Enter` qui confirme le texte n’envoie pas le message.

Les raccourcis avec une lettre ou un chiffre utilisent la position de la touche : ils restent donc au même endroit sur toutes les dispositions de clavier. LeapMux affiche la lettre qu’un clavier américain comporte à cette position. Sur un clavier français, par exemple, la touche `A` s’affiche sous la forme `Q`.

## Pages associées {#related}

- La page [Préférences](/docs/preferences/settings/) répertorie tous les autres paramètres.
- La page [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/) explique ce que devient un message pendant que l’agent travaille.
- La page [Terminaux](/docs/workspace/terminals/) décrit le terminal Quake.
