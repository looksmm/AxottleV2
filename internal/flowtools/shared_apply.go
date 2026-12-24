package flowtools

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/auth"
	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"github.com/looksmm/AxottleV2/internal/geoassets"
)

// SharedTransitApply detects when a Flow's compiled transit nodes reuse active
// listeners already deployed by another Flow (the standard Remnawave model
// where N entry servers share one existing transit inbound per node/role) and
// applies the entry side directly to Remnawave without duplicating transit
// inbounds or tripping closed Engine's NODE_LISTENER_CONFLICT check.
func (s *LocalReality) SharedTransitApply(w http.ResponseWriter, r *http.Request, read Reader, next http.Handler) {
	if s == nil || s.Database == nil {
		next.ServeHTTP(w, r)
		return
	}
	flow, ok := strings.CutPrefix(r.URL.EscapedPath(), "/api/v1/connection-units/")
	flow, ok2 := strings.CutSuffix(flow, "/apply")
	project := r.Header.Get("X-Axottle-Project")
	if r.Method != http.MethodPost || !ok || !ok2 || !identifier.MatchString(flow) || !identifier.MatchString(project) {
		next.ServeHTTP(w, r)
		return
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 32<<10))
	if err != nil {
		next.ServeHTTP(w, r)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	var reqInput applyInput
	if json.Unmarshal(bodyBytes, &reqInput) != nil || !reqInput.valid() {
		next.ServeHTTP(w, r)
		return
	}
	// Verify operator authorization via Engine before touching Remnawave or DB.
	var actor struct {
		Username    string   `json:"username"`
		IsAdmin     bool     `json:"is_admin"`
		IsSuper     bool     `json:"is_bootstrap_superuser"`
		Permissions []string `json:"permissions"`
	}
	if code := read(r, "/api/v1/auth/me", &actor); code != http.StatusOK {
		next.ServeHTTP(w, r)
		return
	}
	if !actor.IsSuper && !actor.IsAdmin && !(&auth.Admin{Permissions: actor.Permissions}).Can(auth.PermUnitsApply) {
		next.ServeHTTP(w, r)
		return
	}
	if code := flowAccess(r, read, flow, project); code != http.StatusOK {
		w.WriteHeader(code)
		return
	}
	if actor.Username == "" {
		actor.Username = "admin"
	}

	handled, err := s.trySharedTransitApply(r, read, w, project, flow, reqInput.Plan, reqInput.Revision, actor.Username, r.Header.Get("X-Request-ID"), reqInput.PoolUpdate)
	if !handled {
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		next.ServeHTTP(w, r)
		return
	}
	if err != nil {
		writeApplyError(w, flow, reqInput.Plan, err)
	}
}

type applyInput struct {
	PoolUpdate *poolUpdate `json:"pool_update"`
	Plan       string      `json:"expected_compile_plan_id"`
	Revision   string      `json:"expected_compile_revision"`
}

func (i applyInput) valid() bool {
	return identifier.MatchString(i.Plan) && identifier.MatchString(i.Revision)
}
func writeApplyError(w http.ResponseWriter, flow, plan string, err error) {
	log.Printf("shared-transit apply failed: flow=%s plan=%s err=%v", flow, plan, err)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    "flow.apply_failed",
		"message": err.Error(),
	})
}
func flowAccess(r *http.Request, read Reader, flow, project string) int {
	var doc struct {
		ID      string
		Project string `json:"project_id"`
	}
	if code := read(r, "/api/v1/connection-units/"+flow, &doc); code != http.StatusOK {
		return code
	}
	if doc.ID != flow || doc.Project != project {
		return http.StatusForbidden
	}
	return http.StatusOK
}

type compiledPlanDoc struct {
	NodeDomains  map[string]string           `json:"node_domains,omitempty"`
	WebDelivery  *wsDelivery                 `json:"websocket_delivery,omitempty"`
	WebEntries   []json.RawMessage           `json:"websocket_entries,omitempty"`
	Palette      palettePlan                 `json:"palette"`
	RelayPaths   flowconfig.RelayPaths       `json:"tcp_relay_paths"`
	Relays       map[string]tcprelay.Binding `json:"tcp_relay_endpoints"`
	FirstEntries map[string]firstEntry       `json:"first_entries"`
	SiteReturn   *siteReturn                 `json:"site_return,omitempty"`
	GeoDirect    *geoassets.Policy           `json:"geo_direct"`
	Configurator flowconfig.Settings         `json:"configurator"`
	Compiler     string                      `json:"compiler"`
	Status       string                      `json:"status"`
	CheckedLocal time.Time                   `json:"local_reality_checked_at"`
	localPlan    *realityPlan
	ID           string            `json:"id"`
	Revision     string            `json:"revision"`
	BundleID     string            `json:"bundle_id"`
	Version      string            `json:"version_id"`
	Project      string            `json:"project_id"`
	Profiles     []compiledProfile `json:"profiles"`
}

type compiledProfile struct {
	ClientXHTTP      map[string]flowconfig.XHTTP `json:"inbound_client_xhttp,omitempty"`
	CDNListeners     map[string]string           `json:"cdn_listeners,omitempty"`
	CDNRoutes        map[string]cdnLeg           `json:"cdn_routes,omitempty"`
	Fingerprints     map[string]string           `json:"inbound_client_fingerprints"`
	Name             string                      `json:"name"`
	Role             string                      `json:"role"`
	NodeIDs          []string                    `json:"node_ids"`
	InboundNodeIDs   map[string][]string         `json:"inbound_node_ids"`
	InboundBlockIDs  map[string]string           `json:"inbound_block_ids"`
	OutboundNodeIDs  map[string][]string         `json:"outbound_node_ids"`
	OutboundBlockIDs map[string]string           `json:"outbound_block_ids"`
	Body             map[string]any              `json:"body"`
}

type activeTransitInbound struct {
	NodeID          string
	ProfileUUID     string
	InboundUUID     string
	Tag             string
	Listen          string
	Port            int
	Network         string
	ClientTransport bool
	ServerName      string
	ShortID         string
	PrivateKey      string
	PublicKey       string
	ClientFlow      string
	IsWarp          bool
}

type clientTransportSpec struct {
	DisableXHTTPPing bool
	Network          string
	SettingsKey      string
	SettingsValue    map[string]any
	Path             string
	Fingerprint      string
}

func extractEntryClientTransport(entryProfile *compiledProfile) clientTransportSpec {
	spec := clientTransportSpec{Network: "raw", Fingerprint: "chrome"}
	if entryProfile == nil {
		return spec
	}
	for _, item := range sliceAny(entryProfile.Body["inbounds"]) {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		ss, _ := m["streamSettings"].(map[string]any)
		if ss == nil {
			continue
		}
		netw := strings.ToLower(strings.TrimSpace(stringVal(ss["network"])))
		if netw == "" {
			netw = "raw"
		}
		if netw == "tcp" {
			netw = "raw"
		}
		spec.Network = netw
		for _, k := range []string{"xhttpSettings", "splithttpSettings", "grpcSettings", "wsSettings", "httpupgradeSettings"} {
			if sv, ok := ss[k].(map[string]any); ok && len(sv) > 0 {
				spec.SettingsKey = k
				spec.SettingsValue = cloneMap(sv)
				if k == "xhttpSettings" || k == "splithttpSettings" {
					delete(spec.SettingsValue, "h2Params")
					if extra, ok := spec.SettingsValue["extra"].(map[string]any); ok {
						delete(extra, "h2Params")
					}
				}
				if p := stringVal(sv["path"]); p != "" {
					spec.Path = p
				}
				break
			}
		}
		if netw == "xhttp" && spec.Path == "" {
			spec.Path = "/"
		}
		if rs, ok := ss["realitySettings"].(map[string]any); ok {
			if fp := stringVal(rs["fingerprint"]); fp != "" {
				spec.Fingerprint = fp
			}
		}
		if fp := entryProfile.Fingerprints[stringVal(m["tag"])]; fp != "" {
			spec.Fingerprint = fp
		} else if netw == "xhttp" && spec.Fingerprint == "chrome" {
			spec.Fingerprint = "firefox"
		}
		break
	}
	return spec
}

