package nativeengine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// RegionRow holds the measured egress region for one exit mode (direct, warp, psiphon).
type RegionRow struct {
	Mode         string        `json:"mode"`
	IP           string        `json:"ip"`
	Cloudflare   string        `json:"cloudflare"`
	Warp         string        `json:"warp"`
	Google       string        `json:"google"`
	YouTube      string        `json:"youtube"`
	GoogleIssue  string        `json:"google_issue,omitempty"`
	YouTubeIssue string        `json:"youtube_issue,omitempty"`
	TraceIssue   string        `json:"trace_issue,omitempty"`
	Gemini       GeminiVerdict `json:"gemini"`
}

// GeminiVerdict is the server-computed Gemini availability classification for a region row.
type GeminiVerdict struct {
	State string `json:"state"` // ok | warn | crit | muted
	Label string `json:"label"`
	Code  string `json:"code,omitempty"`
}

// RegionCheckJob represents a node's egress region check state (persisted in Postgres + indexed in RAM while pending).
type RegionCheckJob struct {
	ID         string      `json:"id,omitempty"`
	NodeID     string      `json:"node_id"`
	AgentID    string      `json:"agent_id,omitempty"`
	State      string      `json:"state"` // idle | pending | done | timeout | no_agent
	StartedAt  *time.Time  `json:"started_at,omitempty"`
	FinishedAt *time.Time  `json:"finished_at,omitempty"`
	Rows       []RegionRow `json:"rows,omitempty"`
	AgentState string      `json:"agent_status,omitempty"`
	WorkerSeen *time.Time  `json:"worker_last_seen_at,omitempty"`

	projectID string
}

var (
	regionCountryCode = regexp.MustCompile(`^[A-Z]{2}$`)
	regionCountryName = regexp.MustCompile(`^[\pL][\pL\pM .,'’&()\-]{0,68}$`)
	regionIssueRe     = regexp.MustCompile(`^(timeout|dns|tls|connection|too_large|consent|challenge|redirect|http_[45][0-9]{2}|unrecognized|warp_unconfirmed)$`)
	regionWorkerSem   = make(chan struct{}, 6)
)

var geminiBlockedCodes = map[string]bool{
	"RU": true, "BY": true, "CN": true, "HK": true, "MO": true,
	"IR": true, "KP": true, "SY": true, "CU": true, "SD": true, "AF": true,
}

var googleCountryNameToCode = map[string]string{
	"russia": "RU", "russian federation": "RU",
	"belarus": "BY", "china": "CN", "hong kong": "HK", "macao": "MO", "macau": "MO",
	"iran": "IR", "north korea": "KP", "syria": "SY", "cuba": "CU", "sudan": "SD", "afghanistan": "AF",
	"germany": "DE", "deutschland": "DE",
	"netherlands": "NL", "the netherlands": "NL", "nederland": "NL",
	"finland": "FI", "suomi": "FI",
	"sweden": "SE", "sverige": "SE",
	"poland": "PL", "polska": "PL",
	"estonia": "EE", "eesti": "EE",
	"latvia": "LV", "lithuania": "LT",
	"united states": "US", "united states of america": "US", "usa": "US",
	"united kingdom": "GB", "uk": "GB", "great britain": "GB",
	"france": "FR", "spain": "ES", "italy": "IT", "austria": "AT", "switzerland": "CH",
	"czechia": "CZ", "czech republic": "CZ",
	"turkey": "TR", "türkiye": "TR", "turkiye": "TR",
	"kazakhstan": "KZ", "singapore": "SG", "japan": "JP", "canada": "CA",
	"ireland": "IE", "norway": "NO", "denmark": "DK", "belgium": "BE",
	"luxembourg": "LU", "romania": "RO", "bulgaria": "BG", "hungary": "HU",
	"slovakia": "SK", "slovenia": "SI", "croatia": "HR", "serbia": "RS",
	"ukraine": "UA", "moldova": "MD", "georgia": "GE", "armenia": "AM", "israel": "IL",
	"united arab emirates": "AE", "brazil": "BR", "australia": "AU", "south korea": "KR",
	"portugal": "PT", "greece": "GR", "cyprus": "CY", "iceland": "IS", "india": "IN",
}

