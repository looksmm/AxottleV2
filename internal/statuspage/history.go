package statuspage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Each sample describes only publicly reportable components. Never persist an
// address, a node ID, job output or a private incident from the monitoring DB.
type status string

const (
	up      status = "up"
	partial status = "partial"
	down    status = "down"
	unknown status = "unknown"
)

var moscow = time.FixedZone("MSK", 3*60*60)

const historyDays = 90
const freshFor = 3 * time.Minute

type sample map[string]status

type day struct {
	Date    string `json:"date"`
	OK      int    `json:"ok"`
	Failed  int    `json:"failed"`
	Missing int    `json:"missing"`
}
type component struct {
	Key   string `json:"key"`
	State status `json:"state"`
	Days  []day  `json:"days"`
}
type incident struct {
	Key     string     `json:"key"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
}
type history struct {
	Detailed    bool        `json:"detailed,omitempty"`
	ProbeFailed bool        `json:"probe_failed,omitempty"`
	Updated     time.Time   `json:"updated"`
	Since       time.Time   `json:"since"`
	Items       []component `json:"items"`
	Events      []incident  `json:"events"`
}

func dayKey(t time.Time) string { return t.In(moscow).Format(time.DateOnly) }

func (c *component) bucket(t time.Time) *day {
	today := dayKey(t)
	if len(c.Days) == 0 || c.Days[len(c.Days)-1].Date != today {
		c.Days = append(c.Days, day{Date: today})
		cutoff := dayKey(t.AddDate(0, 0, 1-historyDays))
		c.Days = slices.DeleteFunc(c.Days, func(d day) bool { return d.Date < cutoff })
	}
	return &c.Days[len(c.Days)-1]
}

func (c *component) add(t time.Time, s status) {
	d := c.bucket(t)
	switch s {
	case up:
		d.OK++
	case down, partial:
		d.Failed++
	default:
		d.Missing++
	}
}

func (h *history) record(t time.Time, keys []string, states sample) {
	t = t.UTC().Truncate(time.Minute)
	// Keep the public events field an array even before the first incident.
	if h.Events == nil {
		h.Events = []incident{}
	}
	if !h.Updated.IsZero() && !t.After(h.Updated) {
		return
	}
	if h.Since.IsZero() {
		h.Since = t
	}
	cleaned := make([]component, 0, len(keys))
	byKey := map[string]component{}
	for _, c := range h.Items {
		byKey[c.Key] = c
	}
	for _, k := range keys {
		c := byKey[k]
		c.Key = k
		s := states[k]
		if s != up && s != down && s != partial {
			s = unknown
		}
		if !h.Updated.IsZero() && len(c.Days) > 0 {
			// Count missed minutes by Moscow day, including gaps across
			// midnight. Never invent samples before this component was added.
			local := t.In(moscow)
			first := time.Date(local.Year(), local.Month(), local.Day()+1-historyDays, 0, 0, 0, 0, moscow)
			from := h.Updated.Add(time.Minute).In(moscow)
			if from.Before(first) {
				from = first
			}
			for from.Before(t) {
				end := time.Date(from.Year(), from.Month(), from.Day()+1, 0, 0, 0, 0, moscow)
				if end.After(t) {
					end = t
				}
				c.bucket(from).Missing += int(end.Sub(from) / time.Minute)
				from = end
			}
		}
		c.add(t, s)
		c.State = s
		cleaned = append(cleaned, c)
		// Lack of data cannot either start an outage or resolve one.
		open := false
		for i := range h.Events {
			e := &h.Events[i]
			if e.Key != k || e.Ended != nil {
				continue
			}
			open = true
			if s == up {
				end := t
				e.Ended = &end
			}
		}
		if !open && (s == down || s == partial) {
			h.Events = append(h.Events, incident{Key: k, Started: t})
		}
	}
	h.Items = cleaned
	cutoff := t.AddDate(0, 0, -historyDays)
	h.Events = slices.DeleteFunc(h.Events, func(e incident) bool {
		return !slices.Contains(keys, e.Key) || (e.Ended != nil && e.Ended.Before(cutoff))
	})
	if len(h.Events) > 512 {
		// Retain every open outage, only trim the oldest closed ones.
		drop := len(h.Events) - 512
		h.Events = slices.DeleteFunc(h.Events, func(e incident) bool {
			if e.Ended != nil && drop > 0 {
				drop--
				return true
			}
			return false
		})
	}
	h.Updated = t
}

func loadHistory(path string) (history, error) {
	var h history
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	if err = json.Unmarshal(data, &h); err != nil || h.Updated.IsZero() {
		return history{}, fmt.Errorf("invalid history file")
	}
	return h, nil
}

func saveHistory(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".history-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
