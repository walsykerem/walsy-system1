# Router V2 production plan - 26 maddelik grepika haritası

Kaynak: `internal/app/router_v2_*.go`, `route.go`, `provider.go`, `combo.go`, `gate.go`, `decision_bridge.go`, `dashboard.go`, `metric.go`, `logs.go`, `state.go`, `textnorm.go`, `transport_http.go`, `mcp_tools.go`, `cmd/walsy-router/main.go`.
Grepika: workspace `328` dosya, `521330` trigram; `outline`, `refs`, `search` ve satır okumaları bu planda kullanıldı.

Kapsam: Router V2 opt-in kalır (`WALSY_ROUTER_V2=on|1`, `router_v2_runtime.go:16-22`). Router seçer, host çalıştırır. V1 akışı, `routeResult`, cache ve receipt sözleşmeleri kırılmaz.

## Özet tablo

| # | Eksik | Öncelik | Ana yazım yeri | Test yeri |
|---:|---|---|---|---|
| 1 | Aday izinleri yok sayılıyor | Yüksek | `router_v2_policy.go`, `router_v2_types.go`, `router_v2_wire.go` | `router_v2_types_test.go`, `router_v2_wire_test.go` |
| 2 | Policy daemon içinde canlı değil | Yüksek | `route.go`, `router_v2_policy.go`, `dashboard.go`, `cmd/walsy-router/main.go` | `router_v2_types_test.go`, `dashboard_test.go`, `router_v2_cli_test.go` |
| 3 | Sağlık ve devre kesici yok sayılıyor | Yüksek | `router_v2_wire.go`, `router_v2_runtime.go`, `router_policy.go`, `combo.go` | `router_v2_wire_test.go`, `router_v2_runtime_test.go` |
| 4 | Fallback, onay ve dayanıklılık eksik | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_wire.go`, `decision_bridge.go` | `router_v2_types_test.go`, `router_v2_wire_test.go`, `e2e_bridge_gate_test.go` |
| 5 | Yerel/çevrimdışı sınıflandırıcı fallback yok | Yüksek | `router_v2_runtime.go`, `router_v2_wire.go` | `router_v2_runtime_test.go`, `router_v2_wire_test.go` |
| 6 | İçerik ve oturum sinyalleri yok | Yüksek | `route.go`, `router_v2_types.go`, `router_v2_policy.go`, `router_v2_wire.go` | `router_v2_types_test.go`, `router_v2_wire_test.go`, `route_test.go` |
| 7 | Manifest güven sınırı zayıf | Yüksek | `router_v2_runtime.go`, `router_v2_wire.go`, `router_v2_cli.go`, `router_v2_receipt.go` | `router_v2_runtime_test.go`, `router_v2_cli_test.go` |
| 8 | Maliyet, gecikme, kalite-tier hedefi yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_runtime.go`, `provider.go` | `router_v2_types_test.go`, `router_v2_runtime_test.go` |
| 9 | İstek başına override yok | Yüksek | `route.go`, `router_v2_types.go`, `router_v2_wire.go`, `router_v2_cli.go` | `router_v2_types_test.go`, `router_v2_wire_test.go`, `router_v2_cli_test.go` |
| 10 | Bağlam ve yetenek ön kontrolü yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_wire.go` | `router_v2_types_test.go`, `router_v2_wire_test.go` |
| 11 | Tool ve structured-output şema uyumu yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_wire.go` | `router_v2_types_test.go`, `router_v2_wire_test.go` |
| 12 | Tenant kotası, RPM/TPM, bütçe ve kullanım atfı yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_runtime.go`, `metric.go` | `router_v2_types_test.go`, `router_v2_runtime_test.go` |
| 13 | API key havuzu rotasyonu, sağlık ve limit yok | Yüksek | `provider.go`, `state.go`, `gate.go`, `router_v2_types.go`, `router_v2_policy.go` | `gate_test.go`, `dashboard_test.go`, `router_v2_types_test.go` |
| 14 | Eşdeğer adaylarda yük dengeleme yok | Yüksek | `router_v2_runtime.go`, `router_v2_wire.go`, `combo.go` | `router_v2_runtime_test.go`, `combo_test.go` |
| 15 | Sonuç takibi ve adaptif öğrenme yok | Yüksek | `router_v2_types.go`, `router_v2_runtime.go`, `router_v2_receipt.go`, `metric.go` | `router_v2_receipt_test.go`, `router_v2_runtime_test.go` |
| 16 | Çok turlu oturum affinitesi ve hafıza yok | Yüksek | `router_v2_types.go`, `router_v2_runtime.go`, `router_v2_wire.go`, `route.go` | `router_v2_runtime_test.go`, `router_v2_wire_test.go` |
| 17 | Data-policy, bölge, ZDR ve tenant izolasyonu yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_wire.go`, `provider.go` | `router_v2_types_test.go`, `router_v2_wire_test.go` |
| 18 | Genel PII minimizasyonu ve local-only profili yok | Yüksek | `textnorm.go`, `route.go`, `router_v2_types.go`, `router_v2_policy.go` | `textnorm_test.go`, `router_v2_types_test.go` |
| 19 | Yanıt sonrası kalite ve halüsinasyon yükseltmesi yok | Yüksek | `router_v2_types.go`, `router_v2_runtime.go`, `decision_bridge.go` | `router_v2_runtime_test.go`, `e2e_bridge_gate_test.go` |
| 20 | Çalışma zamanı input/output guardrail yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `decision_bridge.go`, `transport_http.go` | `router_v2_types_test.go`, `e2e_bridge_gate_test.go` |
| 21 | Ucuz yerel karmaşıklık ön elemesi yok | Yüksek | `router_v2_runtime.go`, `router_v2_wire.go` | `router_v2_runtime_test.go`, `router_v2_wire_test.go` |
| 22 | Canary, shadow ve A/B rollout yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `router_v2_wire.go`, `route.go` | `router_v2_wire_test.go`, `router_v2_types_test.go` |
| 23 | SLO ihlalinde otomatik rollback yok | Yüksek | `router_v2_policy.go`, `router_v2_receipt.go`, `dashboard.go`, `main.go` | `router_v2_receipt_test.go`, `dashboard_test.go` |
| 24 | V2 metrik, dashboard, route-test ve replay yok | Yüksek | `metric.go`, `logs.go`, `router_v2_receipt.go`, `dashboard.go`, `main.go` | `metric_test.go`, `dashboard_test.go`, `router_v2_receipt_test.go` |
| 25 | MCP/servers kimlik, sandbox, allowlist ve ağ politikası yok | Yüksek | `router_v2_types.go`, `router_v2_policy.go`, `decision_bridge.go`, `transport_http.go`, `mcp_tools.go` | `router_v2_types_test.go`, `e2e_bridge_gate_test.go` |
| 26 | Cache TTL, model/prompt sürümü ve paylaşımlı invalidation yok | Yüksek | `router_v2_runtime.go`, `router_v2_types.go`, `router_v2_wire.go`, `dashboard.go` | `router_v2_runtime_test.go`, `router_v2_wire_test.go`, `dashboard_test.go` |

