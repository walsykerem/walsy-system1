# SO/jev Router Yüzey Kontrol Listesi (fix14)

- [ ] 1. Yeni kullanıcı turu ve efor seçimi (system one router)
- [ ] 2. Yükseltme-only güvenlik kapısı (system one router)
- [ ] 3. Niyet sapması kontrolü (system one router)
- [ ] 4. Shadow ve telemetri karşılaştırması (system one router)
- [ ] 5. İç araç döngüsündeki her mikro adım (system one router bypass)
- [ ] 6. Sabitlenmiş model ve gizli tarama öncesi (system one router bypass)
- [ ] 7. Çakışan çift proxy ve belirsiz öncelik (system one router / jev router çakışması)
- [ ] 8. Timeout ve düşük güven anı (system one router fallback)

## Durum (fix14 @ 014c860)

| # | Yüzey | Verdict | Özet |
|---|---|---|---|
| 1 | Tur + efor | PARTIAL | `reasoning.effort` item'ı tanımlı ama turdan seçilmiyor, `large` aksiyonu uygulanmıyor, testi yok |
| 2 | Yükseltme-only güvenlik kapısı | MISSING | Adı geçen bir implementasyon, sembol, alan ya da test yok; yalnız checklist maddesi. Kapı SO yanıtı çevresinde (`SelectWithFallback` öncesi) ve `enforcingGateLocked` verdict'i çevresinde olmalı, yalnız daraltmalı |
| 3 | Niyet sapması | PARTIAL | `PostCheckDecision` seçilen adayı gerekçeyle karşılaştırır, kullanıcının ilk niyetiyle değil; ayrı drift dedektörü yok |
| 4 | Shadow + telemetri | PARTIAL | Shadow seçimi audit + receipt'e yazılır (`router_v2_wire.go:261-280`, `router_v2_receipt.go:174`); agree/diff metriği yok, `preflightCalibration` ring'inin okuyucusu yok, farklı policy shadow testi yok |
| 5 | Araç döngüsü mikro adımları | PARTIAL | Bypass kasıtlı ve dokümante (`route.go:453-475` inScope yalnız initialize/tools/call, `decision_bridge.go:960` layer0-scope, `1462-1468` enforcing dalı); enforcing modda tools/list, system1_status, system1_audit için SO POST sayacı testi yok, sunucu→istemci çerçeveleri için sayaç testi yok |
| 6 | Sabit model + gizli tarama | PARTIAL | `GuardrailModeration` (`decision_bridge.go:1485`) pin (`1499-1507`) ve `argsGuardCheck` (`1520`) öncesinde; moderation açık policy'de ham istek SO'ya gidebilir, sıra testi yok. `DefaultRouterPolicy` Guardrails'ında Moderation yok |
| 7 | Çift proxy / öncelik | PARTIAL | V2 önceliğini uçtan uca sabitleyen test yok; `router_v2_wire.go:185-200` shadow false dönüşü V1 `askSO:643` ile ikinci SO yolunu açar; `docs/SYSTEM_ONE_ROUTER_SKILL.md:8` ve `docs/ROUTER_V2_PRODUCTION_PLAN.md:6` kodla çelişir |
| 8 | Timeout / düşük güven | PARTIAL | Fail-open kasıtlı ve dokümante (`route.go:680-685`, `731-742`; `decision_bridge.go:1674-1675`); V2 SO kesintisi `local_fallback` ile enforcing reddini atlıyor (`route.go:594-598`, `router_v2_runtime.go:601`, `router_v2_guards.go:55-61`) ve `AGENT_CONTRACT` kesinti için fail-closed diyor; timeout→`local_fallback` e2e, `below_min_confidence` ve kesinti sapması testleri yok |

