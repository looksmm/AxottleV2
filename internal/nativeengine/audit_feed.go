package nativeengine

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The journal only shows a short projection of an event. In particular,
// request URLs, IPs, snapshots and arbitrary metadata stay out of this view.
type journalEntry struct {
	ProjectID    string    `json:"project_id"`
	ID           int64     `json:"id,string"`
	ActorType    string    `json:"actor_type"`
	ActorID      string    `json:"actor_id"`
	Action       string    `json:"action"`
	Category     string    `json:"category"`
	ResourceType string    `json:"resource_type"`
	ResourceID   string    `json:"resource_id"`
	ResourceName string    `json:"resource_name"`
	Summary      string    `json:"summary"`
	Status       string    `json:"status"`
	Created      time.Time `json:"created_at"`
}

type journalPage struct {
	ProjectID  string         `json:"scope_project_id"`
	Entries    []journalEntry `json:"entries"`
	Limit      int            `json:"limit"`
	HasMore    bool           `json:"has_more"`
	NextBefore string         `json:"next_before"`
}

type journalFilter struct {
	project string
	maxID   int64
	limit   int
	outcome string
	term    string
	aliases []string
}

func parseJournalFilter(q url.Values) (journalFilter, bool) {
	f := journalFilter{limit: 25, maxID: math.MaxInt64, outcome: q.Get("outcome")}
	if values, ok := q["project_id"]; ok {
		if len(values) != 1 {
			return f, false
		}
		project := values[0]
		if project == "" || len(project) > 256 || !utf8.ValidString(project) ||
			strings.TrimSpace(project) != project || strings.IndexFunc(project, unicode.IsControl) >= 0 {
			return f, false
		}
		f.project = project
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			return f, false
		}
		f.limit = n
	}
	if raw := q.Get("before_id"); raw != "" {
		before, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || before <= 0 {
			return f, false
		}
		f.maxID = before - 1
	}
	switch f.outcome {
	case "all":
		f.outcome = ""
	case "", "ok", "failed", "unknown":
	default:
		return f, false
	}
	search := strings.TrimSpace(q.Get("q"))
	if search == "" {
		return f, true
	}
	if len(search) > 256 || !utf8.ValidString(search) || strings.ContainsAny(search, "\x00\x1f") {
		return f, false
	}
	// Use a literal substring, even for names containing %, _ or backslashes.
	f.term = strings.ToLower(search)
	f.aliases = q["action_alias"]
	if len(f.aliases) > 64 {
		return f, false
	}
	for _, key := range f.aliases {
		if key == "" || len(key) > 128 || !utf8.ValidString(key) || strings.ContainsRune(key, 0) {
			return f, false
		}
	}
	return f, true
}

// Read one extra row instead of counting and returning every match twice.
// Seek on the primary key so newer inserts cannot shift subsequent pages.
// The visibility condition covers every search term, including translated
// action names supplied by the UI. Membership is read in this statement.
const journalSelect = `
 SELECT id, actor_type, actor_id, action, coalesce(category,''),
        coalesce(resource_type,''), coalesce(resource_id,''), coalesce(resource_name,''),
        coalesce(summary,''), coalesce(status,''), created_at, coalesce(metadata_json->>'project_id','')
 FROM audit_log
 WHERE id <= $1 AND ($2 OR metadata_json->>'project_id' IN
       (SELECT project_id FROM admin_projects WHERE admin_id=$3))
   AND ($8='' OR metadata_json->>'project_id'=$8)
   AND ($4='' OR $4=CASE
           WHEN status IN ('ok','success') THEN 'ok'
           WHEN status IN ('failed','error','denied') THEN 'failed'
           ELSE 'unknown' END)
   AND ($5='' OR action=ANY($6::text[]) OR `

// The field separator is excluded from q so matches never span two fields.
// PostgreSQL 17 supports Unicode case conversion even for LC_CTYPE=C.
// Older installations get explicit Russian case handling.
const journalText = `concat_ws(chr(31),action,summary,actor_id,resource_id,resource_name,resource_type,status)`
const journalEnd = `,$5)>0) ORDER BY id DESC LIMIT $7`
const journalQuery = journalSelect + `strpos(translate(lower(` + journalText + `),
    'АБВГДЕЁЖЗИЙКЛМНОПРСТУФХЦЧШЩЪЫЬЭЮЯ','абвгдеёжзийклмнопрстуфхцчшщъыьэюя')` + journalEnd
const journalUTF8Query = journalSelect + `strpos(lower(` + journalText + ` COLLATE pg_catalog."pg_c_utf8")` + journalEnd

func (a *APIPlane) auditFeed(w http.ResponseWriter, r *http.Request, op *Operator, q url.Values) {
	f, ok := parseJournalFilter(q)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid audit filter"})
		return
	}
	query := journalQuery
	if f.term != "" {
		a.journalOnce.Do(func() {
			// A failed capability check leaves the portable query enabled.
			_ = a.db.QueryRowContext(r.Context(), `SELECT to_regcollation('pg_catalog."pg_c_utf8"') IS NOT NULL`).Scan(&a.journalUTF8)
		})
		if a.journalUTF8 {
			query = journalUTF8Query
		}
	}
	rows, err := a.db.QueryContext(r.Context(), query, f.maxID,
		op.IsBootstrapSuperuser || op.GlobalProjects, op.ID, f.outcome, f.term, f.aliases, f.limit+1, f.project)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	page := journalPage{ProjectID: f.project, Entries: make([]journalEntry, 0, f.limit), Limit: f.limit}
	for rows.Next() {
		if len(page.Entries) == f.limit {
			page.HasMore = true
			page.NextBefore = strconv.FormatInt(page.Entries[f.limit-1].ID, 10)
			break
		}
		var e journalEntry
		if err := rows.Scan(&e.ID, &e.ActorType, &e.ActorID, &e.Action, &e.Category,
			&e.ResourceType, &e.ResourceID, &e.ResourceName, &e.Summary, &e.Status, &e.Created, &e.ProjectID); err != nil {
			storageFailure(w)
			return
		}
		page.Entries = append(page.Entries, e)
	}
	if rows.Close() != nil || rows.Err() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, page)
}
