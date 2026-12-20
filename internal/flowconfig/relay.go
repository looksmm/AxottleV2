package flowconfig

import (
	"context"

	"encoding/json"

	"regexp"

	"github.com/looksmm/AxottleV2/internal/tcprelay"
)

// Canonical JSON keeps settings comparable when verifying cached plans.
// This type only imports pre-graph drafts and version snapshots.
type Relays string

var relayID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)

func (v Relays) Decode() (map[string]string, error) {
	m := map[string]string{}
	if v == "" {
		return m, nil
	}
	if json.Unmarshal([]byte(v), &m) != nil || m == nil || len(m) > 32 {
		return nil, errInvalid
	}
	for bridge, relay := range m {
		if !relayID.MatchString(bridge) || !relayID.MatchString(relay) || bridge == relay {
			return nil, errInvalid
		}
	}
	return m, nil
}

func (v *Relays) UnmarshalJSON(b []byte) error {
	m, err := Relays(b).Decode()
	if err != nil {
		return err
	}
	*v = ""
	if len(m) > 0 {
		raw, _ := json.Marshal(m)
		*v = Relays(raw)
	}
	return nil
}
func (v Relays) MarshalJSON() ([]byte, error) {
	m, err := v.Decode()
	if err != nil {
		return nil, err
	}
	return json.Marshal(m)
}
func (v Relays) Resolve(ctx context.Context, db tcprelay.Rows, project string) (map[string]tcprelay.Binding, error) {
	m, err := v.Decode()
	if err != nil {
		return nil, err
	}
	return tcprelay.Resolve(ctx, db, project, m)
}
