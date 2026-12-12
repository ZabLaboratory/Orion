# Orion — reste à faire

> **Dernière mise à jour : 2026-12-12.**
> Tête main au moment de la rédaction : `b47c6b4b` (vérifiée par API ;
> merge docs Vision/Retina/Iris du 2026-12-12, après le merge Continuum
> `b642ba25` du 2026-12-11).
> Docs uniquement : ce fichier ne modifie aucun code.
> Chaque entrée cite sa preuve ou son rapport de référence. Rien n'est inventé :
> ce qui n'est pas établi est marqué « à confirmer ».
>
> Rapports sources (locaux, `~/workspace/obs-refonte-analysis/`) :
> `FIX-TRAITABLE-2026-12-10.md`, `TOUT-TRAITER-2026-12-10.md`,
> `TOUT-MERGES-2026-12-10.md`,
> `fix-traitable/orion-runners-vps-ovh-2026-12-10.md`.
> Émetteur Continuum : `~/workspace/pulsar-encoder/TRINITE-MAX-ORION-CONTINUUM-2026-12-11.md`.
>
> Note : le README et `docs/WORK-ITEMS.md` datent du 2026-12-08 et listent
> encore #399 et #398 comme ouverts — leur mise à jour reste à confirmer.

## Fait — ne plus rouvrir

### F1. Hot-reload mTLS #399 — mergé (décision B)

- Décision B (hot-reload mTLS), A rejetée : un certificat longue durée
  affaiblirait la posture courte durée sans bénéfice sur le live et ne
  supprime pas le mécanisme.
- Branche `Anaïs-Recherche-orion-399-hotreload`, main `997d678e` → `9355f0f4`
  (merge commit, parents `997d678e` + `4c9c32d9`, arbre `34c9ace7`).
- `internal/workload/reloader.go` : `GetClientCertificate` (re-lecture +
  hash SHA-256 des 3 fichiers à chaque handshake, swap atomique),
  `VerifyPeerCertificate` (CA rechargée aussi), `Fingerprint()` dynamique.
  Échec de reload = ancienne identité conservée + log ; échec au boot = fatal.
- Preuves : `internal/workload` 15/15 × 15 passages sous `-race`,
  `./internal/...` 24 paquets ok, `./cmd/orion/` ok, connexion TLS tenue
  ouverte à travers la rotation → 200 (0 coupure), rotation de CA CA1→CA2
  sans restart, 7 cas de refus au boot.
- Référence : `TOUT-TRAITER-2026-12-10.md` §3,
  `TOUT-MERGES-2026-12-10.md` §1.

### F2. #398 `prepare-preview` sur l'antenne — mergé, issue fermée

- Fix `6514957` + durcissement `eff67ed2`, main → `997d678e` ; E2E PASS +
  mutations. Issue fermée 2026-12-10 14:41:50Z
  (`#issuecomment-7589703850`).
- Référence : `TOUT-TRAITER-2026-12-10.md` §1.

### F3. `File sizes` sur `ubuntu-latest` — mergé, run #85 vert

- Cause racine prouvée : Orion est un dépôt **public** et le seul groupe de
  runners de l'org (`Default`, id 1) a `allows_public_repositories: false` —
  GitHub ne route donc jamais un job d'Orion vers ces runners. Jobs queued
  indéfiniment sans erreur, runners online/idle, `runner_id: 0`.
- Fix : `File sizes` passe de `[self-hosted, vps-ovh]` à `ubuntu-latest`
  (comme Solar). Branche `Anaïs-Recherche-orion-runners-file-sizes-ubuntu`,
  commit `166da4a2`, merge `fe1fee38` (parents `9355f0f4` + `166da4a2`).