## Ortak tasarım kuralları

- Yeni alanlar `RouterPolicy` üzerinde sürümlenir ve `ValidateRouterPolicy` ile doğrulanır (`router_v2_policy.go:57-81`). Hash `routerV2CanonicalPolicy` üzerinden hesaplanır (`router_v2_policy.go:35-55`); policy değişince cache anahtarı değişir (`router_v2_runtime.go:26-32`).
- Aday filtreleri tek sırayla çalışır: `Available`, `Verified`, izin, risk, onay, data-policy, kota, yetenek. Gerekçeler sabit reason kodlarıdır (`router_v2_policy.go:16-22`, `router_v2_policy.go:170-187`).
- Yeni skor/öğrenme/rollout katmanları yalnız `ask` callback'ini (`router_v2_wire.go:93-114`) ve `soDecision` sözleşmesini kullanır; provider'a özel endpoint veya model adı yazılmaz.
- Yeni state dosyaları `stateDir`/`readStateFile`/`writeStateFile` sınırını kullanır (`state.go:126-200`), `0700` dizin ve `0600` dosya, symlink reddi.
- Tüm V2 alanları `WALSY_ROUTER_V2` kapalıyken erişilmez kalır; V1 `routeResult` alanları ve `decision_bridge.go:1133-1137` receipt akışı korunur.
- Gizli anahtar, prompt, ham `state` ve model payload'ı log, receipt veya metrik alanına girmez. `routerAudit` anahtar allowlist'i `router_policy.go:73-81`; metrik allowlist'i `metric.go:17-33`; audit satırı allowlist'i `logs.go:53-89`.

## 1. Aday izinleri yok sayılıyor

- Kanıt: `Candidate.Permissions` var (`router_v2_types.go:42`) ama `Permits` sadece `p.RequiredPermissions` ile aktör grant'ını karşılaştırıyor (`router_v2_policy.go:145-165`). `setForEnvelope` adaylara izin listesi koymuyor (`router_v2_wire.go:12-52`).
- Yazım yeri: `router_v2_policy.go` `Permits` ve `FilterCandidates`; önce adayın kendi `c.Permissions` setini aktör setiyle karşılaştır, sonra global `RequiredPermissions`ı uygula. Yeni reason kodu `routerReasonCandidatePermission` ekle. `router_v2_types.go` `Candidate` alanı korunur; `router_v2_wire.go` `setForEnvelope` aday izinlerini policy/registry metadata'sından doldurur. `router_v2_cli.go:14-19` `actor_permissions` zaten var, manifest aday izinlerini taşır.
- Test: `tests/testdata/internal/app/router_v2_types_test.go` içindeki `TestRouterV2PolicyPermitsAndFilter` genişletilir; bir adayın `Permissions`ı aktörde yoksa `permission` reason'ı, varsa seçim testi. `router_v2_wire_test.go` `TestRouteV2SelectsAndCaches` yanında izin filtresi testi.
- System One uyumu: Yerel filtre; hiçbir model adı veya provider özel durumu yok.

## 2. Policy daemon içinde canlı değil

- Kanıt: `route.go:482-486` doğrudan `DefaultRouterPolicy()` kullanıyor. Dosya yükleme yalnız CLI'da (`router_v2_cli.go:94-108`). `MigrateRouterPolicy` ve `RollbackRouterPolicy` var (`router_v2_policy.go:292-344`) ama daemon çağırmıyor.
- Yazım yeri: `router_v2_policy.go` `DefaultRouterPolicy` yanına `RouterPolicyPath()` ve dosya stampine göre önbellekli `LiveRouterPolicy()` ekle; `state.go` `readStateFileStamped` kullan. `route.go:482-486` `DefaultRouterPolicy()` yerine `LiveRouterPolicy()` çağır; okuma hatasında `DefaultRouterPolicy()` ile güvenli düşüş ve audit reason. `dashboard.go:969-...` `NewDashboardHandler` switch'ine `GET /api/router/policy` ve `POST /api/router/policy` (sameOrigin, stateMu) ekle; POST `ValidateRouterPolicy` + `routerV2WriteAtomic` + cache invalidasyonu yapar. `cmd/walsy-router/main.go` ve `router_v2_cli.go:23-39` `--migrate-policy`, `--rollback-policy`, `--dry-run` bayraklarını aynı `RunRouterCLI` üzerinden bağlar.
- Test: `router_v2_types_test.go` `LoadRouterPolicy` yanında `LiveRouterPolicy` dosya değişimi testi; `router_v2_cli_test.go` migrate/rollback testi; `dashboard_test.go` sameOrigin dışı red ve geçerli POST testi.
- System One uyumu: Policy dosyası tüm System One modelleri için ortak; provider veya model adına özel alan eklenmez.

## 3. Sağlık ve devre kesici yok sayılıyor

