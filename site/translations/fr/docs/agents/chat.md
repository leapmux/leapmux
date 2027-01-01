---
title: "Discuter avec un agent"
description: "Envoyez des messages et des fichiers à un agent, arrêtez son tour, lisez ses appels d’outils et ses diffs, suivez ses objectifs et changez son modèle."
type: docs
weight: 2
source_blob: b84415b4f6a395ace0e5c9ecb5dcdc1573a286c0
---

Cette page explique comment envoyer des messages et des fichiers à un agent, comment l’arrêter, comment lire son travail et comment modifier ses paramètres.

{{< screenshot src="coding-agent-chat" alt="Un onglet d’agent avec le diff d’un fichier Go, une commande de test en dessous, une demande d’approbation avec les boutons Deny et Allow au-dessus du composer, et la barre d’état avec la branche, le modèle, le niveau d’effort et le mode" caption="Un agent qui a modifié un fichier et qui demande votre accord avant d’exécuter les tests." >}}

## Envoyer un message {#send-a-message}

Le composer est la zone de saisie des messages, située sous la discussion. Saisissez votre message, puis appuyez sur `⌘Enter` / `Ctrl+Enter` ou cliquez sur **Send**. L’agent commence un tour : le travail compris entre votre message et sa dernière réponse.

- Le composer met en forme le Markdown pendant la saisie, comme `**bold**`, les listes et les blocs de code. `Enter` commence une nouvelle ligne. Les commandes et le code, comme `cp ~/a ~/b` ou `*.ts`, restent tels que vous les saisissez, et l’agent reçoit exactement ces caractères.
- Pour envoyer un message avec `Enter` seul, ouvrez le menu **+** du composer et désactivez **Send with ⌘⏎** (**Send with Ctrl+⏎** sous Windows et Linux). La page [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/) répertorie tous les raccourcis du composer.
- Un message qui commence par `/` exécute une commande de l’agent. Deux commandes fonctionnent avec tous les agents : `/clear` démarre une nouvelle session dans le même onglet avec un contexte vide, et `/compact` demande à l’agent de résumer la conversation pour libérer du contexte. La discussion conserve les messages précédents.
- Saisissez `/`, `$` (pour les agents qui l’utilisent, comme Codex), `@`, `:` ou `&` dans le composer pour ouvrir l’autocomplétion des skills, des éléments et fichiers de l’espace de travail, des codes courts d’émoji et des caractères Unicode. Vous pouvez aussi appuyer sur `⇧⌘P` / `Ctrl+Shift+P` et saisir `/` pour rechercher un skill et le préparer ou l’exécuter depuis la palette de commandes.
- `@` trouve un onglet, un espace de travail ou un fichier par son nom. À partir de deux caractères, il [recherche](/docs/workspace/search/) aussi dans le contenu des artefacts, de la mémoire partagée et des automatisations sur le Worker de l’agent.
- Pour insérer un émoji, appuyez sur `⇧⌘.` / `Ctrl+Shift+.` ou choisissez **Insert Emoji** dans la palette de commandes. Pour insérer un caractère Unicode, appuyez sur `⌥⌘.` / `Ctrl+Alt+.` ou choisissez **Insert Unicode Character**.
- Dans une discussion ou un brouillon de nouvel agent, vous pouvez aussi sélectionner `/emoji` ou `/unicode` dans le menu d’autocomplétion des commandes slash. Si l’agent propose un skill du même nom, ce skill est prioritaire. Pour ouvrir le sélecteur, utilisez le raccourci ou choisissez la commande correspondante dans la palette de commandes.
- Dans le sélecteur, alternez entre **Emoji** et **Unicode**. Parcourez une catégorie ou effectuez une recherche par nom. Pour les caractères Unicode, vous pouvez aussi saisir un point de code comme `U+2192` ou une entité comme `&middot;`. Cliquez sur un résultat ou appuyez sur `Enter` pour l’insérer à l’emplacement du curseur ou remplacer la sélection. La couleur de peau que vous choisissez s’applique à la fois au sélecteur et aux suggestions de codes courts d’émoji.
- Lorsque vous saisissez un code court d’émoji complet comme `:laugh:` ou une entité de caractère HTML visible comme `&middot;`, ce texte est automatiquement remplacé par le caractère correspondant. Appuyez une fois sur `Backspace` juste après pour rétablir le texte que vous avez saisi. Vous pouvez désactiver cette option dans **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes**.

