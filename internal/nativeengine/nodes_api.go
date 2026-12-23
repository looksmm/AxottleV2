package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/enrollment"
	"github.com/looksmm/AxottleV2-sdk/selfsteal"
)

func (a *APIPlane) handleNodesAndPools(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/nodes":
		a.handleListNodes(w, r)
		return true
	case r.Method == http.MethodPost && p == "/api/v1/nodes":
		a.handleCreateNode(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/node-groups":
		a.handleListNodeGroups(w, r)
		return true
	case r.Method == http.MethodPost && p == "/api/v1/node-groups":
		a.handleCreateNodeGroup(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/decoy/deployments":
		a.handleListDecoyDeployments(w, r)
		return true
	case r.Method == http.MethodGet && p == "/api/v1/decoy/templates":
		a.handleListDecoyTemplates(w, r)
		return true
	}

	if rest, ok := strings.CutPrefix(p, "/api/v1/node-groups/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 0 || !agentIDPattern.MatchString(parts[0]) {
			return false
		}
		gid := parts[0]
		switch {
		case len(parts) == 1 && r.Method == http.MethodGet:
			a.handleGetNodeGroup(w, r, gid)
			return true
		case len(parts) == 1 && (r.Method == http.MethodPatch || r.Method == http.MethodPut):
			a.handleUpdateNodeGroup(w, r, gid)
			return true
		case len(parts) == 1 && r.Method == http.MethodDelete:
			a.handleDeleteNodeGroup(w, r, gid)
			return true
		case len(parts) == 2 && parts[1] == "graph" && r.Method == http.MethodPut:
			a.handleUpdateNodeGroupGraph(w, r, gid)
			return true
		case len(parts) == 2 && parts[1] == "geo" && r.Method == http.MethodGet:
			a.handleGetNodeGroupGeo(w, r, gid)
			return true
		case len(parts) == 3 && parts[1] == "geo" && parts[2] == "check" && r.Method == http.MethodPost:
			a.handleCheckNodeGroupGeo(w, r, gid)
			return true
		}
		return false
	}

	if rest, ok := strings.CutPrefix(p, "/api/v1/nodes/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 0 || !agentIDPattern.MatchString(parts[0]) {
			return false
		}
		nodeID := parts[0]
		switch {
		case len(parts) == 1 && r.Method == http.MethodGet:
			a.handleGetNode(w, r, nodeID)
			return true
		case len(parts) == 1 && r.Method == http.MethodPatch:
			a.handlePatchNode(w, r, nodeID)
			return true
		case len(parts) == 1 && r.Method == http.MethodDelete:
			a.handleNodeRemoval(w, r, nodeID, true)
			return true
		case len(parts) == 2 && parts[1] == "removal" && r.Method == http.MethodGet:
			a.handleNodeRemoval(w, r, nodeID, false)
			return true
		case len(parts) == 2 && parts[1] == "network" && r.Method == http.MethodGet:
			a.handleGetNodeNetwork(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "agent" && parts[2] == "network" && r.Method == http.MethodGet:
			a.handleGetNodeNetwork(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "network" && parts[2] == "refresh" && r.Method == http.MethodPost:
			a.handleRefreshNodeNetwork(w, r, nodeID)
			return true
		case len(parts) == 2 && parts[1] == "domains" && r.Method == http.MethodGet:
			a.handleGetNodeDomains(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "recipes" && parts[2] == "latest" && r.Method == http.MethodGet:
			a.handleGetNodeLatestRecipe(w, r, nodeID)
			return true
		case len(parts) == 2 && parts[1] == "selfsteal" && r.Method == http.MethodGet:
			a.handleGetNodeSelfsteal(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "selfsteal" && parts[2] == "existing" && r.Method == http.MethodGet:
			a.handleGetNodeExistingSelfsteal(w, r, nodeID)
			return true
		case len(parts) == 2 && parts[1] == "suppression" && r.Method == http.MethodPost:
			a.handleSetNodeSuppression(w, r, nodeID)
			return true
		case len(parts) == 2 && parts[1] == "suppression" && r.Method == http.MethodDelete:
			a.handleDeleteNodeSuppression(w, r, nodeID)
			return true
		case len(parts) == 3 && parts[1] == "agent" && (parts[2] == "enrollment-token" || parts[2] == "enroll-token") && r.Method == http.MethodPost:
			a.handleCreateNodeEnrollmentToken(w, r, nodeID)
			return true
		}
	}
	return false
}

const nodeColumns = `
		SELECT n.id, n.name, coalesce(n.display_name,''), coalesce(n.ip,''), coalesce(n.domain,''),
		       coalesce(n.remnawave_node_id,''), coalesce(n.connection_id,''), coalesce(n.status,'active'),
		       coalesce(n.traffic_status,''), coalesce(n.source,'manual'), coalesce(n.management_mode,'managed'),
		       coalesce(n.runtime_mode,''), coalesce(n.node_type,''),
		       coalesce(n.country_code,''), coalesce(n.country_name,''), coalesce(n.city,''),
		       coalesce(n.location_json::text,'{}'),
		       coalesce(n.ssh_port,22), coalesce(n.ssh_user,'root'), coalesce(n.ssh_auth_mode,'key'),
		       coalesce(n.node_port,2222), coalesce(n.config_profile_uuid,''),
		       coalesce(n.dns_mode,'manual'), coalesce(n.cert_mode,'none'), coalesce(n.domain_source,''),
		       coalesce(n.domain_config_json::text,'{}'),
		       coalesce(n.security_profile_id,''),
		       coalesce(n.monitoring_config_json::text,'{}'), coalesce(n.recovery_config_json::text,'{}'),
		       coalesce(n.custom_geo_files::text,'[]'),
		       coalesce(n.weight,100), coalesce(n.priority,0), coalesce(n.uplink_mbps,0),
		       coalesce(n.notes,''), coalesce(n.tags_json::text,'[]'), coalesce(n.pools_json::text,'[]'),
		       coalesce(n.cert_issuer,''), n.cert_not_after, coalesce(n.cert_days_left, 0), coalesce(n.cert_source,''),
		       n.cert_checked_at, coalesce(n.cert_last_error,''),
		       coalesce(n.last_security_check_status,''), coalesce(n.last_security_check_error,''),
		       coalesce(n.last_security_services_overall,''), coalesce(n.last_security_services_report_json::text,'{}'),
		       coalesce(n.project_id,''), n.created_at, n.updated_at,
		       ` + agentStatusSQL + ` AS ag_status,
		       coalesce(a.agent_version, '') AS ag_version,
		       coalesce(a.os_family, n.os_family, '') AS os_family,
		       coalesce(a.os_distro, n.os_distro, '') AS os_distro,
		       coalesce(a.os_version, n.os_version, '') AS os_version,
		       coalesce(a.kernel_version, n.kernel_version, '') AS kernel_version,
		       coalesce(a.arch, n.arch, '') AS arch,
		       coalesce(a.capabilities_json::text, n.capabilities_json::text, '{}') AS caps_json,
		       coalesce(ncs.health_status, n.health_status, 'unknown') AS health_st,
		       coalesce(NULLIF(rns.status,''), NULLIF(ncs.remnawave_status,'unknown'), '') AS rw_status,
		       rns.updated_at AS rw_updated_at,
		       coalesce(rns.raw_json::text, '{}') AS rw_raw_json,
		       coalesce(links.flows::text,'[]') AS active_flows_json,
		       (EXISTS(SELECT 1 FROM node_group_members m WHERE m.node_id = n.id AND m.drained)
		        AND NOT EXISTS(SELECT 1 FROM node_group_members m WHERE m.node_id = n.id AND m.enabled AND NOT m.drained)) AS is_drained,
		       EXISTS(SELECT 1 FROM node_suppressions ns WHERE ns.node_id = n.id AND ns.state = 'active' AND (ns.expires_at IS NULL OR ns.expires_at > now())) AS is_suppressed,
		       coalesce(CASE WHEN a.id IS NOT NULL THEN ncs.services_json::text END, '{}') AS svcs_json,
		       ` + nodeMetricColumns + `,` + nodeHeartbeat + ` AS heartbeat,
		       greatest(` + nodeHeartbeat + `,CASE WHEN n.last_seen_at BETWEEN a.enrolled_at AND now()+interval '30 seconds'
		          THEN n.last_seen_at END) AS seen_at, `

const nodeFrom = `
		FROM nodes n
		LEFT JOIN agents a ON a.node_id = n.id AND a.role='node' AND n.management_mode IS DISTINCT FROM 'agentless'
		` + nodeLatestMetric + `
		LEFT JOIN node_current_status ncs ON ncs.node_id = n.id
		LEFT JOIN LATERAL (
			SELECT status, raw_json, updated_at
			FROM remnawave_nodes_snapshot
			WHERE remnawave_node_id = n.remnawave_node_id AND n.remnawave_node_id <> ''
			  AND connection_id IN (SELECT c.id FROM remnawave_connections c WHERE c.project_id=n.project_id
			      AND (c.id=n.connection_id OR (coalesce(n.connection_id,'')='' AND NOT EXISTS
			          (SELECT 1 FROM remnawave_connections other WHERE other.project_id=n.project_id AND other.id<>c.id))))
			ORDER BY updated_at DESC LIMIT 1
		) rns ON true`

// The directory uses only published versions, including
// relays whose contributions are recorded on the next hop.
const nodeSelectColumns = nodeColumns + `NULL::jsonb` + nodeFrom + `
 LEFT JOIN LATERAL (
   SELECT json_agg(json_build_object('id', c.bundle_id, 'name', cb.name, 'role', c.profile_role)) AS flows
   FROM node_config_contributions c JOIN connection_bundles cb ON cb.id=c.bundle_id AND cb.project_id=n.project_id
   WHERE c.node_id=n.id AND c.status='active'
 ) links ON true`

const nodeListOrder = `
		WHERE n.status <> 'removed' AND ($1 = '' OR n.project_id = $1)
		ORDER BY
			CASE
				WHEN EXISTS(SELECT 1 FROM node_config_contributions c WHERE c.node_id = n.id AND c.status = 'active') AND ` + nodeOnline + ` THEN 0
				WHEN ` + nodeOnline + ` THEN 1
				WHEN n.status = 'active' THEN 2
				WHEN coalesce(rns.status,'') = 'connected' THEN 3
				ELSE 4
			END ASC,
			n.name ASC`

func (a *APIPlane) handleListNodes(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	// Trigger non-blocking background Remnawave status sync if snapshot is >45s old.
	go func(projectID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		a.syncRemnawaveNodesSnapshot(ctx, projectID, false)
	}(pid)

	query := nodeSelectColumns
	if r.URL.Query().Get("view") == "directory" {
		query = nodeDirectoryList
	}
	rows, err := a.db.QueryContext(r.Context(), query+nodeListOrder, pid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "nodes unavailable"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		if item, err := a.scanNodeSummaryRow(rows); err != nil {
			rows.Close()
			storageFailure(w)
			return
		} else {
			redactNodeSummary(op, item)
			list = append(list, item)
		}
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}

	if query == nodeDirectoryList {
		a.directoryAvailability(r.Context(), pid, op, list)
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"nodes": list, "items": list})
}

func (a *APIPlane) handleGetNode(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, nodeID)
	if code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	directory := r.URL.Query().Get("view") == "directory"
	query := nodeSelectColumns
	if directory {
		query = nodeDirectoryDetail
	}
	row := a.db.QueryRowContext(r.Context(), query+`
		WHERE n.id = $1 AND n.status <> 'removed' AND coalesce(n.project_id,'')=$2`, nodeID, project)
	item, err := a.scanNodeSummaryRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "node not found"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if directory && op.Can("connection_units.view") {
		var memberships json.RawMessage
		err = a.db.QueryRowContext(r.Context(), `
		 SELECT coalesce(json_agg(json_build_object('id',g.id,'name',g.name,'enabled',m.enabled,'drained',m.drained)
		   ORDER BY g.name,g.id),'[]'::json)
		 FROM node_group_members m JOIN node_groups g ON g.id=m.group_id
		 WHERE m.node_id=$1 AND g.project_id=$2`, nodeID, project).Scan(&memberships)
		if err != nil {
			storageFailure(w)
			return
		}
		item["memberships"] = memberships
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	redactNodeSummary(op, item)
	writeJSON(w, http.StatusOK, item)
}

func countryCodeToFlag(cc string) string {
	cc = strings.ToUpper(strings.TrimSpace(cc))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
		return ""
	}
	return string([]rune{rune(0x1F1E6 + int(cc[0]-'A')), rune(0x1F1E6 + int(cc[1]-'A'))})
}

func (a *APIPlane) scanNodeSummaryRow(s taskScanner) (map[string]any, error) {
	var id, name, displayName, ip, domain, rwID, connID, status string
	var trafficSt, source, mgmtMode, runtimeMode, nodeType, cc, cn, city, locRaw string
	var sshPort, nodePort, weight, priority, uplinkMbps, certDays int
	var sshUser, sshAuthMode, cfgProfUUID, dnsMode, certMode, domSource, domCfgRaw string
	var secProfID, monCfgRaw, recCfgRaw, geoFilesRaw string
	var notes, tagsRaw, poolsRaw, certIssuer, certSource, certLastErr string
	var lastSecSt, lastSecErr, lastSecSvcOverall, lastSecSvcRepRaw, projID string
	var agStatus, agVer, osFamily, osDistro, osVersion, kernelVer, arch, capsRaw, healthSt, rwStatus, rwRawJSON, activeFlowsRaw, svcsRaw string
	var isDrained, isSuppressed bool
	var certNotAfter, certCheckedAt, rwUpdatedAt, lastHB sql.NullTime
	var evidence []byte
	var createdAt, updatedAt time.Time
	var readings nodeReadings
	var lastSeen sql.NullTime
	err := s.Scan(
		&id, &name, &displayName, &ip, &domain, &rwID, &connID, &status,
		&trafficSt, &source, &mgmtMode, &runtimeMode, &nodeType,
		&cc, &cn, &city, &locRaw,
		&sshPort, &sshUser, &sshAuthMode, &nodePort, &cfgProfUUID,
		&dnsMode, &certMode, &domSource, &domCfgRaw,
		&secProfID, &monCfgRaw, &recCfgRaw, &geoFilesRaw,
		&weight, &priority, &uplinkMbps,
		&notes, &tagsRaw, &poolsRaw,
		&certIssuer, &certNotAfter, &certDays, &certSource, &certCheckedAt, &certLastErr,
		&lastSecSt, &lastSecErr, &lastSecSvcOverall, &lastSecSvcRepRaw,
		&projID, &createdAt, &updatedAt,
		&agStatus, &agVer, &osFamily, &osDistro, &osVersion, &kernelVer, &arch, &capsRaw,
		&healthSt, &rwStatus, &rwUpdatedAt, &rwRawJSON, &activeFlowsRaw, &isDrained, &isSuppressed, &svcsRaw,
		&readings.cpu, &readings.memory, &readings.disk, &readings.load, &readings.uptime, &readings.measured, &readings.fresh, &lastHB, &lastSeen, &evidence,
	)
	if err != nil {
		return nil, err
	}
	tags := []any{}
	pools := []any{}
	geoFiles := []any{}
	activeFlows := []map[string]any{}
	loc := map[string]any{}
	domCfg := map[string]any{}
	monCfg := map[string]any{}
	recCfg := map[string]any{}
	caps := map[string]any{}
	svcs := map[string]any{}
	secRep := map[string]any{}
	rwRaw := map[string]any{}
	_ = json.Unmarshal([]byte(tagsRaw), &tags)
	_ = json.Unmarshal([]byte(poolsRaw), &pools)
	_ = json.Unmarshal([]byte(geoFilesRaw), &geoFiles)
	_ = json.Unmarshal([]byte(activeFlowsRaw), &activeFlows)
	_ = json.Unmarshal([]byte(locRaw), &loc)
	_ = json.Unmarshal([]byte(domCfgRaw), &domCfg)
	_ = json.Unmarshal([]byte(monCfgRaw), &monCfg)
	_ = json.Unmarshal([]byte(recCfgRaw), &recCfg)
	_ = json.Unmarshal([]byte(capsRaw), &caps)
	_ = json.Unmarshal([]byte(svcsRaw), &svcs)
	_ = json.Unmarshal([]byte(lastSecSvcRepRaw), &secRep)
	_ = json.Unmarshal([]byte(rwRawJSON), &rwRaw)

	// Reconcile Remnawave live status & active inbounds from remnawave_nodes_snapshot.raw_json
	hasFlow := len(activeFlows) > 0
	inUse := hasFlow
	if len(rwRaw) > 0 {
		if isDis, ok := rwRaw["isDisabled"].(bool); ok && isDis {
			rwStatus = "disabled"
		} else if isConn, ok := rwRaw["isConnected"].(bool); ok {
			if isConn {
				rwStatus = "connected"
			} else if rwStatus == "" || rwStatus == "unknown" {
				rwStatus = "disconnected"
			}
		}
		if cp, ok := rwRaw["configProfile"].(map[string]any); ok {
			inbounds, _ := cp["activeInbounds"].([]any)
			for _, inbound := range inbounds {
				id, _ := inbound.(string)
				if ref, ok := inbound.(map[string]any); ok {
					id = strField(ref, "uuid")
				}
				if strings.TrimSpace(id) != "" {
					inUse = true
					break
				}
			}
			if cfgProfUUID == "" {
				if pu := strField(cp, "activeConfigProfileUuid"); pu != "" {
					cfgProfUUID = pu
				}
			}
		}
	}

	// Keep historical observations, but don't present the old registration
	// as a live connection or score a missing agent against this node.
	if mgmtMode == "agentless" {
		agStatus = "agentless"
	}

	// Active and standby can predate the current configuration. Reconcile them
	// on read while preserving explicit traffic overrides.
	switch trafficSt {
	case "", "standby", "active":
		switch {
		case rwStatus == "disabled":
			trafficSt = "disabled"
		case isDrained:
			trafficSt = "draining"
		case inUse:
			trafficSt = "active"
		case trafficSt != "" || agStatus == "online" || rwStatus == "connected":
			trafficSt = "standby"
		}
	}

	// Reconcile country_code / country_name / country_flag with multi-source auto-detection.
	cc = strings.ToUpper(strings.TrimSpace(cc))
	if cc == "" {
		if v, ok := loc["country_code"].(string); ok && len(strings.TrimSpace(v)) == 2 {
			cc = strings.ToUpper(strings.TrimSpace(v))
		} else if v, ok := loc["country"].(string); ok && len(strings.TrimSpace(v)) == 2 {
			cc = strings.ToUpper(strings.TrimSpace(v))
		}
	}
	if cc == "" {
		if rwCC := strings.ToUpper(strings.TrimSpace(strField(rwRaw, "countryCode"))); len(rwCC) == 2 {
			cc = rwCC
		}
	}
	if cc == "" {
		lookupKey := ip
		if lookupKey == "" {
			lookupKey = domain
		}
		if cached, ok := getCachedGeoIP(lookupKey); ok && cached.CountryCode != "" {
			cc = cached.CountryCode
			if cn == "" {
				cn = cached.CountryName
			}
			if city == "" {
				city = cached.City
			}
		} else if inferred := inferCountryFromName(name); inferred != "" {
			cc = inferred
		} else if lookupKey != "" {
			a.backfillNodeGeoAsync(id, lookupKey, geoHTTP)
		}
	}
	if cn == "" && cc != "" {
		cn = countryCodeToName(cc)
	}
	flag := countryCodeToFlag(cc)
	if cc != "" {
		loc["country_code"] = cc
		loc["country"] = cc
	}
	if cn != "" {
		loc["country_name"] = cn
	}
	if flag != "" {
		loc["country_flag"] = flag
	}
	if city != "" {
		if _, ok := loc["city"]; !ok {
			loc["city"] = city
		}
	}

	// Auto-detect hosting provider from node name tag (e.g. [AEZA], [DHOST], [QWINS], [SERV.HOST], [REG.RU])
	// when location.provider is not explicitly set.
	if strings.TrimSpace(strField(loc, "provider")) == "" {
		if pID, pName, pLogo := inferProviderFromName(name); pName != "" {
			loc["provider"] = pName
			loc["provider_id"] = pID
			if pLogo != "" {
				loc["provider_logo_url"] = pLogo
			}
		}
	}
	normalizeProviderIcon(loc)

	var scoreObj map[string]any
	if mgmtMode != "agentless" {
		scoreObj = computeNodeScore(status, agStatus, rwStatus, healthSt, trafficSt, hasFlow, isSuppressed,
			readings.scoreValue(readings.cpu), readings.scoreValue(readings.memory), readings.scoreValue(readings.disk))
	}

	item := map[string]any{
		"id":                             id,
		"name":                           name,
		"display_name":                   displayName,
		"ip":                             ip,
		"domain":                         domain,
		"remnawave_node_id":              rwID,
		"connection_id":                  connID,
		"status":                         status,
		"traffic_status":                 trafficSt,
		"in_use":                         inUse,
		"flows":                          activeFlows,
		"connection_units":               activeFlows,
		"is_suppressed":                  isSuppressed,
		"source":                         source,
		"management_mode":                mgmtMode,
		"runtime_mode":                   runtimeMode,
		"node_type":                      nodeType,
		"country":                        cc,
		"country_code":                   cc,
		"country_name":                   cn,
		"country_flag":                   flag,
		"city":                           city,
		"location":                       loc,
		"ssh_port":                       sshPort,
		"ssh_user":                       sshUser,
		"ssh_auth_mode":                  sshAuthMode,
		"node_port":                      nodePort,
		"config_profile_uuid":            cfgProfUUID,
		"dns_mode":                       dnsMode,
		"cert_mode":                      certMode,
		"domain_source":                  domSource,
		"domain_config":                  domCfg,
		"security_profile_id":            secProfID,
		"monitoring_config":              monCfg,
		"recovery_config":                recCfg,
		"custom_geo_files":               geoFiles,
		"weight":                         weight,
		"priority":                       priority,
		"uplink_mbps":                    uplinkMbps,
		"notes":                          notes,
		"tags":                           tags,
		"pools":                          pools,
		"cert_issuer":                    certIssuer,
		"cert_days_left":                 certDays,
		"cert_source":                    certSource,
		"cert_last_error":                certLastErr,
		"last_security_check_status":     lastSecSt,
		"last_security_check_error":      lastSecErr,
		"last_security_services_overall": lastSecSvcOverall,
		"last_security_services_report":  secRep,
		"project_id":                     projID,
		"agent_status":                   agStatus,
		"agent_version":                  agVer,
		"os_family":                      osFamily,
		"os_distro":                      osDistro,
		"os_version":                     osVersion,
		"kernel_version":                 kernelVer,
		"arch":                           arch,
		"capabilities":                   caps,
		"health_status":                  healthSt,
		"remnawave_status":               rwStatus,
		"services":                       svcs,
		"created_at":                     createdAt,
		"updated_at":                     updatedAt,
	}
	readings.publish(item)
	if len(evidence) > 0 {
		item["directory"] = json.RawMessage(evidence)
	}
	if scoreObj != nil {
		item["score"] = scoreObj
	}
	if rwUpdatedAt.Valid {
		item["remnawave_status_updated_at"] = rwUpdatedAt.Time
	}
	if certNotAfter.Valid {
		item["cert_not_after"] = certNotAfter.Time
	}
	if certCheckedAt.Valid {
		item["cert_checked_at"] = certCheckedAt.Time
	}
	if lastHB.Valid {
		item["last_heartbeat_at"] = lastHB.Time
	}
	if lastSeen.Valid {
		item["last_seen_at"] = lastSeen.Time
	}
	return item, nil
}

func (a *APIPlane) handlePatchNode(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, nodeID)
	if code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var body map[string]any
	if err := decodeJSONLimit(r, &body, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	var tagsRaw, locRaw string
	if t, ok := body["tags"].([]any); ok {
		if b, err := json.Marshal(t); err == nil {
			tagsRaw = string(b)
		}
	}
	// Merge only supplied properties in the UPDATE. Reading and replacing the
	// whole JSON document here could undo a concurrent geolocation update.
	var expected *time.Time
	if hasKey(body, "expected_updated_at") {
		t, err := time.Parse(time.RFC3339Nano, strField(body, "expected_updated_at"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid expected_updated_at"})
			return
		}
		expected = &t
	}
	loc, _ := body["location"].(map[string]any)
	if loc == nil {
		loc = make(map[string]any)
	}
	for _, k := range []string{"provider", "provider_id", "provider_logo_url", "provider_logo_asset", "country_code", "country_name", "country_flag", "city", "asn"} {
		if v, ok := body[k]; ok {
			loc[k] = v
		}
	}
	ccVal := strings.ToUpper(strField(loc, "country_code"))
	hasCC := hasKey(loc, "country_code")
	resetKeys := []string{}
	if hasCC {
		if _, ok := loc["country_code"].(string); !ok || (ccVal != "" && countryCodeToFlag(ccVal) == "") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid country_code"})
			return
		}
		resetKeys = append(resetKeys, "country", "country_code", "country_name", "country_flag")
		if ccVal == "" {
			for _, key := range resetKeys {
				delete(loc, key)
			}
		} else {
			loc["country_code"], loc["country"], loc["country_flag"] = ccVal, ccVal, countryCodeToFlag(ccVal)
			if strField(loc, "country_name") == "" {
				loc["country_name"] = countryCodeToName(ccVal)
			}
		}
	}
	if len(loc) > 0 || hasCC {
		if bundledProviderIcon(strField(loc, "provider_id")) != "" {
			resetKeys = append(resetKeys, "provider_logo_asset")
			normalizeProviderIcon(loc)
		}
		b, err := json.Marshal(loc)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid location"})
			return
		}
		locRaw = string(b)
	}
	intVal := func(k string) (int, bool) {
		v, ok := body[k].(float64)
		return int(v), ok
	}
	sshPort, hasSSHPort := intVal("ssh_port")
	nodePort, hasNodePort := intVal("node_port")
	uplinkMbps, hasUplink := intVal("uplink_mbps")
	weight, hasWeight := intVal("weight")
	priority, hasPriority := intVal("priority")

	changed, err := a.db.ExecContext(r.Context(), `
		UPDATE nodes
		SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    display_name = CASE WHEN $3 THEN $4 ELSE display_name END,
		    notes = CASE WHEN $5 THEN $6 ELSE notes END,
		    domain = CASE WHEN $7 THEN $8 ELSE domain END,
		    country_code = CASE WHEN $9 THEN $10 ELSE country_code END,
		    country_name = CASE WHEN $11 THEN $12 ELSE country_name END,
		    city = CASE WHEN $13 THEN $14 ELSE city END,
		    ssh_port = CASE WHEN $15 THEN $16 ELSE ssh_port END,
		    ssh_user = CASE WHEN $17 <> '' THEN $17 ELSE ssh_user END,
		    ssh_auth_mode = CASE WHEN $18 <> '' THEN $18 ELSE ssh_auth_mode END,
		    node_port = CASE WHEN $19 THEN $20 ELSE node_port END,
		    uplink_mbps = CASE WHEN $21 THEN $22 ELSE uplink_mbps END,
		    weight = CASE WHEN $23 THEN $24 ELSE weight END,
		    priority = CASE WHEN $25 THEN $26 ELSE priority END,
		    dns_mode = CASE WHEN $28 <> '' THEN $28 ELSE dns_mode END,
		    cert_mode = CASE WHEN $29 <> '' THEN $29 ELSE cert_mode END,
		    tags_json = CASE WHEN $30 <> '' THEN $30::jsonb ELSE tags_json END,
		    location_json = CASE WHEN $31 <> '' THEN (location_json - $36::text[]) || $31::jsonb ELSE location_json END,
		    traffic_status = CASE WHEN $32 THEN $33 ELSE traffic_status END,
		    updated_at = now()
		WHERE id=$1 AND coalesce(project_id,'')=$34 AND status<>'removed'
		  AND ($35::timestamptz IS NULL OR updated_at=$35)
		  AND ($27='' OR $27=management_mode)
		  AND (node_type<>'relay' OR ((NOT $19 OR $20=node_port) AND (NOT $15 OR $16<>node_port)))`,
		nodeID,
		strField(body, "name"),
		hasKey(body, "display_name"), strField(body, "display_name"),
		hasKey(body, "notes"), strField(body, "notes"),
		hasKey(body, "domain"), strField(body, "domain"),
		hasCC, ccVal,
		hasCC || hasKey(loc, "country_name"), strField(loc, "country_name"),
		hasKey(loc, "city"), strField(loc, "city"),
		hasSSHPort, sshPort,
		strField(body, "ssh_user"),
		strField(body, "ssh_auth_mode"),
		hasNodePort, nodePort,
		hasUplink, uplinkMbps,
		hasWeight, weight,
		hasPriority, priority,
		strField(body, "management_mode"),
		strField(body, "dns_mode"),
		strField(body, "cert_mode"),
		tagsRaw, locRaw,
		hasKey(body, "traffic_status"), strField(body, "traffic_status"), project, expected, resetKeys,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "update failed"})
		return
	}
	if !oneSetupRow(changed) {
		if expected != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Параметры ноды изменились или недоступны. Обновите карточку.", "code": "node_conflict"})
			return
		}
		if strField(body, "management_mode") != "" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Для смены режима используйте отдельное действие в карточке ноды."})
			return
		}
		writeJSON(w, 409, map[string]string{"error": "Настройте порт TCP-ретранслятора в разделе «Сервисы». Порт SSH должен отличаться."})
		return
	}
	a.handleGetNode(w, r, nodeID)
}

