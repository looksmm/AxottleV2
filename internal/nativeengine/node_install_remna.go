package nativeengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/remnacache"
)

// Use the API of the selected project, never a URL from a wizard form.
func (j *setupJob) remote(ctx context.Context, path string, body, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	return j.remoteMethod(ctx, method, path, body, out)
}

func (j *setupJob) remoteMethod(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return errors.New("Неверные параметры Remnawave.")
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, j.panel+path, reader)
	if err != nil {
		return errors.New("Проверьте URL подключения Remnawave.")
	}
	req.Header.Set("Authorization", "Bearer "+j.token)
	req.Header.Set("User-Agent", "Axottle/2.0")
	req.Header.Set("Content-Type", "application/json")
	res, err := j.api.install.rw.Do(req)
	if err != nil {
		return errors.New("Нет ответа от Remnawave. Проверьте подключение и журнал панели.")
	}
	defer res.Body.Close()
	if method == http.MethodDelete && res.StatusCode == http.StatusNoContent {
		return nil
	}
	if res.StatusCode != 200 && res.StatusCode != 201 {
		return fmt.Errorf("Remnawave вернул HTTP %d. Проверьте доступ и параметры ноды.", res.StatusCode)
	}
	if method == http.MethodDelete {
		return nil
	} // Verify disappearance separately.
	var envelope struct {
		Response json.RawMessage `json:"response"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&envelope) != nil || json.Unmarshal(envelope.Response, out) != nil {
		return errors.New("Неожиданный формат ответа Remnawave.")
	}
	return nil
}

type setupRemoteNode struct {
	UUID, Name, Address string
	Port                int
	IsConnected         bool
	ConfigProfile       struct{ ActiveConfigProfileUuid string }
}

// Only the Core's configured loopback Remnawave cache may use plain HTTP.
func setupPanelURL(base, listener string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && u.Host == listener && remnacache.ValidateLoopback(listener) == nil)
}

func (j *setupJob) preparePanel(ctx context.Context) error {
	q := &j.q
	if q.Mode == "bot_runner" {
		return nil
	}
	if q.Mode == "subscription" {
		if err := j.api.validateSubscriptionSetup(ctx, j.project, q.Conn, q.Domain, q.IP); err != nil {
			return err
		}
		return q.checkSubscriptionDomain(ctx, j.api.db, false)
	}
	if q.Mode == "relay" {
		var err error
		j.relay, err = resolveRelay(ctx, j.api.db, j.project, q.Conn, q.IP, q.NodePort, q.RelayLimit, q.RelayTarget, q.RelayTargetPort)
		j.relay.Backend = q.RelayBackend.Effective()
		return err
	}
	_, base, token, err := j.api.resolveRemnawaveConn(ctx, j.project, q.Conn)
	if err != nil || token == "" || !setupPanelURL(base, strings.TrimSpace(os.Getenv("AXOTTLE_REMNAWAVE_CACHE_LISTEN"))) {
		return errors.New("Проверьте подключение Remnawave по HTTPS в выбранном проекте.")
	}
	j.panel = strings.TrimSuffix(base, "/api") + "/api"
	j.token = token
	var nodes []setupRemoteNode
	if err = j.remote(ctx, "/nodes", nil, &nodes); err != nil {
		return err
	}
	if nodes == nil {
		return errors.New("Не удалось получить список нод Remnawave.")
	}
	for _, n := range nodes {
		same := normalizeIPStr(n.Address) == q.IP || q.Domain != "" && j.dns.Ready && strings.EqualFold(n.Address, q.Domain)
		if q.Mode == "attach_existing" {
			if n.UUID != q.Node {
				continue
			}
			if !same || n.Port < 1 || n.Port > 65535 {
				return errors.New("Адрес выбранной ноды Remnawave не совпадает с сервером или не настроен порт.")
			}
			q.Profile = n.ConfigProfile.ActiveConfigProfileUuid
			q.NodePort = n.Port
			return nil
		}
		if same || strings.EqualFold(n.Name, q.Name) {
			return fmt.Errorf("Имя или адрес уже есть в Remnawave у ноды «%s». Выберите существующую ноду или откройте её карточку в разделе «Ноды» и проверьте возможность удаления.", n.Name)
		}
	}
	if q.Mode == "attach_existing" {
		return errors.New("Выбранная нода отсутствует в Remnawave.")
	}
	if q.Primary {
		return nil
	}
	var profile struct {
		UUID     string
		Inbounds []setupInbound
	}
	if err = j.remote(ctx, "/config-profiles/"+q.Profile, nil, &profile); err != nil {
		return err
	}
	if profile.UUID != q.Profile {
		return errors.New("Обновите профиль Remnawave.")
	}
	possible := map[string]setupInbound{}
	for _, in := range profile.Inbounds {
		possible[in.UUID] = in
	}
	for _, in := range q.Inbounds {
		entry, ok := possible[in]
		if in == "" || !ok {
			return errors.New("Список входов профиля изменился. Вернитесь к выбору профиля.")
		}
		if q.UFW || q.Inkdown {
			ports, err := entry.ports()
			if err != nil {
				return err
			}
			for _, p := range ports {
				if q.Inkdown && p.Protocol == "tcp" && p.Port == 443 {
					return errors.New("TCP/443 выбран для входа. Отключите публикацию Inkdown на 443.")
				}
			}
			j.ports = append(j.ports, ports...)
		}
		delete(possible, in)
	}
	if q.Inbounds == nil {
		q.Inbounds = []string{}
	}
	return nil
}

var setupSecret = regexp.MustCompile(`^[a-zA-Z0-9._+/=:-]+$`)

func (j *setupJob) remnaInstall(ctx context.Context) error {
	var q struct{ SecretKey string }
	if e := j.remote(ctx, "/keygen", nil, &q); e != nil {
		return e
	}
	if len(q.SecretKey) < 12 || len(q.SecretKey) > 16384 || !setupSecret.MatchString(q.SecretKey) {
		return errors.New("Remnawave не предоставил ключ ноды.")
	}
	res, e := j.task(ctx, "remnanode.install", map[string]any{"node_port": j.q.NodePort}, q.SecretKey)
	if e != nil {
		return e
	}
	if res["container_up"] != true {
		return errors.New("Нет подтверждения запуска Remnanode.")
	}
	return nil
}

func (j *setupJob) createRemote(ctx context.Context) error {
	if len(j.q.Inbounds) == 0 {
		return errors.New("Для регистрации в Remnawave выберите хотя бы один вход.")
	}
	q := j.q
	if q.Primary {
		in, e := j.inspectPrimary(ctx, q.Profile)
		if e != nil {
			return e
		}
		if len(q.Inbounds) != 1 || q.Inbounds[0] != in {
			return errManualPrimary
		}
	}
	payload := map[string]any{"name": q.Name, "address": q.IP, "port": q.NodePort,
		"configProfile": map[string]any{"activeConfigProfileUuid": q.Profile, "activeInbounds": q.Inbounds}}
	if cc := strings.ToUpper(q.Location["country_code"]); len(cc) == 2 {
		payload["countryCode"] = cc
	}
	var n setupRemoteNode
	if e := j.remote(ctx, "/nodes", payload, &n); e != nil {
		return e
	}
	if !agentIDPattern.MatchString(n.UUID) || normalizeIPStr(n.Address) != q.IP || n.Port != q.NodePort {
		return errors.New("Сверьте созданную ноду в Remnawave перед повтором.")
	}
	result, e := j.api.db.ExecContext(ctx, `UPDATE nodes SET remnawave_node_id=$3,config_profile_uuid=$5,updated_at=now() WHERE id=$1 AND project_id=$2 AND status='active' AND connection_id=$4 AND remnawave_node_id IS NULL`, j.node, j.project, n.UUID, q.Conn, q.Profile)
	if e != nil || !oneSetupRow(result) {
		return errors.New("Нода уже создана в Remnawave. Проверьте привязку в карточке.")
	}
	j.q.Node = n.UUID
	return nil
}
func (j *setupJob) verifyRemote(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		var n setupRemoteNode
		if e := j.remote(ctx, "/nodes/"+j.q.Node, nil, &n); e == nil && n.UUID == j.q.Node && n.IsConnected && n.Port == j.q.NodePort {
			return nil
		}
		if !waitInstall(ctx, 5*time.Second) {
			return errors.New("Агент установлен, но Remnawave не подтвердил подключение. Проверьте доступ к порту ноды с сервера Remnawave.")
		}
	}
}
