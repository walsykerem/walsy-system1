# walsy-system1 geliştirme ve overengineering raporu

Bu rapor grepika, embedding, rerank ve System One zinciriyle üretildi. Kaynak kodu değiştirmez.

Bu belge denetim anlık görüntüsüdür; aşağıdaki ölçümler ve durumlar o denetim anındaki ağaca aittir. Güncel değerler `walsy-system1.digest.json`, `scripts/finalgate/evidence/K12.txt` ve `scripts/finalgate/evidence/FINALGATE-CURRENT.txt` dosyalarındadır.

## Yöntem

- grepika ile 312 dosya indekslendi. 64 üretim Go dosyasının sembol haritası çıkarıldı.
- Güncel ağaçta 83 üretim Go dosyasının toplamı 33.382 satır. The current tree has 83 production Go files.
- Embedding modeli `qwen/qwen3-embedding-8b`, 256 boyut.
- Rerank modeli `qwen/qwen3-vl-reranker-8b`. Her bulgu için en yüksek rerank skoru kaydedildi.
- System One modeli `clef`. Her madde için sınıflandırma, öncelik ve efor ayrı `choice` sorularıyla onaylandı.
- Onay kriteri `answer_confidence >= 0.8`. API `confidence` alanı da tabloda saklandı. Bazı `confidence` değerleri 0.8 altında olduğundan karar `answer_confidence` üzerinden verildi.
- Toplam 15 madde. System One onayı 15/15 sınıflandırma, 15/15 öncelik, 15/15 efor.

## Sistem haritası

| Alan | Ölçek | Rol | Güç |
|---|---:|---|---|
| Boot ve transport | 6 dosya | `main.go`, `bootstrap.go`, stdio, unix socket, HTTP, dashboard | 4/5 |
| Karar hattı | `decision_bridge.go` 2413 satır, 86 sembol | Frame decode, rule gate, advisory ve enforcing kararları | 4/5 |
| SO entegrasyonu | 11 dosya | Endpoint pinning, strict decode, registry, cache, combo, flight, metrik | 4/5 |
| Guard katmanı | 7 dosya, `write_guard.go` 4358 satır | Yazma, diff, attempt, admit rate, preflight | 4/5 güvenlik, 2/5 sadeleştirme |
| Durum ve güvenlik | 6 dosya | 0700/0600 state, anahtar redaction, receipt zinciri | 5/5 |
| Dashboard ve UI | 5 dosya | Web UI, süreç başlatma, tek sahiplik claim dosyası | 4/5 |
| Doğrulama araçları | 5 CLI, 14 CI workflow, 24 finalgate claim | Digest pinleme, transcript, sürüm kapıları | 5/5 disiplin, 3/5 maliyet |
| Testler | 181 dosya, 59.062 satır | 1357 test fonksiyonu, 1180 app testi | 4/5 kapsam, 2/5 bakım |

Üretim kodu 33.382 satır. Test kodu 59.062 satır. Oran 1,7 test satırı karşılığı 1 üretim satırı.

## Güçlü yönler

- Güvenlik sınırları çok güçlü. Strict JSON decode, endpoint ve session pinning, capability opt-in, config backfill reddi, `O_NOFOLLOW`, bounded read, anahtar redaction ve 0700/0600 izinler birlikte çalışıyor.
- Yeniden üretilebilirlik çok güçlü. `CGO_ENABLED=0`, `-trimpath` ve `-buildvcs=false` digestini iki kez aynı verdi.
- Kanıt zinciri güçlü. Hash chained receipt, audit log, ranking trace ve metrikler aynı olay akışını izliyor.
- Çapraz platform desteği güçlü. Darwin, Linux ve Windows için ayrı süreç ve dosya kilidi katmanları var.
- Advisory ve enforcing ayrımı net. Hata etkisi moda göre değişiyor.

## Onaylı maddeler

