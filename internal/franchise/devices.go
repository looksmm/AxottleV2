package franchise

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

type hwRecord struct {
	HWID, Platform, DeviceModel, OSVersion string
	UserID                                 int64
}

func (d hwRecord) token(a account) string { return hash(a.ShortUUID + "/" + d.HWID) }

func (d hwRecord) label() string {
	name := strings.Join(strings.FieldsFunc(d.DeviceModel+" "+d.Platform+" "+d.OSVersion, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf)
	}), " ")
	if name == "" {
		return "Устройство"
	}
	if runes := []rune(name); len(runes) > 48 {
		return string(runes[:47]) + "…"
	}
	return name
}

func (r remote) devices(ctx context.Context, a account) ([]hwRecord, error) {
	var data struct {
		Devices []hwRecord
		Total   *int
	}
	if e := r.call(ctx, "GET", fmt.Sprintf("/hwid/devices/%d", a.ID), nil, &data); e != nil {
		return nil, e
	}
	if data.Total == nil || *data.Total != len(data.Devices) || data.Devices == nil {
		return nil, errRemote
	}
	seen := make(map[string]bool, len(data.Devices))
	for _, d := range data.Devices {
		if d.UserID != a.ID || d.HWID == "" || seen[d.HWID] {
			return nil, errRemote
		}
		seen[d.HWID] = true
	}
	return data.Devices, nil
}

func (r remote) removeDevice(ctx context.Context, a account, current, device string) error {
	if !usable(a) || current != hash(a.ShortUUID) {
		return ErrAccess
	}
	list, e := r.devices(ctx, a)
	if e != nil {
		return e
	}
	for _, d := range list {
		if d.token(a) != device {
			continue
		}
		if e = r.call(ctx, "POST", "/hwid/devices/delete", obj{"userId": a.ID, "hwid": d.HWID}, nil); e != nil {
			return e
		}
		after, e := r.devices(ctx, a)
		if e != nil {
			return e
		}
		for _, v := range after {
			if v.HWID == d.HWID {
				return errRemote
			}
		}
		return nil
	}
	return ErrAccess
}

func (r remote) rotateKey(ctx context.Context, id string, chat int64, slot string, c Config, a account, current string) (account, error) {
	if !usable(a) || current != hash(a.ShortUUID) {
		return account{}, ErrConflict
	}
	if e := r.call(ctx, "POST", fmt.Sprintf("/users/%d/actions/revoke", a.ID), obj{"revokeOnlyPasswords": false}, nil); e != nil {
		return account{}, e
	}
	changed, e := r.lookup(ctx, id, chat, slot, c)
	if e != nil || changed.ID != a.ID || changed.ShortUUID == a.ShortUUID || link(changed, c) == "" {
		return account{}, errRemote
	}
	return changed, nil
}

func deviceAction(action string) bool {
	switch kind, _, _ := strings.Cut(action, ":"); kind {
	case "devices", "device", "reissue", "confirm":
		return true
	}
	return false
}

