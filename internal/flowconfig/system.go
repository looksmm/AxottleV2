package flowconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// System is an access boundary. A matching remote name alone never grants
// Axottle ownership. Pin the UUID to a single connection and project.
const SystemSquad = "System"

func ReservedSquad(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return name == "system" || name == "axottle-health" || strings.HasPrefix(name, "axottle-cu-") && strings.HasSuffix(name, "-transit")
}

const systemSchema = `CREATE TABLE IF NOT EXISTS core_flow_system_squads(
 connection_id text PRIMARY KEY REFERENCES remnawave_connections(id) ON DELETE CASCADE,
 project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 squad_uuid text UNIQUE NOT NULL, created_at timestamptz NOT NULL DEFAULT now())`

type SystemMember struct {
	Flow     string
	Username string
	UserID   int64
	Inbounds []string
	Pending  []string
	Detached bool
}
type SystemRegistry struct {
	Project, Connection, Squad string
	Members                    map[string]SystemMember
}

func LoadSystem(ctx context.Context, db *sql.DB, project, connection string) (SystemRegistry, error) {
	s := SystemRegistry{Project: project, Connection: connection, Members: map[string]SystemMember{}}
	var installed bool
	if err := db.QueryRowContext(ctx, `select to_regclass('core_flow_system_squads') is not null`).Scan(&installed); err != nil || !installed {
		return s, err
	}
	err := db.QueryRowContext(ctx, `select squad_uuid from core_flow_system_squads where project_id=$1 and connection_id=$2`, project, connection).Scan(&s.Squad)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	rows, err := db.QueryContext(ctx, `select connection_unit_id,username,user_id,expected_usage_json->'system_inbounds', expected_usage_json->'pending_system_inbounds',
 not exists(select 1 from connection_bundles b where b.project_id=$3 and b.id=i.connection_unit_id and b.ownership='managed_by_flow_builder')
 from service_identities i where connection_id=$1 and internal_squad_uuid=$2 and internal_squad_name='System'
 and status='active' and identity_class='transport_service' and service_role='entry_to_transit' and protected_from_auto_actions`, connection, s.Squad, project)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	seen := map[int64]bool{}
	for rows.Next() {
		var m SystemMember
		var raw, pending []byte
		if e := rows.Scan(&m.Flow, &m.Username, &m.UserID, &raw, &pending, &m.Detached); e != nil {
			return s, e
		}
		if m.Flow == "" || m.UserID <= 0 || seen[m.UserID] || s.Members[m.Flow].Username != "" || json.Unmarshal(raw, &m.Inbounds) != nil || m.Inbounds == nil || pending != nil && json.Unmarshal(pending, &m.Pending) != nil {
			return s, errors.New("неоднозначная запись служебной учётной записи System")
		}
		seen[m.UserID] = true
		s.Members[m.Flow] = m
	}
	return s, rows.Err()
}

func BindSystem(ctx context.Context, db *sql.DB, project, connection, id string) error {
	if _, err := db.ExecContext(ctx, systemSchema); err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO core_flow_system_squads(project_id,connection_id,squad_uuid)
 SELECT project_id,id,$3 FROM remnawave_connections WHERE project_id=$1 AND id=$2
 ON CONFLICT(connection_id) DO NOTHING`, project, connection, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); n != 1 || err != nil {
		return errors.New("привязка System уже существует или проект изменился")
	}
	return nil
}

// Store only public control-plane identifiers. Keep historical metadata and
// the previous short subscription identifier of any existing identity.
func (s SystemRegistry) Record(ctx context.Context, db *sql.DB, m SystemMember) error {
	if s.Squad == "" || m.Username == "" || m.UserID <= 0 || m.Inbounds == nil {
		return errors.New("неполная запись System")
	}
	ids, err := json.Marshal(m.Inbounds)
	if err != nil {
		return err
	}
	pending, err := json.Marshal(m.Pending)
	if err != nil {
		return err
	}
	r, err := db.ExecContext(ctx, `INSERT INTO service_identities(id,connection_id,user_uuid,user_id,username,identity_class,service_role,
 connection_unit_id,internal_squad_uuid,internal_squad_name,protected_from_auto_actions,expected_usage_json,status)
 SELECT 'svcid_'||substr(md5($1||':'||$3::text),1,24),$1,$3::text,($3::text)::integer,$4,'transport_service','entry_to_transit',
 b.id,$2,'System',true,jsonb_strip_nulls(jsonb_build_object('system_inbounds',$5::jsonb,'aggregated_transport',true,'pending_system_inbounds',$8::jsonb)),'active'
 FROM connection_bundles b JOIN core_flow_system_squads s ON s.project_id=b.project_id AND s.connection_id=$1 AND s.squad_uuid=$2
 WHERE b.project_id=$6 AND b.id=$7 AND b.ownership='managed_by_flow_builder'
 ON CONFLICT(connection_id,user_uuid) DO UPDATE SET internal_squad_uuid=excluded.internal_squad_uuid,
 internal_squad_name='System',user_id=excluded.user_id,protected_from_auto_actions=true,updated_at=now(),
 expected_usage_json=(service_identities.expected_usage_json-'pending_system_inbounds')||excluded.expected_usage_json
 WHERE service_identities.username=excluded.username AND service_identities.connection_unit_id=excluded.connection_unit_id
 AND service_identities.service_role='entry_to_transit' AND service_identities.identity_class='transport_service'
 AND service_identities.status='active'`, s.Connection, s.Squad, strconv.FormatInt(m.UserID, 10), m.Username, string(ids), s.Project, m.Flow, string(pending))
	if err != nil {
		return err
	}
	if n, e := r.RowsAffected(); n != 1 || e != nil {
		return errors.New("не удалось подтвердить принадлежность служебной учётной записи Flow")
	}
	return nil
}

func systemStatus(ctx context.Context, db *sql.DB, project, flow string) map[string]any {
	var name string
	var count int
	var checked time.Time
	var installed bool
	if db.QueryRowContext(ctx, `select to_regclass('core_flow_system_squads') is not null`).Scan(&installed) != nil || !installed {
		return nil
	}
	if db.QueryRowContext(ctx, `select i.username,jsonb_array_length(i.expected_usage_json->'system_inbounds'),i.updated_at
 from core_flow_system_squads s join service_identities i on i.connection_id=s.connection_id and i.internal_squad_uuid=s.squad_uuid
 join connection_bundles b on b.id=i.connection_unit_id and b.project_id=s.project_id
 where s.project_id=$1 and b.id=$2 and i.status='active' and i.service_role='entry_to_transit'`, project, flow).Scan(&name, &count, &checked) != nil {
		return nil
	}
	return map[string]any{"squad": SystemSquad, "username": name, "inbounds": count, "checked_at": checked.UTC()}
}