func (a *APIPlane) handleGetNodeNetwork(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	a.writeNodeNetwork(w, r, nodeID, http.StatusOK, "")
}

func (a *APIPlane) writeNodeNetwork(w http.ResponseWriter, r *http.Request, nodeID string, code int, taskID string) {
	doc, err := a.buildNodeNetworkDoc(r.Context(), nodeID)
	if err != nil {
		storageFailure(w)
		return
	}
	if taskID != "" {
		if doc["checked_at"] == nil {
			writeJSON(w, 502, map[string]any{"task_id": taskID, "error": "network snapshot unavailable"})
			return
		}
		doc["task_id"] = taskID
		doc["refresh_status"] = "succeeded"
		if doc["status"] == "partial" {
			doc["refresh_status"] = "partial"
		}
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, code, doc)
}

func (a *APIPlane) buildNodeNetworkDoc(ctx context.Context, nodeID string) (map[string]any, error) {
	var primaryIP string
	if err := a.db.QueryRowContext(ctx, `SELECT coalesce(ip,'') FROM nodes WHERE id = $1`, nodeID).Scan(&primaryIP); err != nil {
		return nil, err
	}

	rows, err := a.db.QueryContext(ctx, `
		SELECT ip, prefix_len, family, coalesce(iface,''), coalesce(gateway,''),
		       coalesce(source,'observed'), managed, coalesce(role,'none'),
		       present, is_primary, standby, last_seen_at
		FROM node_ips WHERE node_id = $1
		ORDER BY is_primary DESC, family ASC, ip ASC`, nodeID)
	addrs := make([]map[string]any, 0)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ip, fam, iface, gw, src, role string
		var pref int
		var managed, present, isPrimary, standby bool
		var seen sql.NullTime
		if err := rows.Scan(&ip, &pref, &fam, &iface, &gw, &src, &managed, &role, &present, &isPrimary, &standby, &seen); err != nil {
			return nil, err
		}
		addrs = append(addrs, map[string]any{
			"ip":         ip,
			"prefix_len": pref,
			"family":     fam,
			"iface":      iface,
			"interface":  iface,
			"gateway":    gw,
			"source":     src,
			"managed":    managed,
			"role":       role,
			"present":    present,
			"is_primary": isPrimary,
			"standby":    standby,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Real interfaces, routes, rules from node_network_state
	var latest any
	availability := "unknown"
	netStatus := "unknown"
	netReason := ""
	interfaces := []any{}
	routes := []any{}
	rules := []any{}
	var ifaceRaw, routeRaw, ruleRaw string
	var netChecked sql.NullTime
	if err := a.db.QueryRowContext(ctx, `
		SELECT coalesce(status,'unknown'), coalesce(reason,''),
		       coalesce(interfaces_json::text,'[]'), coalesce(routes_json::text,'[]'),
		       coalesce(rules_json::text,'[]'), checked_at
		FROM node_network_state WHERE node_id = $1`, nodeID,
	).Scan(&netStatus, &netReason, &ifaceRaw, &routeRaw, &ruleRaw, &netChecked); err == nil {
		if json.Unmarshal([]byte(ifaceRaw), &interfaces) != nil || json.Unmarshal([]byte(routeRaw), &routes) != nil || json.Unmarshal([]byte(ruleRaw), &rules) != nil {
			return nil, errors.New("invalid network snapshot")
		}
		if netChecked.Valid {
			latest = netChecked.Time
			availability = "ready"
		} else {
			netStatus = "unknown"
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// Real netaddr apply state from node_netaddr_state
	applyState := map[string]any{
		"status": "idle",
		"reason": "",
	}
	var aStatus, aDesHash, aAppHash, aBackend, aReason string
	var aVer int
	var aPersist bool
	var aChecked sql.NullTime
	if err := a.db.QueryRowContext(ctx, `
		SELECT coalesce(status,'idle'), coalesce(desired_hash,''), coalesce(applied_hash,''),
		       coalesce(version,0), coalesce(backend,''), persistent, coalesce(reason,''), checked_at
		FROM node_netaddr_state WHERE node_id = $1`, nodeID,
	).Scan(&aStatus, &aDesHash, &aAppHash, &aVer, &aBackend, &aPersist, &aReason, &aChecked); err == nil {
		applyState = map[string]any{
			"status":       aStatus,
			"desired_hash": aDesHash,
			"applied_hash": aAppHash,
			"version":      aVer,
			"backend":      aBackend,
			"persistent":   aPersist,
			"reason":       aReason,
		}
		if aChecked.Valid {
			applyState["checked_at"] = aChecked.Time
		}
	}

	return map[string]any{
		"node_id":      nodeID,
		"availability": availability,
		"status":       netStatus,
		"reason":       netReason,
		"primary_ip":   primaryIP,
		"checked_at":   latest,
		"addresses":    addrs,
		"interfaces":   interfaces,
		"rules":        rules,
		"routes":       routes,
		"apply":        applyState,
	}, nil
}

func (a *APIPlane) handleRefreshNodeNetwork(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	taskID, _, message, err := a.runAgentTaskSync(r.Context(), nodeID, "netaddr.inventory", map[string]any{"reason": "network_refresh"}, op.Username, 15*time.Second)
	if errors.Is(err, errAgentUnavailable) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": message})
		return
	}
	if errors.Is(err, context.DeadlineExceeded) && taskID != "" {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending", "task_id": taskID})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": message, "task_id": taskID})
		return
	}
	a.writeNodeNetwork(w, r, nodeID, 200, taskID)
}

func (a *APIPlane) handleGetNodeDomains(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireAny(w, r, "nodes.view", "nodes.operate")
	if !ok {
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, domain, managed, coalesce(dns_mode,''), coalesce(cert_mode,''),
		       coalesce(cert_issuer,''), cert_not_after, cert_checked_at, coalesce(cert_last_error,''),
		       dns_ready, coalesce(dns_addresses::text,'[]'), coalesce(dns_last_error,''), dns_checked_at, created_at, updated_at,
            (SELECT jsonb_build_object('status',t.status,'at',coalesce(t.finished_at,t.created_at),'verified',t.result_json->>'renewal_verified'='true')
              FROM agent_tasks t WHERE t.node_id=d.node_id AND t.kind='cert.renewal' AND t.payload_json->>'domain'=d.domain
               AND t.created_at>=d.created_at ORDER BY t.created_at DESC LIMIT 1)
		FROM node_domains d WHERE node_id = $1 ORDER BY created_at ASC`, nodeID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "domains unavailable"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0)
	for rows.Next() {
		var id, dom, dnsMode, certMode, issuer, certErr, dnsAddrsRaw, dnsErr string
		var renewal []byte
		var managed, dnsReady bool
		var certAfter, certChecked, dnsChecked sql.NullTime
		var created, updated time.Time
		if err := rows.Scan(&id, &dom, &managed, &dnsMode, &certMode, &issuer, &certAfter, &certChecked, &certErr, &dnsReady, &dnsAddrsRaw, &dnsErr, &dnsChecked, &created, &updated, &renewal); err != nil {
			rows.Close()
			storageFailure(w)
			return
		}
		addrs := []any{}
		_ = json.Unmarshal([]byte(dnsAddrsRaw), &addrs)
		item := map[string]any{
			"id":              id,
			"node_id":         nodeID,
			"domain":          dom,
			"managed":         managed,
			"dns_mode":        dnsMode,
			"cert_mode":       certMode,
			"cert_issuer":     issuer,
			"cert_last_error": certErr,
			"dns_ready":       dnsReady,
			"dns_addresses":   addrs,
			"dns_last_error":  dnsErr,
			"created_at":      created,
			"updated_at":      updated,
		}
		if len(renewal) > 0 && json.Valid(renewal) {
			item["renewal_check"] = json.RawMessage(renewal)
		}
		if certAfter.Valid {
			item["cert_not_after"] = certAfter.Time
		}
		if certChecked.Valid {
			item["cert_checked_at"] = certChecked.Time
		}
		if dnsChecked.Valid {
			item["dns_checked_at"] = dnsChecked.Time
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		storageFailure(w)
		return
	}

	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"domains": list, "items": list})
}

func (a *APIPlane) handleGetNodeLatestRecipe(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireAny(w, r, "nodes.view", "nodes.operate")
	if !ok {
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var id, mode, status, createdBy, errStr string
	var created, updated time.Time
	var finished sql.NullTime
	err := a.db.QueryRowContext(r.Context(), `
		SELECT id, coalesce(mode,''), coalesce(status,''), coalesce(created_by,''), coalesce(error,''), created_at, updated_at, finished_at
		FROM node_install_recipes WHERE node_id = $1 ORDER BY created_at DESC LIMIT 1`, nodeID,
	).Scan(&id, &mode, &status, &createdBy, &errStr, &created, &updated, &finished)
	w.Header().Set("X-Axottle-Engine", "native-go")
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"recipe": nil, "steps": []any{}})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "recipe lookup failed"})
		return
	}
	steps := make([]map[string]any, 0)
	sRows, err := a.db.QueryContext(r.Context(), `
		SELECT id, step_order, coalesce(type,''), coalesce(title,''), coalesce(description,''),
		       status, coalesce(result::text,'{}'), coalesce(error,''), started_at, finished_at
		FROM node_install_steps WHERE recipe_id = $1 ORDER BY step_order ASC`, id)
	if err != nil {
		storageFailure(w)
		return
	} else {
		for sRows.Next() {
			var sid, stype, title, desc, sst, resRaw, serr string
			var sorder int
			var stAt, finAt sql.NullTime
			if err := sRows.Scan(&sid, &sorder, &stype, &title, &desc, &sst, &resRaw, &serr, &stAt, &finAt); err != nil {
				sRows.Close()
				storageFailure(w)
				return
			}
			resObj := map[string]any{}
			_ = json.Unmarshal([]byte(resRaw), &resObj)
			st := map[string]any{
				"id":          sid,
				"step_order":  sorder,
				"step_number": sorder,
				"type":        stype,
				"title":       title,
				"name":        title,
				"description": desc,
				"status":      sst,
				"result":      resObj,
				"error":       serr,
			}
			if stAt.Valid {
				st["started_at"] = stAt.Time
			}
			if finAt.Valid {
				st["finished_at"] = finAt.Time
			}
			steps = append(steps, st)
		}
		if err := sRows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = sRows.Close()
	}
	rec := map[string]any{
		"id":         id,
		"node_id":    nodeID,
		"mode":       mode,
		"status":     status,
		"created_by": createdBy,
		"error":      errStr,
		"created_at": created,
		"updated_at": updated,
		"steps":      steps,
	}
	if finished.Valid {
		rec["finished_at"] = finished.Time
	}
	writeJSON(w, http.StatusOK, map[string]any{"recipe": rec, "steps": steps})
}

func (a *APIPlane) handleGetNodeExistingSelfsteal(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireAny(w, r, "selfsteal.view", "selfsteal.manage")
	if !ok {
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var svc, path, label, rev, chkRev, chkErr string
	var valid bool
	var chkAt sql.NullTime
	err := a.db.QueryRowContext(r.Context(), `
		SELECT coalesce(service,''), coalesce(path,''), coalesce(label,''), coalesce(revision,''),
		       coalesce(checked_revision,''), valid, coalesce(check_error,''), checked_at
		FROM node_existing_selfsteal WHERE node_id = $1`, nodeID,
	).Scan(&svc, &path, &label, &rev, &chkRev, &valid, &chkErr, &chkAt)
	w.Header().Set("X-Axottle-Engine", "native-go")
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"existing": nil, "binding": nil})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "selfsteal lookup failed"})
		return
	}
	obj := map[string]any{
		"node_id":          nodeID,
		"service":          svc,
		"path":             path,
		"label":            label,
		"revision":         rev,
		"checked_revision": chkRev,
		"valid":            valid,
		"check_error":      chkErr,
	}
	if chkAt.Valid {
		obj["checked_at"] = chkAt.Time
	}
	writeJSON(w, http.StatusOK, map[string]any{"existing": obj, "binding": obj})
}

func (a *APIPlane) handleSetNodeSuppression(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	var req struct {
		SuppressHealth   bool       `json:"suppress_health"`
		SuppressCU       bool       `json:"suppress_cu"`
		SuppressAbuse    bool       `json:"suppress_abuse"`
		SuppressTelegram bool       `json:"suppress_telegram"`
		Reason           string     `json:"reason"`
		ExpiresAt        *time.Time `json:"expires_at"`
	}
	if err := decodeJSONLimit(r, &req, 16<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suppression body"})
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE id=$1 FOR UPDATE`, nodeID).Scan(&locked); err != nil {
		storageFailure(w)
		return
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE node_suppressions SET state = 'revoked', revoked_at = now(), revoked_by = $2, updated_at = now()
		WHERE node_id = $1 AND state = 'active'`, nodeID, op.Username); err != nil {
		storageFailure(w)
		return
	}
	supID := "sup_" + randomHex(12)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO node_suppressions (id, node_id, suppress_health, suppress_cu, suppress_abuse, suppress_telegram, reason, expires_at, created_by, state, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'active', now(), now())`,
		supID, nodeID, req.SuppressHealth, req.SuppressCU, req.SuppressAbuse, req.SuppressTelegram, req.Reason, req.ExpiresAt, op.Username,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "suppression save failed"})
		return
	}
	if err := tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	a.handleGetNodeSuppression(w, r, nodeID)
}

