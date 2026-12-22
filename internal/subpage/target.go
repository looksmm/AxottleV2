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

func roleAddress(ip netip.Addr) bool {
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
		if netip.MustParsePrefix(block).Contains(ip) {
			return false
		}
	}
	return true
}

func validPageToken(s string) bool {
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

// DeliveryPayload is built only when the bound registration leases the task.
// The page credential pins its destination independently of the editable API URL.
func (s Server) DeliveryPayload(install bool, base string) (json.RawMessage, error) {
	if !s.valid() || s.TargetNodeID == "" {
		return nil, ErrInventory
	}
	payload := map[string]string{"Domain": s.Domain, "Origin": s.Origin, "Target": s.Target, "Prefix": s.Prefix, "axottle_expected_agent_id": s.TargetAgentID}
	if install {
		raw, err := privateFile(s.PageTokenFile)
		var page struct{ PanelURL, Token string }
		base = strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/api")
		if err != nil || json.Unmarshal(raw, &page) != nil || page.PanelURL != base || !validPageToken(page.Token) {
			return nil, ErrInventory
		}
		domain, ok := strings.CutPrefix(page.PanelURL, "https://")
		if !ok || !deliveryDomain(domain) || numericTLD.MatchString(domain) || domain == s.Domain {
			return nil, ErrInventory
		}
		payload["PanelURL"], payload["Token"] = page.PanelURL, page.Token
	}
	return json.Marshal(payload)
}

// RunWithAgent keeps the DNS controller on the origin. No target SSH fallback.
func (s Server) RunWithAgent(ctx context.Context, action, rev, domain string, target func(context.Context, string) (AgentStatus, TargetState, error)) (Report, error) {
	if s.TargetNodeID == "" || !s.valid() || target == nil {
		return Report{}, ErrInventory
	}
	agent := AgentStatus{State: "unavailable"}
	var targetErr error
	report, err := s.run(ctx, action, rev, domain, func(ctx context.Context, origin bool, op string) (remoteState, error) {
		if origin {
			return s.call(ctx, true, op)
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
