---
title: "Poser une question dans une discussion parallèle"
description: "Interrogez un agent de programmation en marge de sa conversation, voyez comment il a trouvé la réponse, choisissez le modèle et retrouvez la question."
type: docs
weight: 3
source_blob: 0cbd64a3e666defed2f9c306cb95d4288f0ae576
---

Une discussion parallèle répond à une question sans modifier la conversation. L’agent poursuit son tour, et votre question et la réponse restent en dehors de l’historique de sa discussion et de sa file d’attente des messages.

## Poser une question {#ask-a-question}

1. Sélectionnez ce que vous ne comprenez pas : du texte dans une discussion, des lignes d’un fichier ou d’un diff, une partie d’un artefact ou la sortie d’un terminal.
2. Cliquez sur **Ask in Side Chat…** dans la petite barre d’outils qui apparaît. Une carte s’ouvre au-dessus ou en dessous du texte sélectionné, là où il y a assez de place. Dans un fichier ou un diff, la carte s’ouvre sous les lignes sélectionnées.
3. Écrivez votre question et cliquez sur **Ask**. Sous la réponse, vous pouvez poser une question complémentaire.

{{< screenshot src="side-chat-selection" alt="Du texte sélectionné dans la réponse d’un agent. Le libellé du dernier bouton de la petite barre d’outils située au-dessus indique Ask in Side Chat et le nom de l’agent." >}}

