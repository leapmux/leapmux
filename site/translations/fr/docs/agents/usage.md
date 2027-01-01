---
title: "Utilisation et limites"
description: "Consultez ce qu’il reste de vos abonnements d’agents, les tokens utilisés et leur coût au tarif des API, pour toutes vos machines dans une seule vue."
type: docs
weight: 8
source_blob: 0ebd1f9eaff96a76db5cebee570707664badf3ce
---

La vue **Usage** répond à deux questions : quelle part des limites de votre abonnement reste disponible, et combien de tokens vos agents ont utilisés. Elle couvre tous les agents de toutes les machines connectées à LeapMux.

Appuyez sur `⌘U` / `Ctrl+U` pour l’ouvrir dans un onglet. L’onglet comporte trois modes : **Overview**, **Limits** et **Sessions**.

{{< video-clip src="usage-dashboard" alt="L’onglet Usage : l’utilisateur masque Cache read dans le graphique quotidien, passe à Limits pour voir les périodes de quota et les soldes de crédits, développe une session dans Sessions pour voir ses tours et ouvre le résumé Usage Limits depuis la barre latérale" caption="Overview affiche ce que vous avez utilisé, Limits affiche ce qu’il reste, et Sessions affiche chaque conversation." >}}

## Voir ce qu’il reste {#see-how-much-is-left}

La section **Usage** de la barre latérale gauche affiche toujours les limites que vous atteindrez en premier. Cliquez dessus pour ouvrir le résumé **Usage Limits**. Cliquez sur **Refresh Limits** à côté du titre de la section pour actualiser les limites sans ouvrir le résumé. Lorsque la barre latérale est réduite, le bouton avec le graphique affiche le pourcentage le plus élevé.

{{< screenshot src="usage-quick-popover" alt="Le résumé Usage Limits au-dessus de la section Usage de la barre latérale : trois comptes avec leurs pourcentages et leurs heures de réinitialisation, un solde de crédits et trois agents qui utilisent actuellement des tokens" caption="Le résumé, avec chaque compte, l’heure de sa réinitialisation et les agents qui utilisent actuellement des tokens." >}}

Pour plus de détails, cliquez sur **Open Usage Tab**, ou choisissez **Limits** dans l’onglet. Ce mode affiche les parties suivantes :

- **Rolling quota windows :** une carte pour chaque compte, avec chaque limite du forfait, comme une période de 5 heures et une période de 7 jours. LeapMux ne comptabilise chaque compte qu’une seule fois, même lorsque plusieurs machines l’utilisent. Lorsque vous utilisez deux comptes ou plus avec un même agent, une carte supplémentaire affiche leur utilisation combinée. La mention **Overage** signifie que vous utilisez plus que ce que le forfait inclut, ce qui peut entraîner des frais supplémentaires.
- **Credit, budget & prepaid balances :** les crédits et les sommes prépayées, dans l’unité du fournisseur.
- **Pay-as-you-go agents :** ce que vous avez dépensé avec un agent sans limite de forfait.
- **Burning now & waiting for reset :** les agents qui utilisent actuellement des tokens, et les agents qui attendent la réinitialisation d’une limite. **Focus Tab** ouvre l’onglet, **Interrupt** arrête le tour, et **Cancel Retry** supprime une nouvelle tentative planifiée.

{{< screenshot src="usage-limits" alt="L’onglet Usage en mode Limits : des cartes pour un compte Claude Code, un compte Codex et un compte OpenCode avec leurs périodes de 5 heures et de 7 jours, et un solde de crédits Codex" caption="La fine marque sur chaque barre correspond à un rythme régulier. Une barre qui dépasse la marque signale une consommation trop rapide du quota." >}}

Utilisez les filtres des agents et des Workers pour choisir les limites à afficher. Vous pouvez sélectionner plusieurs entrées dans chaque menu. Par exemple, sélectionnez Claude Code et Codex, puis trois Workers pour voir ces deux agents sur les machines correspondantes. Sélectionnez la première entrée d’un menu pour effacer le filtre correspondant.

