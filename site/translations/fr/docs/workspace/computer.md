---
title: "Onglets Computer"
description: "Diffusez le bureau de la machine d’un Worker à côté de vos agents, partagez le contrôle avec un agent, saisissez des secrets en privé et désignez des éléments."
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

Un onglet Computer (**Computer tab**) affiche le bureau de la machine d’un Worker à côté de vos agents. Vous et un agent le partagez : l’un contrôle le bureau, l’autre observe.

{{< screenshot src="computer-agent-control" alt="Un onglet Computer avec un bureau sur lequel une application affiche des factures. La ligne au-dessus du bureau indique quel agent contrôle cet ordinateur, à côté du bouton Take Control. Le curseur de l’agent est sur le bouton Export CSV de l’application." caption="Un agent travaille sur le bureau. Vous observez jusqu’à ce que vous preniez le contrôle." >}}

Computer Use est désactivé par défaut sur chaque Worker. Pour l’activer, [préparez d’abord la machine du Worker](/docs/workspace/computer-setup/).

## Ouvrir un onglet Computer {#open-a-computer-tab}

1. Cliquez sur **New Computer** dans la [barre d’onglets](/docs/workspace/open-a-tab/), ou appuyez sur `⇧⌘U` / `Ctrl+Shift+U`.
2. Choisissez le Worker (**Host Worker**) et le mode de session (**Session mode**), puis cliquez sur **Open Computer**.

| Mode de session | Ce qu’il affiche | Où il fonctionne |
| --- | --- | --- |
| **Physical** | Le bureau de l’utilisateur connecté. Un Worker ne peut avoir qu’un seul onglet de ce type à la fois. | macOS, Windows et Linux avec X11, mais pas avec Wayland |
| **Virtual** | Un bureau isolé sans écran | Uniquement Linux, où il est le mode par défaut |