func resolveGoogleCode(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	if len(s) == 2 && regionCountryCode.MatchString(strings.ToUpper(s)) {
		return strings.ToUpper(s)
	}
	if code, ok := googleCountryNameToCode[s]; ok {
		return code
	}
	return ""
}

// ComputeGeminiVerdict classifies whether Gemini is accessible for the measured egress row.
func ComputeGeminiVerdict(row RegionRow) GeminiVerdict {
	gCode := resolveGoogleCode(row.Google)
	ytCode := strings.ToUpper(strings.TrimSpace(row.YouTube))
	cfCode := strings.ToUpper(strings.TrimSpace(row.Cloudflare))

	if row.Mode == "warp" && row.Warp != "on" && row.Warp != "plus" {
		return GeminiVerdict{State: "muted", Label: "WARP не активен"}
	}
	if row.IP == "" && gCode == "" && ytCode == "" && cfCode == "" {
		if row.Mode == "psiphon" {
			return GeminiVerdict{State: "muted", Label: "Psiphon не активен"}
		}
		return GeminiVerdict{State: "muted", Label: "Нет данных"}
	}
	if gCode != "" {
		if geminiBlockedCodes[gCode] {
			return GeminiVerdict{State: "crit", Label: "Заблокирован (" + gCode + ")", Code: gCode}
		}
		return GeminiVerdict{State: "ok", Label: "Доступен (" + gCode + ")", Code: gCode}
	}
	if ytCode != "" {
		if geminiBlockedCodes[ytCode] {
			return GeminiVerdict{State: "crit", Label: "Вероятно блок (" + ytCode + ")", Code: ytCode}
		}
		return GeminiVerdict{State: "warn", Label: "По YouTube (" + ytCode + ")", Code: ytCode}
	}
	if cfCode != "" {
		if geminiBlockedCodes[cfCode] {
			return GeminiVerdict{State: "crit", Label: "Риск блока (" + cfCode + ")", Code: cfCode}
		}
		return GeminiVerdict{State: "warn", Label: "Только CF (" + cfCode + ")", Code: cfCode}
	}
	return GeminiVerdict{State: "muted", Label: "Нет данных"}
}

func enrichRegionRows(rows []RegionRow) []RegionRow {
	if len(rows) == 0 {
		return nil
	}
	out := make([]RegionRow, len(rows))
	for i, r := range rows {
		r.Gemini = ComputeGeminiVerdict(r)
		out[i] = r
	}
	return out
}

func validRegionRows(rows []RegionRow) bool {
	if len(rows) != 3 {
		return false
	}
	for i, mode := range []string{"direct", "warp", "psiphon"} {
		r := rows[i]
		if r.Mode != mode ||
			(r.IP != "" && !validRegionPublicIP(r.IP)) ||
			(r.Cloudflare != "" && !regionCountryCode.MatchString(r.Cloudflare)) ||
			(r.Google != "" && !regionCountryName.MatchString(r.Google)) ||
			(r.YouTube != "" && !regionCountryCode.MatchString(r.YouTube)) {
			return false
		}
		for _, item := range [][2]string{{r.Google, r.GoogleIssue}, {r.YouTube, r.YouTubeIssue}, {r.Cloudflare, r.TraceIssue}} {
			if item[1] != "" && (item[0] != "" || !regionIssueRe.MatchString(item[1]) || (item[1] == "warp_unconfirmed" && mode != "warp")) {
				return false
			}
		}
		if r.Warp != "" && r.Warp != "off" && r.Warp != "on" && r.Warp != "plus" {
			return false
		}
		if mode == "warp" && r.Warp != "on" && r.Warp != "plus" && (r.Google != "" || r.YouTube != "") {
			return false
		}
	}
	return true
}

func validRegionPublicIP(s string) bool {
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.IsGlobalUnicast() && !addr.IsPrivate() && addr.Zone() == ""
}

