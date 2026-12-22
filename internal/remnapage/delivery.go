package remnapage

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// DeliverySettings keeps independent results. A Subscription Page token can
// read pages but may not have permission for system or subscription settings.
type DeliverySettings struct {
	Version  string          `json:"version,omitempty"`
	Pages    *int            `json:"pages,omitempty"`
	Custom   *bool           `json:"custom,omitempty"`
	Remarks  map[string]bool `json:"remarks,omitempty"`
	Squad    string          `json:"squad,omitempty"`
	Override bool            `json:"override,omitempty"`
	texts    map[string][]string
}

func (d DeliverySettings) Messages(status string) []string { return d.texts[status] }

var versionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([-+][A-Za-z0-9.-]{1,48})?$`)

func (d *DeliverySettings) readSettings(settings Object) {
	if value, ok := settings["isShowCustomRemarks"].(bool); ok {
		d.Custom = &value
	}
	if values, ok := settings["customRemarks"].(Object); ok {
		d.replaceRemarks(values)
	}
}

// Remnawave replaces the entire set when a squad supplies customRemarks.
// Each line produces a separate placeholder. Skipping blank or malformed
// lines would incorrectly confirm an incomplete response.
func (d *DeliverySettings) replaceRemarks(values Object) {
	for status, key := range map[string]string{"EXPIRED": "expiredUsers", "DISABLED": "disabledUsers", "LIMITED": "limitedUsers"} {
		lines, ok := values[key].([]any)
		if !ok {
			lines = []any{values[key]} // Also accept a legacy single string.
		}
		var texts []string
		for _, line := range lines {
			text, ok := line.(string)
			if !ok || strings.TrimSpace(text) == "" {
				texts = nil
				break
			}
			texts = append(texts, text)
		}
		d.texts[status] = texts
		d.Remarks[status] = len(texts) != 0
	}
}

func (c Client) Delivery(ctx context.Context, squad, page string) DeliverySettings {
	d := DeliverySettings{Remarks: map[string]bool{}, texts: map[string][]string{}}
	pages, err := c.List(ctx)
	if err == nil {
		total := len(pages)
		d.Pages = &total
	}
	var settings Object
	if c.resource(ctx, "GET", "/subscription-settings", nil, &settings) == nil {
		d.readSettings(settings)
	}
	var metadata struct{ Version string }
	if c.resource(ctx, "GET", "/system/metadata", nil, &metadata) == nil && versionPattern.MatchString(metadata.Version) {
		d.Version = metadata.Version
	}
	if squad == "" {
		return d
	}
	d.Squad = "unknown"
	var list struct {
		ExternalSquads []struct {
			UUID, SubpageConfigUUID string
			SubscriptionSettings    Object
			CustomRemarks           Object
		}
	}
	if !idPattern.MatchString(squad) || c.resource(ctx, "GET", "/external-squads", nil, &list) != nil || list.ExternalSquads == nil {
		return d
	}
	d.Squad = "missing"
	for _, v := range list.ExternalSquads {
		if v.UUID != squad {
			continue
		}
		if len(v.SubscriptionSettings) != 0 {
			d.Override = true
			d.readSettings(v.SubscriptionSettings)
		}
		if len(v.CustomRemarks) != 0 {
			d.Override = true
			d.replaceRemarks(v.CustomRemarks)
		}
		switch {
		case page != "" && v.SubpageConfigUUID != page:
			d.Squad = "changed"
		case v.SubpageConfigUUID == "":
			d.Squad = "default"
		case err != nil:
			d.Squad = "unknown"
		default:
			d.Squad = "missing_page"
			for _, p := range pages {
				if p.ID == v.SubpageConfigUUID {
					d.Squad = "linked"
					break
				}
			}
		}
		break
	}
	return d
}

var probeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// A probe link is ephemeral. Only the account identity can be pinned in Core.
type probeRecord struct {
	ID                                                                         json.RawMessage
	UUID, Username, ShortUUID, SubscriptionURL, ExternalSquadUUID, Status, Tag string
	HWIDDeviceLimit                                                            *int
}

func (c Client) probeRecord(ctx context.Context, name, squad, base string) (probeRecord, error) {
	var user probeRecord
	if !probeID.MatchString(name) {
		return probeRecord{}, ErrInvalid
	}
	if err := c.resource(ctx, "GET", "/users/by-username/"+name, nil, &user); err != nil {
		return probeRecord{}, err
	}
	if user.Username != name || !probeID.MatchString(user.ShortUUID) || user.ExternalSquadUUID != squad ||
		user.SubscriptionURL != base+user.ShortUUID || user.HWIDDeviceLimit == nil || *user.HWIDDeviceLimit != 0 {
		return probeRecord{}, ErrInvalid
	}
	switch user.Status {
	case "ACTIVE", "EXPIRED", "DISABLED", "LIMITED":
		return user, nil
	}
	return probeRecord{}, ErrInvalid
}

// ProbeAccount retains the existing host inventory contract.
func (c Client) ProbeAccount(ctx context.Context, name, squad, base string) (short, status string) {
	user, _ := c.probeRecord(ctx, name, squad, base)
	return user.ShortUUID, user.Status
}

func (r probeRecord) identity() string {
	if r.Tag != "AXOTTLE_PROBE" {
		return ""
	}
	var id int64
	identity := ""
	if json.Unmarshal(r.ID, &id) == nil && id > 0 {
		identity = "id:" + strconv.FormatInt(id, 10)
	}
	if idPattern.MatchString(r.UUID) {
		identity += "uuid:" + r.UUID
	}
	return identity
}

// IdentifyProbe is for the owner's explicit opt-in. No subscription link is
// fetched or stored during assignment. Re-check the marker on every later read.
func (c Client) IdentifyProbe(ctx context.Context, name, squad, base string) (string, error) {
	user, err := c.probeRecord(ctx, name, squad, base)
	if err != nil {
		return "", err
	}
	if id := user.identity(); id != "" {
		return id, nil
	}
	return "", ErrInvalid
}

func (c Client) PinnedProbe(ctx context.Context, name, squad, base, identity string) (short, status string) {
	user, err := c.probeRecord(ctx, name, squad, base)
	if err != nil || identity == "" || user.identity() != identity {
		return "", ""
	}
	return user.ShortUUID, user.Status
}
