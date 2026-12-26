---
title: "Mémoire partagée et rôles"
description: "Donnez une même mémoire aux agents de tous les fournisseurs : enregistrez des faits, contrôlez les ajouts des agents, attribuez des rôles et importez vos notes."
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

La mémoire partagée contient des faits et des instructions que tous les agents lisent dans LeapMux, quel que soit leur fournisseur. Cette page explique comment l’activer, comment gérer ses entrées et où LeapMux les conserve.

Une **entrée** est un fait, comme « La base de données de test a besoin du port 5433 ». Les agents enregistrent la plupart des entrées, et vous pouvez ajouter les vôtres. Les **instructions** sont les règles que vous seul écrivez, comme « Ne jamais pousser vers main ».

## Activer la mémoire partagée {#turn-the-shared-memory-on}

La mémoire partagée est désactivée pour un nouveau compte.

1. Ouvrez **Preferences → Memory**.
2. Activez **Shared memory**.

L’interrupteur indique ce qui change :

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. (Les agents que LeapMux démarre partagent une même mémoire. Tant qu’elle est activée, Claude Code, Codex, GitHub Copilot et Muse Code démarrent dans LeapMux sans leur propre mémoire. En dehors de LeapMux, rien ne change. Pour un agent déjà en cours d’exécution, le changement de sa propre mémoire prend effet à son prochain démarrage.)

Tous les autres agents conservent leurs paramètres. Par exemple, si vous avez activé la mémoire de Grok Build ou d’Oh My Pi, elle reste activée dans LeapMux aussi.

Si vous désactivez la mémoire partagée par la suite, LeapMux conserve ses entrées.

{{< screenshot src="memory-preferences" alt="La section Memory avec l’interrupteur Shared memory, le choix entre Smart et Bypass, l’importation et les machines qui conservent la mémoire" caption="Preferences → Memory." >}}

## Consulter et modifier les entrées {#read-and-change-the-entries}

Ouvrez le menu **`⋯`** à côté de **Workspaces**, et choisissez **Memory…**. Vous pouvez aussi choisir **Open Memory** dans la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="Les portées de la mémoire à gauche, et les instructions et les entrées d’un dépôt à droite" caption="Les entrées d’un dépôt." >}}

La liste à gauche affiche les portées. La **portée** (level) d’une entrée détermine quels agents la reçoivent :

