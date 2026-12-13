package franchise

import (
	"context"
	"errors"
	"fmt"
)

// Only ever patch a squad returned by our own successful create. Persist
// each acknowledged UUID independently so a retry can resume after a failed
// binding. Never claim an existing object by looking at its name.
func (s Service) setup(ctx context.Context, r remote, id, conn string) (string, error) {
	var page, squad string
	name := "FR_" + hash(id + "/" + conn)[:14]
	e := s.DB.QueryRowContext(ctx, `INSERT INTO franchise_setup(service,connection) VALUES($1,$2)
 ON CONFLICT(service,connection) DO UPDATE SET service=$1 RETURNING page,squad`, id, conn).Scan(&page, &squad)
	if e != nil {
		return "", ErrUnavailable
	}
	persist := func() error {
		_, e := s.DB.ExecContext(ctx, `UPDATE franchise_setup SET page=$3,squad=$4 WHERE service=$1 AND connection=$2`, id, conn, page, squad)
		if e != nil {
			return ErrUnavailable
		}
		return nil
	}
	uncertain := fmt.Errorf("Не удалось подтвердить создание %s. Проверьте объекты с этим именем в Remnawave перед повтором.", name)
	var pages struct{ Configs []Option }
	if r.call(ctx, "GET", "/subscription-page-configs", nil, &pages) != nil || pages.Configs == nil {
		return "", errRemote
	}
	catalog, e := r.catalog(ctx)
	if e != nil {
		return "", e
	}
	var pageFound bool
	for _, p := range pages.Configs {
		if page != "" && p.ID == page {
			pageFound = true
		}
		if p.Name == name && p.ID != page {
			return "", uncertain
		}
	}
	for _, v := range catalog.External {
		if v.Name == name && v.ID != squad {
			return "", uncertain
		}
	}
	if page == "" {
		var p Option
		if r.call(ctx, "POST", "/subscription-page-configs", obj{"name": name}, &p) != nil || p.Name != name || !uuidRE.MatchString(p.ID) {
			return "", uncertain
		}
		page = p.ID
		if e = persist(); e != nil {
			return "", e
		}
	} else if !pageFound {
		return "", errors.New("Созданная страница удалена. Выберите сквад вручную.")
	}
	if squad == "" {
		var v Option
		if r.call(ctx, "POST", "/external-squads", obj{"name": name}, &v) != nil || v.Name != name || !uuidRE.MatchString(v.ID) {
			return "", uncertain
		}
		squad = v.ID
		if e = persist(); e != nil {
			return "", e
		}
	} else {
		found := false
		for _, v := range catalog.External {
			if v.ID != squad {
				continue
			}
			if v.Page == page {
				return squad, nil
			}
			if v.Page != "" || v.Name != name {
				return "", errors.New("Внешний сквад изменён вручную. Проверьте его и выберите из списка.")
			}
			found = true
		}
		if !found {
			return "", errors.New("Созданный сквад недоступен. Выберите сквад вручную.")
		}
	}
	var result Option
	_ = r.call(ctx, "PATCH", "/external-squads", obj{"uuid": squad, "subpageConfigUuid": page}, &result)
	catalog, e = r.catalog(ctx)
	if e == nil {
		for _, v := range catalog.External {
			if v.ID == squad && v.Page == page {
				return squad, nil
			}
		}
	}
	return "", fmt.Errorf("Привязка страницы %s пока не подтверждена. Повторите создание, чтобы продолжить с сохранённого шага.", name)
}