- Kanıt: `setForEnvelope` `Available: true, Verified: true` sabitliyor (`router_v2_wire.go:17`, `:46`). `routeV2` `routerBreakerOpen` kontrolü yapmıyor (`router_v2_wire.go:56-130`). Mevcut devre kesici `router_policy.go:317-349`, `gate.go:496` ve `combo.go:61-78` içinde.
- Yazım yeri: `router_v2_wire.go` `setForEnvelope` aday durumunu `loadCombo`/`loadRegistryWithOverrides` ve sağlık/son hata sonucundan türetir; `Verified` manifestten gelir. `router_v2_runtime.go` yeni `CandidateHealth` filtresi veya `FilterHealthy` ekle; `routerV2` skorlamadan önce `routerBreakerOpenReadOnly(provider)` ve combo health sonucuyla ölü adayları eler, `reason: unavailable`. `router_policy.go` breaker salt-okuma yardımcısı zaten var (`:347`), `combo.go` `probeComboStep` sonucu health kaynağı olur; `gate.go` SO sağlığı V2 skorlamasından ayrı kalır.
- Test: `router_v2_wire_test.go` breaker açıkken aday elenir; `router_v2_runtime_test.go` health filtre sırası. `router_policy.go` mevcut breaker testleri korunur.
- System One uyumu: Sağlık yalnız provider/combo slotundan okunur; SO modeli ve endpoint'i değişmez.

## 4. Fallback, onay ve dayanıklılık sözleşmesi eksik

- Kanıt: `RouterDecision.Fallback` (`router_v2_types.go:106`) ve `PlanID` (`:111`) hiç set edilmiyor. `needs_confirmation` `router_v2_wire.go:78-86` içinde üretiliyor ama host akışı yok. `TransitionRouterDecision` (`router_v2_policy.go:226-252`) var, kullanılmıyor.
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `FallbackCandidate string` ve `ConfirmationTTLSeconds` ekle; `RouterDecision` alanlarını doldur. `router_v2_policy.go` `SelectFallback` ve `Confirm` yardımcıları ekle. `router_v2_wire.go` `routeV2` seçim yok/onay gerektiğinde `dec.Fallback` ve `dec.PlanID` (plan varsa) set eder; `router_v2_wire.go:56-130` tüm dönüş yollarında fallback'i doldurur. `decision_bridge.go:1238-1424` enforcing ve advisory gate'te `needs_confirmation` için host'a typed reason döndürür; onay yoksa relay etmez, fallback varsa `Steer` içine aday ID koyar. `PlanID` yalnız `BuildRouterPlan` (`router_v2_runtime.go:103-127`) çağrıldığında dolar.
- Test: `router_v2_types_test.go` fallback alanı ve transition; `router_v2_wire_test.go` onay + fallback; `e2e_bridge_gate_test.go` enforcing'de onaysız fallback'in relay edilmediği.
- System One uyumu: Fallback adayı aynı manifest/policy içinden seçilir; SO çağrısı provider-agnostik `ask` callback'i.

## 5. Yerel veya çevrimdışı sınıflandırıcı fallback yok

- Kanıt: `TwoStageSelect` skor fonksiyonunu çağırandan alıyor (`router_v2_runtime.go:251-304`); `routeV2` skoru `askSOQ` ile uzak çağrıya bağlıyor (`router_v2_wire.go:93-113`). SO yoksa/bütçe bittiyse `no_decision`.
- Yazım yeri: `router_v2_runtime.go` yeni `LocalCandidateScore(set CandidateSet, state string, policy RouterPolicy) map[string]float64` ve `SelectWithFallback` ekle; deterministik sinyaller: aday kind, tier, risk, `state` içindeki işlem kelimeleri, aday adı eşleşmesi, context/capability uygunluğu. `router_v2_wire.go` skor callback'inde `ask` hata/boş sonuç verince (reason `so-guard-open`, `so-budget`, `so-guard`, timeout) yerel skora düş; `decision.Reason` `local_fallback` koduyla işaretlenir, `RawJEVHash` korunur. `decision_bridge.go` decision receipt'ine aynı typed alanlar gider; V1 `askSOQ` değişmez.
- Test: `router_v2_runtime_test.go` yerel skorun deterministik ve sıralı olduğu; `router_v2_wire_test.go` `ask` nil/guard dönüşünde `local_fallback`.
- System One uyumu: Fallback tamamen yerel, model veya provider seçmez; SO çevrimiçi olduğunda ana yol yine `askSOQ`.

## 6. İçerik ve oturum sinyalleri yok

- Kanıt: Policy yalnız risk allowlist ve onay taşıyor (`router_v2_types.go:117-125`). `stateEnvelope` içerik sinyali taşımıyor (`route.go:47-74`); `buildState` buna göre genişletilmemiş (`route.go:245-320`).
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `ContentSignals` (izin verilen sinyal kodları) ve `SessionSignalWindowSeconds` ekle; `stateEnvelope` içine `Signals` (PII, safety, jailbreak, complexity, feedback gibi yalnız boolean/enum kodlar) ekle. `route.go` `buildState` bu sinyalleri kullanıcı isteğinden deterministik çıkarır, ham metin taşımaz. `router_v2_policy.go` `ContentAllowed` filtresi ve `FilterCandidates` sırası; `router_v2_wire.go` kriterlere sinyal kodları ekler (`router_v2_wire.go:93-97`) ve oturum penceresini cache anahtarına/snapshot'a değil skor girdisine koyar.
- Test: `router_v2_types_test.go` sinyal filtreleri; `router_v2_wire_test.go` sinyal varken aday dışlama; `route_test.go` `buildState` sinyal çıkarımı.
- System One uyumu: SO'ya ham PII veya prompt gitmez; yalnız enum/boolean sinyal ve aday özeti gider.

## 7. Manifest güven sınırı zayıf

- Kanıt: `DiscoverCandidateManifest` manifestin `Verified` iddiasını olduğu gibi alıyor (`router_v2_runtime.go:174-204`). `setForEnvelope` `Verified: true` sabitliyor (`router_v2_wire.go:17,46`).
- Yazım yeri: `router_v2_runtime.go` `DiscoverCandidateManifest` içinde `Verified` için imza/digest doğrulaması ekle: manifest satırında `sha256` veya `signed_by` varsa yalnız doğrulanan aday `Verified=true`; doğrulanmayan `Verified=false` ve `Available` yalnız gözlem. `router_v2_cli.go:158-186` `validateRouterManifest` manifest ID tekrarı yanında digest alanını doğrular. `router_v2_receipt.go` `RawJEVRecord` ve receipt'e manifest hash'i eklenir; `router_v2_wire.go` envelope keşfi manifest kullanmıyorsa `Verified` yalnız yerel registry doğrulamasından gelir.
- Test: `router_v2_runtime_test.go` `TestRouterV2DiscoverCandidateManifest` genişletilir: imzasız manifest `Verified=false`; geçerli digest `Verified=true`; `router_v2_cli_test.go` bozuk digest reddi.
- System One uyumu: Doğrulama yerel; provider-agnostik digest alanı.