func (a *APIPlane) handleDeleteNodeSuppression(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	if _, code := a.verifyNodeAccess(r.Context(), op, r, nodeID); code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	_, err := a.db.ExecContext(r.Context(), `
		UPDATE node_suppressions SET state = 'revoked', revoked_at = now(), revoked_by = $2, updated_at = now()
		WHERE node_id = $1 AND state = 'active'`, nodeID, op.Username)
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"suppressed": false, "active": false, "suppression": nil})
}

func (a *APIPlane) handleListDecoyDeployments(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "selfsteal.view", "selfsteal.manage")
	if !ok {
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	list, err := a.siteDeployments(r.Context(), pid, "")
	if err != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"deployments": list, "items": list})
}

func (a *APIPlane) handleListDecoyTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAny(w, r, "selfsteal.view", "selfsteal.manage"); !ok {
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, slug, name, coalesce(description,''), coalesce(category,''), coalesce(preview_image,''),
		       coalesce(tags_json::text,'[]'), coalesce(status,'active'), sort_order
		FROM decoy_site_templates ORDER BY sort_order ASC, name ASC`)
	list := make([]map[string]any, 0)
	if err != nil {
		storageFailure(w)
		return
	} else {
		for rows.Next() {
			var id, slug, name, desc, cat, img, tagsRaw, st string
			var order int
			if err := rows.Scan(&id, &slug, &name, &desc, &cat, &img, &tagsRaw, &st, &order); err != nil {
				rows.Close()
				storageFailure(w)
				return
			}
			tags := []any{}
			_ = json.Unmarshal([]byte(tagsRaw), &tags)
			if selfsteal.Files(slug) == nil {
				st = "disabled"
				desc = "В этой версии нет файлов шаблона. " + desc
			}
			list = append(list, map[string]any{
				"id": id, "slug": slug, "name": name, "description": desc, "category": cat,
				"preview_image": img, "tags": tags, "status": st, "sort_order": order,
			})
		}
		if err := rows.Err(); err != nil {
			storageFailure(w)
			return
		}

		_ = rows.Close()
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{"templates": list, "items": list})
}

func (a *APIPlane) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.create") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed || pid == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project required"})
		return
	}
	var req struct {
		SSHPassword       string         `json:"ssh_password"`
		SSHKey            string         `json:"ssh_key"`
		Name              string         `json:"name"`
		DisplayName       string         `json:"display_name"`
		IP                string         `json:"ip"`
		Domain            string         `json:"domain"`
		Country           string         `json:"country"`
		CountryCode       string         `json:"country_code"`
		CountryName       string         `json:"country_name"`
		CountryFlag       string         `json:"country_flag"`
		City              string         `json:"city"`
		Provider          string         `json:"provider"`
		ProviderID        string         `json:"provider_id"`
		ProviderLogoURL   string         `json:"provider_logo_url"`
		ProviderLogoAsset string         `json:"provider_logo_asset"`
		TrafficStatus     string         `json:"traffic_status"`
		ManagementMode    string         `json:"management_mode"`
		DNSMode           string         `json:"dns_mode"`
		CertMode          string         `json:"cert_mode"`
		NodePort          int            `json:"node_port"`
		Notes             string         `json:"notes"`
		SSHPort           int            `json:"ssh_port"`
		SSHUser           string         `json:"ssh_user"`
		Location          map[string]any `json:"location"`
	}
	if err := decodeJSONLimit(r, &req, 64<<10); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "node name is required"})
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.ManagementMode), "agentless") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Режим «Без агента» можно выбрать только в карточке активной ноды."})
		return
	}
	nodeID := randomHex(16)
	if req.SSHPassword != "" || req.SSHKey != "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Обновите страницу и подтвердите ключ SSH в мастере установки."})
		return
	}
	sshPort := req.SSHPort
	if sshPort <= 0 {
		sshPort = 22
	}
	nodePort := req.NodePort
	if nodePort <= 0 {
		nodePort = 2222
	}
	sshUser := strings.TrimSpace(req.SSHUser)
	if sshUser == "" {
		sshUser = "root"
	}
	display := strings.TrimSpace(req.DisplayName)
	if display == "" {
		display = strings.TrimSpace(req.Name)
	}
	ipStr := strings.TrimSpace(req.IP)
	domStr := strings.TrimSpace(req.Domain)

	// Auto-detect country, flag, city, and provider when omitted.
	cc := strings.ToUpper(strings.TrimSpace(req.CountryCode))
	if cc == "" && len(strings.TrimSpace(req.Country)) == 2 {
		cc = strings.ToUpper(strings.TrimSpace(req.Country))
	}
	if cc == "" && req.Location != nil {
		cc = strings.ToUpper(strings.TrimSpace(strField(req.Location, "country_code")))
	}
	cn := strings.TrimSpace(req.CountryName)
	city := strings.TrimSpace(req.City)
	asnStr := ""
	if cc == "" {
		lookupTarget := ipStr
		if lookupTarget == "" {
			lookupTarget = domStr
		}
		if geo, ok := lookupGeoIP(r.Context(), lookupTarget); ok && geo.CountryCode != "" {
			cc = geo.CountryCode
			if cn == "" {
				cn = geo.CountryName
			}
			if city == "" {
				city = geo.City
			}
			if geo.ASN > 0 {
				asnStr = fmt.Sprintf("AS%d", geo.ASN)
			}
		} else if inferred := inferCountryFromName(req.Name); inferred != "" {
			cc = inferred
		}
	}
	if cn == "" && cc != "" {
		cn = countryCodeToName(cc)
	}
	flag := strings.TrimSpace(req.CountryFlag)
	if flag == "" && cc != "" {
		flag = countryCodeToFlag(cc)
	}

	loc := map[string]any{}
	for k, v := range req.Location {
		loc[k] = v
	}
	if cc != "" {
		loc["country"] = cc
		loc["country_code"] = cc
	}
	if cn != "" {
		loc["country_name"] = cn
	}
	if flag != "" {
		loc["country_flag"] = flag
	}
	if city != "" {
		loc["city"] = city
	}
	if asnStr != "" && strField(loc, "asn") == "" {
		loc["asn"] = asnStr
	}
	prov := strings.TrimSpace(req.Provider)
	provID := strings.TrimSpace(req.ProviderID)
	provLogo := strings.TrimSpace(req.ProviderLogoURL)
	if prov == "" && strField(loc, "provider") == "" {
		if id2, name2, logo2 := inferProviderFromName(req.Name); name2 != "" {
			prov, provID, provLogo = name2, id2, logo2
		}
	}
	if prov != "" {
		loc["provider"] = prov
	}
	if provID != "" {
		loc["provider_id"] = provID
	}
	if provLogo != "" {
		loc["provider_logo_url"] = provLogo
	}
	if strings.TrimSpace(req.ProviderLogoAsset) != "" {
		loc["provider_logo_asset"] = strings.TrimSpace(req.ProviderLogoAsset)
	}
	normalizeProviderIcon(loc)
	locBytes, _ := json.Marshal(loc)
	mgmt := strings.TrimSpace(req.ManagementMode)
	if mgmt == "" {
		mgmt = "managed"
	}
	dnsMode := strings.TrimSpace(req.DNSMode)
	if dnsMode == "" {
		dnsMode = "manual"
	}
	certMode := strings.TrimSpace(req.CertMode)
	if certMode == "" {
		certMode = "none"
	}
	tStatus := strings.TrimSpace(req.TrafficStatus)
	if tStatus == "" {
		tStatus = "standby"
	}

	_, err := a.db.ExecContext(r.Context(), `
		INSERT INTO nodes (
			id, name, display_name, ip, domain, country_code, country_name, city, location_json, notes,
			ssh_port, ssh_user, node_port, management_mode, dns_mode, cert_mode, traffic_status,
			status, agent_status, health_status, project_id, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13, $14, $15, $16, $17, 'active', 'not_installed', 'unknown', $18, now(), now())`,
		nodeID, strings.TrimSpace(req.Name), display, ipStr, domStr,
		cc, cn, city, string(locBytes), req.Notes,
		sshPort, sshUser, nodePort, mgmt, dnsMode, certMode, tStatus, pid,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create node"})
		return
	}
	a.handleGetNode(w, r, nodeID)
}

func (a *APIPlane) handleCreateNodeEnrollmentToken(w http.ResponseWriter, r *http.Request, nodeID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("nodes.operate") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	projID, code := a.verifyNodeAccess(r.Context(), op, r, nodeID)
	if code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	rawTok := "axe_" + randomHex(24)
	sum := sha256.Sum256([]byte(rawTok))
	tokHash := hex.EncodeToString(sum[:])
	tokID := "ae_" + randomHex(12)
	expires := time.Now().UTC().Add(24 * time.Hour)
	issued, err := a.db.ExecContext(r.Context(), `
		INSERT INTO agent_enrollment_tokens (id, node_id, token_hash, token_prefix, expires_at, created_by, role, token_kind, project_id, created_at)
		SELECT $1, n.id, $3, $4, $5, $6, 'node', 'single', n.project_id, now()
		FROM nodes n WHERE n.id=$2 AND coalesce(n.project_id,'')=$7 AND n.status<>'removed'
		  AND n.management_mode<>'agentless' FOR SHARE OF n`,
		tokID, nodeID, tokHash, rawTok[:12], expires, op.Username, projID,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to issue enrollment token"})
		return
	}
	if !oneSetupRow(issued) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Для этой ноды регистрация агента недоступна."})
		return
	}
	cmd := nodeInstallCommand(r, nodeID, rawTok)
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":               tokID,
		"node_id":          nodeID,
		"token":            rawTok,
		"enrollment_token": rawTok,
		"expires_at":       expires,
		"install_command":  cmd,
	})
}

func nodeInstallCommand(r *http.Request, nodeID, token string) string {
	return enrollment.Command(r.Host, nodeID, token)
}

func hasKey(m map[string]any, key string) bool {
	_, ok := m[key]
	return ok
}

// All membership writers take the parent lock first, including graph PUT.
// An unqualified addition to a multi-block graph needs an explicit placement.
