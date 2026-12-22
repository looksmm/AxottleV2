package subpage

import (
	"context"
	"encoding/json"
	"net/netip"
	"regexp"
	"strings"
)

var inventoryID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

var numericTLD = regexp.MustCompile(`\.[0-9]+$`)

func ValidServerIP(value string) bool {
	ip, err := netip.ParseAddr(value)
	return err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && roleAddress(ip)
}

func ValidServerDomain(value string) bool {
	return deliveryDomain(value) && !numericTLD.MatchString(value)
}

func roleAddress(ip netip.Addr) bool {
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
		if netip.MustParsePrefix(block).Contains(ip) {
			return false
		}
	}
	return true
}

func ValidPageToken(s string) bool {
	if len(s) < 1 || len(s) > 8192 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._~+/=-", c)) {
			return false
		}
	}
	return true
}

// PanelURL accepts only the base address of the matching Remnawave connection.
func (s Server) PanelURL(base string) string {
	base = strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/api")
	domain, ok := strings.CutPrefix(base, "https://")
	if !ok || !deliveryDomain(domain) || numericTLD.MatchString(domain) || domain == s.Domain {
		return ""
	}
	return base
}

// BindingOrigin never contacts or changes the prospective target.
func (s Server) BindingOrigin(ctx context.Context) (string, error) {
	state, err := s.call(ctx, true, "status")
	if err != nil || state.Current != s.Target && state.Current != s.Origin {
		return "", ErrDNS
	}
	return state.Current, nil
}

func (s Server) WithTarget(node, agent, enrollment, version, panel string) (Server, error) {
	if s.TargetNodeID != "" || s.CheckOnly || version == "" || enrollment == "" || s.PanelURL(panel) != panel || panel == "" {
		return Server{}, ErrInventory
	}
	s.TargetKey = ""
	s.PanelBinding = false
	s.TargetNodeID, s.TargetAgentID, s.TargetEnrollment = node, agent, enrollment
	s.BindingRevision, s.BoundPanelURL = version, panel
	if !s.valid() {
		return Server{}, ErrInventory
	}
	return s, nil
}

// The credential is dispatched only with an installation, never a status read.
func (s Server) DeliveryPayload(install bool, base string) (json.RawMessage, error) {
	if !install {
		return s.deliveryPayload("", "")
	}
	if s.PageTokenFile == "" {
		return nil, ErrInventory
	}
	raw, err := privateFile(s.PageTokenFile)
	var page struct{ PanelURL, Token string }
	if err != nil || json.Unmarshal(raw, &page) != nil || page.PanelURL != s.PanelURL(base) || !ValidPageToken(page.Token) {
		return nil, ErrInventory
	}
	return s.deliveryPayload(page.PanelURL, page.Token)
}

func (s Server) StoredDeliveryPayload(base, token string) (json.RawMessage, error) {
	if s.BindingRevision == "" || s.BoundPanelURL == "" || s.BoundPanelURL != s.PanelURL(base) || !ValidPageToken(token) {
		return nil, ErrInventory
	}
	return s.deliveryPayload(s.BoundPanelURL, token)
}

func (s Server) deliveryPayload(base, token string) (json.RawMessage, error) {
	if !s.valid() || s.TargetNodeID == "" {
		return nil, ErrInventory
	}
	payload := map[string]string{"Domain": s.Domain, "Origin": s.Origin, "Target": s.Target, "Prefix": s.Prefix, "axottle_expected_agent_id": s.TargetAgentID}
	if token != "" {
		if base == "" || s.PanelURL(base) != base {
			return nil, ErrInventory
		}
		payload["PanelURL"], payload["Token"] = base, token
	}
	return json.Marshal(payload)
}

// RunWithAgent keeps the DNS controller on the origin. No target SSH fallback.
func (s Server) RunWithAgent(ctx context.Context, action, rev, domain string, target func(context.Context, string) (AgentStatus, TargetState, error)) (Report, error) {
	return s.runWithAgent(ctx, action, rev, domain, s.call, target)
}

func (s Server) runWithAgent(ctx context.Context, action, rev, domain string, controller remoteCall, target func(context.Context, string) (AgentStatus, TargetState, error)) (Report, error) {
	if s.TargetNodeID == "" || !s.valid() || target == nil {
		return Report{}, ErrInventory
	}
	agent := AgentStatus{State: "unavailable"}
	var targetErr error
	report, err := s.run(ctx, action, rev, domain, func(ctx context.Context, origin bool, op string) (remoteState, error) {
		if origin {
			return controller(ctx, true, op)
		}
		var state TargetState
		var e error
		agent, state, e = target(ctx, op)
		targetErr = e
		if e != nil || agent.State != "ready" || state.Domain != s.Domain || state.Target != s.Target || state.Origin != s.Origin || state.Prefix != s.Prefix || (op == "install" && (state.Problem != "" || state.Installation != "running")) {
			if agent.State == "ready" {
				agent.State = "unavailable"
			}
			return TargetState{}, ErrRemote
		}
		return state, nil
	})
	report.Agent = &agent
	if err != nil && (targetErr == ErrInventory || targetErr == ErrChanged) {
		return report, targetErr
	}
	return report, err
}