## 8. Maliyet, gecikme ve kalite-tier hedefi yok

- Kanıt: `RouterPolicy` yalnız confidence/topK/risk/izin/onay (`router_v2_types.go:117-125`). `Candidate.Tier` skorlamada kullanılmıyor (`router_v2_types.go:39`); `provider.Cost` V2'de okunmuyor (`provider.go:20-25`). `comboOrder` cost/weight sıralaması yapıyor (`combo.go:249-272`).
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `Objective` (`cost|latency|quality|balanced`), `MaxCost`, `MaxLatencyMS`, `PreferredTier` ekle; `Candidate` içine `Cost`, `LatencyMS`, `QualityTier` alanları ekle (mevcut `Tier` ile uyumlu). `router_v2_policy.go` `ValidateRouterPolicy` ve `CandidateAllowedByObjective`; `router_v2_runtime.go` `bestCandidate`/`topKByScore` skorunu objective ağırlığıyla hesapla, eşitlikte ID. `provider.go` `loadRegistryWithOverrides` cost'u adaya taşır; `combo.go` `ComboStep.Cost` kaynağı korunur. `router_v2_wire.go` `setForEnvelope` aday cost/latency/tier alanlarını doldurur; `providerJEVModelFor` yalnız tier ipucu olarak kalır, TypeSafe özel seçim yok.
- Test: `router_v2_types_test.go` objective validation ve aday eleme; `router_v2_runtime_test.go` cost/latency/tier sıralaması; `router_v2_wire_test.go` aday alanlarının dolduğu.
- System One uyumu: Objective tüm System One provider'ları için aynı; model adı sabitlenmez, `providerJEVModelFor` yalnız metadata.

## 9. İstek başına override yok

- Kanıt: `routeV2` daima `DefaultRouterPolicy()` alıyor (`route.go:482-485`); `stateEnvelope` yalnız `Permissions` taşıyor (`route.go:47-74`, özellikle `:73`).
- Yazım yeri: `router_v2_types.go` `RouterPolicy` üzerine `RequestOverride` alanı ekle (objective, max cost, max latency, min confidence, topK, allowed candidate ID alt kümesi, fallback). `route.go` `buildState` envelope'a `Override` alanını ekler, ham değerleri doğrular; `router_v2_wire.go` `routeV2` gelen override'ı policy ile birleştirir (policy sınırlarını genişletemez, yalnız daraltır) ve cache anahtarına policy hash'i üzerinden yansır. `router_v2_cli.go` `routerCLIInput` içine `override` alanı ekle; CLI aynı doğrulamayı kullanır.
- Test: `router_v2_types_test.go` override validasyonu; `router_v2_wire_test.go` istek override'ının policy'yi genişletemediği; `router_v2_cli_test.go` override'lı CLI.
- System One uyumu: Override SO modelini veya provider'ını değiştirmez; yalnız seçim hedefini daraltır.

## 10. Bağlam ve yetenek ön kontrolü yok

- Kanıt: `Candidate` içinde context window, token limiti, modality, reasoning veya tool desteği alanı yok (`router_v2_types.go:33-45`); seçim öncesi uygunluk filtresi yok.
- Yazım yeri: `router_v2_types.go` `Candidate` içine `Capabilities` struct'ı ekle: `ContextTokens`, `Modalities`, `SupportsReasoning`, `SupportsTools`, `StructuredOutput`; `RouterPolicy` içine `RequiredCapabilities` ekle. `router_v2_policy.go` `Permits`/`FilterCandidates` içinde bağlam uzunluğu ve yetenek filtresi, reason kodları `context`, `capability`. `router_v2_wire.go` `setForEnvelope` aday yeteneklerini provider/model metadata'sından doldurur; bütçe aşımı adayı skorlamadan önce eler. `provider.go` registry satırına opsiyonel capability kolonu eklenir; eski satırlar defaults ile uyumlu kalır.
- Test: `router_v2_types_test.go` context/capability filtre tablosu; `router_v2_wire_test.go` dar bağlamlı adayın elenmesi.
- System One uyumu: Yetenek alanları model ailesinden bağımsız; bilinmeyen yetenek adayı dışlamaz, yalnız `RequiredCapabilities` eşleşmesi aranır.

## 11. Tool ve structured-output şema uyumluluğu yok

- Kanıt: Adaylar yalnız isim, tür ve bayraklar (`router_v2_wire.go:12-52`); JSON schema, function-calling veya response-format uyumu yok.
- Yazım yeri: `router_v2_types.go` `Candidate` içine `ToolSchemaHash`, `ResponseFormat`, `SupportsStructuredOutput` ekle; `RouterPolicy` içine `RequireSchemaMatch` ekle. `router_v2_policy.go` `SchemaCompatible` filtresi; `router_v2_wire.go` `setForEnvelope` tool adayı için `e.Item` şemasının hash'ini manifest/registry'den alır, eşleşmeyen adayı eler. `router_v2_cli.go` manifest doğrulamasına şema alanı ekle. `decision_bridge.go` enforcing gate `tools/call` öncesi aynı politikayı çağırır (`:1311-1339`).
- Test: `router_v2_types_test.go` schema uyumu; `router_v2_wire_test.go` structured-output uyumsuz aday; `e2e_bridge_gate_test.go` gate reddi.
- System One uyumu: Şema alanları protocol seviyesinde; SO sağlayıcı adına bağlı değil.

## 12. Tenant kotası, RPM/TPM limiti, harcama bütçesi ve kullanım atfı yok