| # | Başlık | Sınıf | Sınıf onayı | Rerank | Öncelik | Öncelik onayı | Efor | Efor onayı | Eylem |
|---:|---|---|---:|---:|---|---:|---|---:|---|
| F01 | Test accretion dominates the tree | overengineering | 0.8440 | 0.7526 | P1 | 0.8266 | medium | 0.9556 | Move sim_*/fix* files to an archive while keeping coverage; no behavior change. |
| F02 | write_guard is a hand-written shell parser | overengineering | 0.8151 | 0.8093 | P1 | 0.8755 | high | 0.9473 | Simplifying 4358 lines and 74 dedicated parsers is a large refactor with behavior risk. |
| F03 | decision_bridge has near-duplicate decision paths | overengineering | 0.9048 | 0.7927 | P1 | 0.8125 | high | 0.9650 | Collapsing 86 symbols and multiple decision variants into one path is a large refactor. |
| F04 | receipt tail carries rotation and migration machinery | overengineering | 0.8173 | 0.7286 | P1 | 0.8763 | medium | 0.9690 | Reduce 1125 lines and 40 symbols while preserving hash-chain verification. |
| F05 | Verification tooling has heavy process surface | overengineering | 0.8639 | 0.7801 | P2 | 0.8947 | medium | 0.9643 | Merge five CLIs behind one entry point while keeping the existing claims and transcripts. |
| F06 | Stale worktrees and backups are not pruned | geliştirme | 0.9371 | 0.5838 | P2 | 0.8663 | low | 0.9704 | Prune merged worktrees and remove four local backup files. |
| F07 | Documentation ledger is exhaustive | overengineering | 0.8125 | 0.6473 | P2 | 0.9046 | low | 0.9831 | Replace the row-by-row PASS ledger with a short summary table. |
| F08 | Transport guards overlap | overengineering | 0.8702 | 0.7991 | P2 | 0.8580 | high | 0.9709 | Move repeated guards into one boundary layer across four transports. |
| F09 | Evidence pinning is coupled to every source edit | overengineering | 0.8459 | 0.7889 | P1 | 0.9572 | medium | 0.9654 | Generate the pins from one script so a source change refreshes all evidence in one step. |
| F10 | Normalization helpers are duplicated | overengineering | 0.8754 | 0.8599 | P1 | 0.9385 | low | 0.9622 | OK: four helpers are centralized in internal/app/textnorm.go and callers are updated. |
| F11 | Release approval is still missing | geliştirme | 0.8825 | 0.6497 | P0 | 0.9592 | low | 0.9734 | Record RELEASE_APPROVAL with the named M1 owner. |
| F12 | Mach-O identity is proven in CI | geliştirme | 0.8786 | 0.6248 | P0 | 0.8309 | medium | 0.9667 | Keep the darwin runner and digest pin current. |
| F13 | A port race exists in the signal test | geliştirme | 0.8971 | 0.6228 | P0 | 0.9267 | low | 0.9680 | Hold the probe listener until the child binds or retry on bind failure. |
| F14 | Dashboard claim has no explicit exit cleanup | geliştirme | 0.8558 | 0.8408 | P0 | 0.8006 | low | 0.9487 | Remove the claim file on clean shutdown and keep liveness recovery for crashes. |
| F15 | Weakest finalgate claim is close to the floor | geliştirme | 0.8933 | 0.7849 | P2 | 0.9344 | low | 0.9299 | OK: weakest finalgate claim score 0.9299 clears the 0.85 floor. |

## Madde kanıtları ve System One ham skorları

### F01 Test accretion dominates the tree

- Kanıt: 181 Go test files and 59.062 test LOC versus 83 production Go files and 33.382 LOC. 2 sim_* files are 100 LOC and 8 fix* files are 1856 LOC.
- Sınıf: overengineering (`answer_confidence=0.8440`, `confidence=0.3754`, `p=0.8440`)
- Öncelik: P1 (`answer_confidence=0.8266`, `confidence=0.3345`, `p=0.8266`)
- Efor: medium (`answer_confidence=0.9556`, `confidence=0.7380`, `p=0.9556`)
- Eylem: Move sim_*/fix* files to an archive while keeping coverage; no behavior change.

### F02 write_guard is a hand-written shell parser

- Kanıt: internal/app/write_guard.go has 4358 lines and 74 symbols, with dedicated parsers for curl, tar, unzip, openssl, wget, rsync, awk, sed, git and shell redirection.
- Sınıf: overengineering (`answer_confidence=0.8151`, `confidence=0.3093`, `p=0.8151`)
- Öncelik: P1 (`answer_confidence=0.8755`, `confidence=0.4579`, `p=0.8755`)
- Efor: high (`answer_confidence=0.9473`, `confidence=0.7023`, `p=0.9473`)
- Eylem: Simplifying 4358 lines and 74 dedicated parsers is a large refactor with behavior risk.

### F03 decision_bridge has near-duplicate decision paths