Cliquez sur **Refresh Usage** à côté du titre de l’onglet pour actualiser les valeurs des agents et des Workers sélectionnés.

La fine marque sur une barre indique ce que vous auriez utilisé jusqu’à maintenant à un rythme régulier. La ligne sous la barre donne le résultat : **Lasts to reset**, ou le temps restant jusqu’à ce que vous atteigniez la limite. Le bouton **Pace** détermine si LeapMux compte cinq jours ouvrés ou les sept jours de la semaine.

LeapMux affiche une limite uniquement lorsque l’agent ou son fournisseur en indique une. Un agent que vous utilisez avec une clé API n’a pas de limite de forfait.

Le lanceur affiche aussi le pourcentage dans sa liste d’agents : vous pouvez donc choisir un autre agent avant d’atteindre une limite. Lorsque l’agent sélectionné est proche d’une limite, ou qu’il l’atteindra avant la réinitialisation, le lanceur affiche aussi cette limite au-dessus de la zone de saisie. Par exemple, `Claude Code 74% 5h · ~1h 9m` signifie que 74 % du quota de la période de 5 heures sont utilisés et que, à ce rythme, vous atteindrez la limite dans 1 heure et 9 minutes environ.

## Voir ce que vous avez utilisé {#see-what-you-used}

Choisissez **Overview**. Ce mode affiche d’abord les 30 derniers jours. Changez la période avec **Today**, **7d**, **30d** ou **Custom…**, et basculez entre **Tokens** et **Est. cost**.

{{< screenshot src="usage-overview" alt="L’onglet Usage en mode Overview : les limites les plus proches, le total des tokens avec une liste d’agents, et un graphique avec une barre empilée pour chaque jour" caption="Cliquez sur un agent pour n’afficher que cet agent. Cliquez à nouveau sur le même agent pour afficher tous les agents." >}}

Dans **Overview** et **Sessions**, vous pouvez aussi sélectionner plusieurs comptes, modèles ou dossiers du projet. **Refresh Usage** conserve les filtres. Si vous incluez l’activité en dehors de LeapMux, les Workers sélectionnés lisent d’abord les historiques locaux auxquels vous leur avez donné accès. Ils mettent ensuite à jour les totaux.

Le graphique répartit les tokens en cinq parties :

| Partie | Ce qu’elle comptabilise |
| --- | --- |
| **Uncached input** | Les données d’entrée que le modèle a lues pour la première fois |
| **Cache read** | Les données d’entrée que le fournisseur avait stockées lors d’une requête antérieure, à un prix inférieur |
| **Cache write** | Les données d’entrée que le fournisseur a stockées pour une requête ultérieure |
| **Output** | Le texte des réponses |
| **Reasoning** | La réflexion du modèle |

**Cache read** est généralement la partie la plus importante. Cliquez sur ce nom sous le graphique pour masquer cette partie et mieux voir les autres.

Sous le graphique se trouvent **Cache hit rate** et quatre autres totaux. Le tableau **Breakdown** répertorie les mêmes tokens par modèle, par machine ou par dossier de travail, et un calendrier affiche les huit dernières semaines.

## Examiner une conversation {#look-into-one-conversation}

Choisissez **Sessions**, puis cliquez sur une session pour voir ses tours. Chaque tour indique son modèle, ses tokens et son coût. Un sous-agent a ses propres lignes sous le tour qui l’a démarré, et LeapMux ne compte pas ses tokens deux fois.

Pour Antigravity CLI, **Breakdown** et le filtre des modèles regroupent tous les niveaux d’effort d’un même modèle. Par exemple, l’utilisation de `gemini-4-neon-high` et celle de `gemini-4-neon-low` sont toutes deux comptabilisées dans le total de `gemini-4-neon`. **Sessions** affiche le niveau d’effort séparément lorsque l’agent l’indique.

Hermes n’enregistre que les totaux de chaque modèle d’une session. Une session Hermes affiche donc ces totaux au lieu de ses tours, et LeapMux les comptabilise à la date de la première requête.