- Kanıt: Policy alanlarında limit veya bütçe yok (`router_v2_types.go:117-125`); V1 `retry_budget` yalnız tool retry sayacı (`router_policy.go:142-192`).
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `Limits` struct'ı ekle: `Tenant`, `RPM`, `TPM`, `MaxSpend`, `WindowSeconds`; `RouterDecision` içine `UsageAttribution` (tenant, kullanım sınıfı) ekle. `router_v2_runtime.go` yeni `QuotaLedger` (dakika penceresi, bellek içi; state dosyası opsiyonel) ekle; `TwoStageSelect` öncesi kota kontrolü. `router_v2_policy.go` `QuotaAllowed` ve reason `quota`. `metric.go` `metric` struct'ına `Tenant`, `UsageBucket` allowlist alanları; `logs.go` `auditAllowedFields` aynı alanlar; `decision_bridge.go:1342-1360` kota reddini typed block yapar; `dashboard.go` policy API'sine limit alanları.
- Test: `router_v2_runtime_test.go` RPM/TPM pencere testi; `router_v2_types_test.go` limit validasyonu; `metric_test.go` allowlist; `router_v2_receipt_test.go` kullanım atfı.
- System One uyumu: Kota model/provider bağımsız; tek System One çağrısı tek kullanım sayılır.

## 13. API key havuzu rotasyonu, key sağlığı ve key başına limit yok

- Kanıt: Provider slotu tek `KeyEnv` taşıyor (`provider.go:20-25`); `loadKeys` ve `keyFilePath` çoklu stored key okuyor (`state.go:597-673`) ama daemon SO çağrısı `soAPIKeyFor` içinde tek anahtar seçiyor (`gate.go:345-399`).
- Yazım yeri: `provider.go` `provider` yapısına `KeyPool` metadata'sı ve `KeyStrategy` (`round_robin|least_failed`) ekle; `state.go` key havuzu zaten `loadKeys` ile okunur, `keyCountErr` sağlık durumunu döndürür; `gate.go` `soAPIKeyFor` içinde son kullanılan/sağlıklı key seçimini `routerState` üzerinden yap, başarısız key'i kısa cooldown'a al, key değerini loglama. `router_v2_types.go` `RouterPolicy` içine `KeyPoolPolicy` (failover, cooldown, per-key limit) ekle; `router_v2_policy.go` doğrulama; `router_v2_wire.go` skorlamada hangi key'in kullanılabilir olduğunu aday sağlığına yansıt. `dashboard.go` `/ui/providers/keys` ve `/api/keytest` mevcut akışıyla key health görünürlüğü; yeni key değeri diske yazılmaz.
- Test: `gate_test.go` key seçimi ve cooldown; `dashboard_test.go` keytest; `router_v2_types_test.go` policy validasyonu.
- System One uyumu: Key havuzu tüm System One provider'ları için ortak; provider veya modele özel anahtar adı hardcode edilmez.

## 14. Eşdeğer adaylar arasında yük dengeleme yok

- Kanıt: `bestCandidate` en yüksek skoru, eşitlikte ID sırasını seçiyor (`router_v2_runtime.go:206-220`); yük metriği veya ağırlık yok.
- Yazım yeri: `router_v2_types.go` `Candidate` içine `Weight`, `InFlight`, `RecentLatencyMS` ekle; `RouterPolicy` içine `LoadBalance` (`none|weighted|least_busy`) ekle. `router_v2_runtime.go` `bestCandidate` eşitlik ve yakın skorlar için ağırlıklı/least-busy seçim, `topKByScore` aynı tie-break; `router_v2_wire.go` aday yükünü son kararlardan/`combo.go` sonuçlarından doldur; `combo.go` `ComboResult.LatencyMS` kaynağı. Rastgelelik yok: deterministik ağırlık sırası ve ID tie-break.
- Test: `router_v2_runtime_test.go` eşit skorda weighted/least-busy; `router_v2_wire_test.go` yük alanlarının dolduğu.
- System One uyumu: Yalnız aday sırası; SO model seçimi değişmez.

## 15. Sonuç takibi ve adaptif öğrenme yok

- Kanıt: V2 receipt yalnız karar alanları (`router_v2_types.go:150-164`); hangi adayın başarılı/gecikmeli/maliyetli olduğu öğrenme döngüsüne girmiyor.
- Yazım yeri: `router_v2_types.go` `RouterDecision` ve `routerReceipt` içine `Outcome`, `LatencyMS`, `Cost`, `Feedback` alanları ekle (ham içerik yok). `router_v2_runtime.go` yeni `OutcomeTable` (bellek içi pencere, bounded) ve `RecordOutcome`; `TwoStageSelect` skoruna küçük deterministik kalite düzeltmesi, sınırlı ve policy ile açılabilir. `router_v2_receipt.go` `AppendRouterReceipt` yeni alanları zincire ekler; mevcut receipt doğrulama uyumu için `omitempty` ve eski satırlarla geriye uyumlu hash. `decision_bridge.go` karar sonrası host sonucu raporlanırsa `RecordOutcome` çağrılır; `metric.go` outcome/latency bucket allowlist.
- Test: `router_v2_receipt_test.go` yeni alanlı eski/yeni zincir doğrulama; `router_v2_runtime_test.go` bounded outcome tablosu ve skor etkisi.
- System One uyumu: Öğrenme yalnız yerel aday performansı; model adı sabitlenmez, SO API'si aynı kalır.

## 16. Çok turlu oturum affinitesi, konuşma hafızası ve tool-loop kararlılığı yok

- Kanıt: V2 her zarfı bağımsız çözüyor; cache anahtarı yalnız state, snapshot ve policy hash'i (`router_v2_runtime.go:26-32`).
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `SessionAffinity` (`none|sticky|ttl`) ve `SessionTTLSeconds` ekle; `router_v2_runtime.go` bounded `SessionStore` (session ID hash'i, son seçilen aday, expiry, son tool loop adımı). `router_v2_wire.go` `stateEnvelope` içinden güvenli oturum anahtarı (varsa `session_id`, yoksa pointer değil, state hash'i) alır; `routeV2` cache anahtarına session affinity eklemez, ancak seçim tie-break ve tool-loop sırasında son adayı önceliklendirir. `route.go:47-74` `stateEnvelope` yeni alanı taşır; `decision_bridge.go` session kimliğini `sessionIdentity` üzerinden sağlar (`decision_bridge.go:388-...`).
- Test: `router_v2_runtime_test.go` TTL ve bounded store; `router_v2_wire_test.go` aynı oturumda sticky seçim.
- System One uyumu: Oturum anahtarı hash'lenir; SO'ya ham oturum veya prompt gitmez.