Avant d’ouvrir le bureau physique, fermez tout ce qu’un agent ou un autre observateur de l’onglet ne doit pas voir. La section [Protéger vos secrets](#protect-your-secrets) indique ce qu’ils peuvent voir.

Un bureau virtuel est vide au départ. Ses applications ont leurs propres paramètres, et vous n’y êtes connecté à aucun compte. Un agent y démarre les programmes.

## Partager le contrôle et le rendre {#share-control-and-hand-it-back}

La ligne au-dessus du bureau indique qui a le contrôle.

| La ligne indique | Actions possibles |
| --- | --- |
| **An agent controls this computer.** | Observer |
| **You control this computer. Agents wait.** | Utiliser le bureau. Un agent ne peut pas agir, mais il peut toujours lire l’écran. |
| **Local user controls this computer. Remote actions are paused.** | Observer, prendre le contrôle ou le donner à un agent. |
| **Nobody controls this virtual desktop. The agent can start at any time.** | Observer ou prendre le contrôle. |

Dans un nouvel onglet, l’utilisateur local a le contrôle d’un bureau physique. C’est la personne devant la machine du Worker. Personne ne se trouve devant un bureau virtuel : un agent y travaille donc sans que vous ayez à cliquer.

- **Take Control** agit immédiatement, y compris pendant qu’un agent agit.
- **Resume Agent** donne le contrôle à l’agent de **To:**. Sur un bureau virtuel, l’agent n’a besoin de ce clic qu’après vous avoir demandé de l’aide.
- **Hand Back** donne le contrôle à l’agent de **To:**. Lorsque vous n’en avez choisi aucun, l’utilisateur local a le contrôle d’un bureau physique, et personne n’a le contrôle d’un bureau virtuel.

{{< screenshot src="computer-user-control" alt="La ligne au-dessus du bureau indique « You control this computer. Agents wait. » à côté des boutons Private Entry et Hand Back." caption="Une fois que vous avez pris le contrôle, la ligne propose Private Entry et Hand Back." >}}

Un agent qui n’envoie aucune requête pendant 5 minutes perd le contrôle. Sur un bureau physique, cliquez sur **Resume Agent** pour le lui rendre. Sur un bureau virtuel, l’agent reprend le contrôle dès sa prochaine action. Lorsque vous fermez votre vue pendant que vous avez le contrôle, vous perdez le contrôle après 5 minutes. Sur un bureau virtuel, l’agent peut alors agir de nouveau.

Lorsque vous choisissez un autre agent dans **To:**, l’ancien agent perd immédiatement le contrôle, et l’image continue de s’afficher. Sur un bureau physique, cliquez sur **Resume Agent** pour que le nouvel agent commence. Sur un bureau virtuel, le nouvel agent peut commencer sans que vous ayez à cliquer.

Pendant que vous avez le contrôle, que vous utilisez Private Entry ou que vous faites un enregistrement, aucun agent ne peut fermer l’onglet ni y choisir un autre agent. Cela vaut aussi pour une commande `leapmux` dans un onglet de terminal de LeapMux.

Toutes les vues d’un onglet montrent le même écran. Pendant que vous avez le contrôle, seule la vue dans laquelle vous avez pris le contrôle permet de sélectionner l’écran.

### Utiliser le bureau {#use-the-desktop}

Cliquez d’abord sur **Take Control**.

- **Écran tactile :** touchez pour cliquer, et balayez pour faire défiler. Lorsque le bouton **1:1** affiche le bureau en taille réelle, déplacez l’image avec deux doigts. Un doigt ne peut ni faire glisser ni faire un clic droit.
- **Raccourcis de LeapMux :** ils restent dans LeapMux. Pour les envoyer au bureau, choisissez **Send LeapMux Shortcuts to Desktop** dans le menu **More Computer Options**. Les raccourcis de votre système et de votre navigateur web, comme `Ctrl+W`, restent toujours sur votre machine.
- **Option sur un Mac :** `⌥` avec une lettre saisit le caractère de votre clavier, comme `€`. Depuis un Mac, vous ne pouvez donc pas envoyer un raccourci composé uniquement de `Alt` et d’une lettre.
- **Programmes avec droits d’administrateur sous Windows :** Windows refuse les saisies de LeapMux dans un tel programme. L’utilisateur local doit utiliser ce programme directement sur la machine.

## Arrêter le contrôle sur la machine {#stop-control-at-the-machine}

Une personne devant la machine du Worker peut mettre fin au contrôle du bureau physique avec le raccourci d’arrêt : `⌃⌥Esc` sous macOS, et `Ctrl+Alt+Esc` sous Windows et Linux. Un agent ou un observateur ne peut pas l’utiliser à distance. La souris et les autres touches de la machine n’arrêtent pas le contrôle.

Une bordure bleu-vert indique l’écran que vous ou un agent contrôlez. Le libellé en haut de l’écran indique qui a le contrôle et quel raccourci permet de l’arrêter. Pendant Private Entry, la bordure et le point prennent une couleur ambrée.

Sous Linux, l’indicateur apparaît dans les captures d’écran et les enregistrements du bureau physique. Si vous cliquez sur l’indicateur, l’application située en dessous reçoit le clic.

{{< callout type="warning" >}}
**Le raccourci d’arrêt ne fonctionne pas dans toutes les situations.** Sous macOS, il n’a aucun effet pendant qu’un champ de mot de passe a le focus. Cliquez d’abord en dehors du champ. Sous Windows, il peut n’avoir aucun effet pendant qu’un programme avec droits d’administrateur a le focus. Pour arrêter le contrôle dans n’importe quelle situation, exécutez `leapmux daemon worker computer disable` sur la machine.
{{< /callout >}}

## Quand LeapMux met la session en pause {#when-leapmux-pauses-the-session}

LeapMux met la session en pause dans les cas suivants :

- L’utilisateur local utilise le raccourci d’arrêt.
- L’utilisateur connecté ferme sa session, ou la machine passe à la session d’un autre utilisateur.
- L’écran affiché par l’onglet est déconnecté, ou sa taille ou sa position change. Sous Windows et Linux, un changement de n’importe quel écran met la session en pause.
- Sur un Mac, quelqu’un arrête la capture de l’écran dans la barre des menus.
- Sous Linux, LeapMux ne peut plus lire aucun clavier : il ne peut donc pas détecter le raccourci d’arrêt.
- LeapMux Computer Use s’arrête ou perd la connexion au Worker.

Une pause retire le contrôle, à vous ou à l’agent, et relâche toutes les touches et tous les boutons de la souris enfoncés. Elle arrête aussi le son et l’enregistrement, et plus aucune vue n’affiche le bureau.

L’onglet affiche la raison. Après une pause, LeapMux ne reprend jamais de lui-même :

1. Effectuez l’étape sur la machine, par exemple rouvrir la session.
2. Cliquez sur **Hand Back / Resume**. Après une pause, ce clic est aussi nécessaire pour un bureau virtuel. Le contrôle passe alors au même côté qu’après un clic sur **Hand Back**. En mode `observe`, le bouton est **Resume Viewing**.

### Quand le système ne fournit temporairement aucune image {#when-the-system-gives-no-picture-for-a-time}

Un écran de verrouillage ou une demande du système ne met pas la session en pause. Celui qui a le contrôle peut les utiliser comme toute autre fenêtre. Le système lui-même peut toutefois retirer l’image ou refuser les saisies :

- **Windows :** Windows affiche son écran séparé pour une autorisation ou pour le verrouillage.
- **macOS :** l’écran est en veille, macOS ne fournit aucune image de son écran de verrouillage, ou LeapMux Computer Use a perdu l’autorisation de contrôler toutes les applications.
- **Linux :** l’écran de verrouillage de la machine s’exécute sur une autre console.

L’onglet affiche alors la raison par-dessus la dernière image, et la session se poursuit d’elle-même lorsque le système le permet. Celui qui avait le contrôle le garde. Jusqu’à ce que la session se poursuive, un enregistrement montre la dernière image.

Pendant que quelqu’un observe à distance votre bureau physique ou l’enregistre, votre écran reste allumé et votre ordinateur ne se verrouille pas de lui-même. Cela vaut pour macOS, GNOME et KDE. Verrouillez vous-même l’ordinateur lorsque vous le quittez, ou fermez la vue.

## Protéger vos secrets {#protect-your-secrets}

**LeapMux ne masque aucune application.** Un agent et un observateur voient tout ce qui se trouve sur le bureau, et un enregistrement le montre aussi, même un gestionnaire de mots de passe ouvert. Un agent qui a le contrôle peut également cliquer et saisir du texte dans ce gestionnaire.

- **Fermez ou verrouillez votre gestionnaire de mots de passe** avant de partager le bureau.
- **Les agents ne peuvent pas lire la valeur d’un champ de mot de passe.** Lorsque l’application affiche le mot de passe à l’écran, ils peuvent le voir.
- **LeapMux ne lit pas un mot de passe copié** lorsque l’application l’a marqué comme privé dans le presse-papiers. Sans cette marque, un agent peut le lire.

### Private Entry {#private-entry}

Utilisez Private Entry pour saisir vous-même un secret. Pendant ce temps, seule votre vue affiche le bureau, et aucun agent ne peut lire l’écran ni agir.

{{< callout type="warning" >}}
**Private Entry ne couvre pas l’écran de la machine du Worker.** Une personne devant cet écran voit toujours le bureau. Après votre sortie, les autres observateurs et les agents voient aussi de nouveau le bureau. Avant de quitter Private Entry, fermez tout ce qu’ils ne doivent pas voir.
{{< /callout >}}

1. Cliquez sur **Take Control**, puis sur **Private Entry**. Le son et l’enregistrement s’arrêtent.
2. Saisissez le secret.
3. Cliquez sur **Exit Private Entry**. Vous gardez le contrôle jusqu’à ce que vous cliquiez sur **Hand Back**. Pour enregistrer à nouveau, démarrez un nouvel enregistrement.

Private Entry prend aussi fin lorsque votre vue perd sa connexion. Vous perdez alors le contrôle.

## Poser une question sur un élément {#ask-about-an-element}

1. Cliquez sur **Point & Ask** (un réticule) dans la barre d’outils, ou appuyez sur `⇧⌘E` / `Ctrl+Shift+E`.
2. Cliquez sur un élément, ou faites glisser le curseur sur une zone. Appuyez sur `Esc` pour annuler.
3. Rédigez une note. Pour envoyer la sélection à l’agent, choisissez l’agent dans **To:** et cliquez sur **Send**. Pour poser votre question en privé à côté de la sélection, cliquez sur **Ask in Side Chat…**.

Une [discussion parallèle](/docs/agents/side-chats/) reçoit votre note et le texte de la sélection. Elle ne reçoit aucune image et ne peut ni contrôler le bureau, ni faire de capture d’écran, ni effectuer d’enregistrement. Lorsque vous faites glisser le curseur sur une zone, LeapMux Computer Use lit sur le Worker le texte de l’image sélectionnée. L’application ne conserve pas l’image pour la discussion parallèle. Si elle ne trouve aucun texte ou ne peut pas lire l’image, sélectionnez une autre zone.

{{< screenshot src="computer-pick-popover" alt="Une fenêtre contextuelle sous le bouton Export CSV sélectionné. Elle affiche le rôle et le nom du bouton, son application, une image du bouton, une note, le menu To et le bouton Send." caption="La fenêtre contextuelle affiche l’élément et son image. L’agent les reçoit avec votre note." >}}

Pour conserver l’image de l’élément sous forme d’[artefact](/docs/workspace/artifacts/), cliquez sur **Save Crop as Artifact**.

## Enregistrer et consulter {#record-and-review}

- **Save Screenshot as Artifact** conserve une image du bureau.
- **Start Recording** enregistre le bureau sans le son, jusqu’à ce que vous cliquiez sur **Stop Recording**, que la session se mette en pause ou que Private Entry commence. Lorsque vous sélectionnez un autre écran, l’enregistrement conserve la taille de sa première image, avec des bandes noires.
- **Activity & Recordings** lit les enregistrements, et enregistre une image ou un extrait sous forme d’artefact. Pendant la lecture, un anneau signale chaque clic d’un agent, et un cadre signale la zone qui a changé.

{{< screenshot src="computer-recording-player" alt="Le lecteur avec un enregistrement. Un anneau signale un clic sur le bouton Export CSV, et un cadre signale la zone qui a changé. La liste Action timeline, à côté de l’image, indique le moment du clic." caption="Cliquez sur une action de la liste pour aller au moment correspondant." >}}

**Activity & Recordings** indique aussi, pendant 90 jours, qui avait le contrôle, chaque action d’un agent, chaque pause et chaque modification de la politique. Cette liste ne contient jamais le texte que quelqu’un a saisi.

Les enregistrements des onglets Computer et des onglets de navigateur se partagent 500 Mo sur chaque machine. Lorsque l’espace est plein, LeapMux supprime les anciens enregistrements, en commençant par ceux des agents. Lorsque vous fermez l’onglet Computer, LeapMux supprime ses enregistrements. Les artefacts sont conservés.

## Laisser un agent utiliser le bureau {#let-an-agent-use-the-desktop}

1. Demandez à l’agent d’ouvrir un onglet Computer, ou choisissez l’agent dans **To:** d’un onglet que vous avez ouvert.
2. Sur un bureau physique, cliquez sur **Resume Agent**.
3. L’agent peut vous demander de l’aide, par exemple pour une connexion à un compte. L’onglet affiche alors sa demande, et vous recevez une notification dans LeapMux et dans vos canaux de messagerie connectés. Cliquez sur **Take Control**, effectuez l’étape, puis cliquez sur **Hand Back**.

{{< callout type="warning" >}}
**Pendant que vous avez le contrôle, un agent peut toujours voir l’écran.** Il voit votre nom d’utilisateur, un code à usage unique et les pages qui suivent la connexion au compte, mais pas la valeur d’un champ de mot de passe. Démarrez [Private Entry](#private-entry) avant une telle étape.
{{< /callout >}}

Un agent utilise les commandes de [`leapmux computer`](/docs/reference/commands/computer/). Sur un bureau Linux, il peut démarrer n’importe quel programme de la machine du Worker avec vos droits, et l’autorisation `computer:write` le permet.

Les agents lisent les noms des boutons et des champs, ce qui est plus rapide et plus précis qu’une image. Sous Linux, certaines applications, comme Firefox, n’indiquent ces noms que lorsqu’un agent démarre l’application avec `leapmux computer app open`. Exécutez `leapmux guide computer` pour obtenir la liste de ces applications.

Si vous connaissez les étapes suivantes, regroupez les commandes en un lot. Par exemple, pour un formulaire qui comporte un champ intitulé Parcel et un bouton Submit, exécutez cette commande dans un shell Unix.

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

Chaque ligne recherche le libellé qu’elle indique. Une correspondance exacte est prioritaire sur une correspondance partielle. Si plusieurs éléments correspondent, l’exécution du lot s’arrête et LeapMux affiche leurs références. Utilisez une référence pour sélectionner l’un de ces éléments. Un diff indique les éléments qui sont apparus, ont disparu ou ont changé.

- Utilisez `leapmux computer wait --app "System Settings" --focused` pour vérifier si la fenêtre de Réglages Système recevra votre saisie au clavier. Sans `--focused`, l’attente prend fin même si la fenêtre visible est en arrière-plan.
- Utilisez `leapmux computer find Parcel --wait 5s --context` pour rechercher un élément par son libellé ou sa valeur et connaître son parent et sa position. Pour lire la valeur de cet élément, exécutez `leapmux computer read e5 --value`. Remplacez `e5` par la référence obtenue.
- Utilisez `leapmux computer snapshot -i` pour les éléments interactifs courants. Ajoutez `--within e5` pour limiter l’instantané à une branche. Pour les éléments personnalisés, utilisez un instantané complet.
- Ajoutez `--offscreen` à `find` pour inclure les éléments situés hors de la zone visible. Lorsque vous agissez sur une référence marquée `offscreen`, LeapMux demande à l’application de faire défiler la vue jusqu’à l’élément. Certaines applications ne créent les éléments que lorsqu’ils deviennent visibles.
- Pour un glisser-déposer, indiquez le point de départ et le point d’arrivée par leurs références ou leurs positions. Vous pouvez aussi donner un libellé pour chaque point, comme dans `leapmux computer drag --from-name Amber --to-name Sent`.
- Utilisez `leapmux computer ocr --region 100,150,720,400 --plain` pour lire le texte d’une zone rectangulaire. Les nombres indiquent, dans le repère du bureau, la position du bord gauche, celle du bord supérieur, la largeur et la hauteur. Omettez `--plain` pour conserver les références et les coordonnées sur le bureau.

`fill` indique `confirmed` uniquement lorsque LeapMux lit le texte demandé dans le champ cible. Un changement dans l’image ne suffit pas à confirmer la saisie. LeapMux ne lit jamais le contenu d’un champ de mot de passe.

Pour les valeurs au format ISO comme `2027-01-15`, `2027-01`, `14:30` ou `2027-01-15T14:30`, la commande `fill` effectue une vérification avant la saisie. Elle compare au tableau ci-dessous le navigateur et l’ordre des parties du champ que fournit l’interface d’accessibilité. Les lettres indiquent l’année (Y), le mois (M), le jour (D), l’heure (h), les minutes (m) et la mention AM/PM (P). Après la saisie, la commande lit le résultat complet.

| Système et navigateur | Date | Mois | Heure | Date et heure locales | Format du champ de texte |
|---|---|---|---|---|---|
| macOS Safari | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| macOS Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Windows Edge | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Firefox (snap) | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

Lorsqu’une application n’indique pas ces noms, un agent peut reconnaître le texte dans l’image. LeapMux Computer Use effectue cette opération sur la machine du Worker : l’image ne quitte donc jamais la machine pour cela.

## Pages associées {#related}

- [Configurer Computer Use](/docs/workspace/computer-setup/) : préparez une machine, et activez ou désactivez Computer Use.
- [Onglets de navigateur](/docs/workspace/browser/) : partagez une page web au lieu d’un bureau.