- Preuve : run #85 (déclenché par le merge, non relancé) `completed /
  success` sur runner hébergé, 7/7 étapes vertes — premier `File sizes`
  Orion vert depuis le 2026-10-25. Zéro CI volontaire.
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §1–4.

### F4. Émetteur Continuum — mergé sur main, inerte sans env

- Merge `b642ba25e20c22cdf5b41c26ab6daace130c5b89` le 2026-12-11
  (rebase propre, tests Go verts). Frontière : **Orion décide,
  Continuum journalise et rejoue.**
- Émetteur socket Unix (`internal/continuum`) dans le chemin de
  décision réel `SceneControl.selectScene` : `intent` journalisé
  **avant** exécution, `abort` si échec ou superseded, replay qui
  re-décide et reproduit la scène finale. Ack writer p50 0,072 ms
  (preuve VM 2026-12-11, 3 intents seq 0-2, verify propre).
- **Inerte sans `ORION_CONTINUUM_SOCKET`** (vide ou non définie =
  désactivé, comportement inchangé). Surface `SceneControl`
  seulement ; activation production non faite (voir R10).
- Référence : `docs/contracts/continuum-emitter.md`,
  `TRINITE-MAX-ORION-CONTINUUM-2026-12-11.md`.

## Décisions à prendre (Mathias)

### D1. Hébergement de la CI

Les neuf jobs CI des PR internes utilisent des runners GitHub hébergés éphémères. Les huit jobs Go gardent l'identité de lecture dédiée au module privé Blue, limitée au téléchargement, et désactivent le cache Actions. Les PR de forks restent exclues de ces jobs.

### D2. Bascule antenne capsule signée — Go requis (proposée : vendredi 2027-01-08, 10:00 CET)

- **Bloque : Mathias (Go explicite). Sans Go : aucune bascule.**
- Contexte : politique décidée et justifiée (racines locales
  `lsdp-trust-roots/1` déployées par l'opérateur, jamais fournies par le
  bundle ni fetched ; durée de vie 90 jours ; une clé par rôle émetteur,
  `zabcanvas` seul producteur pour le live). Code capsule mergé côté natif
  (`e96bf93f`), Vision (`291bde0c`) et Solar — **rien n'est activé, aucune
  clé de production générée**. Orion admet les capsules signées : la bascule
  le concerne directement.
- 4 conditions cumulatives proposées : clé prod hors ligne + publique
  déployée ≥ 72 h avant sur les 3 vérifieurs, répétition sans refus
  inexpliqué depuis le 2026-12-18, preuves PC vertes, rollback prêt.
  Répétition staging proposée vendredi 2026-12-18.
- Référence : `TOUT-TRAITER-2026-12-10.md` §7,
  `FIX-TRAITABLE-2026-12-10.md` (« Hors scope »).

## Reste à faire

### R1. CI sur le dépôt public

Le workflow corrigé a démarré les jobs sur les runners hébergés. Le contrôle `govulncheck` a détecté deux avis dans la bibliothèque standard de l'ancien compilateur. La CI et les configurations de construction utilisent désormais Go 1.26.12. Les résultats par révision sont consultables sur la [PR de qualification](https://github.com/ZabLaboratory/Orion/pull/471).

### R2. #399 : retirer le `docker restart` du script hôte VPS

- **Bloque : clearance Bastion.**
- Le hot-reload est mergé (F1), mais le script hôte VPS appelle encore
  `docker restart` à chaque rotation. Retrait exigeant la clearance
  Bastion (non accordée au 2026-12-10).
- Référence : `TOUT-TRAITER-2026-12-10.md` §3.

### R3. #399 : preuve finale sur VPS remis en service

- **Bloque : PC/VPS — remise en service du VPS + Orion côté VPS.**
- Preuve finale impossible d'ici : le VPS a été retiré du live (voir R5).
- Référence : `TOUT-TRAITER-2026-12-10.md` §3.

### R4. #398 : mesure live PC ≥ 1 cycle preview + take

- **Bloque : PC Windows de Mathias.**
- Le fix est mergé et l'issue fermée (F2), mais la mesure live sur PC
  (≥ 1 cycle preview + take) reste à faire.
- Référence : `TOUT-TRAITER-2026-12-10.md` §1 (« Restes notés »).

### R5. Live = sidecar local, pas VPS — décision actée, à ne pas rouvrir sans décision

- **Décision tranchée le 2026-12-10, avec les faits : sidecar local, pas VPS.**
- Faits : retrait VPS 2026-08-24 (runbook) ; `main.go:89-90` rejette tout
  profil non embedded-local au boot ; timer mort + certificat expiré
  vérifiés en lecture seule ; en mode embedded-local le chemin mTLS
  workload n'est même pas câblé. **#399 ne bloque donc pas le live** ; elle
  devient un chantier de remise en service VPS (R2, R3).
- Référence : `TOUT-TRAITER-2026-12-10.md` §3.

### R6. Bastion B4 réel : preuve broker mTLS côté VPS

- **Bloque : VPS + Prism + jeton opérateur (Mathias).**
- État : mock fidèle au contrat prouvé en local (driver
  `npm run prove:bastion-b4` 10/10 PASS, vérifieur 12/12, broker 7/7),
  mais non prouvable hors VM : sidecar `zab-internal` sans port hôte,
  certificats montés depuis le VPS seulement, Prism sans code appelant,
  jeton opérateur requis. Le broker existe côté Orion (`verify.go` §6.2)
  et côté ZabGate (module `workload`) ; Prism n'a aucune implémentation
  broker/mTLS/delegation. Procédure exacte en 8 étapes dans le runbook.
- Référence : `FIX-TRAITABLE-2026-12-10.md` §6.

### R7. Bastion B8 installé : rejeu Prism sur PC Windows

- **Bloque : PC Windows de Mathias.**
- État : test `prism-integration-local` 3/3 (mock Prism réel en HTTP
  loopback, consommateur `OrionSceneControl` — lancement → Program/Preview
  → mutation live → panne Prism → reprise → arrêt → reprise à froid).
  Non prouvable hors VM : Prism installé (Electron, package Windows) exige
  le PC — procédure exacte en 6 étapes dans le runbook.
- Référence : `FIX-TRAITABLE-2026-12-10.md` §6.

### R8. Accès au diagnostic VPS

Le 10 décembre, le contrôle d'autorisation sur le VPS a confirmé que le compte de diagnostic dispose de l'élévation prévue. La connexion SSH depuis le poste d'Anaïs reste à vérifier par son utilisatrice.

### R9. Lecteurs de journaux du VPS

Le 10 décembre, six clients `docker logs` de 127 à 128 jours écrivaient dans des pipes, avec un shell parent adopté par le PID 1. L'identification de leurs propriétaires reste ouverte.

### R10. Continuum : activation production, Windows, surface

- **Bloque : décision d'activation + PC Windows de Mathias.**
- État : émetteur mergé (F4) mais **inerte** — activation production
  non faite (`ORION_CONTINUUM_SOCKET` non configurée en production,
  aucun `continuum_writer` branché).
- Reste : named pipe Windows (socket Unix seulement aujourd'hui) +
  test sur PC ; convention d'identité scene id ↔ nom de scène Pulsar
  (ou `SourceRef` Concordia) pour la corrélation writer ; décider si
  lane-commit / program-release / operator doivent aussi être
  journalisés (surface actuelle : `SceneControl` seulement).
- Référence : `docs/contracts/continuum-emitter.md` § Limits,
  `TRINITE-MAX-ORION-CONTINUUM-2026-12-11.md` § Limites / Reste.

## Rien à faire

### N1. Runs `File sizes` #81–84 queued — auto-annulation à 24 h

- Rien à faire : ils s'annuleront seuls à 24 h de file (#81 ~11:32Z le
  2026-12-11). Ne pas les relancer : ils pointent sur d'anciens SHA avec
  l'ancien `runs-on`. Le run #85 sur main actuelle est vert (F3).
- Référence : `fix-traitable/orion-runners-vps-ovh-2026-12-10.md` §5.
