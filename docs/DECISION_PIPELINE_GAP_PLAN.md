# Karar Hattı Eksik Kapatma Planı

Grepika haritası: 23 madde → **14 PASS, 9 PARTIAL, 0 MISSING**.

System One onayı:
- İlk plan: `approve`, güven 0.896
- Kapsam denetimi (9/9 PARTIAL, kanıt satırlarıyla): `approve`, güven 0.875

Eşik 0.8. (Ara denetim 0.729 ile kararsız kaldı; plan kanıt satırlarıyla güçlendirilip yeniden onaylandı.)

## PARTIAL maddeler

| # | Madde | Eksik |
|---|---|---|
| 2 | MCP şema/yetki | `RequireAuth` üretimde okunmuyor; şema hash'i yalnız araç adından |
| 4 | Politika/mod | `SelectRollout` çağıranı yok, shadow karar kaydı yok |
| 11 | Gerekçe kodu | Cache'lenen admitte `Reason: "margin=1"` sabit |
| 15 | Bütçe | Token/maliyet muhasebesi yok (çağrı sayısı + gecikme var) |
| 16 | Sürüm etiketi | Politika sürümü metrik etiketinde/receipt'te yok |
| 17 | İzlenebilirlik | Trace/span ID yok, yalnız FrameID |
| 21 | Override denetimi | Override değerleri denetim satırına yazılmıyor; ölü yardımcılar var |
| 22 | Kısmi hata/sağlık | `degraded` bayrağı hiç temizlenmiyor; `so_health` yalnız SO breaker'ı |
| 23 | İhtiyaca göre çağrılma | Maskeleme yalnız mirror yolunda; üretim kararı replay'i yok; DELETE oturum kancası yok |

## Plan (S1 onaylı, sırayla)

Her adım sonunda kanıt satırı zorunlu: PASS, ancak kanıt geçince işaretlenir.

1. **item2** `proxyHTTP` ve stdio yolunda `server.RequireAuth` true iken `Authorization` yoksa `mcp_policy` ile reddet. Şema hash'ini `inputSchema` digest'inden üret ya da ad-tabanlı hash'i `shortcut:` yorumuyla belgele. `tools/call` argümanlarını `inputSchema`'ya göre reddet ya da kapsam dışını `shortcut:` yorumuyla belgele.
   Kanıt: `RequireAuth:true` + auth yok testi reddi doğrular; şema hash testi.
2. **item4** `SelectRollout`'u bağla: shadow modda karar kaydedilir, aksiyon uygulanmaz.
   Kanıt: shadow e2e testi kararın kaydedildiğini ve aksiyonun uygulanmadığını gösterir.
3. **item11** Cache'lenen admitte sabit `Reason: "margin=1"` yerine gerçek sebep. Dağınık V1 sebep kodlarını tek tabloda topla ya da dağınıklığı belgele.
   Kanıt: cache hit admitte sebep gerçek değeri taşır (test).
4. **item15** SO usage yanıtından token muhasebesini mevcut çağrı+gecikme bütçesine ekle.
   Kanıt: usage'lı bir SO yanıtından sonra token sayacı artar (test).
5. **item16** Politika sürümünü metrik etiketine ve receipt'e ekle.
   Kanıt: metrik etiketi ve receipt alanı dolu (test).
6. **item17** Receipt ve audit satırlarına trace/span ID ekle.
   Kanıt: aynı istekte receipt ve audit aynı trace ID (test).
7. **item21** Uygulanan override değerleri için denetim satırı yaz; `ApplyRouterOverride`/`RestrictCandidates` ölü ise sil, değilse bağla.
   Kanıt: override'lı istek audit'te değerleriyle görünür (test).
8. **item22** Breaker kapandığında `degraded` temizle; `/api/health`'te provider/combo/MCP upstream sağlığını birleştir; degraded iken readiness sinyali ver (`ok:false` ya da 503); `docs/plan.md` stateless iddiasını düzelt.
   Kanıt: degraded açık→kapalı geçişi test edilir; `/api/health` degraded iken ok:false döner.
9. **item23** Maskelemeyi her relay edilen frame'e uygula (mirror dışında da); receipt→replay yükleyicisi; MCP DELETE oturum kancası; eksik testler (geçersiz `Mcp-Session-Id` başlığı, transport timeout alanları, KeyRef expiry, `local_fallback` e2e).
   Kanıt: yeni testler yeşil; relay edilen frame'de secret maskeli.

PASS maddeler değişmez. Tüm iş `walsy-fix14-loop` içinde kalır.

## PASS notları (plan kapsamı dışı, belgelenir)

- **item1** Path guard yok (her path 200). Geçersiz `Mcp-Session-Id` başlığı testi adım 9'da.
- **item3** MCP DELETE oturum kancası yok; adım 9'da.
- **item6** `GuardrailCheck` üretimde çağrılmıyor, parçaları bağlı; mevcut davranış belgelenir.
- **item13** Otomatik upstream retry döngüsü tasarım gereği yok (bütçe + tek sınırlı reask).
- **item19** Receipt zincirinden otomatik replay yükleyicisi adım 9'da.
- **item20** HTTP `Idempotency-Key` başlığı tasarım gereği yok.
- **item23** Guardrail yalnız enforcing modda reddeder (tasarım), tie-break dağılım yoksa legacy güvene düşer (`MarginKnown`); ikisi de belgelenir.