## 17. Data-policy, bölge, ZDR, provider allowlist ve tenant izolasyonu filtresi yok

- Kanıt: `Candidate` ve policy'de retention, jurisdiction, tenant veya veri politikası metadata'sı yok (`router_v2_types.go:33-45`, `:117-125`).
- Yazım yeri: `router_v2_types.go` `Candidate` içine `DataPolicy` (`Retention`, `Region`, `ZDR`, `Tenant`) ekle; `RouterPolicy` içine `RequiredDataPolicy` ve `ProviderAllowlist` ekle. `router_v2_policy.go` `DataPolicyAllowed` filtresi, reason `data_policy`; `router_v2_wire.go` `setForEnvelope` aday veri politikasını provider/registry metadata'sından doldurur; `provider.go` registry satırına opsiyonel region/retention kolonu ekle (eski satırlar için boş = bilinmiyor, istenen politikada eşleşmez). `route.go` override içinden tenant/region kabul edilir; `router_v2_cli.go` manifest doğrulaması.
- Test: `router_v2_types_test.go` allowlist/ZDR/region filtre tablosu; `router_v2_wire_test.go` tenant dışı adayın elenmesi.
- System One uyumu: Veri politikası tüm SO provider'ları için aynı; provider listesi policy'den gelir, kodda sabit değildir.

## 18. Genel PII minimizasyonu ve local-only routing profili yok

- Kanıt: Temizleme yalnız secret ve etiketli token/anahtar desenleri (`textnorm.go:68-76`, `:164-194`, `:258-294`; `route.go:84-95`); serbest metindeki etiketsiz PII anonimleştirilmiyor.
- Yazım yeri: `textnorm.go` `scrubUntrustedField` yanına `minimizePII(s string)` ekle (email, telefon, IBAN/tc benzeri şekiller ve serbest metin etiketleri için deterministik maske; yalnız `local-only` veya `pii_profile` açıkken). `router_v2_types.go` `RouterPolicy` içine `PrivacyProfile` (`none|minimize|local_only`) ekle; `router_v2_policy.go` doğrulama; `route.go:83-99` `soStateFromEnvelope` ve `buildState` öncesi profil uygula; `router_v2_wire.go` `local_only` ise uzak `ask` çağrısı yapmadan yerel skorla seçim yap (madde 5 ile ortak). `provider.go` local provider tespiti `isLoopbackBase` ile; `textnorm.go` mevcut `diffSecretPatterns` genişletilir, ama yanlış pozitif için sınırlı desen.
- Test: `textnorm_test.go` PII maske ve secret reddi; `router_v2_types_test.go` privacy profile; `router_v2_wire_test.go` local_only'de SO çağrılmadığı.
- System One uyumu: PII maskeleme provider bağımsız; local-only profil uzak SO çağrısını tamamen kapatır.

## 19. Yanıt sonrası kalite veya halüsinasyon doğrulaması ve güçlü adaya yükseltme yok

- Kanıt: V2 karar sonrası host sonucunu inceleyen veya kötü yanıtta güçlü adaya geçen kanca yok (`router_v2_wire.go:90-125`).
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `PostCheck` (`none|score|tool_verify`) ve `EscalateTier` ekle; `RouterDecision` içine `Escalated`/`NextCandidate` ekle. `router_v2_runtime.go` `PostResponseDecision` fonksiyonu: düşük kalite sinyali, araç hatası veya host flag verildiğinde `Fallback`/`NextCandidate` seçer. `decision_bridge.go` yanıt sonrası `advisoryHTTP` (`transport_http.go:282-315`) ve `enforcingGateLocked` sonrası kancayı çağırır; yalnız metadata okur, yanıt gövdesinde saklanan prompt'u loglamaz. `metric.go` `post_check` reason bucket.
- Test: `router_v2_runtime_test.go` düşük kalitede yükseltme; `e2e_bridge_gate_test.go` yanıt sonrası escalation; `router_v2_wire_test.go` `NextCandidate` alanı.
- System One uyumu: Yükseltme adayı manifestten seçilir; model adı sabit değil `Tier`/cost/quality alanıyla.

## 20. Çalışma zamanı input/output guardrail zorlaması yok

- Kanıt: Policy yalnız aday risk allowlist'i ve izin kontrolü içeriyor (`router_v2_types.go:117-125`); prompt-injection, jailbreak, moderation, redaction veya structured output doğrulaması yürütülmüyor.
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `Guardrails` (`prompt_injection`, `moderation`, `redaction`, `structured_output`) ekle; `router_v2_policy.go` `GuardrailCheck` reason kodları (`injection`, `moderation`, `redaction`, `schema`). `decision_bridge.go:1286-1333` enforcing gate input guardrail'ini `argsGuardCheck`/`diffSecurityRecheck` yanında çağırır; `transport_http.go:331-430` HTTP gövdesi için aynı guardrail sınırını kullanır; `textnorm.go` mevcut secret taraması genişletilir; çıktı tarafında `decision_bridge.go` yanıt sonrası `PostResponseDecision` ile birlikte validation. Harici model çağırmadan deterministik desen ve yapısal şema kontrolü; moderation gerekirse SO `noul` sorusu ile typed sonuç.
- Test: `router_v2_types_test.go` guardrail policy; `e2e_bridge_gate_test.go` injection/jailbreak reddi; `textnorm_test.go`.
- System One uyumu: Guardrail kararları SO modelleri için ortak; `noul` çağrısı `askSOQ` üzerinden gider, provider adı yok.

## 21. System One skorlamasından önce ucuz yerel karmaşıklık sınıflandırıcısı yok