| Portée | Agents qui reçoivent l’entrée |
| --- | --- |
| **You** | Tous les agents, sur toutes les machines |
| Un dépôt | Tous les agents qui travaillent dans ce dépôt, sur chacune de vos machines |
| Un espace de travail | Tous les agents de cet espace de travail |
| Un rôle | Tous les agents qui ont ce [rôle](#give-an-agent-a-role) |

Lorsque deux entrées se contredisent, LeapMux demande à l’agent de suivre la plus spécifique : d’abord celle de l’espace de travail, puis celle du rôle, celle du dépôt et enfin celle de **You**. `AGENTS.md` l’emporte sur une entrée sans la mention **Confirmed**.

- **Add Entry** ajoute une entrée à la portée affichée.
- **Edit** modifie une entrée. La mention **Confirmed** indique alors que vous avez approuvé son texte. Le champ de texte fonctionne comme le composer de la discussion, mais `Enter` y commence toujours une nouvelle ligne. Appuyez sur `⌘Enter` / `Ctrl+Enter` pour enregistrer.
- **Move to** déplace une entrée vers une autre portée. Sélectionnez plusieurs entrées pour les déplacer ensemble.
- **Undo** annule la dernière modification d’une entrée qui porte la mention **New**. Un agent a effectué cette modification depuis votre dernière consultation de la mémoire.
- **History…** affiche les versions antérieures, et l’auteur de chacune d’elles.
- **Deleted**, à la fin de la liste, contient les entrées que vous pouvez restaurer.

LeapMux conserve les entrées supprimées et les versions antérieures pendant {{< duration account-store-retention >}}. Une portée contient au maximum 500 entrées, et une entrée contient au maximum 4 096 octets de texte.

Un agent en cours d’exécution reçoit une modification avec le prochain message qui lui parvient. Dans [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session), la ligne **Memory** indique ce dont il dispose actuellement.

## Décider de ce que les agents peuvent modifier {#decide-what-agents-may-change}

**Preferences → Memory → When an agent changes the memory** propose deux modes :

- **Smart** est le mode par défaut. Un agent enregistre des faits concernant un dépôt ou un espace de travail sans vous poser de question. Il demande votre accord avant qu’une entrée s’applique à tous les agents ou à un rôle, et avant de modifier une entrée confirmée.
- **Bypass** permet aux agents d’enregistrer, de modifier et de supprimer des entrées sans demander votre accord.

Ce mode ne change rien à ce qu’un agent a le droit d’exécuter. À ce sujet, consultez la page [Autorisations et approbations](/docs/agents/permissions/). Dans les deux modes, LeapMux refuse un texte lorsqu’il y reconnaît un mot de passe, un jeton ou une clé. Les agents ne peuvent jamais modifier les instructions, les rôles ni ces paramètres.

{{< screenshot src="memory-question" alt="La question d’un agent qui souhaite ajouter une entrée, avec les boutons Deny et Allow, et le menu à côté de Allow" caption="Un agent demande votre accord avant d’ajouter une entrée pour tous les agents." >}}

La question apparaît dans la [liste des onglets qui ont besoin de vous](/docs/workspace/attention/). L’agent n’attend pas votre réponse. Il continue de travailler, et il reçoit votre réponse avec le prochain message qui lui parvient.

- **Allow** enregistre l’entrée et la confirme.
- **Allow for This Workspace Only**, dans le menu à côté de **Allow**, enregistre le texte comme entrée de cet espace de travail. Lorsque l’agent souhaite modifier une entrée existante, celle-ci reste telle quelle pour tous les agents en dehors de cet espace de travail. Un message vous indique que l’ancienne entrée est conservée, et son bouton **Undo** supprime la nouvelle.
- **Edit Before Allowing…**, dans le même menu, vous permet de modifier d’abord le texte. Pour enregistrer l’entrée dans une autre portée, répondez plutôt avec la commande `leapmux memory approve <change> --level <level>`. La commande `leapmux memory requests` répertorie les modifications qui attendent votre réponse.
- **Deny** n’enregistre rien. Pour expliquer votre refus à l’agent, cliquez sur la question elle-même et saisissez la raison dans la boîte de dialogue.

## Attribuer un rôle à un agent {#give-an-agent-a-role}

Un rôle est un type de mission que vous définissez une seule fois, comme « Reviewer » (relecteur). Il peut sélectionner le programme, le modèle, le niveau d’effort et les autorisations d’un nouvel agent. Tous les agents qui ont ce rôle reçoivent ses instructions et ses entrées.

1. Ouvrez la mémoire, et choisissez **New Role…** dans la liste à gauche.
2. Saisissez le nom et les instructions. Chaque choix sous **Starts with** peut rester sur **Not set**. Le lanceur conserve alors son propre dernier choix.
3. Dans le lanceur, cliquez sur **No Role** au-dessus de la zone de saisie, et choisissez le rôle.

Le lanceur reprend les choix définis dans le rôle. Pour attribuer un autre rôle à un agent en cours d’exécution, faites un clic droit sur son onglet, et choisissez **Role**. L’agent reçoit les nouvelles instructions avec le prochain message qui lui parvient, mais il conserve son programme et son modèle.

Un rôle fonctionne aussi lorsque la mémoire partagée est désactivée. Ses agents reçoivent alors les instructions, mais pas les entrées. Avec une commande, tout agent peut encore lire tous les rôles et leurs instructions, mais rien d’autre dans la mémoire.

Pour obtenir un avis indépendant, vous pouvez aussi [démarrer un nouvel agent sans la mémoire de l’espace de travail](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab).

## Importer vos notes existantes {#import-the-notes-that-you-have}

Les programmes de nombreux agents conservent leurs propres notes. Les autres agents ne les voient qu’une fois que vous les avez importées.

1. Ouvrez **Preferences → Memory**, et cliquez sur **Import Their Memories…**.
2. Choisissez la machine et le programme.
3. Sélectionnez les notes, choisissez une portée pour chacune, et cliquez sur **Import**.

LeapMux ne modifie et ne supprime jamais les fichiers du programme. Lors d’une nouvelle importation, LeapMux reconnaît les notes que vous avez déjà importées.

| Programme | Emplacement de ses notes |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` et `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`, et `.agents/memory/` dans le dépôt |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `learned.md` dans son dossier `memories` |
| Command Code | `~/.commandcode/taste/`, et `.commandcode/taste/` dans le dépôt |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

LeapMux ne permet pas d’importer les notes de GitHub Copilot, car ce programme les conserve sur GitHub.

## Intégrer des entrées dans AGENTS.md {#write-entries-into-agentsmd}

Déplacez un fait dans `AGENTS.md` lorsque votre équipe et les agents en dehors de LeapMux en ont aussi besoin.

1. Ouvrez le dépôt dans la mémoire, et cliquez sur **Incorporate into AGENTS.md…**. Le lanceur s’ouvre avec cette tâche et un nouveau worktree.
2. Choisissez l’agent, et cliquez sur **Send**. L’agent écrit dans le fichier les entrées qui sont encore exactes, sur une branche distincte.
3. Relisez la branche, et fusionnez-la.

LeapMux supprime une entrée lorsque la branche par défaut contient son texte. Lorsque la tâche a été lancée par un agent, et non par vous, LeapMux demande d’abord votre accord pour chaque entrée qui porte la mention **Confirmed**, sauf dans le mode **Bypass**. Vous pouvez encore retrouver une entrée supprimée sous **Deleted** pendant {{< duration account-store-retention >}}.

## Où LeapMux conserve la mémoire et les titres {#where-leapmux-keeps-the-memory-and-the-titles}

Chacune de vos machines conserve la totalité de la mémoire partagée et les titres de tous vos espaces de travail, en clair, dans le fichier `worker.db` de son Worker. Le Hub se contente de transmettre les modifications d’une machine aux autres, sous une forme qu’il ne peut pas lire. La page [Modèle de confiance](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indique l’étendue de cette protection.

- **Une machine doit être en ligne.** Sinon, l’application affiche les derniers titres et les dernières entrées qu’elle connaît, et vous ne pouvez pas les modifier.
- **Une nouvelle machine** obtient sa copie auprès d’une autre machine en ligne. En attendant, elle ne peut enregistrer que de nouvelles entrées et les titres des nouveaux espaces de travail. Si vos autres machines n’existent plus, [supprimez-les](/docs/machines/workers/#remove-a-machine). La nouvelle machine continue alors avec ce dont elle dispose.
- **Une machine qui était hors ligne** reçoit les modifications à son retour. Après une absence de plus de {{< duration account-store-retention >}}, elle reçoit une copie complète.
- **Une machine que vous supprimez** conserve sa copie sur son disque et ne reçoit plus aucune modification. S’il s’agissait de votre seule machine, vous perdez la mémoire et les titres, sauf si vous [enregistrez de nouveau cette même machine](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** répertorie les machines, et indique lesquelles sont à jour.

### Conserver une sauvegarde {#keep-a-backup}

Une seconde machine constitue une sauvegarde de l’ensemble. Si vous n’avez qu’une seule machine, effectuez de temps en temps l’une des opérations suivantes :

- **Enregistrez la mémoire dans un fichier.** Choisissez **Export All…** dans le menu **`⋯`** de n’importe quelle portée. Le fichier contient les entrées, les instructions, les rôles et les dépôts associés. Il ne contient ni les versions antérieures, ni les entrées supprimées, ni les titres. Pour le réimporter, cliquez sur **Import Their Memories…**, et choisissez **Exported File…** dans la liste des programmes.
- **[Sauvegardez le Worker](/docs/self-hosting/upgrade-backup-remove/).** Seule une copie de `worker.db` contient aussi les titres de vos espaces de travail.

## Limites propres à certains agents {#limits-of-single-agents}

- **Command Code** reçoit la mémoire, mais il ne peut enregistrer une entrée qu’avec **Bypass permissions**. Dans son autre mode, il refuse toute commande qui nécessite une autorisation.
- **Codex et Muse Code** doivent exécuter `leapmux` en dehors de leur sandbox lorsque le réseau de celle-ci est désactivé : ils demandent donc l’autorisation de le faire. LeapMux [autorise lui-même les commandes `leapmux memory` simples](/docs/agents/permissions/#answer-an-approval-prompt), sauf sur une machine Windows. Vous voyez toutes les autres demandes.
- **Les sous-agents d’un programme** ne reçoivent pas la mémoire automatiquement, sauf dans Codex, Antigravity CLI et DeepSeek Harness. Ils peuvent la lire avec `leapmux memory list`.

## Utiliser la ligne de commande {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

La page [Commandes de la mémoire et des rôles](/docs/reference/commands/memory/) répertorie toutes les commandes.

## En cas de problème {#if-something-goes-wrong}

### Deux dépôts doivent partager leurs entrées {#two-repositories-should-share-their-entries}

LeapMux identifie un dépôt par son dépôt distant (remote). Lorsque vous changez le dépôt distant d’un checkout, LeapMux vous demande si vous souhaitez conserver les entrées. Pour un fork ou un miroir, choisissez **Same Repository As…** dans le menu **`⋯`** du dépôt. Les agents des deux dépôts lisent alors les entrées des deux.

### Une entrée affiche « Not sent yet » {#an-entry-shows-not-sent-yet}

Cette machine ne parvient pas à joindre le Hub, ou elle attend encore qu’une autre machine lui envoie une copie de la mémoire. Aucune autre machine ni aucun agent n’a donc encore reçu l’entrée. LeapMux envoie l’entrée lorsque la connexion est rétablie ou que la copie est arrivée.

## Pages associées {#related}

- [Onglets qui ont besoin de vous](/docs/workspace/attention/) : répondez aux questions de vos agents.
- [Démarrer un agent](/docs/agents/start-an-agent/) : choisissez le programme, le modèle et le rôle.
- [Archiver ou supprimer un espace de travail](/docs/workspace/archive-and-delete/) : décidez de ce que deviennent les entrées d’un espace de travail.
