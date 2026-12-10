# Orion — Work items (vers 20/20)

> Préparé le 2026-12-08 (docs-rework), mergé le même jour. Base : lecture
> du repo le 2026-12-08 (README, CLAUDE.md, `docs/development/scene-control.md`,
> issues #399/#398 lues intégralement, 21 issues ouvertes, dernier commit
> 2026-10-19 #469, Blue v4.4.0 épinglée #468).

## P0 — incidents de production ouverts depuis le 2026-08-17

| # | Axe | Problème | Preuve | Action concrète |
|---|---|---|---|---|
| ORI-P0-1 | Stabilité / Production-ready | #399 — Orion redémarre entièrement toutes les ~6 min en prod : rotation workload mTLS appelle `docker restart` en dur (timer 2 min, seuil 240 s, certificat ~10 min de vie). Impact spectateur non mesuré ; handler d'arrêt possiblement sans drain (fenêtre ~0,3 ms). | Issue #399 lue intégralement ; constat Keeper sur `vps-ovh` (`docker inspect`, `journalctl`). | 1) Mesurer l'impact spectateur sur ≥ 2 cycles. 2) Établir drain vs coupure sèche du handler d'arrêt. 3) Trancher avec clearance Bastion : certificat à durée de vie compatible avec la diffusion OU rotation sans redémarrage ; documenter le choix + rollback. Ne pas juste allonger le seuil. |
| ORI-P0-2 | Sécurité / Stabilité | #398 — `prepare-preview` projette sur le fil de l'antenne : `MirrorFor` câblé en dur sur `antenneWire`, slot ignoré, signature incapable d'exprimer le flux ; Solar ne filtre pas `target`. | Issue #398 lue intégralement ; `cmd/orion/main.go:359-364`, `internal/api/scene_intent.go:538-541`. | 1) Établir et citer le mode de boot réel de la prod (`dual`/`lsdp` vs `bespoke`) pour requalifier la gravité. 2) Signature `MirrorFor` avec flux en paramètre (erreur inexprimable). 3) Test qui échoue sur le code actuel (aucun delta antenne sur prepare-preview). 4) Décider/documenter le comportement Solar sur `target` inattendu (filtrer ou refuser). 5) Mesure live avant le prochain direct si nécessaire. |

## P1 — avant toute prétention « production-ready »

| # | Axe | Problème | Preuve | Action concrète |
|---|---|---|---|---|
| ORI-P1-1 | Production-ready | Dérive de version : README dit 2.0.3, commits en 2.0.1/2.0.2. | Corrigé sur `Anaïs-Recherche-p0-3-version-2.0.3` (2026-12-10) : `VERSION` 2.0.3, tag `v2.0.3` (commit `7b30062e`), section `CHANGELOG.md` ajoutée, notes de dérive retirées ; gate `scripts/check-version.sh` + `version_test.go`, étape `version-gate` en CI. Reste : la release GitHub `v2.0.3` publiée le 2026-10-19 a des notes vides (section manquante au moment du tag) — à remplir à la main par le propriétaire, ou à la prochaine release. | Aligner `VERSION` + README + tags avant toute release ; test/CI qui compare la version affichée au fichier `VERSION`. |
| ORI-P1-2 | Stabilité | `lumencast-go` vendu (`replace` → `./third_party/lumencast-go`) : drift silencieux, pas de resync tracée. | `go.mod` (README). Même pattern côté Prism (`resources/lumencast/compiler`). | Une seule source de vérité par dépendance vendue : version épinglée, procédure de resync documentée, test d'attrape-drift (hash/version du vendu vs amont). |
| ORI-P1-3 | Sécurité | #396 — gate `boundLeafSet` inactif. | README Orion (issues notables). | Activer le gate ou fermer l'issue par ADR motivée ; un gate de sécurité inactif ne reste pas ouvert sans décision. |
| ORI-P1-4 | Stabilité | #340/#339 — retrait DB/runtime/credentials legacy et cutover borné, non fermés ; #318 clearance Bastion (ADR 018) en attente. | README Orion. | Fermer le cutover legacy (borné, avec preuve) ; obtenir ou refuser explicitement la clearance Bastion #318. |
| ORI-P1-5 | Sécurité | Double autorité de switch — **tranchée en doc le 2026-12-08** : Orion décide, Pulsar exécute, Prism transmet (`docs/architecture/switch-authority.md`, canonique). | Décision documentée le 2026-12-08. | Porter en ADR inter-repos ; test fail-closed interdisant le Take direct Prism → Pulsar. |
| ORI-P1-6 | Performance | #457 — double décodage des enveloppes d'événements Blue en ingress (baseline mesurée : 69 170 ns/op, 32 615 B/op, 440 allocs/op ; candidat : 58 189 ns/op, 29 061 B/op, 382 allocs/op). | Issue #457 (2026-09-28). | Appliquer le correctif avec benchmark reproductible avant/après sur le même hôte, un seul delta LSDP par événement accepté. |

## P2 — consolidation

| # | Axe | Problème | Preuve | Action concrète |
|---|---|---|---|---|
| ORI-P2-1 | Stabilité | #274 — collapse au lieu de drop silencieux quand le buffer WS est plein. | README Orion. | Trancher collapse vs drop par ADR, avec test. |
| ORI-P2-2 | Ajustements | #24 — wire LSDP/1.1 via lumencast-go (ADR 007) ouvert ; deux wires LSDP incompatibles dans l'écosystème (LSDP/1 vs LSDP-TCP/2.0). | README Orion ; rapport §3. | Plan de convergence ou adaptateur explicite ; à défaut, documenter quel wire Orion parle et ce qu'il ne parle pas. |
| ORI-P2-3 | Ajustements | #292/#286/#285/#283 — overlay-apps et routes opérateur ouvertes ; admission coordonnée Blue/contrats/Solar et transfert d'autorité Prism hors périmètre. | README Orion. | Cadrer le périmètre manquant (qui possède l'admission coordonnée et le transfert d'autorité) ou fermer explicitement. |
| ORI-P2-4 | Ajustements | Silence depuis le 2026-10-19 (~7 semaines) sans statut explicite. | Commits vérifiés 2026-12-08. | Statut explicite dans le README : actif / en pause / gelé — ne pas laisser le silence parler. |
| ORI-P2-5 | Innovation | Aucune mesure publique de latence de bout en bout (scene-intent → frame à l'antenne). | Absence dans les docs lues. | Instrumenter et publier la latence d'admission + switch (Orion → Solar → Pulsar), protocole rejouable. |

## Fusion / assimilation

- **Ne pas fusionner Orion dans Prism.** Orion est le runtime d'exécution
  avec ses invariants (bail de commit, barrière native, stateless) ; le
  retirer de Prism (#740) va dans le bon sens : Prism devient relais
  opaque + UX, Orion reste l'autorité d'exécution. La fusion inverse
  détruirait la séparation.
- **À assimiler :** la gestion des dépendances vendues (ORI-P1-2) doit être
  mutualisée avec Prism (même règle, même procédure de resync).
- **mPrism est mort** (incompatible avec cet Orion stateless) : ne pas
  tenter de le faire reparler à Orion ; le déprécier formellement.

## Innovation

- Le modèle stateless + bail de commit par voie + refus des résultats
  ambigus est l'architecture la plus rigoureuse du groupe : la rendre
  mesurable (latence bout en bout, preuve de reprise) en ferait la référence
  de l'écosystème plutôt qu'une promesse locale.
- `orion.scene-control.v1` (sélection déclarative desired/observed) est un
  bon embryon de « show state » déclaratif : l'étendre en contrat
  inter-repos versionné, consommable par Prism sans code ad hoc.