Pour poser une question sur le travail d’un agent sans rien sélectionner, saisissez `/btw <question>` dans son composer et envoyez la question, ou cliquez sur **/btw** sous le composer. La carte s’ouvre alors au-dessus du composer. Le menu d’un message, le menu de l’objectif d’une session et la zone d’un [élément de page sélectionné](/docs/workspace/browser/#ask-about-an-element) proposent aussi **Ask in Side Chat…**.

Dans un [onglet Computer](/docs/workspace/computer/#ask-about-an-element), utilisez **Point & Ask** pour cliquer sur un élément ou sélectionner une zone. Cliquez sur **Ask in Side Chat…** pour ouvrir la carte à côté de la sélection. La carte contient votre note ainsi que la description de l’élément ou le texte reconnu dans la zone. Une discussion parallèle ne reçoit aucune image. Elle ne peut ni prendre le contrôle, ni faire de capture d’écran, ni enregistrer le bureau, même lorsque l’agent a le contrôle.

{{< screenshot src="side-chat" alt="Une discussion parallèle au-dessus du composer d’un agent. Elle affiche la question, la réponse et les boutons pour copier la réponse et la coller dans la discussion, pendant que l’agent travaille." >}}

## Lire la réponse {#read-the-answer}

Sous chaque réponse, vous trouvez ces boutons :

- **Copy** place la réponse dans votre presse-papiers.
- **Paste into Chat** ajoute la réponse à votre brouillon de message dans le composer.
- **Add as Comment** commence un [brouillon de commentaire](/docs/guides/review-a-change/) sur le texte que vous avez sélectionné. Vous pouvez modifier le commentaire avant de l’enregistrer. Une discussion parallèle sans sélection, comme celle que vous ouvrez avec `/btw`, ne comporte pas ce bouton.

Pendant que la discussion parallèle travaille, la carte montre ce qu’elle est en train de faire, par exemple le fichier qu’elle lit. Un bouton au-dessus de la réponse indique le nombre d’étapes, par exemple **3 steps**. Cliquez dessus pour voir les réflexions, les remarques et chaque fichier que la discussion parallèle a lu. S’il y a un très grand nombre d’étapes, le Worker cesse de les enregistrer, et la carte vous l’indique. Ces étapes restent dans la discussion parallèle aussi longtemps que la réponse. Les boutons sous la réponse n’utilisent que la réponse.

{{< screenshot src="side-chat-steps" alt="Une discussion parallèle flottante au-dessus du message qu’elle cite. Ses étapes ouvertes montrent une réflexion, une remarque et un fichier que la discussion parallèle a lu. La réponse se trouve sous les étapes, et la carte ne couvre ni le message ni le composer." >}}

Un clic en dehors de la carte ne la ferme pas. Recharger la page ferme toutes les cartes, et un nouveau `/btw` remplace la carte au-dessus du composer. Vous retrouvez ces discussions parallèles dans l’onglet **Side Chats**. Pour y ouvrir la discussion parallèle d’une carte, cliquez sur **Open in Side Chats** dans le titre de la carte. Une carte flottante se ferme alors, et l’onglet conserve le texte que vous n’avez pas envoyé.

Pour déplacer une carte flottante, faites glisser son titre ; pour la redimensionner, faites glisser un bord ou un coin. Tournez la molette de la souris sur le titre pour rendre la carte transparente, jusqu’à une opacité minimale de 20 %.

La réponse continue même si vous fermez la carte, changez d’onglet ou rechargez la page. La réponse s’arrête lorsque LeapMux s’arrête sur la machine de l’agent ou lorsque LeapMux supprime le dossier de l’agent, par exemple son worktree. Cliquez sur **Retry** pour poser de nouveau la question. LeapMux Desktop [demande confirmation avant de se fermer](/docs/machines/keep-agents-running/#the-window-the-app-and-the-computer) lorsqu’une discussion parallèle est encore en train de répondre.

## Retrouver une discussion parallèle {#find-a-side-chat-again}

Dans la barre d’onglets, cliquez sur la flèche à côté des boutons de nouvel onglet, puis choisissez **Side Chats**. L’onglet répertorie les discussions parallèles de cet espace de travail provenant de tous les Workers en ligne, en commençant par celle dont la question est la plus récente. Pour voir les discussions parallèles de tous les espaces de travail, choisissez **All**. Sélectionnez une discussion parallèle pour la lire, poser une question complémentaire ou la supprimer. **Show in File**, **Show in Chat**, **Show Artifact** ou **Show Terminal** mène à l’endroit sur lequel porte la question.

{{< screenshot src="side-chats-tab" alt="L’onglet Side Chats. À gauche, la liste affiche quatre questions : une sur des lignes d’un fichier, une sur un message de la discussion, une sur la sortie d’un terminal et une posée avec /btw. À droite figurent la conversation sur le fichier, le bouton Show in File et le champ pour une question complémentaire." >}}

Le Worker conserve une discussion parallèle pendant 30 jours après sa dernière question, puis la supprime. Une carte ouverte dans un fichier s’affiche dans chaque vue qui contient la version de ses lignes, comme un diff et le fichier sur le disque. Dans une vue sans cette version, la barre sous le fichier affiche **1 side chat in another version**. Cliquez sur **Show** dans cette barre pour accéder à la carte. Lorsque les lignes d’une carte ne contiennent plus le texte que vous avez sélectionné, par exemple après une modification par l’agent, la carte reste à la même ligne et affiche **Anchor moved** et le texte sélectionné.

## Qui répond {#who-answers}

Pour chaque question, LeapMux démarre une session distincte, en lecture seule, dont votre agent n’a pas connaissance. Dans la carte, **About:** indique l’agent sur lequel porte la question. Au-dessus d’un composer, c’est toujours l’agent de ce composer. La session travaille dans le dossier de cet agent et reçoit les messages récents de celui-ci. Si vous avez sélectionné du texte, elle reçoit aussi ce texte et les lignes qui l’entourent. Elle utilise le paramètre de lecture seule le plus strict qui existe pour elle, et le Worker refuse toutes les demandes d’approbation de cette session.

Les deux menus à côté de **About:** permettent de choisir le modèle et le niveau d’effort de la session. Une nouvelle discussion parallèle commence avec les paramètres de votre agent, et une question complémentaire avec ceux de la dernière réponse. Le modèle peut aussi provenir d’un autre agent de programmation, par exemple Codex pour une question sur un agent Claude Code. La question utilise alors le forfait ou le crédit de cet agent de programmation. La ligne sous chaque réponse indique le modèle qui a répondu et son niveau d’effort. Les paramètres de votre agent ne changent jamais.

{{< screenshot src="side-chat-models" alt="Le menu des modèles dans une discussion parallèle. Il répertorie les agents de programmation. Sous Claude Code, il affiche les modèles, avec une coche à côté de Sonnet." >}}

- Vous pouvez choisir un autre agent dans **About:**. Une question complémentaire nécessite un agent situé sur le Worker qui conserve la discussion parallèle.
- Un agent situé sur un autre Worker que celui du fichier reçoit le texte sélectionné, mais pas les lignes qui l’entourent.
- Hermes ne peut pas répondre, car il s’exécute dans une passerelle partagée et non dans une session qui lui est propre. Pour une question sur un agent Hermes, l’application choisit un autre agent de programmation sur la même machine. En ligne de commande, choisissez-en un avec `--provider`.
- Une discussion parallèle peut contenir au maximum 50 questions, et un Worker répond à quatre questions au maximum en même temps.

En ligne de commande, le propriétaire du Worker peut exécuter `leapmux agent btw <agent> "<question>"`. `--provider`, `--model` et `--effort` permettent de choisir l’agent de programmation, le modèle et le niveau d’effort de la réponse.

## Pages associées {#related}

- [Discuter avec un agent](/docs/agents/chat/) : envoyez des messages et des fichiers, et lisez ce que fait l’agent.
- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : lisez un diff et envoyez vos remarques à l’agent.
