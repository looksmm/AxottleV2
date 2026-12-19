package healthpolicy

// TunnelTiming covers the single HTTPS request via local Xray, not a direct TCP
// connection to the entry. Family is the IP pinned in the client outbound.
// Nil means a phase was never reached. A stopped phase includes time until
// the error, not the subsequent site or WebSocket diagnostics.
type TunnelTiming struct {
	Family   string `json:"entry_family"`
	Phase    string `json:"phase"`
	Connect  int64  `json:"connect_ms"`
	TLS      *int64 `json:"tls_ms,omitempty"`
	Response *int64 `json:"response_ms,omitempty"`
}
