package flowtools

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/auth"
	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"github.com/looksmm/AxottleV2/internal/geoassets"
)

const directDeliveryVersion = 22

// DirectCompile handles POST /api/v1/connection-units/<flow>/compile and
// GET /api/v1/connection-units/<flow>/compile-plan directly in Go from Postgres
// without calling the closed Axottle Engine. For unsupported graph types or
// when no DB is attached, it returns
// false so the caller cleanly falls back to the upstream Engine proxy.
func (s *LocalReality) DirectCompile(w http.ResponseWriter, r *http.Request, read Reader) bool {
	if s == nil || s.Database == nil {
		return false
	}
	flow := CompileResource(r)
	project := r.Header.Get("X-Axottle-Project")
	if flow == "" || !identifier.MatchString(project) {
		return false
	}
	// Verify operator authorization before reading or compiling a Flow.
	var actor struct {
		Username    string   `json:"username"`
		IsAdmin     bool     `json:"is_admin"`
		IsSuper     bool     `json:"is_bootstrap_superuser"`
		Permissions []string `json:"permissions"`
	}
	if code := read(r, "/api/v1/auth/me", &actor); code != http.StatusOK {
		return false
	}
	if code := flowAccess(r, read, flow, project); code != http.StatusOK {
		w.WriteHeader(code)
		return true
	}
	if r.Method == http.MethodPost {
		if !actor.IsSuper && !actor.IsAdmin && !(&auth.Admin{Permissions: actor.Permissions}).Can(auth.PermUnitsApply) {
			return false
		}
		raw, handled, err := s.compileFlowFromDB(r, read, project, flow)
		if !handled {
			return false
		}
		if err != nil {
			log.Printf("direct-compile failed for flow=%s: %v", flow, err)
			response(w, http.StatusServiceUnavailable, map[string]string{"error": "Не удалось собрать план Flow. Проверьте настройки конфигуратора."})
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Axottle-Compiler", "direct-go")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return true
	}

	// GET /compile-plan: return the latest compiled plan for the current draft
	// version directly from Postgres without triggering live node checks.
	raw, ok := loadLatestCompilePlanJSON(r.Context(), s.Database, project, flow)
	if !ok {
		// The paired adapter delegates cache misses to its read endpoint.
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Axottle-Compiler", "direct-go")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(directCanvasIssues(raw))
	return true
}

// Cached plans from earlier versions used the synthetic member ID for
// navigation. The canvas only contains the pool. Keep the precise member in
// params.block_ids and in the agent job for correlation.
func directCanvasIssues(raw []byte) []byte {
	if !bytes.Contains(raw, []byte(`"flow.node_reality_check_failed"`)) || !bytes.Contains(raw, []byte("/pool/")) {
		return raw
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil || doc["compiler"] != "direct-go" {
		return raw
	}
	changed := false
	for _, v := range sliceAny(doc["issues"]) {
		issue, _ := v.(map[string]any)
		if issue["code"] != "flow.node_reality_check_failed" {
			continue
		}
		id := stringVal(issue["block_id"])
		if parent, _, pooled := strings.Cut(id, "/pool/"); pooled && validDirectBlockID(id) {
			issue["block_id"] = parent
			changed = true
		}
	}
	if changed {
		if updated, err := json.Marshal(doc); err == nil {
			return updated
		}
	}
	return raw
}

func loadLatestCompilePlanJSON(ctx context.Context, db *sql.DB, project, flow string) ([]byte, bool) {
	raw, ok, _ := readCompilePlan(ctx, db, project, flow)
	return raw, ok
}

// A stale plan needs a new compile. A database failure must not be presented
// to the editor as an uncompiled draft.
func readCompilePlan(ctx context.Context, db *sql.DB, project, flow string) ([]byte, bool, error) {
	var raw string
	var matches bool
	err := db.QueryRowContext(ctx, `SELECT p.summary_json::text,
 coalesce(p.summary_json#>'{bundle_snapshot,balancer_settings}','{}'::jsonb) = coalesce(b.balancer_settings_json,'{}'::jsonb)
 FROM connection_bundles b JOIN flow_compile_plans p ON p.bundle_id=b.id
 WHERE b.id=$1 AND b.project_id=$2 AND p.version_id=b.draft_version_id AND EXISTS (SELECT FROM flow_graphs g WHERE g.bundle_id=b.id AND g.version_id=b.draft_version_id)
 AND NOT EXISTS (SELECT FROM flow_graphs g WHERE g.bundle_id=b.id AND g.version_id=b.draft_version_id AND g.updated_at>p.created_at)
 ORDER BY p.created_at DESC LIMIT 1`, flow, project).Scan(&raw, &matches)
	if err != nil && err != sql.ErrNoRows {
		return nil, false, err
	}
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, false, nil
	}
	var cached struct {
		Delivery   *wsDelivery       `json:"websocket_delivery"`
		WebSockets []json.RawMessage `json:"websocket_entries"`
		Snapshot   struct {
			Blocks []dcBlock `json:"blocks"`
		} `json:"graph_snapshot"`
		Palette         palettePlan                 `json:"palette"`
		Paths           flowconfig.RelayPaths       `json:"tcp_relay_paths"`
		Relays          map[string]tcprelay.Binding `json:"tcp_relay_endpoints"`
		PoolVersions    map[string]string           `json:"pool_versions"`
		NodeDomains     map[string]string           `json:"node_domains"`
		SiteChecks      map[string]bool             `json:"site_checks"`
		GeoDirect       *geoassets.Policy           `json:"geo_direct"`
		DeliveryVersion int                         `json:"delivery_version"`
		Compiler        string                      `json:"compiler"`
		Roles           map[string]string           `json:"node_roles"`
		Configurator    flowconfig.Settings         `json:"configurator"`
	}
	if err = json.Unmarshal([]byte(raw), &cached); err != nil {
		return nil, false, err
	}
	geo, err := geoassets.Load(ctx, db, project, flow)
	if err != nil {
		return nil, false, err
	}
	if !geo.Equal(cached.GeoDirect) {
		return nil, false, nil
	}
	if cached.Compiler == "direct-go" {
		// Plans predating WS validation lack reviewed endpoint identities.
		if len(cached.WebSockets) > 0 && cached.Delivery == nil {
			return nil, false, nil
		}
		if len(cached.WebSockets) == 0 {
			for _, b := range cached.Snapshot.Blocks {
				if b.Data["pool_transport"] == "ws_tls" || b.Type == "entry_node" && transportName(b.Data, "transport") == "ws" {
					return nil, false, nil
				}
			}
		}
		if len(cached.Palette.Resources) > 0 {
			_, v, e := readPark(ctx, db, project, cached.Palette.Resources)
			if e != nil || cached.Palette.checkVersions(v) != nil {
				return nil, false, e
			}
		}
		if len(cached.PoolVersions) > 0 {
			for id, want := range cached.PoolVersions {
				pool, err := loadCompilePool(ctx, db, project, id)
				if err != nil && err != sql.ErrNoRows {
					return nil, false, err
				}
				if err != nil || poolDigest(pool) != want {
					return nil, false, nil
				}
			}
		}
		if len(cached.Roles) > 0 {
			roles, e := loadNodeRoles(ctx, db, project)
			if e != nil {
				return nil, false, e
			}
			for id, role := range cached.Roles {
				if roles[id] != role {
					return nil, false, nil
				}
			}
		}
		if len(cached.NodeDomains) > 0 {
			nodes, e := loadProjectNodes(ctx, db, project)
			if e != nil || !domainsMatch(cached.NodeDomains, nodes) {
				return nil, false, e
			}
		}
		if len(cached.SiteChecks) > 0 {
			sites, err := projectSites(ctx, db, project)
			if err != nil || sites == nil {
				return nil, false, err
			}
			for id, ready := range cached.SiteChecks {
				if sites[id] != ready {
					return nil, false, nil
				}
			}
		}
		current, _, err := flowstore.Load(ctx, db, flow)
		if err != nil {
			return nil, false, err
		}
		latest, e := flowstore.ResolveRelayPaths(ctx, db, project, cached.Paths, current.Relays)
		if e != nil || !cached.Paths.Consistent(current.Relays) || !maps.Equal(cached.Relays, latest) || cached.Configurator != current || !matches || cached.DeliveryVersion != directDeliveryVersion {
			return nil, false, nil
		}
	}
	// Older direct plans have no node measurements. Never display their empty
	// preflight as a successful loopback check.
	var old realityPlan
	if json.Unmarshal([]byte(raw), &old) == nil && len(old.Reality.Targets) == 0 {
		if targets := old.directLoopbacks(); len(targets) > 0 {
			var doc map[string]any
			if json.Unmarshal([]byte(raw), &doc) == nil {
				setDirectRealityResults(doc, resultStates(targets, "node_check_required"))
				updated, err := json.Marshal(doc)
				return updated, err == nil, err
			}
		}
	}
	// Ensure legacy plans with stale panel-side loopback/UFW errors don't leak through on GET.
	var plan compiledPlanDoc
	if json.Unmarshal([]byte(raw), &plan) == nil {
		if strings.Contains(raw, `"flow.reality_target_preflight_failed"`) || strings.Contains(raw, `"will_open"`) || strings.Contains(raw, `"flow.firewall_preflight_failed"`) {
			ufwOpen := func(nodeID string, port int, srcIP string) bool {
				return isPortOpenInUFW(ctx, db, nodeID, port, []string{srcIP})
			}
			if rewritten, changed, rErr := rewriteSharedTransitPlanJSON([]byte(raw), plan, ufwOpen); rErr == nil && changed {
				return rewritten, true, nil
			}
		}
	}
	return []byte(raw), true, nil
}

type dcBundle struct {
	ID               string
	Name             string
	DisplayName      string
	Mode             string
	Status           string
	ProjectID        string
	DraftVersionID   string
	InternalSquadID  string
	BalancerSettings map[string]any
}

type dcBlock = flowconfig.GraphBlock
type dcEdge = flowconfig.GraphEdge

type dcPool struct {
	UpdatedAt time.Time
	ID        string
	Name      string
	Policy    map[string]any
	Blocks    []dcBlock
	Edges     []dcEdge
	Members   map[string]dcPoolMember
}

type dcPoolMember struct {
	NodeID   string
	Enabled  bool
	Drained  bool
	Priority int
	Weight   int
}

type dcCompileInput struct {
	Park             parkInventory
	ResourceVersions resourceKeys
	Relays           map[string]tcprelay.Binding
	RelayOptions     []tcprelay.Binding
	RelayError       error
	PublishedBridges map[string]bool
	Roles            map[string]string
	Sites            map[string]bool
	GeoDirect        *geoassets.Policy
	Configurator     flowconfig.Settings
	Bundle           dcBundle
	GraphID          string
	GraphUpdated     time.Time
	BundleUpdated    time.Time
	Blocks           []dcBlock
	Edges            []dcEdge
	Pools            map[string]dcPool
	Nodes            map[string]nodeMeta
}

func (s *LocalReality) compileFlowFromDB(r *http.Request, read Reader, project, flow string) ([]byte, bool, error) {
	ctx, db := r.Context(), s.Database
	in, ok, err := loadDirectCompileInput(ctx, db, project, flow)
	if err != nil || !ok {
		return nil, ok, err
	}
	doc, supported, err := buildDirectCompilePlan(in)
	if !supported || err != nil {
		return nil, supported, err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, true, err
	}
	var entries compiledPlanDoc
	if err = json.Unmarshal(raw, &entries); err != nil {
		return nil, true, err
	}
	if r.Method == http.MethodPost {
		s.reviewWebDelivery(ctx, project, doc, entries.WebDelivery, in.Nodes)
	}
	s.planBindings(r, read, project, in.Nodes, doc, &entries)
	doc["entry_endpoints"] = plannedEntries(&entries, in.Nodes)
	if prior, err := appliedEntries(ctx, db, project, flow); err == nil && len(prior) > 0 {
		doc["applied_entries"] = prior
	}
	raw, err = json.Marshal(doc)
	if err != nil {
		return nil, true, err
	}
	var p realityPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, true, err
	}
	if targets := p.directLoopbacks(); len(targets) > 0 {
		results := resultStates(targets, "node_check_required")
		if r.Method == http.MethodPost {
			results = s.checkDirectTargets(r, read, p, targets)
		}
		setDirectRealityResults(doc, results)
		raw, err = json.Marshal(doc)
		if err != nil {
			return nil, true, err
		}
	}
	planID := stringVal(doc["id"])
	status := stringVal(doc["status"])
	issues, _ := doc["issues"].([]map[string]any)
	errs := make([]map[string]any, 0)
	warns := make([]map[string]any, 0)
	for _, iss := range issues {
		switch stringVal(iss["severity"]) {
		case "error":
			errs = append(errs, iss)
		case "warning":
			warns = append(warns, iss)
		}
	}
	errsJSON, _ := json.Marshal(errs)
	warnsJSON, _ := json.Marshal(warns)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, true, fmt.Errorf("begin compile tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Network checks run outside the transaction. A concurrent graph save or
	// version change must invalidate their result before it becomes applicable.
	if err = lockCompileInput(ctx, tx, in); err != nil {
		return nil, true, err
	}
	if _, err := tx.ExecContext(ctx, `
    INSERT INTO flow_compile_plans (id, bundle_id, version_id, status, summary_json, diff_json, warnings_json, errors_json, created_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, '{}'::jsonb, $6::jsonb, $7::jsonb, now())`,
		planID, in.Bundle.ID, in.Bundle.DraftVersionID, status, string(raw), string(warnsJSON), string(errsJSON),
	); err != nil {
		return nil, true, fmt.Errorf("insert flow_compile_plans: %w", err)
	}
	// Compiling a plan changes readiness, not the editor's input revision.
	// Keep the revision checked by lockCompileInput valid for the next save.
	if status == "compiled" {
		if _, err = tx.ExecContext(ctx, `
			UPDATE connection_bundles
			SET status = 'ready_to_apply'
			WHERE id = $1 AND project_id = $2 AND status = 'draft'`,
			in.Bundle.ID, project,
		); err != nil {
			return nil, true, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, true, fmt.Errorf("commit compile plan: %w", err)
	}
	// Only the freshly compiled response receives the installer. Both API
	// adapters use this path. Never persist executable content in a plan.
	if files := nginxLogInstallers(doc); len(files) > 0 {
		doc["nginx_log_installers"] = files
		raw, err = json.Marshal(doc)
	}
	return raw, true, err
}

// A loopback address belongs to the node assigned to this inbound.
func (p realityPlan) directLoopbacks() []localSelection {
	var out []localSelection
	for _, pr := range p.Profiles {
		for _, in := range pr.Body.Inbounds {
			if in.Stream.Security != "reality" {
				continue
			}
			host, portText, err := net.SplitHostPort(in.Stream.Reality.Target)
			if err != nil {
				continue
			}
			ip, ipErr := netip.ParseAddr(host)
			if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
				ip = netip.AddrFrom4([4]byte{127, 0, 0, 1})
			} else if ipErr != nil || !ip.Unmap().IsLoopback() {
				continue
			}
			port, err := strconv.ParseUint(portText, 10, 16)
			target := localTarget{Address: in.Stream.Reality.Target, SNI: firstNonEmpty(in.Stream.Reality.Names...), Fingerprint: pr.Fingerprints[in.Tag], Limit: 8192}
			if err == nil && port > 0 {
				target.Address = netip.AddrPortFrom(ip.Unmap(), uint16(port)).String()
			}
			if target.Fingerprint == "" {
				target.Fingerprint = "chrome"
			}
			nodes := pr.Nodes[in.Tag]
			if len(nodes) == 0 {
				nodes = []string{""}
			}
			for _, node := range nodes {
				t := localSelection{Node: node, Block: pr.Block[in.Tag], Target: target}
				// The exit is shared across delivery modes. Another Flow can
				// have added client listeners to a relay-only node, moving its
				// WARP hop. Verify the pair here and the live chain at probe time.
				if p.Compiler == "direct-go" && pr.Role == "transit" &&
					pr.Body.exitPair(in, t, pr.Nodes, pr.Block) {
					t.mergedPort = in.Port
				}
				out = append(out, t)
			}
		}
	}
	return out
}

// A pool member is identified by its canvas block and its own pool block.
// The composite key is local to the compiler, never a node ID or a URL path.
func validDirectBlockID(id string) bool {
	parent, member, pooled := strings.Cut(id, "/pool/")
	return identifier.MatchString(parent) && (!pooled || identifier.MatchString(member))
}

func (s *LocalReality) checkDirectTargets(r *http.Request, read Reader, p realityPlan, targets []localSelection) []nodeResult {
	if len(targets) > 32 || !nativeWrite(r) || authorize(r, read, "nodes.operate") != http.StatusOK {
		return resultStates(targets, "node_check_required")
	}
	for _, t := range targets {
		_, local := parseLoopbackAddrPort(t.Target.Address)
		if !local || !identifier.MatchString(t.Node) || !validDirectBlockID(t.Block) || !localName.MatchString(t.Target.SNI) || len(t.Target.SNI) > 253 || !slices.Contains([]string{"chrome", "firefox", "safari", "ios", "edge", "android"}, t.Target.Fingerprint) {
			return resultStates(targets, "node_check_required")
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	targets = slices.Clone(targets)
	if err := s.resolveExitTargets(ctx, p.Project, targets); err != nil {
		log.Printf("direct-compile read exit profile flow=%s: %v", p.Flow, err)
		return resultStates(targets, "profile_unavailable")
	}
	return s.probePlan(r.WithContext(ctx), read, p, targets)
}

func setDirectRealityResults(doc map[string]any, results []nodeResult) {
	entries := make([]map[string]any, 0, len(results))
	// The draft compiler produces typed slices. Legacy persisted documents are
	// decoded with ordinary JSON types, so preserve existing issues in both cases.
	issues, typed := doc["issues"].([]map[string]any)
	if !typed {
		for _, item := range sliceAny(doc["issues"]) {
			if issue, ok := item.(map[string]any); ok {
				issues = append(issues, issue)
			}
		}
	}
	status := "ready"
	for _, result := range results {
		t := result.target
		state := result.state
		if state == "planned_ready" {
			state = "listener_missing"
		}
		entry := map[string]any{"target": t.Target.Address, "server_name": t.Target.SNI, "fingerprint": t.Target.Fingerprint, "block_ids": []string{t.Block}, "node_id": t.Node, "status": state, "message": nodeReasons[state]}
		if t.Name != "" {
			entry["node_name"] = t.Name
		}
		if t.configuredTarget != "" {
			entry["configured_target"] = t.configuredTarget
		}
		if result.job != "" {
			entry["probe_source"] = "node"
		}
		if state == "ready" {
			entry["largest_server_record_bytes"] = result.largest
			entry["server_record_limit_bytes"] = t.Target.Limit
		} else {
			status = "blocked"
			doc["status"] = "failed"
			// The panel-side issue text claims a TLS handshake was attempted
			// from Core, even for an unmeasured, node-local target.
			canvasID, _, _ := strings.Cut(t.Block, "/pool/")
			issues = append(issues, map[string]any{"code": "flow.node_reality_check_failed", "message": nodeRealityMessage(t.Target.SNI, state), "severity": "error", "field": "reality.dest", "block_id": canvasID, "params": entry})
		}
		entries = append(entries, entry)
	}
	doc["issues"] = issues
	doc["reality_preflight"] = map[string]any{"status": status, "targets": entries}
	if status == "ready" {
		doc["local_reality_checked_at"] = time.Now().UTC()
	} else {
		delete(doc, "local_reality_checked_at")
	}
}

func loadDirectCompileInput(ctx context.Context, db *sql.DB, project, flow string) (dcCompileInput, bool, error) {
	var in dcCompileInput
	var balRaw string
	err := db.QueryRowContext(ctx, `
		SELECT id, name, coalesce(display_name,''), coalesce(mode,'standalone'), coalesce(status,'draft'),
		       project_id, coalesce(draft_version_id,''), coalesce(internal_squad_id,''),
		       coalesce(balancer_settings_json::text, '{}'),updated_at
		FROM connection_bundles
		WHERE id=$1 AND project_id=$2`,
		flow, project,
	).Scan(
		&in.Bundle.ID, &in.Bundle.Name, &in.Bundle.DisplayName, &in.Bundle.Mode, &in.Bundle.Status,
		&in.Bundle.ProjectID, &in.Bundle.DraftVersionID, &in.Bundle.InternalSquadID, &balRaw, &in.BundleUpdated,
	)
	if err == sql.ErrNoRows {
		return in, false, nil
	}
	if err != nil {
		return in, true, err
	}
	if in.Bundle.DraftVersionID == "" {
		return in, false, nil
	}
	in.GeoDirect, err = geoassets.Load(ctx, db, project, flow)
	if err != nil {
		return in, true, fmt.Errorf("read GeoAssets Direct: %w", err)
	}
	in.Configurator, _, err = flowstore.Load(ctx, db, flow)
	if err != nil {
		return in, true, fmt.Errorf("read flow configurator: %w", err)
	}

	in.Bundle.BalancerSettings = map[string]any{}
	if balRaw != "" && balRaw != "{}" {
		_ = json.Unmarshal([]byte(balRaw), &in.Bundle.BalancerSettings)
	}

	// Never compile a published or historical graph in place of a missing draft.
	err = db.QueryRowContext(ctx, `SELECT id,updated_at FROM flow_graphs WHERE bundle_id=$1 AND version_id=$2 ORDER BY updated_at DESC LIMIT 1`, flow, in.Bundle.DraftVersionID).Scan(&in.GraphID, &in.GraphUpdated)
	if err == sql.ErrNoRows {
		return in, false, nil
	}
	if err != nil {
		return in, true, err
	}
	in.Blocks, in.Edges, err = flowstore.ReadGraph(ctx, db, flow, in.GraphID)
	if err != nil {
		return in, true, err
	}
	if len(in.Blocks) == 0 {
		return in, false, nil
	}
	poolIDs := map[string]bool{}
	for _, blk := range in.Blocks {
		if gid := strings.TrimSpace(stringVal(blk.Data["node_group_id"])); gid != "" {
			poolIDs[gid] = true
		}
	}
	if flowconfig.HasRelay(in.Blocks) || in.Configurator.Relays != "" {
		in.RelayOptions, in.RelayError = tcprelaystore.Available(ctx, db, project)
		in.Blocks, in.Edges, err = flowconfig.ProjectRelays(flow, in.Blocks, in.Edges, in.Configurator.Relays, in.RelayOptions)
		if err != nil {
			return in, true, err
		}
	}

	// The presence of an entry block alone used to imply direct delivery.
	// Once a published entry uses a relay, require an explicit path if its
	// relay is removed. Keep unrelated legacy graphs working.
	var previous string
	err = db.QueryRowContext(ctx, `
        SELECT coalesce(jsonb_object_agg(r.metadata_json->>'node_id', true),'{}'::jsonb)::text
        FROM flow_generated_resources r JOIN connection_bundles b
          ON b.id=r.bundle_id AND b.active_version_id=r.version_id
        WHERE b.project_id=$1 AND b.id=$2 AND r.resource_type='remnawave_config_profile'
          AND coalesce(r.metadata_json->>'tcp_relay_id','')<>''
          AND coalesce(r.metadata_json->>'node_id','')<>''`, project, flow).Scan(&previous)
	if err != nil {
		return in, true, fmt.Errorf("read published relay entries: %w", err)
	}
	if err = json.Unmarshal([]byte(previous), &in.PublishedBridges); err != nil {
		return in, true, err
	}

	// Load referenced transit pools.
	in.Pools = map[string]dcPool{}
	for gid := range poolIDs {
		p, err := loadCompilePool(ctx, db, project, gid)
		if err != nil {
			return in, true, fmt.Errorf("read transit pool: %w", err)
		}
		in.Pools[gid] = p
	}

	nodes, err := loadProjectNodes(ctx, db, project)
	if err != nil {
		return in, true, err
	}
	in.Nodes = nodes
	if keys := graphResources(in); len(keys) != 0 {
		in.Park, in.ResourceVersions, err = readPark(ctx, db, project, keys)
		if err != nil {
			return in, true, err
		}
	}
	in.Roles, err = loadNodeRoles(ctx, db, project)
	if err != nil {
		return in, true, err
	}
	in.Sites, err = projectSites(ctx, db, project)
	return in, true, err
}

func loadNodeRoles(ctx context.Context, db *sql.DB, project string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT n.id,s.value_json->>'role' FROM nodes n JOIN system_settings s ON s.key='node.role.v1.'||n.id WHERE n.project_id=$1 AND n.status<>'removed'`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := map[string]string{}
	for rows.Next() {
		var id, role string
		if err := rows.Scan(&id, &role); err != nil {
			return nil, err
		}
		roles[id] = role
	}
	return roles, rows.Err()
}
func roleIssue(role string, entry bool, mode string) string {
	switch role {
	case "standby":
		return "Нода в резерве. Проверьте её готовность перед применением."
	case "entry":
		if !entry {
			return "Для ноды выбрана роль входа, здесь она будет выходом."
		}
	case "transit":
		if entry || mode == ConfiguratorModeInjectHosts {
			return "Нода предназначена только для транзита. Текущая схема разрешает прямое подключение клиентов."
		}
	case "exit":
		if entry {
			return "Для ноды выбрана роль выхода, здесь она будет входом."
		}
	}
	return ""
}
func dcShortHash(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
}

func dcPrefix12(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

func dcRandomHex16() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func buildDirectCompilePlan(in dcCompileInput) (map[string]any, bool, error) {
	originalBlocks, originalEdges := in.Blocks, in.Edges
	for _, b := range originalBlocks {
		if !flowconfig.SupportsBlock(b.Type, false) {
			return nil, false, nil
		}
	}
	// Keep the full graph snapshot for editing and restore, but use exactly
	// the same set of active proxies as graphResources for the runtime plan.
	var detached []string
	in.Blocks, detached = in.routedBlocks()
	var palette paletteCompiler
	palette.prepare(&in)
	blocksByID := map[string]dcBlock{}
	var entryBlocks []dcBlock
	var internetBlockID string
	for _, b := range in.Blocks {

		blocksByID[b.ID] = b
		if b.Type == "entry_node" {
			entryBlocks = append(entryBlocks, b)
		}
		if b.Type == "internet" && internetBlockID == "" {
			internetBlockID = b.ID
		}
	}
	if len(entryBlocks) == 0 && !flowconfig.HasRelay(in.Blocks) && len(palette.issues) == 0 {
		return nil, false, nil
	}
	for _, pool := range in.Pools {
		for _, pb := range pool.Blocks {
			if !flowconfig.SupportsBlock(pb.Type, true) {
				return nil, false, nil
			}
		}
	}

	issues := append([]map[string]any{}, palette.issues...)
	paths, badBlock, problem := flowconfig.RelayTopology(in.Blocks, in.Edges)
	if len(paths) > 0 {
		in.Relays, badBlock = paths.Match(in.RelayOptions)
		if !paths.Consistent(in.Configurator.Relays) || in.RelayError != nil {
			badBlock = paths[0].Block
		}
		if badBlock != "" {
			problem = "Пара или служба TCP-ретранслятора изменилась либо недоступна. Проверьте блок и выберите действующую пару."
		}
	}
	if problem != "" {
		issues = append(issues, map[string]any{"code": "flow.relay_path", "severity": "error", "field": "relay_id", "block_id": badBlock, "message": problem})
	}
	if problem == "" && len(in.PublishedBridges) > 0 {
		direct := map[string]bool{}
		for _, edge := range in.Edges {
			if blocksByID[edge.SourceBlockID].Type == "gateway_root" {
				direct[edge.TargetBlockID] = true
			}
		}
		for _, entry := range entryBlocks {
			if direct[entry.ID] {
				continue
			}
			for _, id := range sliceStrings(entry.Data["assigned_node_ids"]) {
				if _, viaRelay := in.Relays[id]; in.PublishedBridges[id] && !viaRelay && len(palette.plan.Fronts[id]) == 0 {
					issues = append(issues, map[string]any{"code": "flow.relay_path", "field": "assigned_node_ids", "block_id": entry.ID, "severity": "error", "message": "Раньше этот вход работал через ретранслятор. Восстановите цепочку или явно соедините точку выдачи со входом для прямого подключения."})
					break
				}
			}
		}
	}
	usedRoles := map[string]string{}
	checkRole := func(id, block string, entry bool) {
		role := in.Roles[id]
		usedRoles[id] = role
		if msg := roleIssue(role, entry, in.Configurator.Mode); msg != "" {
			issues = append(issues, map[string]any{"code": "flow.node_role", "severity": "warning", "message": in.Nodes[id].Name + " · " + msg, "block_id": block, "params": map[string]any{"node_id": id, "role": role}})
		}
	}
	if in.Bundle.Mode == "balanced" && len(entryBlocks) == 1 && len(sliceStrings(entryBlocks[0].Data["assigned_node_ids"])) == 1 {
		issues = append(issues, map[string]any{
			"code":     "balanced.single_entry",
			"severity": "info",
			"params":   map[string]any{"entry_count": 1},
			"message":  "Balanced gateway has only one entry node — the topology will still create 1 Balancer Host + 1 Target Host + 1 Xray JSON balancer config. Add more entry nodes later for real balancing.",
		})
	}

	bundleShort := in.Bundle.ID
	if len(bundleShort) > 8 {
		bundleShort = bundleShort[:8]
	}

	cfg := bundleBalancerSettings{}
	cfg.Strategy, _ = in.Bundle.BalancerSettings["strategy"].(map[string]any)
	cfg.PingConfig, _ = in.Bundle.BalancerSettings["pingConfig"].(map[string]any)
	previewExits := map[string]injectExitTarget{}

	// Build entry inbounds and track entry nodes.
	entryInbounds := make([]map[string]any, 0, len(entryBlocks))
	entryNodeSet := map[string]bool{}
	entryNodeIDs := make([]string, 0)
	entryInboundNodeIDs := map[string][]string{}
	entryInboundBlockIDs := map[string]string{}
	entryFingerprints := map[string]string{}
	entryXHTTP := map[string]flowconfig.XHTTP{}
	siteChecks := map[string]bool{}
	var wsEntries []map[string]any
	entryBlockTag := map[string][]string{}
	entryDomainStrategy := "IPIfNonMatch"

	for _, eb := range entryBlocks {
		nids := sliceStrings(eb.Data["assigned_node_ids"])
		activeNids := make([]string, 0, len(nids))
		for _, nid := range nids {
			if _, exists := in.Nodes[nid]; exists {
				activeNids = append(activeNids, nid)
				checkRole(nid, eb.ID, true)
				if !entryNodeSet[nid] {
					entryNodeSet[nid] = true
					entryNodeIDs = append(entryNodeIDs, nid)
				}
			}
		}
		if len(activeNids) == 0 {
			issues = append(issues, map[string]any{
				"code":     "flow.entry_no_nodes",
				"severity": "error",
				"block_id": eb.ID,
				"message":  "На входном блоке не назначена ни одна активная нода.",
			})
			continue
		}
		if rt, _ := eb.Data["routing"].(map[string]any); rt != nil {
			if ds := strings.TrimSpace(stringVal(rt["domainStrategy"])); ds != "" {
				entryDomainStrategy = ds
			}
		}
		tag := fmt.Sprintf("entry-%s-%s", dcPrefix12(eb.ID), dcShortHash(in.Bundle.ID, eb.ID))
		var inb map[string]any
		var fp string
		cdn := eb.Data["cdn_provider"] != nil
		for _, id := range activeNids {
			if in.Nodes[id].CDN.Address != "" {
				cdn = true
			}
		}
		if cdn && (wantsHysteria(eb.Data) || len(nids) != 1 || len(entryBlocks) != 1) {
			issues = append(issues, protocolIssue(eb.ID, "Для точки Yandex Cloud CDN используйте один выделенный вход и подключите к нему пулы."))
			continue
		}
		if wantsHysteria(eb.Data) {
			if len(activeNids) != 1 || len(nids) != 1 || !singleEntryToInternet(in, len(entryBlocks), eb.ID) {
				issues = append(issues, protocolIssue(eb.ID, "Для Hysteria2 выберите одну входную ноду с прямым выходом в интернет. Каскадная выдача с VLESS Route несовместима с этим входом."))
				continue
			}
			// Separate identity even when a block was previously deployed as TCP.
			tag += "-hy2"
			var err error
			inb, err = hysteriaEntry(tag, eb.Data, in.Nodes[activeNids[0]])
			if err != nil {
				issues = append(issues, protocolIssue(eb.ID, err.Error()))
				continue
			}
		} else {
			if err := validateVLESS(eb.Data); err != nil {
				issues = append(issues, protocolIssue(eb.ID, err.Error()))
				continue
			}
			if transportName(eb.Data, "transport") == "ws" {
				tag += "-ws"
			}
			inb, fp = buildEntryInbound(tag, eb.Data, in.Nodes[activeNids[0]], in.Configurator.Fingerprint)
			if cdn {
				if err := configureCDN(&palette.plan, in.Nodes[activeNids[0]], eb, inb); err != nil {
					issues = append(issues, protocolIssue(eb.ID, err.Error()))
					continue
				}
			}
			if ss, ws := wsStream(inb); !ws && ss["security"] == "tls" {
				id := activeNids[0]
				if e := configurePublicTLS(inb, eb.Data, in.Nodes[id], len(nids), len(palette.plan.Fronts[id])); e != nil {
					issues = append(issues, protocolIssue(eb.ID, e.Error()))
					continue
				}
			}
			if _, ws := wsStream(inb); ws {
				id := activeNids[0]
				if e := configureWebSocket(inb, eb.Data, nids, in.Nodes[id], palette.plan.Fronts[id]); e != nil {
					issues = append(issues, protocolIssue(eb.ID, e.Error()))
					continue
				}

				// WS serves the entry, not a REALITY client listener on each exit.
				palette.plan.ViaEntry = true
				ss, _ := wsStream(inb)
				ws := wsSettings(ss)
				n := in.Nodes[id]
				port := intVal(inb["port"])
				row := map[string]any{"block_id": eb.ID, "node_id": id, "node": n.Name, "origin": n.Domain, "origin_port": port, "address": ws.Host, "port": port, "path": ws.Path}
				if fronts := palette.plan.Fronts[id]; len(fronts) > 0 {
					front := fronts[0]
					block := blocksByID[front.Block]
					row["port"] = front.Port
					row["external"] = block.Type == "external_ingress"
					row["cloudflare"] = block.Data["cloudflare"] == true
					row["front_id"] = front.Block
					if block.Data["cloudflare"] == true && palette.plan.WebPools == nil {
						host := strings.ToLower(strings.TrimSpace(stringVal(block.Data["cloudflare_origin"])))
						if host == "" {
							host = strings.ToLower(front.Address)
						}
						if !flowconfig.WebDomain(host) {
							issues = append(issues, protocolIssue(front.Block, "Укажите домен Cloudflare без протокола и порта."))
						}
						row["cdn_host"] = host
					}
				}
				if wp := palette.plan.WebPools; wp != nil {
					origin := wp.Origins[id]
					row["local"] = origin == ""
					if origin == "" {
						inb["listen"] = "127.0.0.1"
					} else {
						inb["listen"] = "0.0.0.0"
						ss["wsSettings"] = map[string]any{"host": origin, "path": ws.Path}
						row["cdn_host"] = origin
					}
					row["filtered"] = slices.Contains(wp.Filtered, id)
					row["block_id"], _, _ = strings.Cut(eb.ID, "/pool/")
				}
				wsEntries = append(wsEntries, row)
			}
		}
		if ts, ok := eb.Data["transport_settings"].(map[string]any); ok && !cdn {
			if extra, present := ts["extra"]; present && transportName(eb.Data, "transport") == "xhttp" {
				var opt flowconfig.XHTTP
				var err error
				if extra == nil {
					// Explicit return to the Flow defaults also clears prior block values.
					opt = in.Configurator.XHTTP
					opt.Managed = true
					opt.Mode = ""
				} else {
					opt, err = flowconfig.ParseXHTTPExtra(extra)
				}
				if err != nil {
					issues = append(issues, protocolIssue(eb.ID, "XHTTP · "+err.Error()))
				} else {
					entryXHTTP[tag] = opt
				}
			}
		}
		if mode := in.Configurator.XHTTP.Mode; !cdn && mode != "" {
			stream, _ := inb["streamSettings"].(map[string]any)
			if xs, ok := stream["xhttpSettings"].(map[string]any); ok {
				xs["mode"] = mode
			}
		}
		flowconfig.ConfigureXHTTPPing(inb, in.Configurator.DisableXHTTPPing)
		// One REALITY listener per node. Preserve the old tag for the first
		// listener and keep every generated tag tied to the same graph block.
		for i, id := range activeNids {
			current, currentTag := inb, tag
			if i > 0 {
				currentTag = tag + "-" + dcShortHash(id)
				current = cloneMap(inb)
				current["tag"] = currentTag
				ss, _ := current["streamSettings"].(map[string]any)
				if ss["security"] == "reality" {
					data := eb.Data
					if data["node_domain"] == nil && data["manual_reality"] == nil {
						data = cloneMap(data)
						data["node_domain"] = in.Nodes[activeNids[0]].Domain
					}
					names, dest := realityEndpoint(data, in.Nodes[id])
					r := ss["realitySettings"].(map[string]any)
					r["serverNames"], r["target"] = names, dest
				}
				if x, ok := entryXHTTP[tag]; ok {
					entryXHTTP[currentTag] = x
				}
			}
			if b, ok := in.Relays[id]; ok && !validRelayEntry(current, b, in.Nodes[id]) {
				issues = append(issues, protocolIssue(eb.ID, "Для TCP-ретранслятора нужен действующий вход моста VLESS XHTTP + REALITY на выбранном порту моста."))
			}
			issues = append(issues, entrySiteChecks(in, []string{id}, eb.ID, current, siteChecks)...)
			if ss, _ := wsStream(current); ss["security"] == "reality" && realityTargetOf(current) == "" {
				issues = append(issues, protocolIssue(eb.ID, in.Nodes[id].Name+" · укажите домен ноды или задайте цель REALITY и SNI вручную."))
			}
			entryBlockTag[eb.ID] = append(entryBlockTag[eb.ID], currentTag)
			entryInboundNodeIDs[currentTag] = []string{id}
			entryInboundBlockIDs[currentTag] = eb.ID
			entryInbounds = append(entryInbounds, current)
			if fp != "" {
				entryFingerprints[currentTag] = fp
			}
		}
	}

	if in.RelayError != nil && len(entryBlocks) > 0 && !flowconfig.HasRelay(in.Blocks) {
		issues = append(issues, protocolIssue(entryBlocks[0].ID, tcprelay.ErrBinding.Error()))
	}
	for id := range in.Relays {
		if !entryNodeSet[id] {
			block := ""
			if len(entryBlocks) > 0 {
				block = entryBlocks[0].ID
			}
			for _, p := range paths {
				if p.Target == id {
					block = p.Block
				}
			}
			issues = append(issues, protocolIssue(block, "Мост TCP-ретранслятора удалён из Flow. Проверьте схему."))
		}
	}
	// Expand all transit_node blocks (pool-backed or direct) into entry outbounds,
	// entry balancers, and transit profile inbounds/outbounds/rules.
	entryOutbounds := []map[string]any{
		{
			"tag":      "DIRECT",
			"protocol": "freedom",
			"settings": map[string]any{"domainStrategy": "ForceIPv4"},
		},
	}
	entryOutboundNodeIDs := map[string][]string{}
	entryOutboundBlockIDs := map[string]string{}
	var cdnRoutes map[string]cdnLeg
	cdnListeners := map[string]string{}
	var selection flowconfig.CDNCascade
	if len(palette.plan.Yandex) == 1 && len(entryNodeIDs) == 1 && len(entryBlocks) == 1 {
		cdnRoutes = map[string]cdnLeg{}
		selection, _ = flowconfig.ReadCDNCascade(entryBlocks[0].Data) // validated by configureCDN
	}
	if internetBlockID != "" {
		entryOutboundBlockIDs["DIRECT"] = internetBlockID
	}
	entryBalancers := make([]map[string]any, 0)
	entryObsSelectors := make([]string, 0)
	needFailClosed := false

	transitNodeSet := map[string]bool{}
	transitNodeIDs := make([]string, 0)
	transitInbounds := make([]map[string]any, 0)
	transitInboundNodeIDs := map[string][]string{}
	transitInboundBlockIDs := map[string]string{}
	transitFingerprints := map[string]string{}
	transitOutbounds := []map[string]any{
		{
			"tag":      "DIRECT",
			"protocol": "freedom",
			"settings": map[string]any{"domainStrategy": "ForceIPv4"},
		},
	}
	transitOutboundBlockIDs := map[string]string{}
	if internetBlockID != "" {
		transitOutboundBlockIDs["DIRECT"] = internetBlockID
	}
	transitDispatchRules := make([]map[string]any, 0)
	transitForwardRules := make([]map[string]any, 0)
	warpRequiredOnNodes := make([]map[string]any, 0)

	// Map top-level transit block ID -> balancer tag (or direct outbound tag) on entry.
	blockToBalancerTag := map[string]string{}
	blockToDirectOutbound := map[string]string{}
	var firstPoolPolicy map[string]any

	for _, blk := range in.Blocks {
		if isExitBlock(blk.Type) {
			for _, e := range in.Edges {
				if e.TargetBlockID == blk.ID && blocksByID[e.SourceBlockID].Type == "entry_node" {
					blockToDirectOutbound[blk.ID] = palette.emit(blk, "", &entryOutbounds, entryOutboundBlockIDs)
					break
				}
			}
		}
		if blk.Type != "transit_node" {
			continue
		}
		assignMode := strings.TrimSpace(stringVal(blk.Data["assignment_mode"]))
		groupID := strings.TrimSpace(stringVal(blk.Data["node_group_id"]))

		type expandedTransit struct {
			compositeID string
			nodeID      string
			data        map[string]any
			warpBlock   *dcBlock
			warpCompID  string
		}
		var expanded []expandedTransit
		var poolPolicy map[string]any

		if assignMode == "node_group" && groupID != "" {
			pool, ok := in.Pools[groupID]
			if !ok {
				issues = append(issues, map[string]any{
					"code":     "flow.pool_not_found",
					"severity": "error",
					"block_id": blk.ID,
					"message":  "Выбранный транзитный пул не найден.",
				})
				continue
			}
			poolPolicy = pool.Policy
			if firstPoolPolicy == nil {
				firstPoolPolicy = poolPolicy
			}
			poolBlocksByID := map[string]dcBlock{}
			for _, pb := range pool.Blocks {
				poolBlocksByID[pb.ID] = pb
			}
			// Sort pool blocks deterministically by ID.
			sortedPoolBlocks := append([]dcBlock(nil), pool.Blocks...)
			sort.Slice(sortedPoolBlocks, func(i, j int) bool { return sortedPoolBlocks[i].ID < sortedPoolBlocks[j].ID })
			for _, pb := range sortedPoolBlocks {
				if pb.Type != "transit_node" || palette.conditionalOnly[blk.ID+"/pool/"+pb.ID] {
					continue
				}
				// Find downstream warp block in pool graph (if any).
				var warpBlk *dcBlock
				for _, pe := range pool.Edges {
					if pe.SourceBlockID == pb.ID {
						if tgt, ok := poolBlocksByID[pe.TargetBlockID]; ok && tgt.Type == "warp" {
							copyBlk := tgt
							warpBlk = &copyBlk
							break
						}
					}
				}
				for _, nid := range sliceStrings(pb.Data["assigned_node_ids"]) {
					if _, exists := in.Nodes[nid]; !exists {
						continue
					}
					if len(pool.Members) > 0 {
						if mem, has := pool.Members[nid]; has && (!mem.Enabled || mem.Drained) {
							continue
						}
					}
					compID := blk.ID + "/pool/" + pb.ID
					warpCompID := ""
					if warpBlk != nil {
						warpCompID = blk.ID + "/pool/" + warpBlk.ID
					}
					expanded = append(expanded, expandedTransit{
						compositeID: compID,
						nodeID:      nid,
						data:        pb.Data,
						warpBlock:   warpBlk,
						warpCompID:  warpCompID,
					})
				}
			}
		} else {
			// Direct transit_node placed on the Flow canvas without a pool.
			var warpBlk *dcBlock
			for _, e := range in.Edges {
				if e.SourceBlockID == blk.ID {
					if tgt, ok := blocksByID[e.TargetBlockID]; ok && tgt.Type == "warp" {
						copyBlk := tgt
						warpBlk = &copyBlk
						break
					}
				}
			}
			for _, nid := range sliceStrings(blk.Data["assigned_node_ids"]) {
				if _, exists := in.Nodes[nid]; !exists {
					continue
				}
				warpCompID := ""
				if warpBlk != nil {
					warpCompID = warpBlk.ID
				}
				expanded = append(expanded, expandedTransit{
					compositeID: blk.ID,
					nodeID:      nid,
					data:        blk.Data,
					warpBlock:   warpBlk,
					warpCompID:  warpCompID,
				})
			}
		}

		if len(expanded) == 0 {
			issues = append(issues, map[string]any{
				"code":     "flow.transit_no_nodes",
				"severity": "error",
				"block_id": blk.ID,
				"message":  "В транзитном блоке/пуле нет ни одной активной ноды.",
			})
			continue
		}

		selectorTags := make([]string, 0, len(expanded))
		warpAdded := map[string]bool{}

		for _, ex := range expanded {
			if !validTransit(ex.data) {
				issues = append(issues, protocolIssue(ex.compositeID, "Для транзита выберите VLESS + REALITY и TCP, XHTTP или gRPC. Hysteria2 доступен для прямого входа."))
				continue
			}
			node := in.Nodes[ex.nodeID]
			if node.CDN.Address != "" {
				issues = append(issues, protocolIssue(ex.compositeID, "Ноду Yandex Cloud CDN можно использовать только для входа. Выберите другую ноду для выхода."))
				continue
			}
			if !transitNodeSet[ex.nodeID] {
				transitNodeSet[ex.nodeID] = true
				transitNodeIDs = append(transitNodeIDs, ex.nodeID)
			}
			memberOutTag := fmt.Sprintf("transit-member-%s-%s", dcPrefix12(blk.ID), dcShortHash(in.Bundle.ID, "member", ex.compositeID, ex.nodeID))
			transitInTag := fmt.Sprintf("transit-%s-%s", dcPrefix12(blk.ID), dcShortHash(in.Bundle.ID, "inbound", ex.compositeID, ex.nodeID))

			checkRole(ex.nodeID, ex.compositeID, false)
			var dial string
			var dialErr error
			var leg cdnLeg
			if cdnRoutes != nil {
				family := selection.FamilyFor(flowconfig.CDNRouteKey(ex.compositeID, ex.nodeID))
				leg, dialErr = cdnTransitLeg(family, ex.data, in.Nodes[entryNodeIDs[0]], node)
				cdnRoutes[memberOutTag] = leg
				if leg.Source != "" || family == "ipv4" {
					dial = leg.Address
				}
			} else {
				dial, dialErr = transitDialIPv6(ex.data, node)
				if dialErr == nil && dial != "" {
					for _, id := range entryNodeIDs {
						if _, dialErr = transitSourceIPv6(in.Nodes[id], ""); dialErr != nil {
							break
						}
					}
				}
			}
			if dialErr != nil {
				code := "flow.cascade_ipv6_unavailable"
				if leg.Family == "ipv4" {
					code = "flow.cascade_ipv4_unavailable"
				}
				issues = append(issues, map[string]any{"code": code, "severity": "error", "block_id": blk.ID, "message": dialErr.Error(), "params": map[string]any{"node_id": ex.nodeID, "block_ids": []string{ex.compositeID}}})
			}
			effective, moved := currentTransitSite(ex.data, node)
			if moved {
				issues = append(issues, map[string]any{"code": "flow.site_moved", "severity": "warning", "field": "reality.dest", "block_id": blk.ID, "message": fmt.Sprintf("%s · сайт перенесён с %s на %s. В плане используются новое имя сервера и цель %s:443.", node.Name, node.formerSite, node.Domain, node.Domain), "params": map[string]any{"node_id": node.ID, "block_ids": []string{ex.compositeID}}})
			}
			if effective["node_domain"] == nil && effective["manual_reality"] == nil {
				if ids := sliceStrings(effective["assigned_node_ids"]); len(ids) > 1 {
					effective = cloneMap(effective)
					effective["node_domain"] = in.Nodes[ids[0]].Domain
				}
			}
			outObj, inbObj, fp := buildTransitPair(memberOutTag, transitInTag, effective, node, in.Configurator.Fingerprint, dial)
			if realityTargetOf(inbObj) == "" {
				issues = append(issues, protocolIssue(ex.compositeID, node.Name+" · укажите домен выхода или цель REALITY и SNI."))
			}
			if err := configureTransitXHTTP(outObj, inbObj, effective, in.Configurator.XHTTP); err != nil {
				issues = append(issues, protocolIssue(ex.compositeID, "XHTTP · "+err.Error()))
			}
			if ex.warpBlock != nil {
				issues = append(issues, validateWarp(*ex.warpBlock)...)
			}
			if cdnRoutes != nil {
				// Never reuse another entry's source address, even for an IPv4-only pool.
				delete(outObj, "sendThrough")
				if dial != "" && leg.Family != "pool" {
					cdnListeners[transitInTag] = dial
					if !isLoopbackListen(stringVal(inbObj["listen"])) {
						inbObj["listen"] = dial
						if leg.Family == "ipv4" {
							clearV6Only(inbObj)
						}
					}
				}
				if leg.Source != "" {
					outObj["sendThrough"] = leg.Source
				}
			}
			entryOutbounds = append(entryOutbounds, outObj)
			entryOutboundNodeIDs[memberOutTag] = []string{ex.nodeID}
			entryOutboundBlockIDs[memberOutTag] = ex.compositeID
			previewExits[memberOutTag] = injectExitTarget{NodeID: ex.nodeID, NodeName: node.Name, InboundUUID: transitInTag, IsWarp: ex.warpBlock != nil}
			selectorTags = append(selectorTags, memberOutTag)
			entryObsSelectors = append(entryObsSelectors, memberOutTag)

			flowconfig.ConfigureXHTTPPing(inbObj, in.Configurator.DisableXHTTPPing)
			transitInbounds = append(transitInbounds, inbObj)
			transitInboundNodeIDs[transitInTag] = []string{ex.nodeID}
			transitInboundBlockIDs[transitInTag] = ex.compositeID
			if fp != "" {
				transitFingerprints[transitInTag] = fp
			}

			if palette.transit(ex.compositeID, transitInTag, &transitOutbounds, transitOutboundBlockIDs, &transitForwardRules) {
				continue
			}
			if ex.warpBlock != nil {
				warpBase := fmt.Sprintf("warp-%s-%s", dcPrefix12(blk.ID), dcShortHash(in.Bundle.ID, "warp", ex.warpCompID))
				if !warpAdded[warpBase] {
					warpAdded[warpBase] = true
					wOuts, wRules, wReq := buildWarpArtifacts(warpBase, ex.warpCompID, ex.nodeID, ex.warpBlock.Data)
					transitOutbounds = append(transitOutbounds, wOuts...)
					transitDispatchRules = append(transitDispatchRules, wRules...)
					for _, wo := range wOuts {
						if t := stringVal(wo["tag"]); t != "" {
							transitOutboundBlockIDs[t] = ex.warpCompID
							entryOutboundBlockIDs[t] = ex.warpCompID
						}
					}
					warpRequiredOnNodes = append(warpRequiredOnNodes, wReq)
				}
				transitForwardRules = append(transitForwardRules, map[string]any{
					"type":        "field",
					"network":     "tcp,udp",
					"inboundTag":  []string{transitInTag},
					"outboundTag": warpBase,
				})
			} else {
				transitForwardRules = append(transitForwardRules, map[string]any{
					"type":        "field",
					"inboundTag":  []string{transitInTag},
					"outboundTag": "DIRECT",
				})
			}
		}

		if len(selectorTags) == 0 {
			continue
		}
		if assignMode == "node_group" || len(selectorTags) > 1 {
			balTag := fmt.Sprintf("pool-selector-%s-%s", dcPrefix12(blk.ID), dcShortHash(in.Bundle.ID, "pool", blk.ID))
			blockToBalancerTag[blk.ID] = balTag
			strategyType := strings.TrimSpace(stringVal(poolPolicy["strategy"]))
			if strategyType == "" {
				strategyType = "leastPing"
			}
			failureMode := strings.TrimSpace(stringVal(poolPolicy["failure_mode"]))
			stratObj := map[string]any{"type": strategyType}
			if strategyType == "leastLoad" {
				stratObj["settings"] = map[string]any{
					"maxRTT":    "1s",
					"expected":  1,
					"baselines": []string{"1s"},
					"tolerance": 0.01,
				}
			}
			bal := map[string]any{
				"tag":      balTag,
				"selector": selectorTags,
				"strategy": stratObj,
			}
			if failureMode == "fail_closed" && len(selectorTags) > 1 {
				bal["fallbackTag"] = "AXOTTLE_FAIL_CLOSED"
				needFailClosed = true
			}
			entryBalancers = append(entryBalancers, bal)
		} else {
			blockToDirectOutbound[blk.ID] = selectorTags[0]
		}
	}

	if needFailClosed {
		entryOutbounds = append(entryOutbounds, map[string]any{
			"tag":      "AXOTTLE_FAIL_CLOSED",
			"protocol": "blackhole",
		})
	}

	// Build entry routing rules from edges leaving entry blocks, sorted by priority DESC.
	entryEdges := make([]dcEdge, 0)
	for _, e := range in.Edges {
		if _, isEntry := entryBlockTag[e.SourceBlockID]; isEntry {
			entryEdges = append(entryEdges, e)
		}
	}
	sort.SliceStable(entryEdges, func(i, j int) bool {
		if palette.plan.ViaEntry {
			return byPriority(entryEdges[i], entryEdges[j])
		}
		if entryEdges[i].Priority != entryEdges[j].Priority {
			return entryEdges[i].Priority > entryEdges[j].Priority
		}
		mi := stringVal(entryEdges[i].Condition["route_mode"])
		mj := stringVal(entryEdges[j].Condition["route_mode"])
		if (mi == "conditions") != (mj == "conditions") {
			return mi == "conditions"
		}
		return entryEdges[i].ID < entryEdges[j].ID
	})

	entryRules := make([]map[string]any, 0, len(entryEdges))
	defaults := map[string]int{}
	for _, e := range entryEdges {
		inTags := entryBlockTag[e.SourceBlockID]
		if len(inTags) == 0 {
			continue
		}
		inTag := inTags[0]
		if w, ok := palette.webWarps[e.SourceBlockID]; ok {
			issues = append(issues, validateWarp(w)...)
			outs, rules, req := webWarpPolicy(in.Bundle.ID, entryInboundNodeIDs[inTag][0], inTag, w)
			entryOutbounds = append(entryOutbounds, outs...)
			entryRules = append(entryRules, rules...)
			warpRequiredOnNodes = append(warpRequiredOnNodes, req)
			continue
		}
		rule := map[string]any{
			"type":       "field",
			"inboundTag": inTags,
		}
		if balTag, ok := blockToBalancerTag[e.TargetBlockID]; ok {
			rule["balancerTag"] = balTag
		} else if outTag, ok := blockToDirectOutbound[e.TargetBlockID]; ok {
			rule["outboundTag"] = outTag
		} else if tgt, ok := blocksByID[e.TargetBlockID]; ok && tgt.Type == "internet" {
			rule["outboundTag"] = "DIRECT"
		} else {
			continue
		}

		mode := strings.TrimSpace(stringVal(e.Condition["route_mode"]))
		appliedConds := applyEdgeConditions(rule, e.Condition)
		if mode == "conditions" && !appliedConds {
			issues = append(issues, protocolIssue(e.SourceBlockID, "Укажите значения условий маршрута."))
			continue
		}
		if len(detached) > 0 && !conditional(e) && !appliedConds {
			defaults[e.SourceBlockID]++
		}
		if mode != "conditions" || !appliedConds {
			rule["network"] = "tcp,udp"
		}
		entryRules = append(entryRules, rule)
	}
	issues = append(issues, detachedProxyIssues(detached, entryBlocks, defaults)...)

	// Use exactly the same override and single-member handling as Apply.
	rawBalancers := make([]any, 0, len(entryBalancers))
	for _, bal := range entryBalancers {
		rawBalancers = append(rawBalancers, bal)
	}
	resolvedBalancers := applyBundleBalancerStrategy(rawBalancers, cfg)
	// Build burstObservatory for entry profile, honoring bundle.BalancerSettings.
	pingCfg := buildEntryPingConfig(in.Bundle.BalancerSettings, firstPoolPolicy)

	entryBody := map[string]any{
		"log":       map[string]any{"loglevel": "info"},
		"inbounds":  entryInbounds,
		"outbounds": entryOutbounds,
		"routing": map[string]any{
			"domainStrategy": entryDomainStrategy,
			"rules":          entryRules,
			"balancers":      resolvedBalancers,
		},
	}
	if len(entryObsSelectors) > 0 {
		entryBody["burstObservatory"] = map[string]any{
			"subjectSelector": entryObsSelectors,
			"pingConfig":      pingCfg,
		}
	}

	profiles := []map[string]any{
		{
			"name":                        fmt.Sprintf("axottle-cu-%s-entry", bundleShort),
			"role":                        "entry",
			"node_ids":                    entryNodeIDs,
			"inbound_node_ids":            entryInboundNodeIDs,
			"inbound_block_ids":           entryInboundBlockIDs,
			"outbound_node_ids":           entryOutboundNodeIDs,
			"outbound_block_ids":          entryOutboundBlockIDs,
			"inbound_client_fingerprints": entryFingerprints,
			"body":                        entryBody,
		},
	}

	if len(entryXHTTP) > 0 {
		profiles[0]["inbound_client_xhttp"] = entryXHTTP
	}
	if len(cdnRoutes) > 0 {
		profiles[0]["cdn_routes"] = cdnRoutes
	}
	if len(transitInbounds) > 0 {
		transitRules := make([]map[string]any, 0, len(transitDispatchRules)+len(transitForwardRules))
		transitRules = append(transitRules, transitDispatchRules...)
		transitRules = append(transitRules, transitForwardRules...)

		transitBody := map[string]any{
			"log":       map[string]any{"loglevel": "info"},
			"inbounds":  transitInbounds,
			"outbounds": transitOutbounds,
			"routing": map[string]any{
				"domainStrategy": "IPIfNonMatch",
				"rules":          transitRules,
			},
		}
		profiles = append(profiles, map[string]any{
			"name":                        fmt.Sprintf("axottle-cu-%s-transit", bundleShort),
			"role":                        "transit",
			"node_ids":                    transitNodeIDs,
			"inbound_node_ids":            transitInboundNodeIDs,
			"inbound_block_ids":           transitInboundBlockIDs,
			"outbound_node_ids":           nil,
			"outbound_block_ids":          transitOutboundBlockIDs,
			"inbound_client_fingerprints": transitFingerprints,
			"body":                        transitBody,
		})
		if len(cdnListeners) > 0 {
			profiles[len(profiles)-1]["cdn_listeners"] = cdnListeners
		}
	}

	// Build node_members summary.
	nodeMembers := make([]map[string]any, 0, len(entryNodeIDs)+len(transitNodeIDs))
	for _, nid := range entryNodeIDs {
		nodeMembers = append(nodeMembers, map[string]any{
			"node_id":                 nid,
			"flow_role":               "entry",
			"generated_profile_role":  "entry",
			"priority":                0,
			"weight":                  100,
			"visible_in_subscription": true,
		})
	}
	for _, nid := range transitNodeIDs {
		nodeMembers = append(nodeMembers, map[string]any{
			"node_id":                 nid,
			"flow_role":               "transit",
			"generated_profile_role":  "transit",
			"priority":                0,
			"weight":                  100,
			"visible_in_subscription": true,
		})
	}

	rawRules := make([]any, 0, len(entryRules))
	for _, rule := range entryRules {
		rawRules = append(rawRules, cloneMap(rule))
	}
	preview := classifyInjectTargets(injectTopology{Relays: make([]injectRelayTarget, len(entryNodeIDs))}, previewExits, rawRules, resolvedBalancers)
	deliveryMode := in.Configurator.Mode
	if palette.plan.ViaEntry {
		preview = injectTopology{Relays: preview.Relays}
		if wp := palette.plan.WebPools; wp != nil {
			preview = injectTopology{Relays: make([]injectRelayTarget, len(wp.Main)), AIRelays: make([]injectRelayTarget, len(wp.Filtered)), AIDomains: wp.Domains}
		}
		if deliveryMode == ConfiguratorModeInjectHosts {
			deliveryMode = ConfiguratorModeInjectHostsRelays
			issues = append(issues, map[string]any{"code": "flow.entry_routing", "severity": "info", "message": "Чтобы соблюсти правила схемы, клиент подключится через входы Flow без обхода напрямую к выходам."})
		}
	}
	clientTemplate := buildBalancerTemplateSummary(in.Bundle.ID, deliveryMode, preview, cfg, in.GeoDirect)
	if in.GeoDirect == nil || in.GeoDirect.Inline() {
		if err := geoassets.CheckClientSelectors(clientTemplate["body"]); err != nil {
			issues = append(issues, map[string]any{"code": "flow.client_geo_selector", "severity": "error", "message": err.Error()})
		}
	}
	// Include delivery in the revision even for relay-only and single-entry plans.

	delivery := webDeliveryFor(wsEntries, palette.plan.WebPools)
	poolVersions := poolDigests(in.Pools)
	domains := map[string]string{}
	for id := range usedRoles {
		domains[id] = in.Nodes[id].Domain
	}
	revData := map[string]any{
		"delivery_version": directDeliveryVersion,
		"node_domains":     domains,
		"pool_versions":    poolVersions,
		"node_roles":       usedRoles, "configurator": in.Configurator,
		"bundle_id":         in.Bundle.ID,
		"internal_squad_id": in.Bundle.InternalSquadID,
		"version_id":        in.Bundle.DraftVersionID,
		"mode":              in.Bundle.Mode,
		"balancer_settings": in.Bundle.BalancerSettings,
		"profiles":          profiles,
		"client_template":   clientTemplate,
	}
	if len(paths) > 0 {
		revData["tcp_relay_paths"] = paths
	}
	if len(in.Relays) > 0 {
		revData["tcp_relay_endpoints"] = in.Relays
	}
	if palette.plan.enabled() {
		revData["palette"] = palette.plan
	}
	if delivery != nil {
		revData["websocket_delivery"] = delivery
	}
	revBytes, _ := json.Marshal(revData)
	revSum := sha256.Sum256(revBytes)
	revision := hex.EncodeToString(revSum[:])

	status := "compiled"
	for _, iss := range issues {
		if stringVal(iss["severity"]) == "error" {
			status = "failed"
			break
		}
	}

	displayName := in.Bundle.DisplayName
	if displayName == "" {
		displayName = in.Bundle.Name
	}

	doc := map[string]any{
		"id":               dcRandomHex16(),
		"compiler":         "direct-go",
		"delivery_version": directDeliveryVersion,
		"node_domains":     domains,
		"pool_versions":    poolVersions,
		"node_roles":       usedRoles, "configurator": in.Configurator,
		"tcp_relay_endpoints":    in.Relays,
		"tcp_relay_paths":        paths,
		"revision":               revision,
		"bundle_id":              in.Bundle.ID,
		"version_id":             in.Bundle.DraftVersionID,
		"project_id":             in.Bundle.ProjectID,
		"mode":                   in.Bundle.Mode,
		"status":                 status,
		"created_at":             time.Now().UTC().Format(time.RFC3339Nano),
		"issues":                 issues,
		"profiles":               profiles,
		"node_members":           nodeMembers,
		"site_checks":            siteChecks,
		"warp_required_on_nodes": warpRequiredOnNodes,
		"bundle_snapshot": map[string]any{
			"name":              in.Bundle.Name,
			"display_name":      displayName,
			"internal_squad_id": in.Bundle.InternalSquadID,
			"balancer_settings": in.Bundle.BalancerSettings,
		},
		"graph_snapshot": map[string]any{
			"blocks": originalBlocks,
			"edges":  originalEdges,
			"layout": map[string]any{},
		},
		"dns_preflight": map[string]any{
			"status": "ready",
		},
		"reality_preflight": map[string]any{
			"status":  "ready",
			"targets": []any{},
		},
		"firewall_preflight": map[string]any{
			"status": "ready",
			"rules":  []any{},
		},
	}

	if palette.plan.enabled() {
		doc["palette"] = palette.plan
		if len(wsEntries) > 0 {
			doc["websocket_entries"] = wsEntries
			doc["websocket_delivery"] = delivery
		}
	}
	if in.GeoDirect != nil {
		doc["geo_direct"] = in.GeoDirect
		doc["client_template"] = clientTemplate
	}
	if in.Bundle.Mode == "balanced" {
		doc["balancer_template"] = clientTemplate
	}

	return doc, true, nil
}

func entrySniffing(data map[string]any) map[string]any {
	sniffing := map[string]any{
		"enabled":      true,
		"routeOnly":    false,
		"destOverride": []string{"http", "tls", "quic"},
		"metadataOnly": false,
	}
	if sn, _ := data["sniffing"].(map[string]any); sn != nil {
		if v, ok := sn["enabled"].(bool); ok {
			sniffing["enabled"] = v
		}
		if v, ok := sn["routeOnly"].(bool); ok {
			sniffing["routeOnly"] = v
		}
		if v, ok := sn["metadataOnly"].(bool); ok {
			sniffing["metadataOnly"] = v
		}
		if ov := sliceStrings(sn["destOverride"]); len(ov) > 0 {
			sniffing["destOverride"] = ov
		}
	}
	return sniffing
}

func buildEntryInbound(tag string, data map[string]any, node nodeMeta, override string) (map[string]any, string) {
	protocol := strings.ToLower(strings.TrimSpace(stringVal(data["protocol"])))
	if protocol == "" {
		protocol = "vless"
	}
	port := 443
	listen := "0.0.0.0"
	if adv, _ := data["advanced"].(map[string]any); adv != nil {
		if p := intVal(adv["port"]); p > 0 {
			port = p
		}
		if l := strings.TrimSpace(stringVal(adv["listen"])); l != "" {
			listen = l
		}
	}
	network := normalizeCompileNetwork(stringVal(data["transport"]))
	security := firstNonEmpty(transportName(data, "security"), "reality")
	flow := compileFlow(data, network, security)
	client := map[string]any{
		"id":    "<auto>",
		"email": "<entry>@axottle",
	}
	if flow != "" {
		client["flow"] = flow
	}

	stream := buildStreamSettings(network, data["transport_settings"])
	stream["security"] = security
	fp := "chrome"
	if network == "xhttp" {
		fp = "firefox"
	}
	if security == "reality" {
		realityMap, _ := data["reality"].(map[string]any)
		serverNames, target := realityEndpoint(data, node)
		shortIDs := sliceStrings(realityMap["shortIds"])
		if shortIDs == nil {
			shortIDs = []string{}
		}
		if v := strings.TrimSpace(stringVal(realityMap["fingerprint"])); v != "" {
			fp = v
		}
		stream["realitySettings"] = map[string]any{
			"target":      target,
			"serverNames": serverNames,
			"shortIds":    shortIDs,
			"privateKey":  "<secret:>",
		}
	}

	return map[string]any{
		"tag":            tag,
		"port":           port,
		"listen":         listen,
		"protocol":       protocol,
		"settings":       vlessSettings(client, network, security),
		"sniffing":       entrySniffing(data),
		"streamSettings": stream,
	}, firstNonEmpty(override, fp)
}

func buildTransitPair(memberOutTag, transitInTag string, data map[string]any, node nodeMeta, override, dial string) (map[string]any, map[string]any, string) {
	port := 2053
	listen := ""
	sendThrough := ""
	v6only := false

	if adv, _ := data["advanced"].(map[string]any); adv != nil {
		if p := intVal(adv["port"]); p > 0 {
			port = p
		}
		if l := strings.TrimSpace(stringVal(adv["listen"])); l != "" {
			listen = l
		}
		if st := strings.TrimSpace(stringVal(adv["sendThrough"])); st != "" {
			sendThrough = st
		}
	}
	if so, _ := data["sockopt"].(map[string]any); so != nil {
		if v, ok := so["v6only"].(bool); ok && v {
			v6only = true
		}
	}
	if listen == "" {
		if addr := strings.TrimSpace(stringVal(data["address"])); addr != "" {
			listen = addr
		} else if v6only && node.IPv6 != "" {
			listen = node.IPv6
		} else if node.IP != "" {
			listen = node.IP
		} else {
			listen = "0.0.0.0"
		}
	}
	if dial != "" && cascadeIPv6(listen) != "" && !node.hasIPv6(cascadeIPv6(listen)) {
		listen = dial
	}
	if strings.Contains(listen, ":") && listen != "::" {
		v6only = true
	}

	network := normalizeCompileNetwork(stringVal(data["transport"]))
	flow := compileFlow(data, network, "reality")
	realityMap, _ := data["reality"].(map[string]any)
	serverNames, target := realityEndpoint(data, node)
	sni := ""
	if len(serverNames) > 0 {
		sni = serverNames[0]
	}
	shortIDs := sliceStrings(realityMap["shortIds"])
	if shortIDs == nil {
		shortIDs = []string{}
	}
	shortID := "<auto>"
	if len(shortIDs) > 0 && shortIDs[0] != "" {
		shortID = shortIDs[0]
	}
	fp := firstNonEmpty(override, strings.TrimSpace(stringVal(realityMap["fingerprint"])), "firefox")

	// Transit inbound (on exit node).
	inStream := buildStreamSettings(network, data["transport_settings"])
	inStream["security"] = "reality"
	if v6only {
		inStream["sockopt"] = map[string]any{"V6Only": true}
	}
	inStream["realitySettings"] = map[string]any{
		"target":      target,
		"serverNames": serverNames,
		"shortIds":    shortIDs,
		"privateKey":  "<secret:>",
	}
	inClient := map[string]any{
		"id":    "<auto>",
		"email": "<entry>@axottle",
	}
	if flow != "" {
		inClient["flow"] = flow
	}
	transitInb := map[string]any{
		"tag":      transitInTag,
		"port":     port,
		"listen":   listen,
		"protocol": "vless",
		"settings": vlessSettings(inClient, network, "reality"),
		"sniffing": map[string]any{
			"enabled":      true,
			"routeOnly":    false,
			"destOverride": []string{"http", "tls", "quic"},
			"metadataOnly": false,
		},
		"streamSettings": inStream,
	}

	// Entry outbound (pointing to exit node).
	outStream := buildStreamSettings(network, data["transport_settings"])
	outStream["security"] = "reality"
	outStream["realitySettings"] = map[string]any{
		"serverName":  sni,
		"shortId":     shortID,
		"spiderX":     "/",
		"fingerprint": fp,
		"publicKey":   "<secret:reality_public_key>",
		"password":    "<secret:reality_public_key>",
	}
	outUser := map[string]any{
		"id":         "<auto>",
		"encryption": "none",
	}
	if flow != "" {
		outUser["flow"] = flow
	}
	entryOut := map[string]any{
		"tag":      memberOutTag,
		"protocol": "vless",
		"settings": map[string]any{
			"vnext": []map[string]any{
				{
					"address": firstNonEmpty(dial, "<auto>"),
					"port":    port,
					"users":   []map[string]any{outUser},
				},
			},
		},
		"streamSettings": outStream,
	}
	if sendThrough != "" {
		entryOut["sendThrough"] = sendThrough
	}

	return entryOut, transitInb, fp
}

func buildWarpArtifacts(warpBase, warpBlockID, nodeID string, data map[string]any) ([]map[string]any, []map[string]any, map[string]any) {
	iface := strings.TrimSpace(stringVal(data["interface"]))
	if iface == "" {
		iface = "warp"
	}
	backend := warpMode(data)
	withPsiphon := backend == "hybrid" || backend == "psiphon"
	psiphonHost := strings.TrimSpace(stringVal(data["psiphon_host"]))
	if psiphonHost == "" {
		psiphonHost = "127.0.0.1"
	}
	psiphonPort := intVal(data["psiphon_port"])
	if psiphonPort <= 0 {
		psiphonPort = 1080
	}

	req := map[string]any{
		"backend":      backend,
		"node_id":      nodeID,
		"block_id":     warpBlockID,
		"interface":    iface,
		"psiphon_host": psiphonHost,
		"psiphon_port": psiphonPort,
		"with_psiphon": withPsiphon,
	}

	if backend == "psiphon" {
		return []map[string]any{{"tag": warpBase, "protocol": "socks", "settings": map[string]any{"servers": []map[string]any{{"address": psiphonHost, "port": psiphonPort}}}}}, nil, req
	}
	if !withPsiphon {
		out := []map[string]any{
			{
				"tag":      warpBase,
				"protocol": "freedom",
				"settings": map[string]any{"domainStrategy": "UseIPv4"},
				"streamSettings": map[string]any{
					"sockopt": map[string]any{
						"interface":   iface,
						"tcpFastOpen": true,
					},
				},
			},
		}
		return out, nil, req
	}

	dispatchTag := warpBase + "_dispatch"
	cfTag := warpBase + "_cf"
	psiphonTag := warpBase + "_psiphon"
	udpBlockTag := warpBase + "_udp_block"

	outs := []map[string]any{
		{
			"tag":      warpBase,
			"protocol": "loopback",
			"settings": map[string]any{
				"inboundTag": dispatchTag,
				"sniffing": map[string]any{
					"enabled":      true,
					"routeOnly":    false,
					"destOverride": []string{"http", "tls", "quic"},
				},
			},
		},
		{
			"tag":      cfTag,
			"protocol": "freedom",
			"settings": map[string]any{"domainStrategy": "UseIPv4"},
			"streamSettings": map[string]any{
				"sockopt": map[string]any{
					"interface":   iface,
					"tcpFastOpen": true,
				},
			},
		},
		{
			"tag":      psiphonTag,
			"protocol": "socks",
			"settings": map[string]any{
				"servers": []map[string]any{
					{
						"address": psiphonHost,
						"port":    psiphonPort,
					},
				},
			},
		},
		{
			"tag":      udpBlockTag,
			"protocol": "blackhole",
		},
	}

	googleDomains := expandGoogleGeminiDomains(nil)
	rules := []map[string]any{
		{
			"type":        "field",
			"inboundTag":  []string{dispatchTag},
			"network":     "udp",
			"domain":      googleDomains,
			"outboundTag": udpBlockTag,
		},
		{
			"type":        "field",
			"inboundTag":  []string{dispatchTag},
			"network":     "tcp",
			"domain":      googleDomains,
			"outboundTag": psiphonTag,
		},
		{
			"type":        "field",
			"inboundTag":  []string{dispatchTag},
			"outboundTag": cfTag,
		},
	}
	return outs, rules, req
}

func normalizeCompileNetwork(raw string) string {
	n := strings.ToLower(strings.TrimSpace(raw))
	switch n {
	case "", "tcp", "raw":
		return "raw"
	case "xhttp", "splithttp":
		return "xhttp"
	case "hysteria", "hysteria2", "hy2":
		return "hysteria"
	case "grpc", "ws", "httpupgrade":
		return n
	default:
		return "raw"
	}
}

func buildStreamSettings(network string, rawSettings any) map[string]any {
	ts, _ := rawSettings.(map[string]any)
	stream := map[string]any{"network": network}
	switch network {
	case "xhttp":
		mode := strings.TrimSpace(stringVal(ts["mode"]))
		if mode == "" {
			mode = "auto"
		}
		path := strings.TrimSpace(stringVal(ts["path"]))
		if path == "" {
			path = "/"
		}
		stream["xhttpSettings"] = map[string]any{
			"host": strings.TrimSpace(stringVal(ts["host"])),
			"mode": mode,
			"path": path,
		}
	case "grpc":
		svc := strings.TrimSpace(stringVal(ts["serviceName"]))
		if svc == "" {
			svc = "grpc"
		}
		multi := true
		if v, ok := ts["multiMode"].(bool); ok {
			multi = v
		}
		stream["grpcSettings"] = map[string]any{
			"authority":   strings.TrimSpace(stringVal(ts["authority"])),
			"serviceName": svc,
			"multiMode":   multi,
		}
	case "ws":
		path := strings.TrimSpace(stringVal(ts["path"]))
		if path == "" {
			path = "/"
		}
		ws := map[string]any{"path": path}
		if host := strings.TrimSpace(stringVal(ts["host"])); host != "" {
			ws["host"] = host
		}
		stream["wsSettings"] = ws
	case "httpupgrade":
		path := strings.TrimSpace(stringVal(ts["path"]))
		if path == "" {
			path = "/"
		}
		hu := map[string]any{"path": path}
		if host := strings.TrimSpace(stringVal(ts["host"])); host != "" {
			hu["host"] = host
		}
		stream["httpupgradeSettings"] = hu
	default:
		stream["rawSettings"] = map[string]any{
			"header": map[string]any{"type": "none"},
		}
	}
	return stream
}

func applyEdgeConditions(rule map[string]any, cond map[string]any) bool {
	if cond == nil {
		return false
	}
	var domains []string
	var ips []string
	var protos []string
	var ports []string

	addDomain := func(v string, prefix string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if prefix != "" && !strings.Contains(v, ":") {
			v = prefix + v
		}
		if !slices.Contains(domains, v) {
			domains = append(domains, v)
		}
	}
	addIP := func(v string, prefix string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if prefix != "" && !strings.Contains(v, ":") {
			v = prefix + v
		}
		if !slices.Contains(ips, v) {
			ips = append(ips, v)
		}
	}

	for _, item := range sliceAny(cond["conditions"]) {
		c, _ := item.(map[string]any)
		if c == nil {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(stringVal(c["type"])))
		vals := sliceStrings(c["values"])
		switch typ {
		case "domain":
			for _, v := range vals {
				addDomain(v, "domain:")
			}
		case "geosite":
			for _, v := range vals {
				addDomain(v, "geosite:")
			}
		case "ip":
			for _, v := range vals {
				addIP(v, "")
			}
		case "geoip":
			for _, v := range vals {
				addIP(v, "geoip:")
			}
		case "protocol":
			for _, v := range vals {
				if v = strings.TrimSpace(v); v != "" && !slices.Contains(protos, v) {
					protos = append(protos, v)
				}
			}
		case "port":
			for _, v := range vals {
				if v = strings.TrimSpace(v); v != "" && !slices.Contains(ports, v) {
					ports = append(ports, v)
				}
			}
		}
	}
	for _, gs := range sliceStrings(cond["geo_sets"]) {
		gs = strings.TrimSpace(gs)
		if gs == "" {
			continue
		}
		if strings.HasPrefix(gs, "geoip:") {
			addIP(gs, "")
		} else {
			addDomain(gs, "geosite:")
		}
	}

	applied := false
	if len(domains) > 0 {
		rule["domain"] = domains
		applied = true
	}
	if len(ips) > 0 {
		rule["ip"] = ips
		applied = true
	}
	if len(protos) > 0 {
		rule["protocol"] = protos
		applied = true
	}
	if len(ports) > 0 {
		rule["port"] = strings.Join(ports, ",")
		applied = true
	}
	return applied
}

func buildEntryPingConfig(bundleBal map[string]any, poolPolicy map[string]any) map[string]any {
	dest := "http://www.gstatic.com/generate_204"
	interval := "60s"
	sampling := 3
	if poolPolicy != nil {
		if u := strings.TrimSpace(stringVal(poolPolicy["probe_url"])); u != "" {
			dest = u
		}
		if sec := intVal(poolPolicy["probe_interval_seconds"]); sec > 0 {
			interval = fmt.Sprintf("%ds", sec)
		}
	}
	cfg := map[string]any{
		"destination":  dest,
		"interval":     interval,
		"sampling":     sampling,
		"connectivity": "",
	}
	if pc, _ := bundleBal["pingConfig"].(map[string]any); pc != nil {
		if d := strings.TrimSpace(stringVal(pc["destination"])); d != "" {
			cfg["destination"] = d
		}
		if iv := strings.TrimSpace(stringVal(pc["interval"])); iv != "" {
			cfg["interval"] = iv
		}
		if sm := intVal(pc["sampling"]); sm > 0 {
			cfg["sampling"] = sm
		}
		if to := strings.TrimSpace(stringVal(pc["timeout"])); to != "" {
			cfg["timeout"] = to
		}
		if conn := strings.TrimSpace(stringVal(pc["connectivity"])); conn != "" {
			cfg["connectivity"] = conn
		}
		if hm := strings.TrimSpace(stringVal(pc["httpMethod"])); hm != "" {
			cfg["httpMethod"] = hm
		}
	}
	return cfg
}

func clientTemplateName(flow, mode string) string {
	suffix := "-inject"
	if mode == ConfiguratorModeServerBalancer {
		suffix = "-server"
	}
	return "AXO-" + strings.ToUpper(shortIDPrefix(flow)) + suffix
}

func buildBalancerTemplateSummary(flow, mode string, topo injectTopology, cfg bundleBalancerSettings, geo *geoassets.Policy) map[string]any {
	if mode == "" {
		mode = ConfiguratorModeInjectHosts
	}
	summary := map[string]any{"name": clientTemplateName(flow, mode), "mode": mode}
	if geo != nil {
		summary["geo_release"] = geo.Tag
	}
	if mode == ConfiguratorModeServerBalancer {
		summary["body"] = buildServerTemplate(geo)
		summary["tag"] = "proxy"
		summary["strategy"] = firstNonEmpty(stringVal(cfg.Strategy["type"]), "leastPing")
		return summary
	}
	body := buildInjectTemplate(flow, mode, topo, cfg, geo)
	summary["body"] = body
	for _, raw := range sliceAny(body["routing"].(map[string]any)["balancers"]) {
		bal := raw.(map[string]any)
		if bal["tag"] == "axo-primary" {
			summary["tag"] = bal["tag"]
			summary["strategy"] = bal["strategy"].(map[string]any)["type"]
		}
	}
	return summary
}

func firstSliceString(v any) string {
	list := sliceStrings(v)
	if len(list) > 0 {
		return strings.TrimSpace(list[0])
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
