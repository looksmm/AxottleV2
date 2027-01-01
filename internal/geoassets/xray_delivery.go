package geoassets

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/pointjson"
	"github.com/looksmm/AxottleV2/internal/flowprobe"
	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

func activeSubscriber(user object, now time.Time) bool {
	if user["status"] != "ACTIVE" {
		return false
	}
	if raw, ok := user["expireAt"]; ok && raw != nil {
		expiry, _ := raw.(string)
		until, err := time.Parse(time.RFC3339, expiry)
		return err == nil && until.After(now)
	}
	return true
}

// Inspect the same response already requested by the operator's verification.
// Neither the subscription URL nor the source document is stored or returned.
func (p remotePanel) checkIssuedProfiles(ctx context.Context, out *probeResult, user object, inline bool, headers http.Header, data []byte) {
	fail := func(code, detail string) {
		out.Matched = false
		out.Detail = detail
		out.Delivery = &flowprobe.Delivery{Issue: code}
	}
	if !activeSubscriber(user, time.Now()) {
		fail("account", "Для проверки выдачи выберите активного тестового пользователя.")
		return
	}
	if inline {
		for k, values := range headers {
			if strings.EqualFold(k, "routing") || strings.EqualFold(k, "autorouting") || assetReference(strings.Join(values, " ")) || CheckClientSelectors(values) != nil {
				fail("geo_header", "В заголовках остался внешний маршрут или ссылка на геобазу.")
				return
			}
		}
	}
	profiles, err := xraycfg.ReadProfiles(data)
	if err != nil {
		fail("format", "Сервер не вернул полный список профилей Xray JSON. Проверьте формат и ограничения устройств.")
		return
	}
	for _, doc := range profiles {
		if inline && (CheckClientSelectors(doc) != nil || assetReference(doc)) {
			fail("geo_file", "В одном из профилей найдена зависимость от внешней геобазы.")
			return
		}
		if !xraycfg.HasDirectRules(doc) {
			fail("routing", "В одном из профилей нет управляемых правил Direct.")
			return
		}
	}
	id, _ := user["vlessUuid"].(string)
	report := flowprobe.InspectDelivery(ctx, id, profiles, pointjson.ReadOnly(p.base, p.token))
	out.Delivery = &report
	out.Matched = report.OK()
	switch {
	case !out.Matched:
		out.Detail = "Не удалось подтвердить все параметры выдачи. Сверьте отличия с Host, входами и шаблонами."
	case report.Legacy > 0:
		// The modern form is a separate, local copy. Do not label the
		// response itself as modern and do not send the copy to the panel.
		_, n, err := xraycfg.FlatSubscription(data)
		ready := err == nil && n == report.Legacy
		report.FlatCopy = &ready
		out.Detail = "Параметры маршрутов совпадают. В выдаче остались вложенные настройки выходов, несовместимые с новыми версиями Xray."
	default:
		out.Detail = fmt.Sprintf("Проверено профилей — %d, маршрутов — %d. Параметры совпадают с Remnawave.", len(profiles), report.Checked)
	}
}

func assetReference(v any) bool {
	switch x := v.(type) {
	case string:
		lower := strings.ToLower(x)
		return strings.Contains(lower, "geosite.dat") || strings.Contains(lower, "geoip.dat")
	case []any:
		for _, item := range x {
			if assetReference(item) {
				return true
			}
		}
	case object:
		for key, item := range x {
			if assetReference(key) || assetReference(item) {
				return true
			}
		}
	}
	return false
}
