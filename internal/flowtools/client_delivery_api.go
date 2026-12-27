package flowtools

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
)

type clientDeliveryInput struct {
	Action   string `json:"action"`
	Plan     string `json:"expected_compile_plan_id"`
	Revision string `json:"expected_compile_revision"`
	Active   string `json:"expected_active_version_id"`
	Digest   string `json:"preview_hash"`
}

type clientPlanTemplate struct {
	Name, Mode string
	Body       map[string]any
}

type clientPlan struct {
	compiledPlanDoc
	Template clientPlanTemplate          `json:"client_template"`
	Balancer clientPlanTemplate          `json:"balancer_template"`
	Issues   []struct{ Severity string } `json:"issues"`
}

// Require a current compile and an unchanged applied graph. This operation
// must never mark pending server edits as applied or advance a Flow version.
func (s *LocalReality) clientPlan(ctx context.Context, tx *sql.Tx, project, flow string, input clientDeliveryInput) (clientPlan, error) {
	var plan clientPlan
	raw, ok, err := readCompilePlan(ctx, s.Database, project, flow)
	if err != nil || !ok || json.Unmarshal(raw, &plan) != nil || plan.ID != input.Plan || plan.Revision != input.Revision ||
		plan.Compiler != "direct-go" || plan.Status != "compiled" || plan.BundleID != flow || plan.Project != project {
		return plan, errStaleDraft
	}
	for _, issue := range plan.Issues {
		if issue.Severity == "error" {
			return plan, errStaleDraft
		}
	}
	// Balanced flows without a project policy publish only balancer_template.
	if plan.GeoDirect == nil && plan.Template.Body == nil {
		plan.Template = plan.Balancer
	}
	t := plan.Template
	switch t.Mode {
	case ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer:
	default:
		return plan, errStaleDraft
	}
	if t.Name != clientTemplateName(flow, t.Mode) || t.Body == nil || (t.Mode == ConfiguratorModeServerBalancer) != (t.Body["remnawave"] == nil) {
		return plan, errStaleDraft
	}
	var current bool
	err = tx.QueryRowContext(ctx, `SELECT a.graph_snapshot_json = d.graph_snapshot_json
 FROM connection_bundles b JOIN connection_bundle_versions a ON a.id=b.active_version_id AND a.bundle_id=b.id
 JOIN connection_bundle_versions d ON d.id=b.draft_version_id AND d.bundle_id=b.id
 WHERE b.project_id=$1 AND b.id=$2 AND b.ownership='managed_by_flow_builder' AND a.version_type='applied'
 AND a.id=$3 AND d.id=$4 AND NOT EXISTS (SELECT FROM core_flow_apply_operations WHERE project_id=$1
 AND status IN ('started','applying','reconciliation_required','removing')) FOR SHARE OF b,a,d`,
		project, flow, input.Active, plan.Version).Scan(&current)
	if err != nil || !current {
		return plan, errStaleDraft
	}
	return plan, nil
}

