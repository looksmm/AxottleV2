package watchdog

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

const siteBatchTimeout = 2*sitehealth.Timeout + time.Second
const siteKey = "site_https"

type siteSample struct {
	Binding     string
	At, Expires time.Time
	Failure     string
}

func (s siteSample) fresh(now time.Time) bool {
	return !s.At.IsZero() && !s.At.After(now) && now.Before(s.Expires)
}

type publishedSite struct {
	node, binding string
	target        sitehealth.Target
	local         bool
	agent         string
	request       originCheck
}

func siteInventory(ctx context.Context, db *sql.DB) ([]publishedSite, error) {
	rows, err := db.QueryContext(ctx, `SELECT node_id,deployment_id,version,domain,ip,digest,
 coalesce((to_jsonb(s)->>'selfsteal')::boolean,false),coalesce(to_jsonb(s)->>'origin_agent','')
 FROM axottle_watch.sites s ORDER BY node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []publishedSite
	for rows.Next() {
		var site publishedSite
		var deployment, version string
		t := &site.target
		if err := rows.Scan(&site.node, &deployment, &version, &t.Host, &t.IP, &t.Digest, &site.local, &site.agent); err != nil {
			return nil, err
		}
		// Retain only the identity of this publication and bounded diagnostics.
		site.binding = t.Binding(deployment, version)
		site.request = originCheck{Deployment: deployment, Version: version, Domain: t.Host, SHA: t.Digest}
		out = append(out, site)
	}
	return out, rows.Err()
}

// Probe before opening the scheduling transaction. A slow site must not hold
// a database connection or the advisory lock used by agent diagnostics.
func (s *State) measureSites(ctx context.Context, db *sql.DB, dry bool, probe func(context.Context, sitehealth.Target) error) error {
	var now time.Time
	var raw []byte
	var installed bool
	if err := db.QueryRowContext(ctx, `SELECT now(),value_json,to_regclass('axottle_watch.sites') IS NOT NULL
 FROM axottle_watch.policy`).Scan(&now, &raw, &installed); err != nil {
		return err
	}
	policy, err := healthpolicy.Default().Apply(raw, false)
	if err != nil {
		return err
	}
	s.missingSites = policy.Scheduler && policy.Front && !installed
	s.published = nil
	if !policy.Scheduler || !installed {
		s.Sites = nil
		return nil
	}
	sites, err := siteInventory(ctx, db)
	if err != nil {
		return err
	}
	// Listener diagnostics use the service schedule independently of the
	// external HTTPS check. The current binding is never restored from disk.
	if !policy.Front {
		s.Sites = nil
		s.rememberSites(sites)
		return nil
	}
	pending := make([]publishedSite, 0, len(sites))
	for _, v := range sites {
		last := s.Sites[v.node]
		if !dry && (last.Binding != v.binding || due(now, last.At, policy.FrontEvery)) {
			pending = append(pending, v)
		}
	}
	// If more nodes time out than fit in a pass, serve the oldest first on
	// the next tick. A skipped target is neither a failure nor a recovery.
	slices.SortStableFunc(pending, func(a, b publishedSite) int {
		return s.Sites[a.node].At.Compare(s.Sites[b.node].At)
	})
	results := make([]siteSample, len(pending))
	if len(pending) > 0 {
		batch, stop := context.WithTimeout(ctx, siteBatchTimeout)
		defer stop()
		if probe == nil {
			probe = sitehealth.Check
		}
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
	schedule:
		for i, v := range pending {
			select {
			case slots <- struct{}{}:
			case <-batch.Done():
				break schedule
			}
			wg.Go(func() {
				defer func() { <-slots }()
				r := siteSample{Binding: v.binding, At: now, Expires: now.Add(2*healthpolicy.Seconds(policy.FrontEvery) + time.Minute)}
				if e := probe(batch, v.target); e != nil {
					r.Failure = "Сайт HTTPS · " + short(v.target.Host) + " · " + e.Error()
				}
				if batch.Err() == nil {
					results[i] = r
				}
			})
		}
		wg.Wait()
		// Do not associate a late response with a changed domain or release.
		sites, err = siteInventory(ctx, db)
		if err != nil {
			return err
		}
	}
	next := make(map[string]siteSample, len(sites))
	for _, v := range sites {
		last := s.Sites[v.node]
		if last.Binding != v.binding {
			delete(s.Nodes[v.node], siteKey)
			last = siteSample{Binding: v.binding}
		}
		next[v.node] = last
	}
	for i, r := range results {
		if id := pending[i].node; r.Binding != "" && next[id].Binding == r.Binding {
			next[id] = r
		}
	}
	s.Sites = next
	s.rememberSites(sites)
	return nil
}

func (s *State) rememberSites(rows []publishedSite) {
	s.published = make(map[string]publishedSite, len(rows))
	for _, v := range rows {
		s.published[v.node] = v
	}
}