// Resolve the Telegram user's current remote account on every click, including
// the final confirmation. No account IDs, HWIDs or subscription URLs in callbacks.
func (s Service) deviceReply(ctx context.Context, pid, id string, epoch, chat int64, c Config, action string) (reply, error) {
	kind, tail, _ := strings.Cut(action, ":")
	slot, arg, _ := strings.Cut(tail, ":")
	if !c.cabinet() || !deviceAction(action) || (slot != "main" && slot != "wl") {
		return reply{}, ErrAccess
	}
	var remoteID int64
	if e := s.DB.QueryRowContext(ctx, `SELECT a.remote_id FROM franchise_access a
 JOIN franchise_services f ON f.id=a.service
 JOIN franchise_clients c USING(service,chat)
 WHERE a.service=$1 AND a.chat=$2 AND NOT c.banned AND a.slot=$3
 AND f.project_id=$4 AND f.published=$5 AND f.running AND f.deletion IS NULL`, id, chat, slot, pid, epoch).Scan(&remoteID); e != nil {
		return reply{}, ErrAccess
	}
	r, e := s.remna(ctx, pid, c.Connection)
	if e != nil {
		return reply{}, e
	}
	a, e := r.lookup(ctx, id, chat, slot, c)
	if e != nil || a.ID != remoteID || !usable(a) {
		return reply{}, errRemote
	}
	title := "Основная подписка"
	if slot == "wl" {
		title = c.extraName()
	}
	back := []obj{c.key("Моя подписка", "account")}
	info := func(text string) reply { return keyboard(message(chat, title+"\n\n"+text), [][]obj{back}) }
	stale := func() reply {
		return info("Кнопка устарела. Откройте подписку заново.")
	}
	if kind == "confirm" {
		if len(arg) != 32 {
			return stale(), nil
		}
		var device string
		// Consume before the remote operation. A Telegram retry or a lost HTTP
		// response must never rotate a second key or delete a re-added device.
		e = s.DB.QueryRowContext(ctx, `DELETE FROM franchise_key_confirmations WHERE service=$1 AND chat=$2 AND slot=$3 AND epoch=$4 AND digest=$5 AND key_hash=$6 AND expires>now() RETURNING device_hash`, id, chat, slot, epoch, hash(arg), hash(a.ShortUUID)).Scan(&device)
		if errors.Is(e, sql.ErrNoRows) {
			return stale(), nil
		}
		if e != nil {
			return reply{}, e
		}
		if device == "" {
			updated, e := r.rotateKey(ctx, id, chat, slot, c, a, hash(a.ShortUUID))
			if e != nil {
				return info("Не удалось подтвердить замену. Проверьте текущую ссылку в «Моей подписке»."), nil
			}
			result := info("Ссылка и ключ заменены. Снова добавьте подписку в приложение на каждом устройстве.\n\n" + link(updated, c))
			result.Rows = [][]obj{{c.url("Открыть подписку", "open", link(updated, c))}, back}
			return result, nil
		}
		if e = r.removeDevice(ctx, a, hash(a.ShortUUID), device); e != nil {
			return info("Не удалось подтвердить удаление. Откройте список устройств заново."), nil
		}
		result := info("Устройство удалено. Если на нём осталась ссылка, оно может зарегистрироваться снова.")
		result.Rows = [][]obj{{c.key("Устройства", "devices:"+slot)}, back}
		return result, nil
	}
	if kind == "devices" {
		list, e := r.devices(ctx, a)
		if e != nil {
			return reply{}, e
		}
		page := 0
		if arg != "" {
			page, e = strconv.Atoi(arg)
			if e != nil || page < 0 || page > (len(list)-1)/6 {
				return stale(), nil
			}
		}
		_, e = s.DB.ExecContext(ctx, "DELETE FROM franchise_key_confirmations WHERE service=$1 AND chat=$2 AND slot=$3", id, chat, slot)
		if e != nil {
			return reply{}, e
		}
		summary := fmt.Sprintf("Устройств · %d", len(list))
		if a.HWIDDeviceLimit > 0 {
			summary += fmt.Sprintf(" из %d", a.HWIDDeviceLimit)
		}
		if len(list) > 0 {
			summary += "\nВыберите устройство, чтобы удалить его."
		} else {
			summary += "\nПока нет подключённых устройств."
		}
		rows := [][]obj{}
		for i := page * 6; i < min((page+1)*6, len(list)); i++ {
			d := list[i]
			rows = append(rows, []obj{c.key(fmt.Sprintf("%d. %s", i+1, d.label()), "device:"+slot+":"+d.token(a)[:32])})
		}
		nav := []obj{}
		if page > 0 {
			nav = append(nav, c.key("← Назад", "devices:"+slot+":"+strconv.Itoa(page-1)))
		}
		if (page+1)*6 < len(list) {
			nav = append(nav, c.key("Дальше →", "devices:"+slot+":"+strconv.Itoa(page+1)))
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
		return keyboard(message(chat, title+"\n\n"+summary), append(rows, back)), nil
	}
	device := ""
	cancel := "account"
	text := "Заменить ссылку и ключ?\nСтарая ссылка и старый ключ перестанут работать. Понадобится заново добавить подписку на всех устройствах."
	label := "Заменить ссылку и ключ"
	if kind == "device" {
		list, e := r.devices(ctx, a)
		if e != nil {
			return reply{}, e
		}
		for _, d := range list {
			if d.token(a)[:32] == arg {
				device = d.token(a)
				cancel = "devices:" + slot
				text = "Удалить «" + d.label() + "»?\nЕсли на устройстве осталась ссылка, оно может зарегистрироваться снова. При потере ссылки замените её."
				label = "Удалить устройство"
				break
			}
		}
		if device == "" {
			return stale(), nil
		}
	} else if arg != "" {
		return stale(), nil
	}
	nonce := uid()
	_, e = s.DB.ExecContext(ctx, `INSERT INTO franchise_key_confirmations(service,chat,slot,epoch,digest,key_hash,device_hash,expires)
 VALUES($1,$2,$3,$4,$5,$6,$7,now()+interval '5 minutes')
 ON CONFLICT(service,chat,slot) DO UPDATE SET epoch=excluded.epoch,digest=excluded.digest,key_hash=excluded.key_hash,device_hash=excluded.device_hash,expires=excluded.expires`, id, chat, slot, epoch, hash(nonce), hash(a.ShortUUID), device)
	if e != nil {
		return reply{}, e
	}
	return keyboard(message(chat, title+"\n\n"+text+"\nПодтверждение действует 5 минут."), [][]obj{{c.key(label, "confirm:"+slot+":"+nonce)}, {c.key("Отмена", cancel)}}), nil
}