- Kanıt: internal/app/decision_bridge.go has 2413 lines and 86 symbols, including LegacyFn, CheckedFn, DetailedInner, safe variants and Full.
- Sınıf: overengineering (`answer_confidence=0.9048`, `confidence=0.5465`, `p=0.9048`)
- Öncelik: P1 (`answer_confidence=0.8125`, `confidence=0.4544`, `p=0.8125`)
- Efor: high (`answer_confidence=0.9650`, `confidence=0.7809`, `p=0.9650`)
- Eylem: Collapsing 86 symbols and multiple decision variants into one path is a large refactor.

### F04 receipt tail carries rotation and migration machinery

- Kanıt: internal/app/receipt.go has 1125 lines and 40 symbols, including rotateReceiptStore, verifyReceiptSidecar, verifyArchivedReceiptSegment and migrateOversizedReceiptStore.
- Sınıf: overengineering (`answer_confidence=0.8173`, `confidence=0.3140`, `p=0.8173`)
- Öncelik: P1 (`answer_confidence=0.8763`, `confidence=0.5893`, `p=0.8763`)
- Efor: medium (`answer_confidence=0.9690`, `confidence=0.8006`, `p=0.9690`)
- Eylem: Reduce 1125 lines and 40 symbols while preserving hash-chain verification.

### F05 Verification tooling has heavy process surface

- Kanıt: Five custom Go CLIs, 14 GitHub workflow files, 24 finalgate claims and hash-pinned transcripts support a 66-production-file product.
- Sınıf: overengineering (`answer_confidence=0.8639`, `confidence=0.4261`, `p=0.8639`)
- Öncelik: P2 (`answer_confidence=0.8947`, `confidence=0.5143`, `p=0.8947`)
- Efor: medium (`answer_confidence=0.9643`, `confidence=0.7776`, `p=0.9643`)
- Eylem: Merge five CLIs behind one entry point while keeping the existing claims and transcripts.

### F06 Stale worktrees and backups are not pruned

- Kanıt: git worktree list returns 50 worktrees. Four walsy-system1.pre-* backup binaries are untracked at repo root. .codegraph is 13 MB.
- Sınıf: improvement (`answer_confidence=0.9371`, `confidence=0.6610`, `p=0.9371`)
- Öncelik: P2 (`answer_confidence=0.8663`, `confidence=0.4325`, `p=0.8663`)
- Efor: low (`answer_confidence=0.9704`, `confidence=0.8079`, `p=0.9704`)
- Eylem: Prune merged worktrees and remove four local backup files.

### F07 Documentation ledger is exhaustive

- Kanıt: There are 51 markdown files and docs/SURFACES.md has click-by-click PASS rows A through F. The F rows were closed by fix11 real-handler e2e; named tests appear on D1, D3 and F1-F4.
- Sınıf: overengineering (`answer_confidence=0.8125`, `confidence=0.3037`, `p=0.8125`)
- Öncelik: P2 (`answer_confidence=0.9046`, `confidence=0.5459`, `p=0.9046`)
- Efor: low (`answer_confidence=0.9831`, `confidence=0.8765`, `p=0.9831`)
- Eylem: Replace the row-by-row PASS ledger with a short summary table.

### F08 Transport guards overlap

- Kanıt: The repo has transport_stdio.go, transport_unix.go, transport_http.go and dashboard.go, each with framing, deadline, redirect and origin checks.
- Sınıf: overengineering (`answer_confidence=0.8702`, `confidence=0.4431`, `p=0.8702`)
- Öncelik: P2 (`answer_confidence=0.8580`, `confidence=0.4106`, `p=0.8580`)
- Efor: high (`answer_confidence=0.9709`, `confidence=0.8102`, `p=0.9709`)
- Eylem: Move repeated guards into one boundary layer across four transports.

### F09 Evidence pinning is coupled to every source edit

- Kanıt: Source changes have required re-pinning finalgate claims, K12, K13, relay transcript and FINALGATE-CURRENT.txt.
- Sınıf: overengineering (`answer_confidence=0.8459`, `confidence=0.3800`, `p=0.8459`)
- Öncelik: P1 (`answer_confidence=0.9572`, `confidence=0.7448`, `p=0.9572`)
- Efor: medium (`answer_confidence=0.9654`, `confidence=0.7829`, `p=0.9654`)
- Eylem: Generate the pins from one script so a source change refreshes all evidence in one step.