Vous pouvez aussi envoyer un message pendant que l’agent travaille. La page [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/) explique à quel moment l’agent le lit.

## Poser une question dans une discussion parallèle {#ask-in-a-side-chat}

Une discussion parallèle répond à une question sans modifier la conversation. L’agent poursuit son tour, et votre question et la réponse restent en dehors de l’historique de sa discussion et de sa file d’attente des messages.

1. Sélectionnez ce que vous ne comprenez pas : du texte dans une discussion, des lignes d’un fichier ou d’un diff, une partie d’un artefact ou la sortie d’un terminal.
2. Cliquez sur **Ask in Side Chat…** dans la petite barre d’outils qui apparaît. Une carte s’ouvre au-dessus du texte sélectionné, ou en dessous s’il n’y a pas assez de place. Dans un fichier ou un diff, la carte s’ouvre sous les lignes sélectionnées.
3. Écrivez votre question et cliquez sur **Ask**. Sous la réponse, vous pouvez poser une question complémentaire.

Pour poser une question sur le travail d’un agent sans rien sélectionner, saisissez `/btw <question>` dans son composer et envoyez la question, ou cliquez sur **/btw** sous le composer. La carte s’ouvre alors au-dessus du composer. Le menu d’un message, le menu de l’objectif d’une session et la zone d’un [élément de page sélectionné](/docs/workspace/browser/#ask-about-an-element) proposent aussi **Ask in Side Chat…**.

{{< screenshot src="side-chat" alt="Une discussion parallèle au-dessus du composer d’un agent. Elle affiche la question, la réponse et les boutons pour copier la réponse et la coller dans la discussion, pendant que l’agent travaille." >}}

Sous chaque réponse, vous trouvez ces boutons :

- **Copy** place la réponse dans votre presse-papiers.
- **Paste into Chat** ajoute la réponse à votre brouillon de message dans le composer.
- **Add as Comment** commence un [brouillon de commentaire](/docs/guides/review-a-change/) sur le texte que vous avez sélectionné. Vous pouvez modifier le commentaire avant de l’enregistrer. Une discussion parallèle sans sélection, comme celle que vous ouvrez avec `/btw`, ne comporte pas ce bouton.

Pendant que la discussion parallèle travaille, la carte montre ce qu’elle est en train de faire, par exemple le fichier qu’elle lit. Un bouton au-dessus de la réponse indique le nombre d’étapes, par exemple **3 steps**. Cliquez dessus pour voir les réflexions, les remarques et chaque fichier que la discussion parallèle a lu. S’il y a un très grand nombre d’étapes, le Worker cesse de les enregistrer, et la carte vous l’indique. Ces étapes restent dans la discussion parallèle aussi longtemps que la réponse. Les boutons sous la réponse n’utilisent que la réponse.

Un clic en dehors de la carte ne la ferme pas. Recharger la page ferme toutes les cartes, et un nouveau `/btw` remplace la carte au-dessus du composer. Vous retrouvez ces discussions parallèles dans l’onglet **Side Chats**. Pour déplacer une carte flottante, faites glisser son titre ; pour la redimensionner, faites glisser un bord ou un coin. Tournez la molette de la souris sur le titre pour rendre la carte transparente, jusqu’à une opacité minimale de 20 %. La réponse continue même si vous fermez la carte, changez d’onglet ou rechargez la page.

### Retrouver une discussion parallèle {#find-a-side-chat-again}

Dans la barre d’onglets, cliquez sur la flèche à côté des boutons de nouvel onglet, puis choisissez **Side Chats**. L’onglet répertorie les discussions parallèles de cet espace de travail provenant de tous les Workers en ligne, en commençant par celle dont la question est la plus récente. Pour voir les discussions parallèles de tous les espaces de travail, choisissez **All**. Sélectionnez une discussion parallèle pour la lire, poser une question complémentaire ou la supprimer. **Show in File**, **Show in Chat**, **Show Artifact** ou **Show Terminal** mène à l’endroit sur lequel porte la question.

{{< screenshot src="side-chats-tab" alt="L’onglet Side Chats. À gauche, la liste affiche une question avec son fichier et ses lignes. À droite figurent la conversation, le bouton Show in File et le champ pour une question complémentaire." >}}

Le Worker conserve une discussion parallèle pendant 30 jours après sa dernière question, puis la supprime. Une carte ouverte dans un fichier est liée à une seule version du fichier. Lorsque vous consultez une autre version, la barre sous le fichier affiche **1 side chat in another version**. Cliquez sur **Show** dans cette barre pour revenir à la version de la carte.

### Qui répond {#who-answers}

Pour chaque question, LeapMux démarre une session distincte, en lecture seule, dont votre agent n’a pas connaissance. Dans la carte, **About:** indique l’agent sur lequel porte la question. Au-dessus d’un composer, c’est toujours l’agent de ce composer. La session travaille dans le dossier de cet agent et reçoit les messages récents de celui-ci. Si vous avez sélectionné du texte, elle reçoit aussi ce texte et les lignes qui l’entourent. Elle utilise le paramètre de lecture seule le plus strict qui existe pour elle, et le Worker refuse toutes les demandes d’approbation de cette session.

Les deux menus à côté de **About:** permettent de choisir le modèle et le niveau d’effort de la session. Une nouvelle discussion parallèle commence avec les paramètres de votre agent, et une question complémentaire avec ceux de la dernière réponse. Le modèle peut aussi provenir d’un autre agent de programmation, par exemple Codex pour une question sur un agent Claude Code. La question utilise alors le forfait ou le crédit de cet agent de programmation. La ligne sous chaque réponse indique le modèle qui a répondu et son niveau d’effort. Les paramètres de votre agent ne changent jamais.

- Vous pouvez choisir un autre agent dans **About:**. Une question complémentaire nécessite un agent situé sur le Worker qui conserve la discussion parallèle.
- Un agent situé sur un autre Worker que celui du fichier reçoit le texte sélectionné, mais pas les lignes qui l’entourent.
- Hermes ne peut pas répondre, car il s’exécute dans une passerelle partagée et non dans une session qui lui est propre. Pour une question sur un agent Hermes, LeapMux choisit un autre agent de programmation sur la même machine.
- Une discussion parallèle peut contenir au maximum 50 questions, et un Worker répond à quatre questions au maximum en même temps.

En ligne de commande, le propriétaire du Worker peut exécuter `leapmux agent btw <agent> "<question>"`. `--provider`, `--model` et `--effort` permettent de choisir l’agent de programmation, le modèle et le niveau d’effort de la réponse.

## Joindre des fichiers {#attach-files}

Utilisez l’une des méthodes suivantes :

- Ouvrez le menu **+** et choisissez **Attach File…**.
- Collez une image ou un fichier dans le composer.
- Faites glisser des fichiers sur la discussion.

Le texte et les fichiers d’un même message peuvent représenter au maximum 10 Mio au total, avec au maximum 100 fichiers. Un agent peut avoir une limite plus basse. LeapMux vous avertit lorsque l’agent ne peut pas lire un type de fichier. La [matrice des fonctionnalités](/docs/reference/agent-feature-matrix/) indique quels agents lisent les fichiers texte, les images, les PDF et les autres fichiers.

Lorsque vous [répondez à une question](/docs/agents/permissions/#answer-a-question), ou que vous refusez une action ou un plan, vous pouvez joindre des fichiers de tout type.

### Comment un agent lit un PDF {#how-an-agent-reads-a-pdf}

Certains agents, comme Codex, ne peuvent pas recevoir de PDF. Pour ces agents, LeapMux enregistre le PDF sur la machine de l’agent et communique le chemin à l’agent. L’agent ouvre ensuite le fichier avec ses propres outils, et il peut vous demander une autorisation.

LeapMux enregistre aussi chaque fichier que vous joignez à une réponse ou à un refus, pour tous les agents, et communique le chemin à l’agent.

LeapMux enregistre le fichier dans `.leapmux/uploads/`, à la racine du worktree Git. En dehors de Git, il utilise le répertoire de travail de l’agent.

- Les autres programmes du même compte du système d’exploitation peuvent lire le fichier.
- LeapMux essaie d’exclure ce dossier du suivi de Git. Vérifiez ce que vous indexez avant de créer un commit.
- Le fichier est conservé après la fermeture de l’onglet. Supprimez-le lorsqu’aucune session n’en a besoin. Un message antérieur qui renvoie à un fichier supprimé ne fonctionne plus.

## Arrêter l’agent {#stop-the-agent}

Cliquez sur **Interrupt** dans le composer. L’agent arrête son tour ; la discussion et les fichiers modifiés restent en l’état. Lorsque l’agent attend votre approbation, le bouton carré situé dans l’angle de la demande d’approbation effectue la même action.

Une interruption met aussi en pause la file d’attente de l’agent, afin qu’aucun message en attente ne démarre un nouveau tour. Le bouton **Send** affiche alors **Queue**, et tout nouveau message attend lui aussi. Cliquez sur **Resume** au-dessus du composer pour envoyer les messages en attente.

Si l’agent continue, cliquez de nouveau sur **Interrupt**. Si cela ne suffit pas, [redémarrez l’agent](/docs/agents/restart-and-fork/). La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) compare une interruption aux autres façons d’arrêter un agent.

## Lire le travail de l’agent {#read-what-the-agent-does}

La discussion affiche chaque message de l’agent et chaque appel d’outil avec son résultat : commandes, fichiers modifiés, recherches et pages web. Un fichier modifié s’affiche sous forme de diff, en vue unifiée ou en vue côte à côte, selon votre choix.

Placez le pointeur sur un message ou sur un appel d’outil pour afficher ses boutons, ou faites un clic droit dessus pour ouvrir un menu :

- **Expand** affiche l’intégralité d’une longue sortie, repliée au départ.
- **Quote** insère le texte dans le composer, afin que vous puissiez y répondre.
- **Copy Markdown** copie le texte d’un message.
- **Copy Raw JSON** copie les données d’origine de l’agent.

Les liens de mention (fichiers `@`, onglets, branches, entrées de la mémoire partagée, artefacts et skills) s’affichent sous forme de pastilles interactives dans les messages. Survolez une pastille pour voir ses détails, ou cliquez dessus pour ouvrir ce fichier, cet onglet, cette entrée de la mémoire partagée ou les détails de ce skill.

Pour accéder directement à un prompt ou à une erreur, consultez la page [Se repérer dans une longue discussion](/docs/agents/transcript-navigation/).

### Images et diagrammes {#images-and-diagrams}

Cliquez sur une image dans la discussion pour l’agrandir. Utilisez les commandes de zoom ou pincez l’image. Faites-la glisser pour la déplacer. Appuyez sur `Esc` pour revenir à la discussion. Si l’image est un lien, un clic dessus ouvre le lien.

**Copy Image** copie l’image au format PNG. Dans le cas d’une animation, ce bouton ne copie qu’une seule image. **Download Image** enregistre l’image. Si un outil renvoie une animation, le fichier téléchargé en conserve toutes les images. Les deux boutons figurent dans l’en-tête de la visionneuse agrandie et dans les onglets de fichier et d’image.

Pour garder une image à côté de la discussion, cliquez sur **Open in Tab** dans la visionneuse agrandie. Cette option est disponible pour les images renvoyées par les outils et les fichiers image sur la machine de l’agent. Si l’outil fournit le chemin complet d’un fichier, l’onglet affiche le fichier sur le disque.

Si une image renvoyée par un outil dépasse 5,25 Mio, LeapMux affiche un espace réservé. LeapMux ne charge pas d’image depuis une adresse web. Il affiche un lien.

Sur un diagramme Mermaid, cliquez sur **Expand Diagram**. Dans l’en-tête, cliquez sur **Copy Source** pour copier le texte du diagramme ou sur **Download SVG** pour télécharger le dessin. **Open in Tab** ouvre le diagramme de la conversation. Pour enregistrer une version, cliquez sur **Turn into Artifact** dans la discussion. Pour gérer les versions enregistrées, consultez la page [Artefacts](/docs/workspace/artifacts/).

## Suivre les objectifs, les tâches et les sous-agents {#follow-goals-to-dos-and-subagents}

Deux sections de la barre latérale droite présentent le travail de l’agent actif. Chacune apparaît lorsqu’elle a quelque chose à afficher. Pendant que l’agent travaille, la fin de la discussion affiche aussi des compteurs, comme `2 background tasks`. Cliquez sur l’un d’eux pour voir la même liste.

{{< screenshot src="agent-goals-subagents" alt="La section Goals & To-dos avec le bouton Set a Goal, une tâche en cours, une tâche à faire et une tâche terminée" caption="Goals & To-dos affiche le plan de l’agent pendant qu’il travaille." >}}

**Goals & To-dos** contient deux éléments :

- **La liste de tâches :** les étapes que l’agent a rédigées pour lui-même.
- **L’objectif de la session :** un objectif que l’agent vérifie après chaque tour et auquel il travaille jusqu’à ce qu’il soit atteint. Cliquez sur **Set a Goal**. Le menu de l’objectif propose **Pause**, **Resume**, **Replace Goal…** et **Clear Goal**, lorsque l’agent les prend en charge. Certains agents ne gèrent pas les objectifs.

**Background tasks** répertorie les sous-agents, les commandes en arrière-plan et les workflows de l’agent. Cette section répertorie aussi les autres agents ouverts dans des onglets enfants de cet onglet. Cliquez sur un sous-agent pour lire sa discussion dans son propre onglet. Vous pouvez fermer cet onglet et le rouvrir depuis la liste.

Certains agents acceptent des messages dans l’onglet d’un sous-agent. Pour les autres, l’onglet est en lecture seule. [La matrice des fonctionnalités](/docs/reference/agent-feature-matrix/) indique quels agents acceptent ces messages.

## Modifier les paramètres pendant une session {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="Le menu + ouvert du composer avec Attach File, Model, Effort, Extended Thinking, Fast Mode, Output Style, Permission Mode, la branche, Agent Info, Restart Agent, Smart permissions, Bypass permissions, et les interrupteurs Send with, Send and Steer et Show Status Bar" caption="Le menu + contient tous les paramètres de l’agent." >}}

La barre d’état située sous le composer affiche la branche, le modèle, le niveau d’effort et le mode de l’agent. Cliquez sur l’un de ces éléments pour le modifier. Le menu **+** contient les mêmes paramètres et tous les autres, et il fonctionne aussi lorsque **Show Status Bar** est désactivé.

Vous pouvez aussi modifier un paramètre au clavier, dans le composer d’une discussion ou d’un brouillon d’agent :

- **Saisissez la valeur.** `/opus`, `/xhigh` ou `/bypass` trouve l’option qui porte ce nom. Appuyez sur `Enter` pour l’appliquer.
- **Saisissez d’abord le paramètre.** Saisissez `/model`, `/effort` ou `/permissions`, puis appuyez sur `Enter` pour ouvrir la liste de ses options. Continuez la saisie pour rechercher dans la liste, par exemple `/model opus`.
- **Activez ou désactivez le mode Plan** avec `/plan`.

Le menu affiche uniquement les paramètres dont dispose l’agent. Certains agents ont aussi d’autres paramètres, comme `/mode`. LeapMux supprime la commande saisie et n’envoie aucun message, et le prompt qui suit la commande est conservé. Si l’agent possède sa propre commande du même nom qu’un paramètre que vous pouvez modifier, comme `/model`, LeapMux affiche le paramètre à la place.

La [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) trouve les mêmes paramètres.

La plupart des modifications s’appliquent immédiatement. Pour quelques paramètres, LeapMux redémarre le programme de l’agent, et la conversation continue.

Dans le menu **+**, **Agent Info** affiche la session et le taux de remplissage du contexte. Avec Claude Code, 100 % correspond à la taille à laquelle il compacte le contexte, et non à toute la fenêtre de contexte. Lorsque l’agent les indique, **Agent Info** affiche aussi les limites d’utilisation et le coût de la session.

La page [Autorisations et approbations](/docs/agents/permissions/) décrit le mode, **Smart permissions** et **Bypass permissions**.

### Niveau d’effort {#effort}

Le niveau d’effort détermine à quel point le modèle réfléchit avant de répondre. Un nouvel agent utilise le niveau défini dans sa propre configuration. La barre d’état affiche alors, par exemple, **Low (configured)**, ou **Configured** lorsque l’agent n’indique aucun niveau. Lorsque vous modifiez cette configuration, l’agent l’applique.

Lorsque vous choisissez un niveau, ce niveau est conservé. **Auto** est aussi un choix : il utilise le niveau d’effort par défaut du modèle, et non celui de votre configuration. Pi et Oh My Pi donnent à **Auto** leur propre signification, que leurs [pages d’agent](/agents/) expliquent. Si vous passez à un modèle qui ne propose pas votre niveau, la configuration de l’agent s’applique de nouveau.

## Utiliser la ligne de commande {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` affiche les agents et leurs ID. Consultez [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) et [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set).

## Pages associées {#related}

- [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/) : envoyez des messages pendant que l’agent travaille.
- [Autorisations et approbations](/docs/agents/permissions/) : répondez aux demandes de l’agent.
- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : lisez un diff et envoyez vos remarques à l’agent.