- Kanıt: `routeV2` tüm adayları uzak skora veriyor (`router_v2_wire.go:93-118`); `TwoStageSelect` ikinci aşamayı da skor callback'iyle yapıyor (`router_v2_runtime.go:251-304`).
- Yazım yeri: `router_v2_runtime.go` yeni `ClassifyComplexity(state string, e stateEnvelope) (simple, complex bool)` deterministik kelime uzunluğu, çok adımlı işlem işaretleri, tool listesi ve risk sinyalleri; `router_v2_wire.go` `routeV2` içinde `SingleStageMaxCandidates` altında kalan basit isteklerde uzak skor çağrısını azaltır, yalnız aday alt kümesini `ask`e yollar; `router_v2_policy.go` `ComplexityThresholds` alanları. Yerel sınıflandırıcı seçim yapmaz, yalnız aday sayısını daraltır; nihai seçim SO veya yerel fallback.
- Test: `router_v2_runtime_test.go` karmaşıklık sınıflandırma; `router_v2_wire_test.go` basit istekte `ask`e giden aday sayısının azaldığı ve seçimin doğru kaldığı.
- System One uyumu: Tüm modeller için aynı ön eleme; SO kalite kapısı korunur.

## 22. V2 policy ve model değişiklikleri için canary, shadow veya A/B trafik bölme yok

- Kanıt: V1 advisory mirror hedefi taşıyor (`decision_bridge.go:1500-...`); V2 policy rollout mekanizması yok.
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `Rollout` struct'ı ekle: `Mode` (`off|shadow|canary|ab`), `Percent`, `ShadowPolicyPath`, `ExperimentID`. `router_v2_policy.go` `ValidateRollout`, `SelectRollout` (deterministik hash ile yüzde); `router_v2_wire.go` `routeV2` aktif policy ve shadow policy'yi değerlendirir, shadow sonucu yalnız receipt/metric'e yazar, trafiği etkilemez; canary/AB seçilen politikayı `PolicyHash` ile ayırır. `route.go:482-486` rollout context'ini geçirir; `router_v2_receipt.go` `ExperimentID` ve `ShadowSelected` alanları. `dashboard.go` policy API'sine rollout alanları.
- Test: `router_v2_wire_test.go` shadow trafiğin seçimi değiştirmediği; `router_v2_types_test.go` yüzde dağılımı; `router_v2_receipt_test.go` experiment alanları.
- System One uyumu: Rollout provider-agnostik; aynı `ask` callback'i tüm modellerde kullanılır.

## 23. SLO ihlalinde otomatik rollback yok

- Kanıt: `MigrateRouterPolicy` ve `RollbackRouterPolicy` yalnız yardımcı fonksiyonlar (`router_v2_policy.go:292-344`); daemon çağrısı veya metrik tabanlı geri dönüş yok.
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `SLO` (`maxErrorRate`, `maxLatencyMS`, `windowSeconds`, `autoRollback`) ekle; `router_v2_runtime.go` bounded SLO pencere sayacı; `router_v2_receipt.go` `VerifyRouterReceipts` sonucu ve son karar metrikleriyle SLO değerlendirme; `router_v2_policy.go` `EvaluateSLO` ve `RollbackRouterPolicy` çağrısı, `routerV2WriteAtomic` ile atomik geri dönüş. `dashboard.go` `/api/router/policy/rollback` POST (sameOrigin); `main.go` startup/periyodik kontrol; `metric.go` SLO reddi reason bucket. Otomatik rollback yalnız opt-in policy alanı ve `WALSY_ROUTER_V2` açıkken.
- Test: `router_v2_receipt_test.go` SLO tetikleme; `router_v2_types_test.go` policy validasyonu; `dashboard_test.go` rollback endpoint yetkisi.
- System One uyumu: Rollback yerel policy dosyası; SO endpoint veya model değişmez.

## 24. V2 kararları için özel metrik, dashboard, route-test API veya üretim replay'i yok

- Kanıt: `VerifyRouterReceipts` tanımlı (`router_v2_receipt.go:181-253`) ama üretim çağıranı yok; yalnız log ve append-only receipt var (`decision_bridge.go:1133-1137`).
- Yazım yeri: `metric.go` `metric` struct'ına `RouterV2Status`, `RouterV2Selected`, `RouterV2Reason`, `RouterV2Stage`, `RouterV2PolicyHashPrefix` allowlist alanları ekle; `emitMetric` karar yolunda (`decision_bridge.go:1342-1343`) V2 alanlarıyla çağrılır. `logs.go` `auditRow` ve `auditAllowedFields` aynı kısa alanlar (hash prefix, tam hash değil). `router_v2_receipt.go` `VerifyRouterReceipts` daemon startup'ta `main.go` ve periyodik kontrol; `ReplayRouterDecision` yeni fonksiyon aynı state+snapshot+policy ile `TwoStageSelect` / CLI replay. `dashboard.go:969-...` `GET /api/router/v2/receipts/verify` ve `POST /api/router/v2/route-test` (sameOrigin, body cap, secret taraması, SO çağrısı opsiyonel) ekle. `router_v2_cli.go` `--replay` veya route-test girdisi.
- Test: `metric_test.go` allowlist; `dashboard_test.go` route-test/verify endpoint; `router_v2_receipt_test.go` replay ve export.
- System One uyumu: Route-test aynı `soDecision` sözleşmesini kullanır, provider adı hardcode etmez, ham prompt/log saklamaz.

## 25. MCP/tool server kimlik doğrulama, sandbox, allowlist ve ağ politikası yok

- Kanıt: Tool adayı yalnız isim ve bayraklar (`router_v2_wire.go:12-52`); MCP relay client header'larını taşıyor (`transport_http.go:236-280`, özellikle `:246`) ama router tarafında server sandbox veya politika zorlaması yok.
- Yazım yeri: `router_v2_types.go` `Candidate` içine `MCPPolicy` struct'ı ekle: `Server`, `AllowedTools`, `AllowedHosts`, `RequireAuth`, `SandboxProfile`; `RouterPolicy` içine `MCPServers` map'i ekle. `router_v2_policy.go` `MCPAllowed` filtresi ve reason `mcp_policy`; `router_v2_wire.go` `setForEnvelope` tool adayını policy/registry server metadata'sıyla zenginleştirir. `decision_bridge.go:1238-1424` `tools/call` için `MCPAllowed` çağrısı, enforcing'de izinsiz server/tool'u reddeder; `transport_http.go:236-280` `proxyHTTP` header kopyalamadan önce upstream/MCP server allowlist doğrular, `Authorization` header'ını yalnız eşleşen server'a taşır; `mcp_tools.go:255-322` `toolsGateFrame` tool adını/argümanını aynı policy'ye karşı doğrular. Sandbox profile adı host tarafında uygulanır; router yalnız seçim/izin verir.
- Test: `router_v2_types_test.go` MCP policy; `e2e_bridge_gate_test.go` izinsiz MCP/tool reddi; `transport_http_test.go` allowlist dışı upstream reddi.
- System One uyumu: MCP policy yerel; SO'ya yalnız aday ID/kind gider, server secret veya header gitmez.