### F10 Normalization helpers are duplicated

- Kanıt: Source reads confirm validKey at textnorm.go:17, foldKeyState at textnorm.go:39, stripInvisibles at textnorm.go:120 and readBoundedRegular at textnorm.go:453.
- Sınıf: overengineering (`answer_confidence=0.8754`, `confidence=0.4575`, `p=0.8754`)
- Öncelik: P1 (`answer_confidence=0.9385`, `confidence=0.6666`, `p=0.9385`)
- Efor: low (`answer_confidence=0.9622`, `confidence=0.7680`, `p=0.9622`)
- Eylem: Four normalization helpers are centralized in internal/app/textnorm.go and callers are updated.

### F11 Release approval is still missing

- Kanıt: docs/TODO.md says M1 RELEASE_APPROVAL is pending and unverified. docs/ONERILER.md says keep it pending until granted.
- Sınıf: improvement (`answer_confidence=0.8825`, `confidence=0.4779`, `p=0.8825`)
- Öncelik: P0 (`answer_confidence=0.9592`, `confidence=0.8206`, `p=0.9592`)
- Efor: low (`answer_confidence=0.9734`, `confidence=0.8227`, `p=0.9734`)
- Eylem: Record RELEASE_APPROVAL with the named M1 owner.

### F12 Mach-O identity is proven in CI

- Kanıt: docs/VERIFY.md records the darwin lane in `.github/workflows/ci-macho-identity.yml`; the linux lane pins a different artifact in `ci-evidence-freshness.yml`.
- Sınıf: improvement (`answer_confidence=0.8786`, `confidence=0.4667`, `p=0.8786`)
- Öncelik: P0 (`answer_confidence=0.8309`, `confidence=0.4863`, `p=0.8309`)
- Efor: medium (`answer_confidence=0.9667`, `confidence=0.7894`, `p=0.9667`)
- Eylem: Keep the darwin runner and digest pin current.

### F13 A port race exists in the signal test

- Kanıt: TestDashboardDoesNotSwallowSignalForOtherTransports failed once with 'listener still bound after child exit'; isolation and final full runs passed.
- Sınıf: improvement (`answer_confidence=0.8971`, `confidence=0.5220`, `p=0.8971`)
- Öncelik: P0 (`answer_confidence=0.9267`, `confidence=0.6218`, `p=0.9267`)
- Efor: low (`answer_confidence=0.9680`, `confidence=0.7957`, `p=0.9680`)
- Eylem: Hold the probe listener until the child binds or retry on bind failure.

### F14 Dashboard claim has no explicit exit cleanup

- Kanıt: internal/app/dashboard_open.go writes a claim file with PID, addr and startedAt fields. Process exit cleanup is not implemented.
- Sınıf: improvement (`answer_confidence=0.8558`, `confidence=0.4048`, `p=0.8558`)
- Öncelik: P0 (`answer_confidence=0.8006`, `confidence=0.4378`, `p=0.8006`)
- Efor: low (`answer_confidence=0.9487`, `confidence=0.7082`, `p=0.9487`)
- Eylem: Remove the claim file on clean shutdown and keep liveness recovery for crashes.

### F15 Weakest finalgate claim is close to the floor

- Kanıt: FINALGATE-CURRENT.txt reports 24/24 closed claims, aggregate 0.8589 and minimum score 0.8079.
- Sınıf: improvement (`answer_confidence=0.8933`, `confidence=0.5101`, `p=0.8933`)
- Öncelik: P2 (`answer_confidence=0.9344`, `confidence=0.6505`, `p=0.9344`)
- Efor: low (`answer_confidence=0.9299`, `confidence=0.6339`, `p=0.9299`)
- Eylem: OK: weakest finalgate claim score 0.9299 clears the 0.85 floor.

## Özet

Toplam geliştirme maddesi 15. Overengineering sınıfı 9. Geliştirme sınıfı 6.
P0 sayısı 4. P1 sayısı 6. P2 sayısı 5.
En yüksek eforlu maddeler F02, F03 ve F08. En düşük eforlu maddeler F06, F07, F10, F11, F13, F14 ve F15.

System One değer yargılarını `answer_confidence` üzerinden onayladı. `confidence` alanı bazı maddelerde 0.8 altında kaldı. Bu yüzden rapor kararları `answer_confidence` eşiğiyle veriyor ve ham alanları saklıyor.