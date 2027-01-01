// Package xraycfg handles Xray wire formats used by the compiler, the
// subscription inspector and the isolated route checker.
package xraycfg

import (
	"encoding/json"
	"errors"
	"strings"
)

// VLESS returns the single-destination layout supported by both generations
// of the Xray parser. The checker supplies the resolved IP just before launch.
func VLESS(address string, port int, id, flow string) map[string]any {
	s := map[string]any{"port": port, "id": id, "encryption": "none"}
	if address != "" {
		s["address"] = address
	}
	if flow != "" {
		s["flow"] = flow
	}
	return s
}

var errAmbiguous = errors.New("неоднозначные параметры выхода Xray")

func single(raw any) (map[string]any, error) {
	if list, ok := raw.([]map[string]any); ok && len(list) == 1 && list[0] != nil {
		return list[0], nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) != 1 {
		return nil, errAmbiguous
	}
	m, ok := list[0].(map[string]any)
	if !ok || m == nil {
		return nil, errAmbiguous
	}
	return m, nil
}

// Port rejects fractions, strings and overflow instead of granting access to
// an adjacent port when reading a saved plan or an API response.
func Port(raw any) int {
	var port int
	switch n := raw.(type) {
	case int:
		port = n
	case json.Number:
		v, err := n.Int64()
		if err != nil || v < 1 || v > 65535 {
			return 0
		}
		port = int(v)
	case float64:
		if n != float64(int(n)) {
			return 0
		}
		port = int(n)
	}
	if port < 1 || port > 65535 {
		return 0
	}
	return port
}

// Single returns a shallow copy of the destination and account fields.
// Boundaries are significant: a nested list is never silently truncated, and
// keys from different levels cannot overwrite each other. Consumers validate
// fields used for their operation (a plan may contain placeholders).
func Single(protocol string, settings map[string]any) (map[string]any, error) {
	if len(settings) == 0 {
		return nil, errAmbiguous
	}
	var list string
	switch protocol {
	case "hysteria":
		// Native Hysteria has never accepted a destination list.
	case "vless":
		list = "vnext"
	case "socks", "http", "trojan", "shadowsocks":
		list = "servers"
	default:
		return nil, errAmbiguous
	}
	_, legacy := settings[list]
	if list == "" && legacy {
		return nil, errAmbiguous
	}
	out := make(map[string]any, len(settings)+4)
	seen := make(map[string]bool)
	add := func(k string, v any) bool {
		key := strings.ToLower(k)
		if seen[key] {
			return false
		}
		switch key {
		case "address", "port", "id", "flow", "encryption", "user", "pass", "password", "method":
			if key != k {
				return false
			}
		}
		seen[key] = true
		out[k] = v
		return true
	}
	for k, v := range settings {
		if k == list && legacy {
			continue
		}
		switch strings.ToLower(k) {
		case "vnext", "servers", "users":
			return nil, errAmbiguous
		case "address", "port", "id", "flow", "encryption", "user", "pass", "password", "method":
			if legacy {
				return nil, errAmbiguous
			}
		}
		if !add(k, v) {
			return nil, errAmbiguous
		}
	}
	if !legacy {
		return out, nil
	}
	peer, err := single(settings[list])
	if err != nil {
		return nil, err
	}
	var account map[string]any
	if raw, present := peer["users"]; present {
		if protocol != "vless" && protocol != "http" && protocol != "socks" {
			return nil, errAmbiguous
		}
		account, err = single(raw)
		if err != nil {
			return nil, err
		}
	}
	for k, v := range peer {
		if k == "users" {
			continue
		}
		switch strings.ToLower(k) {
		case "vnext", "servers", "users", "id", "encryption", "flow", "user", "pass":
			return nil, errAmbiguous
		}
		if !add(k, v) {
			return nil, errAmbiguous
		}
	}
	for k, v := range account {
		switch strings.ToLower(k) {
		case "address", "port", "vnext", "servers", "users":
			return nil, errAmbiguous
		}
		if !add(k, v) {
			return nil, errAmbiguous
		}
	}
	return out, nil
}