type nodeMeta struct {
	CDN             flowconfig.YandexOrigin
	ID              string
	Name            string
	IP              string
	IPv6            string
	otherIPv6       []string
	formerSite      string
	siteVersion     string
	localSite       bool
	Domain          string
	RemnawaveNodeID string
}

type bundleBalancerSettings struct {
	Strategy   map[string]any `json:"strategy,omitempty"`
	PingConfig map[string]any `json:"pingConfig,omitempty"`
}

type bundleMeta struct {
	GeoDirect         *geoassets.Policy
	ID                string
	Name              string
	DisplayName       string
	ServerDescription string
	InternalSquadID   string
	DraftVersionID    string
	ActiveVersionID   string
	BalancerSettings  bundleBalancerSettings
}

// SharedTransitCompileRewrite reconciles firewall rules with observed UFW state.
func (s *LocalReality) SharedTransitCompileRewrite(ctx context.Context, raw []byte, project, flow string) ([]byte, bool, error) {
	if s == nil || s.Database == nil || project == "" || flow == "" {
		return nil, false, nil
	}
	var plan compiledPlanDoc
	if err := json.Unmarshal(raw, &plan); err != nil || plan.BundleID != flow || plan.Project != project {
		return nil, false, nil
	}
	hasEntry := false
	for _, p := range plan.Profiles {
		if p.Role == "entry" && len(p.NodeIDs) > 0 {
			hasEntry = true
			break
		}
	}
	if !hasEntry {
		return nil, false, nil
	}
	ufwOpen := func(nodeID string, port int, srcIP string) bool {
		return isPortOpenInUFW(ctx, s.Database, nodeID, port, []string{srcIP})
	}
	out, changed, err := rewriteSharedTransitPlanJSON(raw, plan, ufwOpen)
	if err != nil || !changed {
		return nil, false, err
	}
	return out, true, nil
}

func rewriteSharedTransitPlanJSON(raw []byte, plan compiledPlanDoc, ufwOpen func(nodeID string, port int, srcIP string) bool) ([]byte, bool, error) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, false, err
	}

	// Build set of transit blocks and transit nodes covered by the Direct Remnawave Configurator.
	sharedTransitNodes := map[string]bool{}
	for _, p := range plan.Profiles {
		if p.Role != "transit" {
			continue
		}
		for _, nids := range p.InboundNodeIDs {
			for _, nid := range nids {
				sharedTransitNodes[nid] = true
			}
		}
	}
	changed := false
	clearFirewallIssue := false
	if fw, ok := doc["firewall_preflight"].(map[string]any); ok {
		if rules, ok := fw["rules"].([]any); ok {
			allReady := true
			anyHardError := false
			for _, item := range rules {
				rm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				st := stringVal(rm["status"])
				if st == "ready" {
					continue
				}
				nodeID := stringVal(rm["node_id"])
				port := intVal(rm["port"])
				srcIP := stringVal(rm["source_address"])
				if st == "will_open" && (sharedTransitNodes[nodeID] || (ufwOpen != nil && ufwOpen(nodeID, port, srcIP))) {
					if ufwOpen != nil && ufwOpen(nodeID, port, srcIP) {
						rm["status"] = "ready"
						rm["message"] = "Порт уже открыт в UFW."
						changed = true
					} else {
						rm["message"] = "Порт будет автоматически открыт при применении."
						allReady = false
						changed = true
					}
					continue
				}
				allReady = false
				if st != "will_open" {
					anyHardError = true
				}
			}
			if !anyHardError {
				clearFirewallIssue = true
			}
			if allReady && stringVal(fw["status"]) != "ready" {
				fw["status"] = "ready"
				changed = true
			}
		}
	}

	// 3. Strip resolved issues and recompute overall plan status.
	hasBlockingError := false
	if origIssues, ok := doc["issues"].([]any); ok {
		kept := make([]any, 0, len(origIssues))
		for _, item := range origIssues {
			im, ok := item.(map[string]any)
			if !ok {
				kept = append(kept, item)
				continue
			}
			code := stringVal(im["code"])
			sev := stringVal(im["severity"])
			// Preserve the blocker in previously saved direct plans, but do
			// not describe a missing node result as a panel TLS failure.
			if plan.Compiler == "direct-go" && code == "flow.reality_target_preflight_failed" {
				params, _ := im["params"].(map[string]any)
				if state := stringVal(params["status"]); state == "node_check_required" || params["probe_source"] == "node" {
					im["code"] = "flow.node_reality_check_failed"
					im["message"] = nodeRealityMessage(stringVal(params["server_name"]), state)
					changed = true
				}
			}
			if code == "flow.firewall_preflight_failed" && clearFirewallIssue {
				changed = true
				continue
			}
			if sev == "error" {
				hasBlockingError = true
			}
			kept = append(kept, im)
		}
		doc["issues"] = kept
	}

	dnsReady := true
	if dns, ok := doc["dns_preflight"].(map[string]any); ok {
		if st := stringVal(dns["status"]); st != "" && st != "ready" {
			dnsReady = false
		}
	}
	realityReady := true
	if pre, ok := doc["reality_preflight"].(map[string]any); ok {
		if st := stringVal(pre["status"]); st != "" && st != "ready" {
			realityReady = false
		}
	}
	if !hasBlockingError && dnsReady && realityReady && stringVal(doc["status"]) != "compiled" {
		doc["status"] = "compiled"
		changed = true
	}

	if !changed {
		return nil, false, nil
	}
	out, err := json.Marshal(doc)
	return out, true, err
}

