---
title: "Ouvrir un onglet"
description: "Ouvrez un agent, un terminal ou une page web dans un nouvel onglet : lanceur, choix du dossier, onglets enfants et brouillons."
type: docs
weight: 2
source_blob: fcc2025d52131ba8e489304317a1402f22fd2257
---

Un nouvel agent, un nouveau terminal ou une nouvelle page web démarre dans son propre onglet. Cette page explique comment en ouvrir un, dans quel dossier il démarre et comment placer un onglet auxiliaire sous son parent.

Pour fermer, rouvrir ou déplacer un onglet ouvert, consultez la page [Onglets](/docs/workspace/tabs/).

## Utiliser le lanceur {#use-the-launcher}

1. Dans la barre d’onglets d’une tuile, cliquez sur **New Agent**, **New Terminal**, **New Browser** ou **New Computer**. Le **lanceur** s’ouvre dans la tuile. Le lanceur est le formulaire qui permet d’ouvrir un onglet.
2. Remplissez le formulaire.
3. Cliquez sur le bouton du formulaire, par exemple **Open Terminal**. Le nouvel onglet remplace le formulaire.

Dans l’ordre manuel, un nouvel onglet suit l’onglet depuis lequel vous l’avez ouvert lorsqu’aucun des deux n’est épinglé et qu’ils appartiennent à la même liste. Sinon, il se place à la fin de sa liste. Un [tri automatique](/docs/workspace/workspaces/#arrange-the-rows) peut le placer ailleurs.

Une tuile étroite et un téléphone n’ont qu’un bouton **+** à la place des quatre boutons. Cliquez dessus, puis choisissez **Agent**, **Terminal**, **Browser** ou **Computer** dans le lanceur.

{{< screenshot src="tab-bar-more-menu" alt="Tuile étroite avec un seul bouton + et un menu ouvert qui répertorie des agents, des terminaux avec trois shells, Browser, Side Chats, Reopen Closed Tab et deux options Advanced" caption="Une tuile étroite avec le bouton + et le menu de la flèche ouvert." >}}

La flèche à côté des boutons ouvre un menu. Choisissez-y un agent ou un shell pour le démarrer immédiatement, dans le dossier de l’onglet actuel.

Le raccourci pour un agent est `⌘N` / `Ctrl+N`, et pour un terminal `⌘T` / `Ctrl+T`. Dans un navigateur web, utilisez les boutons, car la plupart des navigateurs [se réservent ces raccourcis](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself).

Pour ouvrir un onglet semblable à un onglet existant, faites un clic droit sur ce dernier et choisissez **New Tab with Same Settings** :

- Pour un agent, LeapMux démarre une nouvelle conversation avec le même agent, le même dossier, le même modèle, le même niveau d’effort et les mêmes autorisations. Pour conserver aussi la conversation, utilisez [**Fork Agent…**](/docs/agents/restart-and-fork/).
- Pour un terminal, LeapMux démarre le même shell dans le même dossier. Il n’exécute pas de nouveau la première commande.

### Le dossier d’un nouvel onglet {#the-folder-of-a-new-tab}

L’endroit depuis lequel vous ouvrez un onglet détermine sa machine et son dossier :

| Où vous ouvrez l’onglet | Où il démarre |
| --- | --- |
| La barre d’onglets, ou un raccourci comme `⌘N` / `Ctrl+N` | Dans le dossier de l’onglet actuel de cette tuile |
| Le menu d’un onglet | Dans le dossier de cet onglet |
| Le menu d’un checkout dans la barre latérale gauche | Dans le dossier racine du checkout |
| Le menu d’un dossier | Dans ce dossier |
| Une tuile vide, ou un onglet sans dossier, comme **Usage** | Dans le dossier que vous avez choisi en dernier dans le lanceur sur cette machine |

Un terminal ouvert depuis le menu d’un dossier démarre son shell dans ce dossier, mais l’onglet lui-même conserve le dossier de l’onglet depuis lequel vous l’avez ouvert. Par conséquent, un agent lancé avec **New Agent** depuis ce terminal démarre dans le dossier de l’onglet, et non dans celui du shell.

Le lanceur affiche le dossier : vous pouvez donc en choisir un autre avant le démarrage. Lorsque l’onglet actuel se trouve dans un worktree, le nouvel onglet démarre dans le même worktree avec **Use Current State**.

Lorsque le dossier de l’onglet actuel n’existe plus, le lanceur affiche le dossier que vous avez choisi en dernier sur cette machine. Lorsque la machine est hors ligne, le lanceur sélectionne une machine en ligne et affiche le dossier que vous y avez choisi en dernier. Si vous n’avez encore choisi aucun dossier, il affiche votre dossier personnel.

LeapMux ne mémorise que les dossiers que vous choisissez dans le lanceur. Un onglet qui démarre dans le dossier d’un autre onglet ne modifie pas le dossier mémorisé.

## Ouvrir un onglet enfant {#open-a-child-tab}

Un onglet enfant est un onglet que la barre latérale affiche sous son parent. Utilisez-le en appui d’une tâche plus longue, par exemple pour un agent de relecture ou une exécution de tests. Un onglet enfant peut utiliser une autre machine, un autre dépôt ou une autre branche que son parent.

1. Faites un clic droit sur l’onglet d’un agent ou d’un terminal. Sur un écran tactile, maintenez le doigt dessus.
2. Choisissez **New Child Tab…**.
3. Dans le lanceur, choisissez **Agent**, **Terminal** ou **File**, et ouvrez l’onglet.

Pour changer le groupe d’un onglet ouvert, utilisez le même menu :

- **Make Child Tab…** place l’onglet sous un parent. Vous pouvez aussi faire glisser sa ligne dans la barre latérale au milieu de la ligne d’un agent ou d’un terminal. Utilisez les bords pour [changer l’ordre](/docs/workspace/tabs/#move-a-tab).
- **Change Tab Parent…** sélectionne un autre parent.
- **Move to Top Level** retire l’onglet de son parent.

Seul un agent ou un terminal peut être un parent. Un onglet enfant que vous ouvrez dans l’application utilise le mode de notification **Normal**. Un onglet enfant qu’un agent ou un script ouvre avec `--child` ou `--parent` démarre en mode **Delegated to Parent** : son parent gère donc ses alertes jusqu’à ce que vous preniez le relais ou que le parent s’arrête (consultez la page [Onglets](/docs/workspace/tabs/#tab-notifications)). Lorsque vous déplacez un onglet enfant au premier niveau ou vers un autre espace de travail sans son parent, cet onglet revient au mode **Normal** s’il était délégué.

Lorsque vous fermez un parent, LeapMux ferme aussi tous ses onglets enfants. La boîte de dialogue **Close Tabs** les répertorie au préalable, avec le travail qui s’arrête. Pour garder un onglet enfant ouvert, déplacez-le au premier niveau avant de fermer le parent.

## Brouillons {#drafts}

Un brouillon est un onglet que vous n’avez pas encore démarré. Lorsque vous écrivez dans le lanceur et passez à un autre onglet, LeapMux conserve le brouillon dans la barre d’onglets. Un point signale un brouillon modifié.

- Les brouillons restent dans ce navigateur pendant 30 jours au maximum, même après un rechargement. Les autres appareils ne les affichent pas.
- Un fichier que vous avez joint à un brouillon n’est pas conservé après un rechargement.
- Si vous avez écrit un texte pour un agent et que vous ouvrez ensuite un terminal, LeapMux conserve le texte inutilisé sous forme de brouillon fermé. Cliquez sur **Restore** dans le message, ou utilisez [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab).
- `Esc` ferme le brouillon. **Undo** et **Reopen Closed Tab** rétablissent un brouillon modifié.

Si vous fermez une tuile contenant des brouillons que vous avez modifiés, LeapMux vous demande ce que vous voulez en faire. Choisissez **Move Drafts to Surviving Tile** pour les conserver.

Vous pouvez continuer à écrire pendant que le Hub vérifie une modification de la disposition. Seul un lancement qui a besoin de la nouvelle tuile attend la confirmation. Vous pouvez ouvrir un onglet dans une autre tuile inchangée.

Si le Hub refuse ce changement, le brouillon revient dans sa tuile d’origine avec vos modifications. Si LeapMux ne peut pas confirmer où ouvrir l’onglet, vérifiez la tuile avant de cliquer sur **Use This Tile** et de démarrer l’onglet.

## Si LeapMux n’a pas confirmé l’ouverture d’un onglet {#if-leapmux-did-not-confirm-that-a-tab-opened}

La connexion peut échouer pendant l’ouverture d’un onglet. L’agent ou le shell peut alors être en cours d’exécution même si vous ne voyez aucun onglet : ne le démarrez donc pas une seconde fois. Ouvrez le lanceur, repérez **Pending launches** et cliquez sur **Retry Same Launch**. LeapMux demande le résultat du premier lancement, et n’envoie pas de nouveau votre message ou votre commande.

## Pages associées {#related}

- [Démarrer un agent](/docs/agents/start-an-agent/) : les champs du lanceur pour un agent.
- [Onglets](/docs/workspace/tabs/) : passez d’un onglet à l’autre, et fermez, rouvrez ou déplacez des onglets.
- [Commandes des espaces de travail et des onglets](/docs/reference/commands/workspaces-and-tabs/) : ouvrez un onglet depuis un script.