func (s *LocalReality) planClientChange(ctx context.Context, tx *sql.Tx, plan clientPlan, active string, records []appliedHost) (*clientChange, *remnawaveClient, string, error) {
	project, flow := plan.Project, plan.BundleID
	if len(records) == 0 {
		return nil, nil, "", errClientBinding
	}
	conn := records[0].Connection
	var base, stored, generation string
	if err := tx.QueryRowContext(ctx, `SELECT api_url,api_token_encrypted,xmin::text FROM remnawave_connections
 WHERE project_id=$1 AND id=$2 FOR SHARE`, project, conn).Scan(&base, &stored, &generation); err != nil || base == "" {
		return nil, nil, "", errClientBinding
	}
	token, err := s.Secrets.RemnawaveToken(ctx, conn, stored)
	token = strings.TrimSpace(token)
	if err != nil || token == "" {
		return nil, nil, "", errClientBinding
	}
	idx, err := indexFlowResources(ctx, tx, project, flow, active, conn)
	if err != nil || len(idx.public) != len(records) {
		return nil, nil, "", errClientBinding
	}
	rw := &remnawaveClient{base: base, token: token, http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	t, err := rw.clientTemplate(ctx, plan.Template.Name)
	if err != nil || !remnaUUID.MatchString(t.id) {
		return nil, nil, "", errClientBinding
	}
	doc, err := clientDocument(flow, t.before, plan.Template.Body, plan.GeoDirect)
	if err != nil {
		return nil, nil, "", err
	}
	p := &clientChange{template: t, after: doc, index: idx}
	hosts, err := rw.listHosts(ctx)
	if err != nil || p.collect(flow, idx, hosts) != nil || p.checkNodes(ctx, rw, idx) != nil {
		return nil, nil, "", errClientBinding
	}
	// Bind confirmation to both sides of the diff and to all selected hosts,
	// including those that do not need a PATCH.
	snapshot, err := json.Marshal([]any{project, flow, active, plan.ID, plan.Revision, conn, base, generation, t.id, t.before, doc, idx.nodes, p.beforeHosts, p.afterHosts})
	if err != nil {
		return nil, nil, "", errClientBinding
	}
	return p, rw, fmt.Sprintf("%x", sha256.Sum256(snapshot)), nil
}

// ClientDelivery has its own endpoint so an older Core or a malformed
// request can never fall through to a full, server-side Apply.
func (s *LocalReality) ClientDelivery(w http.ResponseWriter, r *http.Request, read Reader) {
	w.Header().Set("Cache-Control", "private, no-store")
	flow := strings.TrimPrefix(r.URL.Path, "/api/v1/flow-tools/client-delivery/")
	project := r.Header.Get("X-Axottle-Project")
	if r.Method != "POST" || !sameSite(r) || !identifier.MatchString(project) || !identifier.MatchString(flow) || len(flow) < 8 {
		w.WriteHeader(403)
		return
	}
	if code := authorize(r, read, "connection_units.apply"); code != 200 {
		w.WriteHeader(code)
		return
	}
	var input clientDeliveryInput
	if !readOnlyJSON(r, w, &input) || !identifier.MatchString(input.Plan) || !identifier.MatchString(input.Revision) || !identifier.MatchString(input.Active) ||
		!(input.Action == "preview" && input.Digest == "" || input.Action == "apply" && len(input.Digest) == 64) {
		w.WriteHeader(400)
		return
	}
	if s == nil || s.Database == nil {
		w.WriteHeader(503)
		return
	}
	var actor struct{ Username string }
	if read(r, "/api/v1/auth/me", &actor) != 200 || actor.Username == "" {
		w.WriteHeader(403)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	report, records, code := s.hostBindings(r, read, project, flow)
	if code != 200 {
		w.WriteHeader(code)
		return
	}
	reject := func(err error) {
		response(w, 409, map[string]string{"code": "flow.client_delivery_changed", "message": err.Error()})
	}
	if report.Version != input.Active {
		reject(errStaleDraft)
		return
	}
	tx, err := s.Database.BeginTx(ctx, nil)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	defer tx.Rollback()
	var held bool
	if err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,84))`, project).Scan(&held); err != nil || !held {
		reject(errStaleDraft)
		return
	}
	plan, err := s.clientPlan(ctx, tx, project, flow, input)
	if err != nil {
		reject(err)
		return
	}
	p, rw, digest, err := s.planClientChange(ctx, tx, plan, input.Active, records)
	if err != nil {
		reject(err)
		return
	}
	body, err := json.Marshal(p.after)
	if err != nil {
		reject(errClientBinding)
		return
	}
	result := map[string]any{"status": "preview", "template_sha256": fmt.Sprintf("%x", sha256.Sum256(body)), "public_hosts": len(p.beforeHosts) - p.hidden, "active_version_id": input.Active, "compile_plan_id": input.Plan, "preview_hash": digest,
		"template": p.template.name, "template_changed": !reflect.DeepEqual(p.template.before, p.after), "hidden_hosts": p.hidden, "xmux_changes": p.xmux}
	if input.Action == "preview" {
		response(w, 200, result)
		return
	}
	if input.Digest != digest {
		reject(errClientBinding)
		return
	}
	if _, err = s.clientPlan(ctx, tx, project, flow, input); err != nil {
		reject(err)
		return
	}
	result["status"] = "applied"
	// The journal is separate from the server Apply receipts. If a PATCH loses
	// its response the next preview must inspect the actual remote state.
	metadata, _ := json.Marshal(result)
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,metadata_json,category,summary,status,method,path,request_id)
 VALUES('user',$1,'connection_unit.client_delivery','connection_unit',$2,$3::jsonb,'flow','Обновлена клиентская конфигурация Flow','ok','POST',$4,$5)`,
		actor.Username, flow, string(metadata), r.URL.Path, r.Header.Get("X-Request-ID"))
	if err != nil {
		w.WriteHeader(503)
		return
	}
	if err = p.publish(ctx, rw, flow); err != nil {
		reject(err)
		return
	}
	if err = tx.Commit(); err != nil {
		w.WriteHeader(503)
		return
	}
	response(w, 200, result)
}
