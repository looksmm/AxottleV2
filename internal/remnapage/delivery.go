package remnapage

import (
	"context"
	"regexp"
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

// A service account is named only in the private Core inventory. Never return
// its short ID, full subscription URL, or credentials in a panel response.
func (c Client) ProbeAccount(ctx context.Context, name, squad, expectedBase string) (short, status string) {
	var user struct {
		Username, ShortUUID, SubscriptionURL, ExternalSquadUUID, Status string
		HWIDDeviceLimit                                                 *int
	}
	if !probeID.MatchString(name) || c.resource(ctx, "GET", "/users/by-username/"+name, nil, &user) != nil ||
		user.Username != name || !probeID.MatchString(user.ShortUUID) || user.ExternalSquadUUID != squad ||
		user.SubscriptionURL != expectedBase+user.ShortUUID || user.HWIDDeviceLimit == nil || *user.HWIDDeviceLimit != 0 {
		return "", ""
	}
	switch user.Status {
	case "ACTIVE", "EXPIRED", "DISABLED", "LIMITED":
		return user.ShortUUID, user.Status
	}
	return "", ""
}