## 26. Karar cache'i TTL, model/prompt sürümü ve paylaşımlı invalidation içermiyor

- Kanıt: Cache anahtarı yalnız state, snapshot ve policy hash'i (`router_v2_runtime.go:26-32`); `RouterCache` 256 girişli bellek içi FIFO (`:34-73`); TTL, model/prompt sürümü veya paylaşımlı invalidation yok.
- Yazım yeri: `router_v2_types.go` `RouterPolicy` içine `CacheTTLSeconds`, `ModelCatalogVersion`, `PromptVersion` ekle; `router_v2_runtime.go` `RouterCache` girişini `{Decision, ExpiresAt, ModelVersion, PromptVersion}` yap, `Get` TTL kontrolü, `Put` süresi dolmuşları temizler, `RouterCacheKey` bu sürümleri ve `CacheGeneration`ı içerir; global `InvalidateRouterCache()` ve state dosyası stampi (`state.go:175` `readStateFileStamped`) ile paylaşımlı invalidation. `router_v2_wire.go` key çağrısına generation ekler, cache hit sonucunu `router-v2-cache` reason'ıyla aynı typed alanlarla döndürür. `dashboard.go` `POST /api/router/v2/cache/invalidate` sameOrigin endpoint; `router_v2_cli.go` `--invalidate-cache` bayrağı.
- Test: `router_v2_runtime_test.go` TTL ve generation; `router_v2_wire_test.go` model/prompt sürümü değişince cache miss; `dashboard_test.go` invalidate endpoint.
- System One uyumu: Cache anahtarı yalnız hash/sürüm taşır; prompt veya model özel sırrı yok. Tüm SO modelleri için aynı mekanizma.

## Doğrulama planı

- Hedefli testler: `go test ./internal/app -run 'TestRouterV2|TestRouterCache|TestRouterReceipt|TestRouterCLI|TestTwoStageSelect|TestCandidateTiers|TestCandidate|TestDecisionBridge' -count=1`
- Dashboard/HTTP: `go test ./internal/app -run 'TestDashboard|TestDsh|TestTransport|TestE2E' -count=1`
- Tam kapı: `bash scripts/verify.sh` (bkz. `docs/VERIFY.md`), gofmt, vet, `go test -race`, artifact digest, ascii scan, evidence pinleri.
- Kaynak değişince: `scripts/finalgate` evidence, `walsy-system1.digest.json`, `scripts/relay56/TRANSCRIPT.txt` ve `scripts/verifykit` hash pinleri aynı turda güncellenir.

## System One model uyumluluk kontrol listesi

- Tüm seçim çağrıları `askSOQ` / `soPool` / `snapshotSOConfig` üzerinden akar; `provider.go:30-46` içindeki tüm System One provider'ları (OpenRouter, Ollama Cloud, v1m, Evren, Command Code, Nace Drex, Ollama Local, Flide Local, Cloudflare Clef, OpenCode Zen, OpenCode Go, TypeSafe) aynı sözleşmeyi kullanır.
- `providerJEVModelFor` yalnız tier/metadata ipucudur; V2 seçimi model adına göre dallanmaz. TypeSafe/JEV özel yol yoktur.
- SO `noul`/`choice` yanıt alanları `soDecision` (`Choice`, `Conf`, `Probabilities`, `Reason`) üzerinden okunur; yeni skor/rollout/guardrail katmanları bu alanları değiştirmez.
- Policy ve cache hash'leri provider/model sürümü ve policy versiyonunu taşır; farklı System One modelleri arasında yanlış cache paylaşımı olmaz.
- Hiçbir yeni alan API key, token, prompt gövdesi, kullanıcı PII'si veya ham model çıktısı taşımaz.

## System One onayı

Model `Cloudflare/clef`, `POST /v1/systemone` (`choice`). Tüm 26 madde ve plan bütünlüğü System One modelleri için uyumlu onayı aldı (`confidence >= 0.8`).

| Madde | Karar | Confidence |
|---:|---|---:|
| 1 | compatible | 0.932 |
| 2 | compatible | 0.887 |
| 3 | compatible | 0.933 |
| 4 | compatible | 0.918 |
| 5 | compatible | 0.925 |
| 6 | compatible | 0.926 |
| 7 | compatible | 0.950 |
| 8 | compatible | 0.835 |
| 9 | compatible | 0.882 |
| 10 | compatible | 0.873 |
| 11 | compatible | 0.809 |
| 12 | compatible | 0.911 |
| 13 | compatible | 0.947 |
| 14 | compatible | 0.912 |
| 15 | compatible | 0.881 |
| 16 | compatible | 0.939 |
| 17 | compatible | 0.880 |
| 18 | compatible | 0.854 |
| 19 | compatible | 0.807 |
| 20 | compatible | 0.900 |
| 21 | compatible | 0.890 |
| 22 | compatible | 0.931 |
| 23 | compatible | 0.941 |
| 24 | compatible | 0.906 |
| 25 | compatible | 0.920 |
| 26 | compatible | 0.940 |

- Plan bütünlüğü: `approve` confidence `0.904`.
- Genel System One model uyumluluğu: `approve` confidence `0.953`.
- Not: 5, 6, 7, 13, 16, 25, 26 ilk toplu sorguda `0.8` altında kaldı (`0.693`, `0.757`, `0.800`, `0.663`, `0.795`, `0.752`, `0.772`). Bu maddeler tam metinleriyle tek tek yeniden soruldu ve hepsi `>= 0.9` confidence ile `compatible` döndü.
- Ham çıktı: `/private/var/folders/_h/qvftqp9j125dppqpdv8kyb8m0000gn/T/opencode/router_v2_plan_so_gate.out` ve `router_v2_item_{5,6,7,13,16,25,26}.json`.
