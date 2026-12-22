package nativeengine

import (
	"context"
	"database/sql"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

// Only a published franchise with both current claims can stage a transfer.
// The browser supplies a node ID, never a gateway address, squad or grant.
func writeTransfer(ctx context.Context, tx *sql.Tx, p poolView, d poolDomain, n poolNode, req poolRequest, observed subpool.Entry, base string) error {
	v := d.transfer
	file, err := subpage.ConfiguredServer()
	if err != nil || file != nil && (file.Domain == d.Domain || req.Action != "cancel_transfer" && file.CheckOnly && file.Project == p.Project && file.Connection == p.Connection) ||
		subscriptionPanelURL(subpage.Server{Domain: d.Domain}, base) == "" || v.Lock(ctx, tx) != nil {
		return subpage.ErrChanged
	}
	if req.Action == "move" {
		ip := n.IP
		if req.Node == "gateway" && p.member(p.Gateway) == "gateway" {
			ip = p.Gateway
		}
		if d.Transferring || !d.Move || ip == d.IP || !subpage.ValidServerIP(ip) || !p.validDraftTarget(n, ip) ||
			n.ID != "" && n.Domain == d.Domain || file != nil && ip == file.Origin && ip != p.Gateway {
			return subpage.ErrChanged
		}
		v.Target.Node, v.Target.IP, v.Target.TXT = req.Node, ip, "axottle="+randomHex(16)
	} else {
		if !d.Transferring || req.Node != d.Node {
			return subpage.ErrChanged
		}
		if req.Action == "cancel_transfer" {
			return v.Finish(ctx, tx, false)
		}
		if !d.onGateway || d.State == "offline" || d.TXT == "" || !samePoolEntry(observed, d) {
			return subpage.ErrChanged
		}
		switch req.Action {
		case "verify_txt":
			v.Until = 0
			if observed.Ready() {
				v.Until = observed.CheckedAt.Add(10 * time.Minute).Unix()
			}
			v.Target.CheckedAt = observed.CheckedAt
			v.Target.VerifiedAt = time.Time{}
			v.Target.HTTPS = false
		case "activate":
			v.Target.CheckedAt, v.Target.VerifiedAt = observed.CheckedAt, observed.VerifiedAt
			if observed.Ready() && observed.HTTPS {
				v.Target.HTTPS = true
				return v.Finish(ctx, tx, true)
			}
		default:
			return subpage.ErrChanged
		}
	}
	return writePoolJSON(ctx, tx, franchise.TransferKey(d.Domain), v)
}
