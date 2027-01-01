package watchdog

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

type originCheck struct {
	Deployment string `json:"deployment_id"`
	Domain     string `json:"domain"`
	Version    string `json:"version"`
	SHA        string `json:"index_sha256"`
}

func (s *State) signals(n node) sitehealth.Signals {
	if n.Paused {
		return sitehealth.Signals{}
	}
	site := s.published[n.ID]
	out := sitehealth.Signals{Binding: site.binding, Agent: n.AgentID}
	if sample, ok := s.Sites[n.ID]; ok && sample.Binding == site.binding && !sample.At.IsZero() {
		out.Public = sitehealth.Sample{At: sample.At, Expires: sample.Expires, Status: "ok"}
		if sample.Failure != "" {
			out.Public.Status = "failed"
		}
	}
	return out
}

// Keep observation and incident policy separate. Owner and TLS diagnostics
// explain an existing listener or HTTPS failure without paging a second time.
func projectListener(out *sitehealth.Signals, p probe, j job, checks []check, ttl time.Duration) {
	if p.Kind != "listener.inspect" || j.ID == "" || j.Finished.IsZero() {
		return
	}
	base := sitehealth.Sample{At: j.Created, Expires: j.Created.Add(ttl), Status: "unverified"}
	out.Listeners = base
	for _, c := range checks {
		if c.Key == "listeners" && c.Sample == j.ID {
			out.Listeners.Status = "ok"
			if c.Failed {
				out.Listeners.Status = "failed"
			}
		}
	}
	if !p.Origin {
		return
	}
	out.Local = base
	var report struct {
		Origin string `json:"selfsteal"`
	}
	if j.Status != "succeeded" || json.Unmarshal(j.Result, &report) != nil {
		return
	}
	switch report.Origin {
	case "ok", "binding", "drift", "listener", "tcp", "certificate", "tls", "http", "index":
		out.Local.Status = report.Origin
	}
}

// A rolling upgrade may run a new binary against the previous views. Preserve
// the original upsert until the optional snapshot column is available.
func saveSnapshot(ctx context.Context, tx *sql.Tx, id string, snap Snapshot, signals sitehealth.Signals, installed bool) error {
	raw, err := json.Marshal(snap.Incidents)
	if err != nil {
		return err
	}
	args := []any{id, snap.Health, snap.Services, snap.Warp, raw}
	fields, values, update := "", "", ""
	if installed {
		data, err := json.Marshal(signals)
		if err != nil {
			return err
		}
		args = append(args, data)
		fields, values, update = ",site_checks", ",$6::jsonb", ",site_checks=excluded.site_checks"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO axottle_watch.snapshot(node_id,health,services,warp,incidents`+fields+`)
 VALUES($1,$2,$3,$4,$5::jsonb`+values+`) ON CONFLICT(node_id) DO UPDATE SET checked_at=now(),
 health=excluded.health,services=excluded.services,warp=excluded.warp,incidents=excluded.incidents`+update, args...)
	return err
}