func (a *APIPlane) ensureRegionTable(ctx context.Context) error {
	if a == nil || a.db == nil {
		return nil
	}
	a.regionTableMu.Lock()
	defer a.regionTableMu.Unlock()
	if a.regionTableReady {
		return nil
	}
	_, err := a.db.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS node_egress_region_checks (
				node_id TEXT PRIMARY KEY,
				agent_id TEXT NOT NULL DEFAULT '',
				project_id TEXT NOT NULL DEFAULT '',
				job_id TEXT NOT NULL DEFAULT '',
				state TEXT NOT NULL DEFAULT 'idle',
				rows_json JSONB NOT NULL DEFAULT '[]'::jsonb,
				started_at TIMESTAMPTZ,
				finished_at TIMESTAMPTZ,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
			)`)
	a.regionTableReady = err == nil
	return err
}

func (a *APIPlane) expirePendingRegionsLocked(now time.Time) {
	for agID, job := range a.pendingRegions {
		if job == nil || job.StartedAt == nil {
			delete(a.pendingRegions, agID)
			continue
		}
		if job.State == "pending" && now.Sub(*job.StartedAt) > 95*time.Second {
			job.State = "timeout"
			delete(a.pendingRegions, agID)
			go a.persistRegionJobState(job.NodeID, job.AgentID, job.projectID, job.ID, "timeout", job.Rows, job.StartedAt, job.FinishedAt)
		}
	}
}

func (a *APIPlane) persistRegionJobState(nodeID, agentID, projectID, jobID, state string, rows []RegionRow, startedAt, finishedAt *time.Time) bool {
	if a == nil || a.db == nil || nodeID == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.ensureRegionTable(ctx); err != nil {
		return false
	}
	rowsBytes, _ := json.Marshal(rows)
	if len(rows) == 0 {
		rowsBytes = []byte("[]")
	}
	result, err := a.db.ExecContext(ctx, `
		INSERT INTO node_egress_region_checks (node_id, agent_id, project_id, job_id, state, rows_json, started_at, finished_at, updated_at)
		SELECT n.id,a.id,n.project_id,$4,$5,$6::jsonb,$7,$8,now()
		FROM nodes n JOIN agents a ON a.node_id=n.id
		WHERE n.id=$1 AND a.id=$2 AND n.project_id=$3 AND n.status<>'removed'
		AND n.management_mode<>'agentless' FOR SHARE OF n
		ON CONFLICT (node_id) DO UPDATE SET
			agent_id = EXCLUDED.agent_id,
			project_id = EXCLUDED.project_id,
			job_id = EXCLUDED.job_id,
			state = EXCLUDED.state,
			rows_json = EXCLUDED.rows_json,
			started_at = EXCLUDED.started_at,
			finished_at = EXCLUDED.finished_at,
			updated_at = now()
 WHERE (EXCLUDED.state='pending' AND (node_egress_region_checks.started_at IS NULL
    OR EXCLUDED.started_at > node_egress_region_checks.started_at))
    OR (EXCLUDED.job_id = node_egress_region_checks.job_id AND node_egress_region_checks.state='pending'
        AND node_egress_region_checks.project_id=EXCLUDED.project_id AND node_egress_region_checks.agent_id=EXCLUDED.agent_id)`,
		nodeID, agentID, projectID, jobID, state, string(rowsBytes), startedAt, finishedAt,
	)
	return err == nil && oneSetupRow(result)
}

func (a *APIPlane) loadNodeRegionCheck(ctx context.Context, nodeID, projectID string) RegionCheckJob {
	out := RegionCheckJob{NodeID: nodeID, State: "idle"}
	if a == nil || a.db == nil {
		return out
	}

	var agentID, agentStatus string
	err := a.db.QueryRowContext(ctx, `SELECT a.id, coalesce(a.status,'offline') FROM agents a
 JOIN nodes n ON n.id=a.node_id WHERE n.id=$1 AND n.project_id=$2 AND n.status<>'removed'
 AND n.management_mode<>'agentless'`, nodeID, projectID).Scan(&agentID, &agentStatus)
	if errors.Is(err, sql.ErrNoRows) || agentID == "" {
		out.State = "no_agent"
		return out
	}
	out.AgentID = agentID
	out.AgentState = agentStatus

	now := time.Now().UTC()
	a.regionMu.Lock()
	a.expirePendingRegionsLocked(now)
	if seen, ok := a.regionLastPoll[agentID]; ok {
		t := seen
		out.WorkerSeen = &t
	}

	a.regionMu.Unlock()

	if err := a.ensureRegionTable(ctx); err != nil {
		return out
	}
	var jobID, state, rowsRaw string
	var started, finished sql.NullTime
	err = a.db.QueryRowContext(ctx, `
		SELECT coalesce(job_id,''), coalesce(state,'idle'), coalesce(rows_json::text,'[]'), started_at, finished_at
		FROM node_egress_region_checks WHERE node_id=$1 AND project_id=$2 AND agent_id=$3`, nodeID, projectID, agentID,
	).Scan(&jobID, &state, &rowsRaw, &started, &finished)
	if err != nil {
		return out
	}
	out.ID = jobID
	out.State = state
	if started.Valid {
		t := started.Time.UTC()
		out.StartedAt = &t
	}
	if finished.Valid {
		t := finished.Time.UTC()
		out.FinishedAt = &t
	}
	var rows []RegionRow
	_ = json.Unmarshal([]byte(rowsRaw), &rows)
	out.Rows = enrichRegionRows(rows)
	if out.State == "pending" {
		if out.StartedAt == nil || now.Sub(*out.StartedAt) > 95*time.Second {
			out.State = "timeout"
		}
	}
	return out
}

func (a *APIPlane) startNodeRegionCheck(ctx context.Context, nodeID, projectID string) (RegionCheckJob, error) {
	current := a.loadNodeRegionCheck(ctx, nodeID, projectID)
	if current.State == "no_agent" || current.AgentID == "" {
		return current, nil
	}
	now := time.Now().UTC()
	a.regionMu.Lock()
	a.expirePendingRegionsLocked(now)
	// The database is authoritative across replicas. A locally cached
	// job may have been canceled by another Core during a mode switch.
	if current.State == "pending" {
		current.projectID = projectID
		if a.pendingRegions == nil {
			a.pendingRegions = make(map[string]*RegionCheckJob)
		}
		cached := current
		a.pendingRegions[current.AgentID] = &cached
		a.regionMu.Unlock()
		return current, nil
	}
	// Rate-limit restarts to once every 10 seconds per node.
	if current.StartedAt != nil && current.State != "timeout" && now.Sub(*current.StartedAt) < 10*time.Second && current.State == "done" {
		a.regionMu.Unlock()
		return current, nil
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		a.regionMu.Unlock()
		return RegionCheckJob{}, err
	}
	started := now
	job := &RegionCheckJob{
		ID:         hex.EncodeToString(nonce[:]),
		NodeID:     nodeID,
		AgentID:    current.AgentID,
		State:      "pending",
		StartedAt:  &started,
		FinishedAt: current.FinishedAt,
		Rows:       current.Rows, // preserve previous rows while refreshing
		AgentState: current.AgentState,
		WorkerSeen: current.WorkerSeen,
		projectID:  projectID,
	}
	if a.pendingRegions == nil {
		a.pendingRegions = make(map[string]*RegionCheckJob)
	}
	a.pendingRegions[current.AgentID] = job
	res := *job
	a.regionMu.Unlock()

	if !a.persistRegionJobState(nodeID, current.AgentID, projectID, res.ID, "pending", current.Rows, &started, current.FinishedAt) {
		a.regionMu.Lock()
		if a.pendingRegions[current.AgentID] == job {
			delete(a.pendingRegions, current.AgentID)
		}
		a.regionMu.Unlock()
		return RegionCheckJob{}, errors.New("region check unavailable")
	}
	res.Rows = enrichRegionRows(res.Rows)
	return res, nil
}

// HandleNodeEgressRegion serves GET/POST /api/v1/nodes/{id}/egress-region
// and the legacy alias /api/v1/flow-tools/region/{id}.
func (a *APIPlane) HandleNodeEgressRegion(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	perm := "nodes.view"
	if r.Method == http.MethodPost {
		perm = "nodes.operate"
	}
	if !op.Can(perm) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	projID, code := a.verifyNodeAccess(r.Context(), op, r, nodeID)
	if code != http.StatusOK {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	if r.Method == http.MethodPost {
		job, err := a.startNodeRegionCheck(r.Context(), nodeID, projID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to start region check"})
			return
		}
		writeJSON(w, http.StatusOK, job)
		return
	}
	job := a.loadNodeRegionCheck(r.Context(), nodeID, projID)
	writeJSON(w, http.StatusOK, job)
}

// HandleRegionAgent serves GET/POST /agent-policy/v1/region/{agent_id} for the
// node's region probe worker (axottle-region.timer), keeping idle polls DB-free
// while persisting completed measurements in Postgres.
func (a *APIPlane) HandleRegionAgent(w http.ResponseWriter, r *http.Request) bool {
	if a == nil || a.db == nil || !strings.HasPrefix(r.URL.Path, "/agent-policy/v1/region/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	agentID := strings.TrimPrefix(r.URL.Path, "/agent-policy/v1/region/")
	if !agentIDPattern.MatchString(agentID) || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
		http.NotFound(w, r)
		return true
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) < 12 || len(token) > 256 {
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}

	now := time.Now().UTC()
	a.regionMu.Lock()
	if a.regionLastPoll == nil {
		a.regionLastPoll = make(map[string]time.Time)
	}
	a.regionLastPoll[agentID] = now
	a.expirePendingRegionsLocked(now)
	job := a.pendingRegions[agentID]
	if job == nil || job.State != "pending" || job.StartedAt == nil || now.Sub(*job.StartedAt) > 95*time.Second {
		a.regionMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	jobID, nodeID, projID := job.ID, job.NodeID, job.projectID
	a.regionMu.Unlock()

	var payload struct {
		ID   string      `json:"id"`
		Rows []RegionRow `json:"rows"`
	}
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&payload) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || !validRegionRows(payload.Rows) {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
	}
	select {
	case regionWorkerSem <- struct{}{}:
		defer func() { <-regionWorkerSem }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}

	var hash string
	err := a.db.QueryRowContext(r.Context(), `
		SELECT a.auth_token_hash
		FROM agents a
		JOIN nodes n ON n.id = a.node_id
		JOIN node_egress_region_checks j ON j.node_id=n.id AND j.agent_id=a.id AND j.project_id=n.project_id
		WHERE a.id=$1 AND n.id=$2 AND a.auth_token_prefix=$3 AND n.project_id=$4
		AND j.job_id=$5 AND j.state='pending'
		AND n.status<>'removed' AND n.management_mode<>'agentless'`,
		agentID, nodeID, token[:12], projID, jobID,
	).Scan(&hash)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(token)) != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}

	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"id": jobID, "report_issues": true})
		return true
	}

	if payload.ID != jobID {
		w.WriteHeader(http.StatusConflict)
		return true
	}

	// Serialize the accepted report and its receipt timestamp with mode
	// changes. Never recreate or acknowledge an already canceled check.
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return true
	}
	defer tx.Rollback()
	contact, err := tx.ExecContext(ctx, `UPDATE nodes SET last_seen_at=clock_timestamp()
		WHERE id=$1 AND project_id=$2 AND status<>'removed' AND management_mode<>'agentless'`, nodeID, projID)
	if err != nil {
		storageFailure(w)
		return true
	}
	if !oneSetupRow(contact) {
		w.WriteHeader(http.StatusConflict)
		return true
	}
	rows, err := json.Marshal(enrichRegionRows(payload.Rows))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	saved, err := tx.ExecContext(ctx, `UPDATE node_egress_region_checks SET state='done',
		rows_json=$5::jsonb,finished_at=clock_timestamp(),updated_at=clock_timestamp()
		WHERE node_id=$1 AND project_id=$2 AND agent_id=$3 AND job_id=$4 AND state='pending'
		AND started_at>=clock_timestamp()-interval '95 seconds'
		AND EXISTS (SELECT FROM agents WHERE id=$3 AND node_id=$1 AND auth_token_hash=$6)`,
		nodeID, projID, agentID, jobID, string(rows), hash)
	if err != nil {
		storageFailure(w)
		return true
	}
	if !oneSetupRow(saved) {
		w.WriteHeader(http.StatusConflict)
		return true
	}
	if tx.Commit() != nil {
		storageFailure(w)
		return true
	}
	a.regionMu.Lock()
	if cur := a.pendingRegions[agentID]; cur != nil && cur.ID == jobID {
		delete(a.pendingRegions, agentID)
	}
	a.regionMu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return true
}
