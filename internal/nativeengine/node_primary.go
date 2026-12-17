package nativeengine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

const primaryName = "Primary config"

var primaryTag = regexp.MustCompile("^Shadowsocks_[0-9]+$")
var errManualPrimary = errors.New("Primary config занят или изменён. Выберите профиль вручную. Для автоматической регистрации нужен отдельный локальный вход без клиентов, хостов и сквадов.")

// The default profile is only for registration. No external socket, firewall
// allowance or subscription belongs to the starter.
func starterConfig(tag string) map[string]any {
	return map[string]any{
		"log":       map[string]string{"loglevel": "warning"},
		"inbounds":  []any{map[string]any{"listen": "127.0.0.1", "port": 1234, "tag": tag, "protocol": "shadowsocks", "settings": map[string]any{"network": "tcp", "method": "chacha20-ietf-poly1305", "clients": []any{}}}},
		"outbounds": []any{map[string]string{"tag": "BLOCK", "protocol": "blackhole"}},
	}
}

type primaryProfile struct {
	UUID, Name string
	Inbounds   []struct{ UUID, Tag string }
	Config     struct {
		Inbounds []struct {
			Protocol, Tag, Listen string
			Port                  int
			Settings              struct {
				Clients         []any
				Network, Method string
				Password        any
			}
		}
		Outbounds []struct{ Protocol string }
	}
}

func (p primaryProfile) localInbound(id string) (string, error) {
	if id == "" || p.UUID != id || p.Name != primaryName || len(p.Inbounds) != 1 || len(p.Config.Inbounds) != 1 || len(p.Config.Outbounds) != 1 || p.Config.Outbounds[0].Protocol != "blackhole" {
		return "", errManualPrimary
	}
	ref, in := p.Inbounds[0], p.Config.Inbounds[0]
	if !agentIDPattern.MatchString(ref.UUID) || ref.Tag != in.Tag || !primaryTag.MatchString(in.Tag) || in.Protocol != "shadowsocks" || in.Listen != "127.0.0.1" || in.Port != 1234 || in.Settings.Method != "chacha20-ietf-poly1305" || in.Settings.Network != "tcp" || in.Settings.Clients == nil || len(in.Settings.Clients) > 0 || in.Settings.Password != nil {
		return "", errManualPrimary
	}
	return ref.UUID, nil
}

func (j *setupJob) inspectPrimary(ctx context.Context, id string) (string, error) {
	var p primaryProfile
	if !agentIDPattern.MatchString(id) {
		return "", errManualPrimary
	}
	if e := j.remote(ctx, "/config-profiles/"+id, nil, &p); e != nil {
		return "", e
	}
	inbound, e := p.localInbound(id)
	if e != nil {
		return "", e
	}
	var hosts []struct {
		Inbound struct{ ConfigProfileUUID, ConfigProfileInboundUUID string }
	}
	if e := j.remote(ctx, "/hosts", nil, &hosts); e != nil {
		return "", e
	}
	if hosts == nil {
		return "", errManualPrimary
	}
	for _, h := range hosts {
		if h.Inbound.ConfigProfileUUID == id || h.Inbound.ConfigProfileInboundUUID == inbound {
			return "", errManualPrimary
		}
	}
	var squads struct {
		InternalSquads []struct {
			UUID     string
			Inbounds []struct{ UUID string }
		}
	}
	if e := j.remote(ctx, "/internal-squads", nil, &squads); e != nil {
		return "", e
	}
	if squads.InternalSquads == nil {
		return "", errManualPrimary
	}
	for _, sq := range squads.InternalSquads {
		if sq.UUID == "" || sq.Inbounds == nil {
			return "", errManualPrimary
		}
		for _, in := range sq.Inbounds {
			if in.UUID == "" || in.UUID == inbound {
				return "", errManualPrimary
			}
		}
	}
	return inbound, nil
}

func (j *setupJob) primaryID(ctx context.Context) (string, error) {
	var catalog struct{ ConfigProfiles []struct{ UUID, Name string } }
	if e := j.remote(ctx, "/config-profiles", nil, &catalog); e != nil {
		return "", e
	}
	if catalog.ConfigProfiles == nil {
		return "", errors.New("Не удалось прочитать профили Remnawave.")
	}
	var id string
	for _, p := range catalog.ConfigProfiles {
		if strings.EqualFold(strings.TrimSpace(p.Name), primaryName) {
			if id != "" || p.Name != primaryName || !agentIDPattern.MatchString(p.UUID) {
				return "", errManualPrimary
			}
			id = p.UUID
		}
	}
	return id, nil
}

// Serialize start and register for the same panel. A lost response from POST
// may still have created the profile. Re-read it, never retry the write here.
func (j *setupJob) preparePrimary(ctx context.Context) error {
	if !j.q.Primary {
		return nil
	}
	tx, e := j.api.db.BeginTx(ctx, nil)
	if e != nil {
		return errors.New("Журнал установки недоступен.")
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 488))", j.panel); e != nil {
		return errors.New("Не удалось проверить занятость Primary config.")
	}
	id, e := j.primaryID(ctx)
	if e != nil {
		return e
	}
	if id == "" {
		suffix, e := rand.Int(rand.Reader, big.NewInt(1000000000))
		if e != nil {
			return errors.New("Не удалось подготовить имя входа.")
		}
		tag := fmt.Sprintf("Shadowsocks_%09d", suffix)
		var created struct{ UUID string }
		writeErr := j.remote(ctx, "/config-profiles", map[string]any{"name": primaryName, "config": starterConfig(tag)}, &created)
		id, e = j.primaryID(ctx)
		if e != nil {
			return e
		}
		if id == "" && writeErr != nil {
			return writeErr
		}
		if id == "" || created.UUID != "" && created.UUID != id {
			return errManualPrimary
		}
	}
	in, e := j.inspectPrimary(ctx, id)
	if e != nil {
		return e
	}
	j.q.Profile = id
	if !j.q.Standby {
		j.q.Inbounds = []string{in}
	} else {
		j.q.Inbounds = []string{}
	}
	return nil
}