Cliquez sur **Jump** pour accéder à un tour dans la discussion, ou sur **Open Child** pour ouvrir l’onglet d’un sous-agent.

{{< screenshot src="usage-sessions" alt="L’onglet Usage en mode Sessions avec une session développée qui répertorie quatre tours avec leur modèle, leurs tokens, leur coût et un bouton Jump" caption="Live tab signale une session dont l’onglet est ouvert. External signale une session extérieure à LeapMux, ou une session d’un onglet que vous avez fermé." >}}

## Inclure les sessions extérieures à LeapMux {#include-sessions-from-outside-leapmux}

LeapMux comptabilise les agents qui s’exécutent dans LeapMux. Il peut aussi lire les fichiers de session des mêmes agents dans votre propre terminal, mais uniquement lorsque vous l’autorisez.

La première fois que vous ouvrez l’onglet, il vous pose la question **Include local CLI history?** Choisissez une réponse :

- **Enable All :** LeapMux lit les fichiers de tous les agents qu’il a trouvés.
- **Choose Agents… :** vous sélectionnez les agents.
- **LeapMux Only :** LeapMux ne lit aucun fichier.

LeapMux ne fait que lire ces fichiers. Pour changer votre réponse, ouvrez **Preferences → Usage**. Pour masquer momentanément les sessions extérieures, cliquez sur **Scope: All Activity**.

## Comprendre le coût {#understand-the-cost}

Le coût est une estimation au tarif des API. **Il ne s’agit pas de la facture de votre abonnement.** Pour chaque tour, LeapMux utilise le premier des prix suivants qui existe :

1. Le coût que l’agent indique.
2. Votre propre prix pour le modèle.
3. La liste de prix de LeapMux. Elle donne le prix en vigueur le jour du tour.

Un modèle sans prix affiche **Plan quota**. Pour ajouter un prix, cliquez sur **Set Price** à côté du modèle dans le tableau **Breakdown**.

Pour Antigravity CLI, le prix que vous fixez pour `gemini-4-neon` s’applique à tous les niveaux d’effort de ce modèle. Si vous fixez un prix pour `gemini-4-neon-high`, ce prix est prioritaire pour cette variante.

Chaque machine télécharge une fois par jour la liste de prix la plus récente depuis leapmux.dev. Pour la télécharger maintenant, cliquez sur **Set Price**, puis sur **Check for New Prices**. Vous pouvez [désactiver le téléchargement](/docs/self-hosting/configuration-reference/#model-catalog-options). La machine utilise alors les prix fournis avec sa version de LeapMux.

## Masquer les noms et exporter les données {#hide-names-and-export-the-data}

- **Redact PII** masque les adresses e-mail des comptes, ainsi que les noms des organisations et des dossiers. Activez cette option avant de partager votre écran.
- **Export** enregistre la vue au format CSV ou JSON. Le fichier respecte les filtres et **Redact PII**.

Chaque machine conserve son propre historique d’utilisation pendant 92 jours, et le Hub ne le reçoit pas. Vous pouvez modifier le nombre de jours pour chaque machine sous **Preferences → Usage**. La page [Préférences](/docs/preferences/settings/) répertorie les autres options.

## Utiliser la ligne de commande {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/) affiche les mêmes chiffres. La période par défaut correspond aux sept derniers jours.

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## En cas de problème {#if-something-goes-wrong}

- **Une carte affiche « Stale » :** le chiffre date de plus de 15 minutes. Cliquez sur **Refresh Usage**. Chaque Worker attend au moins une minute entre deux requêtes manuelles adressées au même fournisseur. Le fournisseur peut imposer un délai plus long.
- **Une machine est hors ligne :** vérifiez l’état de la connexion dans le filtre des Workers. **Overview** inclut les totaux enregistrés uniquement si la période et les filtres correspondent. Sélectionnez les Workers en ligne pour exclure les totaux enregistrés.
- **L’onglet ne s’ouvre pas :** au moins une machine doit être en ligne pour ouvrir un nouvel onglet **Usage**.