func (s *LocalReality) trySharedTransitApply(r *http.Request, read Reader, w http.ResponseWriter, project, flow, planID, revision, actor, requestID string, update *poolUpdate) (bool, error) {
	ctx := r.Context()
	started := time.Now()
	plan, err := loadCompiledPlan(ctx, s.Database, project, flow, planID, revision)
	if err != nil {
		return false, nil
	}
	if plan.Status != "compiled" && plan.Compiler != "direct-go" {
		// The Engine review path can apply a blocked upstream plan only after
		// checking its node proofs and the current graph.
		return false, nil
	}
	var entryProfile *compiledProfile
	var transitProfile *compiledProfile
	for i := range plan.Profiles {
		switch plan.Profiles[i].Role {
		case "entry":
			entryProfile = &plan.Profiles[i]
		case "transit":
			transitProfile = &plan.Profiles[i]
		}
	}
	if entryProfile == nil || len(entryProfile.NodeIDs) == 0 {
		return false, nil
	}

	// Per-project profiles can be shared by multiple Flows. Hold the advisory
	// lock on a dedicated transaction while the durable journal uses autocommit.
	// Keep the advisory lock through the durable operation, even if the UI
	// disconnects after Remnawave has accepted a change. Preflight queries
	// and recording the intent still honor the original request context.
	applyCtx, cancelApply := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancelApply()
	lock, err := s.Database.BeginTx(applyCtx, nil)
	if err != nil {
		return true, err
	}
	defer lock.Rollback()
	var held bool
	if err := lock.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 84))`, project).Scan(&held); err != nil {
		return true, err
	}
	if !held {
		response(w, 409, map[string]string{"error": "another Flow apply is running"})
		return true, nil
	}
	var removing bool
	if err := lock.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM core_flow_apply_operations WHERE project_id=$1 AND status='removing')`, project).Scan(&removing); err != nil {
		return true, err
	}
	if removing {
		return true, errors.New("Сначала завершите начатое удаление Flow в проекте.")
	}
	var switching bool
	if err := lock.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM agent_tasks t JOIN nodes n ON n.id=t.node_id WHERE n.project_id=$1 AND t.kind='webserver.config' AND t.payload_json->>'action'='site_rebind' AND t.status IN ('pending','leased','running'))`, project).Scan(&switching); err != nil {
		return true, err
	}
	if switching {
		return true, errors.New("Дождитесь завершения смены домена на ноде.")
	}
	var previousVersion string
	var previousNumber int
	err = lock.QueryRowContext(ctx, `SELECT o.version_id,o.version_number FROM core_flow_apply_operations o JOIN connection_bundles b ON b.id=o.flow_id AND b.project_id=o.project_id AND b.active_version_id=o.version_id WHERE o.project_id=$1 AND o.flow_id=$2 AND o.plan_id=$3 AND o.revision=$4 AND o.status='applied'`, project, flow, planID, plan.Revision).Scan(&previousVersion, &previousNumber)
	if err == nil {
		w.Header().Set("X-Axottle-Apply-Receipt", "verified")
		response(w, 200, map[string]any{"status": "applied", "apply_version_id": previousVersion, "version_number": previousNumber, "compile_plan_id": planID})
		return true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return true, err
	}
	// Execute Direct Remnawave Configurator: one clean profile per exit/country node
	// (axottle-exit-<NODE>) and one clean combined profile per entry node (axottle-entry-<NODE>).
	bundle, err := loadBundleMeta(ctx, s.Database, project, flow)
	if err != nil {
		return true, fmt.Errorf("load bundle: %w", err)
	}
	var recovering bool
	if err := lock.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_flow_apply_operations WHERE project_id=$1 AND flow_id=$2 AND plan_id=$3 AND revision=$4 AND status='reconciliation_required')`, project, flow, planID, plan.Revision).Scan(&recovering); err != nil {
		return true, err
	}
	if plan.Status != "compiled" || (!recovering && plan.Version != bundle.DraftVersionID) {
		response(w, http.StatusConflict, map[string]string{"message": "План содержит ошибки или относится к другой версии черновика. Пересоберите план."})
		return true, nil
	}
	cfg, _, err := flowstore.Load(ctx, s.Database, flow)
	if err != nil {
		return true, fmt.Errorf("read flow configurator: %w", err)
	}
	if recovering && plan.Configurator.Mode != "" {
		// A retry must reproduce the plan that initiated the remote changes.
		cfg = plan.Configurator
	}
	// Even recovery replays the reviewed Direct rules, never new settings.
	bundle.GeoDirect = plan.GeoDirect
	if !recovering && plan.Compiler != "direct-go" {
		geo, err := geoassets.Load(ctx, s.Database, project, flow)
		if err != nil {
			return true, err
		}
		if !geo.Equal(plan.GeoDirect) {
			response(w, http.StatusConflict, map[string]string{"message": "Настройки GeoAssets изменились. Пересоберите план."})
			return true, nil
		}
	}
	// Capture the draft before refreshing the plan and probing remote endpoints.
	// An edit during network I/O must remain dirty instead of entering the receipt.
	draftGraphRaw, err := loadDraftGraph(ctx, s.Database, bundle.DraftVersionID)
	if err != nil {
		return true, fmt.Errorf("load draft graph: %w", err)
	}
	if recovering {
		// Preflight the same frozen draft that will be recorded at commit.
		err = lock.QueryRowContext(ctx, `SELECT draft_id,source_graph::text FROM core_flow_apply_operations
			WHERE project_id=$1 AND flow_id=$2 AND plan_id=$3 AND revision=$4 AND status='reconciliation_required'`,
			project, flow, planID, plan.Revision).Scan(&bundle.DraftVersionID, &draftGraphRaw)
		if err != nil {
			return true, err
		}
	}
	if !recovering && plan.Compiler == "direct-go" {
		current, found, err := loadDirectCompileInput(ctx, s.Database, project, flow)
		if err != nil {
			return true, err
		}
		fresh, supported, err := buildDirectCompilePlan(current)
		if err != nil {
			return true, err
		}
		if issues, _ := fresh["issues"].([]map[string]any); stringVal(fresh["status"]) == "failed" {
			for _, issue := range issues {
				if issue["code"] == "flow.site_https_conflict" {
					response(w, http.StatusConflict, issue)
					return true, nil
				}
			}
		}
		if !found || !supported || stringVal(fresh["status"]) != "compiled" || current.Configurator != cfg || !current.GeoDirect.Equal(plan.GeoDirect) || stringVal(fresh["revision"]) != plan.Revision {
			response(w, http.StatusConflict, map[string]string{"message": "После компиляции изменились граф, пул, настройки конфигуратора или GeoAssets. Пересоберите план."})
			return true, nil
		}
	}
	park, versions, err := readPark(ctx, lock, project, plan.Palette.Resources)
	if err != nil {
		return true, err
	}
	if err = plan.Palette.checkVersions(versions); err != nil {
		return true, err
	}
	if err = s.authorizeOutputs(ctx, project, &plan, park); err != nil {
		return true, err
	}
	priorHA, err := activeHANodes(ctx, lock, project, flow)
	if err != nil {
		return true, err
	}
	approved, err := flowstore.ResolveRelayPaths(ctx, lock, project, plan.RelayPaths, cfg.Relays)
	if err != nil || !maps.Equal(plan.Relays, approved) || len(approved) > 0 && plan.Compiler != "direct-go" {
		return true, tcprelay.ErrBinding
	}
	probe := s.probeRelay
	if probe == nil {
		probe = func(ctx context.Context, b tcprelay.Binding) error { return b.Probe(ctx, true) }
	}
	for id, b := range approved {
		if !slices.Contains(entryProfile.NodeIDs, id) {
			return true, tcprelay.ErrBinding
		}
		if err := b.CheckAddress(ctx, s.lookupRelay); err != nil {
			return true, err
		}
		if err := probe(ctx, b); err != nil {
			return true, fmt.Errorf("Relay %s: %w", b.Name, err)
		}
	}
	// A bulk action must never publish edits made since the pool list
	// was opened. Check again under the same project lock as ordinary Apply.
	if update != nil {
		if recovering || plan.Compiler != "direct-go" || !validPoolUpdate(ctx, s.Database, project, flow, *update) {
			response(w, http.StatusConflict, map[string]string{"code": "pool.update_changed", "message": "Состав пула или Flow изменился. Обновите список."})
			return true, nil
		}
	}
	if targets := plan.directRechecks(time.Now()); len(targets) > 0 {
		checks := s.checkDirectTargets(r, read, *plan.localPlan, targets)
		for _, check := range checks {
			if check.state != "ready" {
				response(w, http.StatusConflict, map[string]string{"code": check.state, "message": nodeReasons[check.state]})
				return true, nil
			}
		}
	}
	nodesByID, err := loadProjectNodes(ctx, s.Database, project)
	if err != nil {
		return true, fmt.Errorf("load nodes: %w", err)
	}
	if !domainsMatch(plan.NodeDomains, nodesByID) {
		return true, errors.New("Домен ноды изменился. Пересоберите план Flow.")
	}
	if len(plan.WebEntries) > 0 && plan.WebDelivery == nil {
		return true, errors.New("Пересоберите план WebSocket для проверки маршрутов.")
	}
	for _, obs := range s.inspectOrigins(ctx, project, plan.WebDelivery, nodesByID) {
		if problems := obs.problems(nodesByID[obs.Node]); len(problems) > 0 {
			return true, errors.New(strings.Join(problems, " "))
		}
	}
	bindings, err := transitBindings(entryProfile, nodesByID)
	if err != nil {
		return true, err
	}
	connID, apiURL, apiToken, err := s.loadRemnawaveConnection(ctx, s.Database, project)
	if err != nil {
		return true, fmt.Errorf("load remnawave connection: %w", err)
	}
	rw := &remnawaveClient{
		journal: &profileJournal{s.Database, project, connID, flow, planID},
		base:    strings.TrimRight(apiURL, "/"),
		token:   apiToken,
		http:    &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}

	if len(plan.FirstEntries) > 0 {
		if plan.Compiler != "direct-go" || !firstEntryAllowed(r, read) {
			return true, errors.New("Для первого подключения нужны права на управление нодой и SelfSteal.")
		}
		for id, x := range plan.FirstEntries {
			if x.Transit {
				if x.Direct.present() || x.CDN || transitProfile == nil || !slices.Contains(transitProfile.NodeIDs, id) || slices.Contains(entryProfile.NodeIDs, id) {
					return true, errors.New("Пересоберите план первого подключения выхода.")
				}
				continue
			}
			inbound, _, e := pickEntryInbound(entryProfile, id)
			if e != nil || transitProfile != nil && slices.Contains(transitProfile.NodeIDs, id) || !x.accepts(&plan, nodesByID[id], inbound) {
				return true, errors.New("Пересоберите план первого подключения ноды.")
			}
		}
		rw.first = plan.FirstEntries
	}
	if err := rw.inspectBindings(ctx, s.Database, project, connID, nodesByID, entryProfile, transitProfile); err != nil {
		response(w, http.StatusConflict, map[string]string{"code": "flow.profile_conflict", "message": err.Error()})
		return true, nil
	}
	// Validate the assigned squad before changing any remote resources.
	squadRefs, err := rw.listSquadRefs(ctx)
	if err != nil {
		return true, fmt.Errorf("remnawave list squads: %w", err)
	}
	squadFound := bundle.InternalSquadID == ""
	for _, sq := range squadRefs {
		if sq.UUID == bundle.InternalSquadID {
			if flowconfig.ReservedSquad(sq.Name) {
				return true, errors.New("выберите клиентский сквад, служебные сквады недоступны для подписок")
			}
			squadFound = true
		}
	}
	if !squadFound {
		return true, errors.New("Remnawave не нашёл внутренний сквад, выбранный для этого Flow. Проверьте назначение сквада")
	}

	// Load all currently active transit inbounds in this project so we preserve existing keys/UUIDs.
	activeTransit, err := loadAllActiveTransitInbounds(ctx, s.Database, project)
	if err != nil {
		return true, fmt.Errorf("load active transit inbounds: %w", err)
	}
	var access transitAccess
	if len(entryProfile.OutboundNodeIDs) > 0 || (transitProfile != nil && len(transitProfile.NodeIDs) > 0) {
		access, err = inspectProjectTransit(ctx, rw, s.Database, project, connID, flow, squadRefs)
		if err != nil {
			return true, fmt.Errorf("проверка транзитного доступа: %w", err)
		}
		if access.squad != "" && access.squad == bundle.InternalSquadID {
			return true, errors.New("для клиентов и транзита нужны разные сквады")
		}
	}

	// Load selected configurator mode for this Flow (default: inject_hosts)
	// and inspect the entry block's client-facing transport (e.g. xhttp, grpc, raw)
	// so direct EU exits in inject_hosts mode use the exact protocol chosen by the user.
	configMode := cfg.Mode
	if plan.Palette.ViaEntry && configMode == ConfiguratorModeInjectHosts {
		configMode = ConfiguratorModeInjectHostsRelays
	}
	directClientAccess := configMode == ConfiguratorModeInjectHosts
	clientTransport := extractEntryClientTransport(entryProfile)
	clientTransport.DisableXHTTPPing = cfg.DisableXHTTPPing
	if cfg.Fingerprint != "" {
		clientTransport.Fingerprint = cfg.Fingerprint
		// Plans supplied by the paired compiler also pass through this path.
		// Only change this Flow's TLS clients, never the shared inbound listener.
		for _, raw := range sliceAny(entryProfile.Body["outbounds"]) {
			out, _ := raw.(map[string]any)
			if len(entryProfile.OutboundNodeIDs[stringVal(out["tag"])]) == 0 {
				continue
			}
			ss, _ := out["streamSettings"].(map[string]any)
			for _, key := range []string{"realitySettings", "tlsSettings"} {
				if opts, _ := ss[key].(map[string]any); opts != nil {
					opts["fingerprint"] = cfg.Fingerprint
				}
			}
		}
	}

	prevHostByNode, err := loadPreviousFlowHosts(ctx, s.Database, flow, connID)
	if err != nil {
		return true, fmt.Errorf("load previous Flow hosts: %w", err)
	}
	// Capture the operator's current ordering before any profile or host changes.
	hostsBefore, err := rw.listHosts(ctx)
	if err != nil {
		return true, fmt.Errorf("remnawave list hosts: %w", err)
	}
	rw.delivery = newHostDelivery(hostsBefore)
	if cfg.XHTTP.Managed && clientTransport.Network == "xhttp" {
		rw.transport = cfg.XHTTP
	}
	if rw.transport.Managed || len(entryProfile.ClientXHTTP) > 0 {
		rw.inboundXHTTP = make(map[string]flowconfig.XHTTP)
		rw.extras = map[string]map[string]any{}
		for _, host := range hostsBefore {
			rw.extras[host.UUID] = host.Extra
		}
	}
	// Inspect all entries before modifying exit profiles or recording an apply.
	sites, err := projectSites(ctx, s.Database, project)
	if err != nil {
		return true, err
	}
	if err := s.confirmLocalSites(r, read, nodesByID, rw.bindings, entryProfile, transitProfile); err != nil {
		return true, err
	}
	draftPorts := draftGraphPorts(draftGraphRaw)
	reviewedPorts := make(map[string]int)
	udpPorts := make(map[string]int)
	for _, node := range entryProfile.NodeIDs {
		if nodesByID[node].RemnawaveNodeID == "" {
			return true, fmt.Errorf("входная нода %s не привязана к Remnawave", node)
		}
		inbound, block, err := pickEntryInbound(entryProfile, node)
		if err != nil {
			return true, err
		}
		if x, ok := entryProfile.ClientXHTTP[stringVal(inbound["tag"])]; ok {
			ss, _ := inbound["streamSettings"].(map[string]any)
			if !x.Valid() || !x.Managed || x.Mode != "" || ss["network"] != "xhttp" || cdnInbound(inbound) {
				return true, errors.New("Перепроверьте параметры extra и XMUX в свойствах входа XHTTP и пересоберите план.")
			}
		}
		port := intendedEntryPort(inbound, draftPorts[block])
		reviewedPorts[node] = port
		nm := nodesByID[node]
		if y, planned := plan.Palette.Yandex[node]; planned || nm.CDN.Address != "" || cdnInbound(inbound) {
			if !planned || y != nm.CDN || !nm.acceptsCDN(inbound) || !plan.Palette.ViaEntry || len(plan.Palette.Fronts[node]) > 0 || port != flowconfig.YandexPort || plan.Palette.WebPools != nil || len(entryProfile.NodeIDs) != 1 {
				return true, errors.New("Изменилась конфигурация CDN. Пересоберите план.")
			}
			if err := checkYandex(ctx, nm); err != nil {
				return true, err
			}
		}
		if b, ok := approved[node]; ok && (port != b.BridgePort() || !validRelayEntry(inbound, b, nodesByID[node]) || rw.bindings[node].starter != nil) {
			return true, tcprelay.ErrBinding
		}
		candidates := append([]int{port}, alternateEntryPorts[:]...)
		if e := checkWebCertificate(ctx, s.Database, nm, inbound); e != nil {
			return true, e
		}
		starter := rw.bindings[node].starter
		if starter != nil && starter.Direct.present() && port != intVal(inbound["port"]) {
			return true, errors.New("Порт прямого входа изменился. Пересоберите план.")
		}
		if ss, ws := wsStream(inbound); ws {
			host := nodesByID[node].Domain
			if fronts := plan.Palette.Fronts[node]; len(fronts) > 0 {
				host = fronts[0].Address
			}
			if wp := plan.Palette.WebPools; wp != nil {
				if origin := wp.Origins[node]; origin != "" {
					host = origin
					if port != 2087 || localWeb(inbound) {
						return true, errors.New("Перепроверьте порт Cloudflare.")
					}
					if err := s.checkWebACL(r, read, nodesByID[node], port); err != nil {
						return true, err
					}
				} else if !localWeb(inbound) {
					return true, errors.New("WebSocket должен слушать локальный адрес.")
				}
			}
			opts := wsSettings(ss)
			_, err := opts.Resolve(host, opts.Host)
			if err != nil || opts.Host == "" || !plan.Palette.ViaEntry || transportName(ss, "security") != "tls" || starter != nil && !starter.Direct.present() {
				return true, errors.New("Пересоберите план WebSocket. Проверьте TLS, домен и порт входа.")
			}
		}
		if isHysteria(inbound) {
			if len(entryProfile.NodeIDs) != 1 || transitProfile != nil || plan.Compiler != "direct-go" {
				return true, errors.New("Пересоберите отдельный прямой вход Hysteria2.")
			}
			ip := publicHost(nodesByID[node].IP)
			if !ip.IsValid() {
				return true, errors.New("У ноды нет публичного адреса для проверки QUIC.")
			}
			inspected := s.inspectPorts(r, read, node, candidates, "udp")
			selected, e := chooseUDPPort(inbound, rw.bindings[node].live.Config, inspected)
			if e != nil {
				return true, e
			}
			if conflict := requestedPortConflict(draftPorts[block], selected, "UDP", nm, block); conflict != nil {
				response(w, http.StatusConflict, conflict)
				return true, nil
			}
			if starter != nil && (selected != port || !unclaimed(inspected[port])) {
				return true, errors.New("Для первого подключения выберите свободный UDP-порт.")
			}
			udpPorts[node] = selected
			reviewedPorts[node] = selected
			continue
		}
		inspected := s.inspectNodePorts(r, read, node, candidates)
		if cdnInbound(inbound) {
			st, known := inspected[port]
			if !known || (!st.Free && (!st.OwnedByXray || rw.bindings[node].starter != nil)) || st.OccupiedByOther {
				return true, errors.New("Агент не подтвердил доступность локального TCP/9003.")
			}
			if err := checkEntryMerge(rw.bindings[node], nm, inbound, port); err != nil {
				return true, err
			}
			continue
		}
		if x := starter; x != nil {
			if x.Direct.present() && !x.movesSite(inbound) {
				if !unclaimed(inspected[port]) {
					return true, fmt.Errorf("%s · агент не подтвердил свободный TCP/%d. Проверьте владельца порта.", nm.Name, port)
				}
				continue
			}
			if port != 443 {
				return true, errors.New("Порт первого входа изменился. Пересоберите план.")
			}
			if err := s.checkSitePort(r, read, nodesByID[node], *x, inspected); err != nil {
				return true, err
			}
			continue
		}
		guard := rw.bindings[node]
		chosen, _ := resolveSafeEntryPort(port, guard.live.Config, nodesByID[node], inspected)
		if sites[node] && takesSiteHTTPS(inbound, chosen) {
			response(w, http.StatusConflict, map[string]string{"code": "flow.site_https_conflict", "field": "advanced.port", "message": siteConflict(nm, inbound), "block_id": block, "node_id": node})
			return true, nil
		}
		if conflict := requestedPortConflict(draftPorts[block], chosen, "TCP", nm, block); conflict != nil {
			response(w, http.StatusConflict, conflict)
			return true, nil
		}
		reviewedPorts[node] = chosen
		if b, ok := approved[node]; ok && chosen != b.BridgePort() {
			return true, tcprelay.ErrBinding
		}
		if isXHTTPTLS(inbound) && chosen != port {
			return true, errors.New("Порт XHTTP + TLS занят. Выберите свободный TCP-порт и пересоберите план.")
		}
		if _, ws := wsStream(inbound); ws && chosen != port {
			return true, errors.New("Порт WebSocket занят. Выберите свободный TCP-порт и пересоберите план.")
		}
		if fronts := plan.Palette.Fronts[node]; len(fronts) > 0 && (chosen != fronts[0].TargetPort || port != chosen) {
			return true, errors.New("Порт принимающей ноды занят или изменился. Проверьте переадресацию.")
		}
		if chosen == 0 {
			response(w, http.StatusConflict, map[string]any{"code": "no_available_entry_port", "node_id": node, "ports": candidates, "message": "Входные порты заняты или недоступны"})
			return true, nil
		}
		move, err := s.reviewSiteReturn(r, read, &plan, guard, inbound)
		if err != nil {
			return true, err
		}
		if move != nil {
			if plan.SiteReturn == nil || *move != *plan.SiteReturn || chosen != move.Port || !unclaimed(inspected[chosen]) {
				return true, errors.New("Условия возврата HTTPS изменились или новый порт занят. Пересоберите план.")
			}
			guard.restoreSite = move
		} else if m := plan.SiteReturn; m != nil && (!recovering || m.Node != node || m.Profile != guard.live.UUID || m.Port != chosen || m.Tag != inbound["tag"] ||
			m.Inbound != findInboundUUID(guard.live.Inbounds, m.Tag) || !firstEntryAllowed(r, read)) {
			return true, errors.New("Назначение входа изменилось. Пересоберите план возврата HTTPS.")
		}
		if err := rw.checkEntryMerge(ctx, guard, nm, inbound, chosen, block); err != nil {
			response(w, http.StatusConflict, map[string]any{"code": "flow.entry_port_conflict", "message": err.Error(), "block_id": block, "node_id": node, "field": "transport"})
			return true, nil
		}
	}
	if err := applyCtx.Err(); err != nil {
		return true, err
	}
	frozenDraft, frozenGraph, err := recordApplyIntent(ctx, s.Database, project, flow, planID, plan.Revision, bundle.DraftVersionID, draftGraphRaw)
	if errors.Is(err, sql.ErrNoRows) {
		response(w, http.StatusConflict, map[string]string{"code": "flow.profile_conflict", "message": "Предыдущее применение изменило Remnawave. Завершите сверку исходного плана перед применением другого черновика."})
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("не удалось сохранить начало применения: %w", err)
	}
	// The committed intent now owns the work until success or reconciliation.
	ctx = applyCtx
	r = r.WithContext(ctx)
	bundle.DraftVersionID = frozenDraft
	draftGraphRaw = frozenGraph
	ha, haErr := s.beginHA(r, read, plan, priorHA)
	if haErr != nil {
		return true, haErr
	}
	defer func() {
		if e := ha.finish("rollback"); e != nil {
			log.Printf("HAProxy rollback for %s: %v", flow, e)
		}
	}()
	if err := access.provision(ctx, rw); err != nil {
		return true, fmt.Errorf("регистрация транзитного доступа: %w", err)
	}
	// 0. Ensure each exit/transit node has its own clean per-node Remnawave profile (axottle-exit-<NAME>)
	//    with real external listeners (dual-stack "::" in inject_hosts mode so IPv4 & IPv6 clients
	//    connect directly), preserved live credentials, matching client-transport chained inbounds
	//    (e.g. xhttp+reality on 127.0.0.1:12053 behind ::2053), and exit inbound UUIDs attached to
	//    the transit service squad (plus the Flow's user squad when directClientAccess is enabled).
	var pushedExits []pushedExitRow
	if transitProfile != nil && len(transitProfile.NodeIDs) > 0 {
		extraSquads := []string{}
		if directClientAccess && bundle.InternalSquadID != "" {
			extraSquads = append(extraSquads, bundle.InternalSquadID)
		}
		liveExits, exitRows, err := ensureExitNodeProfiles(ctx, rw, transitProfile, nodesByID, activeTransit, access.vless, extraSquads, directClientAccess, clientTransport)
		if err != nil {
			return true, fmt.Errorf("configure exit nodes: %w", err)
		}
		for nid, list := range liveExits {
			activeTransit[nid] = list
		}
		pushedExits = exitRows
	}

	// 1. Rebind all transit outbounds in entry profile to the live exit node inbounds
	//    and apply bundle-level balancer strategy settings if configured.
	entryOutbounds, entryRules, entryBalancers, entryObsSelectors, err := rebindTransitOutbounds(entryProfile, transitProfile, activeTransit, nodesByID, &access)
	if err != nil {
		return true, err
	}
	if err := access.attach(ctx, rw, nodesByID); err != nil {
		return true, fmt.Errorf("доступ к транзитным входам: %w", err)
	}
	entryBalancers = applyBundleBalancerStrategy(entryBalancers, bundle.BalancerSettings)
	desiredPingConfig, hasExplicitPingConfig := resolveBundlePingConfig(entryProfile, bundle.BalancerSettings)

	// 1b. Ensure UFW on every referenced transit node allows traffic from every entry node
	//     (and Anywhere when directClientAccess / inject_hosts mode is enabled).
	if err := s.ensureSharedTransitUFW(r, read, entryProfile, entryOutbounds, bindings, nodesByID, directClientAccess); err != nil {
		return true, err
	}

	// Load any previously deployed entry privateKey/shortId/host for idempotent re-apply.
	prevEntryKeys := loadPreviousFlowEntryKeys(ctx, s.Database, flow)

	// 2. Push entry profile(s) to Remnawave for each entry node.
	var pushed []pushedEntry
	var endpoints []entryEndpoint

	// Compute deterministic vlessRouteId (61000..64999) for this Flow so unlimited Flows
	// share ONE clean 0.0.0.0:<port> entry inbound per port on each entry node (exact RU-5 model),
	// PLUS deterministic per-exit vlessRouteIds (50000..59998) so client injectHosts cascades
	// through RU relays can address every EU & AI exit explicitly (just like manual RU cascades).
	routeID := flowVlessRouteID(flow)
	routeIDStr := fmt.Sprintf("%d", routeID)
	exitRouteByTag := buildExitRouteMap(flow, entryOutbounds)

	for _, entryNodeID := range entryProfile.NodeIDs {
		nm, ok := nodesByID[entryNodeID]
		if !ok || nm.RemnawaveNodeID == "" {
			return true, fmt.Errorf("входная нода %s не привязана к Remnawave", entryNodeID)
		}
		rawInbound, blockID, err := pickEntryInbound(entryProfile, entryNodeID)
		if err != nil {
			return true, err
		}
		tag, _ := rawInbound["tag"].(string)
		guard := rw.bindings[entryNodeID]
		liveProf := guard.live
		profileName := liveProf.Name
		if liveProf.UUID == "" {
			profileName = "axottle-entry-" + sanitizeProfileSuffix(nm.Name, entryNodeID)
		}
		existingProfCfg := liveProf.Config
		// Do not reselect after the first write. The live profile may have
		// changed when this node also serves as a transit.
		entryPort := reviewedPorts[entryNodeID]
		rawInbound["port"] = entryPort
		flowconfig.ConfigureXHTTPPing(rawInbound, cfg.DisableXHTTPPing)
		if guard.starter != nil && !guard.starter.CDN {
			if !guard.starter.Direct.present() {
				setRealityTarget(rawInbound, localSiteTarget)
			}
		} else if cdnInbound(rawInbound) {
			if !nm.acceptsCDN(rawInbound) {
				return true, errors.New("Изменился локальный вход CDN.")
			}
		}
		nm.resolveSiteTarget(rawInbound, entryPort)
		ensureEntryInboundCredentials(rawInbound, prevEntryKeys[entryNodeID])

		// Avoid Remnawave HTTP 409 A113 if another (e.g. orphaned) Config Profile already
		// holds this inbound tag while we are merging into a different profile UUID.
		if !profileContainsInboundTag(existingProfCfg, tag) {
			if otherTags, tErr := rw.listAllProfileInboundTags(ctx, liveProf.UUID); tErr == nil && otherTags[tag] {
				newTag := uniqueInboundTag(tag, otherTags)
				rawInbound["tag"] = newTag
				tag = newTag
			}
		}

		// Filter rules/balancers/outbounds for this entry inbound, add per-exit 1-to-1
		// vlessRoute rules (50000..59998) for RU-cascade injectHosts, and stamp Flow vlessRoute.
		origTag, _ := pickEntryInboundTag(entryProfile, entryNodeID)
		nodeRules := filterRulesForInbound(entryRules, origTag)
		if origTag != tag {
			for _, item := range nodeRules {
				if rm, ok := item.(map[string]any); ok {
					rm["inboundTag"] = []any{tag}
				}
			}
		}
		nodeRules = appendPerExitVlessRouteRules(nodeRules, tag, entryOutbounds, exitRouteByTag)
		nodeOuts := entryTransitOutbounds(entryOutbounds, bindings[entryNodeID])
		if plan.Palette.WebPools != nil {
			nodeOuts = webOutbounds(nodeOuts, nodeRules)
		}
		nodeFragment := map[string]any{
			"log": map[string]any{"loglevel": "warning", "dnsLog": false},
			"dns": map[string]any{
				"servers":       []any{"1.1.1.1", "9.9.9.9"},
				"queryStrategy": "UseIP",
			},
			"inbounds":  []any{rawInbound},
			"outbounds": nodeOuts,
			"routing": map[string]any{
				"domainStrategy": "IPIfNonMatch",
				"rules":          nodeRules,
				"balancers":      entryBalancers,
			},
		}
		if len(desiredPingConfig) > 0 {
			nodeFragment["burstObservatory"] = map[string]any{
				"pingConfig": desiredPingConfig,
			}
			if hasExplicitPingConfig {
				nodeFragment["_explicitPingConfig"] = true
			}
		}

		// Check ownership again immediately before merging. saveBoundProfile
		// still compares Remnawave against the untouched live snapshot.
		base, err := rw.entryMergeBase(ctx, guard, nm, rawInbound, entryPort, blockID)
		if err != nil {
			return true, err
		}
		merged, activeTag, err := mergeEntryWithPing(base, nodeFragment, nm.Domain, tag, entryPort, routeIDStr, cfg.DisableXHTTPPing)
		if err != nil {
			return true, fmt.Errorf("merge entry on %s: %w", nm.Name, err)
		}
		// A reused listener may still carry the previous public hostname.
		if nm.localSite {
			for _, raw := range sliceAny(merged["inbounds"]) {
				m, _ := raw.(map[string]any)
				if m["tag"] == activeTag {
					nm.resolveSiteTarget(m, entryPort)
				}
			}
		}
		if err := validateNoPlaceholders(merged); err != nil {
			return true, fmt.Errorf("конфиг для %s содержит незаполненный плейсхолдер: %w", nm.Name, err)
		}
		before := *guard
		saved, err := s.saveEntryProfile(r, read, rw, guard, profileName, merged, activeTag)
		if err != nil {
			return true, fmt.Errorf("remnawave save entry on %s: %w", nm.Name, err)
		}
		profileUUID := saved.UUID
		inboundUUID := findInboundUUID(saved.Inbounds, activeTag)
		// Inbound UUIDs are authoritative after Remnawave reuses a listener.
		// Both visible and injected hosts of this entry use the same override.
		if x, ok := entryProfile.ClientXHTTP[stringVal(rawInbound["tag"])]; ok && inboundUUID != "" {
			rw.inboundXHTTP[inboundUUID] = x
		}
		if inboundUUID == "" || !slices.Contains(inboundIDs(guard.node), inboundUUID) {
			return true, fmt.Errorf("Remnawave не подтвердил активный вход %s", activeTag)
		}
		// On a shared port the first deployed listener owns the credentials, path
		// and local REALITY target. Persist the actual listener for this node.
		for _, item := range sliceAny(merged["inbounds"]) {
			if active := cloneMap(item); active != nil && stringVal(active["tag"]) == activeTag {
				rawInbound = active
				nodeFragment["inbounds"] = []any{active}
				break
			}
		}

		if err := access.verifyEntry(ctx, rw, profileUUID); err != nil {
			return true, fmt.Errorf("проверка каскадов на %s: %w", nm.Name, err)
		}

		// Ensure UFW on the entry node allows external clients on entryPort/tcp.
		if isHysteria(rawInbound) {
			if err := s.checkHysteria(r, read, rw, before, guard, nm, entryPort, activeTag); err != nil {
				if errors.Is(err, errUDPReverted) && !recovering {
					if _, e := s.Database.ExecContext(ctx, "DELETE FROM core_flow_apply_operations WHERE project_id=$1 AND flow_id=$2 AND plan_id=$3 AND revision=$4 AND status='reconciliation_required'", project, flow, planID, plan.Revision); e != nil {
						return true, errors.Join(err, e)
					}
				}
				return true, err
			}
		} else if plan.Palette.WebPools != nil || cdnInbound(rawInbound) || isXHTTPTLS(rawInbound) && before.starter == nil && before.restoreSite == nil {
			// The Remnawave binding may be committed before Xray has picked up a
			// new listener. Never publish an unconfirmed port or open it to everyone.
			wait, cancel := context.WithTimeout(ctx, 45*time.Second)
			err := waitForListener(wait, "TCP", entryPort, func() (portInspectState, bool) {
				st, ok := s.inspectNodePorts(r.WithContext(wait), read, nm.ID, []int{entryPort})[entryPort]
				return st, ok
			}, func() error { return rw.reloadBoundListener(wait, *guard, activeTag) })
			if err == nil && recovering && plan.SiteReturn != nil {
				err = s.resumeSiteReturn(r.WithContext(wait), read, *plan.SiteReturn, guard, activeTag, entryPort)
			}
			cancel()
			if err != nil {
				if before.starter != nil && before.starter.CDN {
					recovery, stop := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
					defer stop()
					err = errors.Join(err, rw.restoreBoundProfile(recovery, before, *guard))
				}
				return true, fmt.Errorf("%s · %w", nm.Name, err)
			}
		}
		if !isHysteria(rawInbound) && plan.Palette.WebPools == nil && !cdnInbound(rawInbound) && !localWeb(rawInbound) {
			s.ensureEntryPortUFW(r, read, entryNodeID, nm, entryPort)
		}

		// Attach inboundUUID to the Flow's Internal Squad.
		if bundle.InternalSquadID != "" && plan.Palette.WebPools == nil {
			if err := rw.addInboundToSquad(ctx, bundle.InternalSquadID, inboundUUID); err != nil {
				return true, fmt.Errorf("remnawave update squad: %w", err)
			}
		}

		remark := strings.TrimSpace(bundle.DisplayName)
		if remark == "" {
			remark = bundle.Name
		}
		hostAddr := nm.Domain
		if hostAddr == "" {
			hostAddr = nm.IP
		}
		ss, isWS := wsStream(rawInbound)

		delete(nodeFragment, "_explicitPingConfig")
		fragBytes, _ := json.Marshal(nodeFragment)
		outTags := make([]string, 0, len(nodeOuts))
		for _, o := range nodeOuts {
			if m, ok := o.(map[string]any); ok {
				if ot, _ := m["tag"].(string); ot != "" {
					outTags = append(outTags, ot)
				}
			}
		}
		pushed = append(pushed, pushedEntry{
			NodeID:        entryNodeID,
			NodeName:      nm.Name,
			RemnaNodeID:   nm.RemnawaveNodeID,
			ProfileUUID:   profileUUID,
			ProfileName:   profileName,
			InboundUUID:   inboundUUID,
			InboundTag:    activeTag,
			EntryBlock:    entryProfile.InboundBlockIDs[origTag],
			HostRemark:    remark,
			HostAddress:   hostAddr,
			SNI:           entrySNI(rawInbound, hostAddr),
			HostPort:      entryPort,
			TransportPath: entryPath(rawInbound),
			XHTTPTLS:      isXHTTPTLS(rawInbound),
			FragmentJSON:  fragBytes,
			InboundTags:   []string{activeTag},
			OutboundTags:  outTags,
		})
		rw.delivery.transportHost[inboundUUID] = entryTransportHost(rawInbound)
		if b, ok := approved[entryNodeID]; ok {
			pushed[len(pushed)-1].setRelay(b)
		}
		if fronts := plan.Palette.Fronts[entryNodeID]; len(fronts) > 0 {
			pe := &pushed[len(pushed)-1]
			pe.HostAddress, pe.HostPort = fronts[0].Address, fronts[0].Port
		}
		if y, ok := plan.Palette.Yandex[entryNodeID]; ok {
			if !nm.acceptsCDN(rawInbound) {
				return true, errors.New("Вход CDN изменился при применении. Проверьте профиль.")
			}
			pe := &pushed[len(pushed)-1]
			pe.CDN, pe.HostAddress, pe.SNI, pe.HostPort = true, y.Address, y.Address, 443
		}
		if isWS {
			pe := &pushed[len(pushed)-1]
			pe.WSHost = wsSettings(ss).Host
			if plan.Palette.WebPools != nil {
				pe.WSHost = pe.HostAddress
			}
			pe.SNI = pe.WSHost
		}
		pe := &pushed[len(pushed)-1]
		endpoint := entryEndpointFor(rawInbound, nm, blockID)
		endpoint.ClientAddress, endpoint.ClientPort, endpoint.SNI = pe.HostAddress, pe.HostPort, pe.SNI
		if pe.CDN || pe.XHTTPTLS || pe.WSHost != "" {
			endpoint.Host = pe.SNI
		}
		pe.ClientHost = endpoint.Host
		endpoints = append(endpoints, endpoint)
	}
	_ = entryObsSelectors

	// 2b. Reconcile hidden injectHosts targets & XRAY_JSON Subscription Template
	//     according to the Flow's selected configurator mode, then upsert the
	//     public visible Host(s) bound to that template.
	if len(udpPorts) > 0 {
		routeID = 0
	}
	relays := make([]injectRelayTarget, 0, len(pushed))
	for _, pe := range pushed {
		relays = append(relays, injectRelayTarget{
			NodeID:       pe.NodeID,
			NodeName:     pe.NodeName,
			Address:      pe.HostAddress,
			Port:         pe.HostPort,
			SNI:          pe.SNI,
			Path:         pe.TransportPath,
			WSHost:       pe.WSHost,
			CDN:          pe.CDN,
			XHTTPTLS:     pe.XHTTPTLS,
			ProfileUUID:  pe.ProfileUUID,
			InboundUUID:  pe.InboundUUID,
			VlessRouteID: routeID,
		})
	}
	for _, pe := range pushed {
		for i, front := range plan.Palette.Fronts[pe.NodeID] {
			if i == 0 {
				continue
			}
			relays = append(relays, injectRelayTarget{NodeID: pe.NodeID, NodeName: fmt.Sprintf("%s-ha-%d", pe.NodeName, i+1), Address: front.Address, Port: front.Port, SNI: pe.SNI, Path: pe.TransportPath, WSHost: pe.WSHost, ProfileUUID: pe.ProfileUUID, InboundUUID: pe.InboundUUID, VlessRouteID: routeID})
		}
	}
	topo := extractInjectTopology(entryProfile, entryOutbounds, entryRules, entryBalancers, activeTransit, nodesByID, relays, clientTransport, exitRouteByTag, access.selected)
	if plan.Palette.ViaEntry {
		topo = injectTopology{Relays: relays}
		if wp := plan.Palette.WebPools; wp != nil {
			topo, err = wp.split(relays)
			if err != nil {
				return true, err
			}
		}
	}
	if plan.Palette.WebPools != nil && bundle.InternalSquadID != "" {
		ids := make([]string, 0, len(pushed))
		for _, pe := range pushed {
			ids = append(ids, pe.InboundUUID)
		}
		if err := rw.addInboundsToSquad(ctx, bundle.InternalSquadID, ids); err != nil {
			return true, fmt.Errorf("remnawave update squad: %w", err)
		}
	}
	templateUUID, hiddenCount, err := reconcileConfiguratorClientDelivery(ctx, rw, s.Database, flow, configMode, bundle, hostsBefore, topo, clientTransport)
	if err != nil {
		return true, fmt.Errorf("configure client delivery (%s): %w", configMode, err)
	}
	for i := range pushed {
		// In injectHosts modes, publish ONE clean public carrier Host for the Flow
		// (all entry relays & direct exits are injected dynamically via hidden hosts).
		if (configMode == ConfiguratorModeInjectHosts || configMode == ConfiguratorModeInjectHostsRelays) && i > 0 {
			continue
		}
		pe := &pushed[i]
		pubFP := strings.TrimSpace(clientTransport.Fingerprint)
		if pubFP == "" {
			pubFP = "firefox"
		}
		params := hostUpsertParams{
			Remark:               pe.HostRemark,
			Address:              pe.HostAddress,
			Port:                 pe.HostPort,
			SNI:                  pe.SNI,
			Path:                 pe.TransportPath,
			WSHost:               pe.WSHost,
			CDN:                  pe.CDN,
			XHTTPTLS:             pe.XHTTPTLS,
			Fingerprint:          pubFP,
			ServerDescription:    bundle.ServerDescription,
			ProfileUUID:          pe.ProfileUUID,
			InboundUUID:          pe.InboundUUID,
			VlessRouteID:         routeID,
			IncludeSquadID:       bundle.InternalSquadID,
			IsHidden:             false,
			XrayJSONTemplateUUID: templateUUID,
		}
		var hostUUID string
		if len(udpPorts) > 0 {
			params.Hysteria = true
			hostUUID, err = rw.upsertHost(ctx, prevHostByNode[pe.NodeID], params)
		} else if configMode == ConfiguratorModeServerBalancer {
			hostUUID, err = rw.upsertHost(ctx, prevHostByNode[pe.NodeID], params)
		} else {
			hostUUID, err = rw.publishInjectHost(ctx, prevHostByNode, params)
		}
		if err != nil {
			return true, fmt.Errorf("remnawave upsert host: %w", err)
		}
		pe.HostUUID = hostUUID
		pe.ClientHost = rw.delivery.expected[hostUUID].host
		endpoints[i].Host = pe.ClientHost
	}
	if err := rw.verifyDelivery(ctx); err != nil {
		return true, err
	}
	for _, id := range rw.delivery.retire {
		if err := rw.deleteHost(ctx, id); err != nil {
			return true, fmt.Errorf("не удалось удалить устаревшую скрытую запись: %w", err)
		}
	}
	if err := rw.restorePublicHostOrder(ctx, hostsBefore, pushed, prevHostByNode, routeID, configMode != ConfiguratorModeServerBalancer); err != nil {
		return true, fmt.Errorf("remnawave restore host order: %w", err)
	}

	if access.system != nil {
		if err := access.syncSystem(ctx, rw, access.system.required, true); err != nil {
			return true, fmt.Errorf("проверка System: %w", err)
		}
	}
	if err := ha.finish("commit"); err != nil {
		return true, err
	}
	var retired []priorWebEntry
	var retiredErr error
	if plan.WebDelivery != nil {
		retired, retiredErr = previousWebEntries(ctx, s.Database, project, connID, flow, pushed)
	}
	// 3. Commit applied state in PostgreSQL so Axottle UI shows "applied" and
	//    Xray JSON (pointjson) sees the published host points immediately.
	newVersionID, newVersionNum, err := commitSharedTransitApply(ctx, s.Database, commitParams{
		Project:      project,
		Flow:         flow,
		PlanID:       planID,
		Revision:     revision,
		DraftID:      bundle.DraftVersionID,
		DraftGraph:   draftGraphRaw,
		Actor:        actor,
		RequestID:    requestID,
		ConnectionID: connID,
		PushedNodes:  pushed,
		PushedExits:  pushedExits,
		TransitCount: len(activeTransit),
		HANodes:      slices.Sorted(maps.Keys(plan.Palette.HA)),
	})
	if err != nil {
		return true, fmt.Errorf("commit apply state: %w", err)
	}

	// Monitoring is auxiliary. A transient failure must not turn a committed
	// deployment into an Apply error or encourage retrying host writes.
	healthCtx, cancelHealth := context.WithTimeout(ctx, 10*time.Second)
	healthEntries := slices.Clone(pushed)
	if directClientAccess {
		for _, ex := range topo.PrimaryExits {
			healthEntries = append(healthEntries, pushedEntry{InboundUUID: ex.InboundUUID})
		}
		if len(topo.AIDomains) > 0 {
			for _, ex := range topo.AIExits {
				healthEntries = append(healthEntries, pushedEntry{InboundUUID: ex.InboundUUID})
			}
		}
	}
	if err := syncHealthEntries(healthCtx, s.Database, rw, connID, healthEntries); err != nil {
		log.Printf("health entry sync failed for applied flow=%s version=%d", flow, newVersionNum)
	}
	cancelHealth()
	cleanupNotes := retireWebEntries(ctx, s.Database, rw, nodesByID, retired, retiredErr)

	log.Printf("shared-transit apply succeeded: flow=%s mode=%s version=%d (%s) entries=%d hidden=%d tpl=%s elapsed=%s",
		flow, configMode, newVersionNum, newVersionID, len(pushed), hiddenCount, templateUUID, time.Since(started).Round(time.Millisecond))

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Axottle-Apply-Receipt", "verified")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":            "applied",
		"apply_version_id":  newVersionID,
		"version_number":    newVersionNum,
		"compile_plan_id":   planID,
		"health":            "healthy",
		"shared_transit":    true,
		"configurator_mode": configMode,
		"template_uuid":     templateUUID,
		"hidden_hosts":      hiddenCount,
		"verified_hosts":    len(rw.delivery.expected),
		"entry_endpoints":   endpoints,
		"cleanup_notes":     cleanupNotes,
	})
	return true, nil
}
