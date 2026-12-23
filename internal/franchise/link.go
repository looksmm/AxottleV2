package franchise

import (
	"context"
	"database/sql"
)

// The encrypted ID contains no account details. The server-side session binds
// the link to one payer, domain, published configuration and invoice request.
func (s Service) paymentDigest(domain, code string) (string, error) {
	if len(code) != 80 || s.Vault == nil {
		return "", errSession
	}
	raw, err := s.Vault.OpenPaymentID(domain, code)
	if err != nil || len(raw) != 32 {
		return "", errSession
	}
	return hash(raw), nil
}

func (s Service) issueLink(ctx context.Context, tx linkDB, id string, chat int64, c Config, plan string) (string, error) {
	if s.Vault == nil {
		return "", ErrUnavailable
	}
	raw := uid()
	code, err := s.Vault.SealPaymentID(c.Domain, raw)
	if err != nil {
		return "", ErrUnavailable
	}
	// Telegram callbacks and renewals serialize on the same service row.
	var issued string
	err = tx.QueryRowContext(ctx, `INSERT INTO franchise_store_sessions(service,chat,digest,epoch,expires,plan_id)
 SELECT id,$2,$3,published,now()+interval '10 minutes',$4 FROM franchise_services
 WHERE id=$1 AND running AND deletion IS NULL AND live->>'Domain'=$5 AND live->>'External'=$6
 AND EXISTS(SELECT FROM franchise_clients WHERE service=$1 AND chat=$2 AND NOT banned)
 AND EXISTS(SELECT FROM franchise_merchants WHERE service=$1 AND enabled)
 ON CONFLICT(service,chat) DO UPDATE SET digest=excluded.digest,expires=excluded.expires,epoch=excluded.epoch,plan_id=excluded.plan_id
 RETURNING digest`, id, chat, hash(raw), plan, c.Domain, c.External).Scan(&issued)
	if err != nil {
		return "", ErrUnavailable
	}
	return code, nil
}

// Recheck a subscription at the authoritative server. A guessed numerical ID
// alone is never sufficient. No raw subscription URL is forwarded to Core.
func (s Service) renewCode(ctx context.Context, domain, squad, remoteID, proof string) (string, error) {
	if len(proof) != 64 || len(remoteID) > 20 {
		return "", errSession
	}
	var id, pid, slot string
	var raw []byte
	var chat, epoch, remote int64
	if s.DB.QueryRowContext(ctx, `SELECT s.id,s.project_id,s.live,s.published,a.chat,a.slot,a.remote_id
 FROM franchise_services s JOIN franchise_access a ON a.service=s.id
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1
 WHERE s.running AND s.live->>'Domain'=$1 AND s.live->>'External'=$2 AND a.remote_id::text=$3 AND s.deletion IS NULL`, domain, squad, remoteID).Scan(&id, &pid, &raw, &epoch, &chat, &slot, &remote) != nil {
		return "", errSession
	}
	c, err := liveConfig(raw)
	if err != nil {
		return "", errSession
	}
	api, err := s.remna(ctx, pid, c.Connection)
	if err != nil {
		return "", ErrUnavailable
	}
	a, err := api.lookup(ctx, id, chat, slot, c)
	if err != nil || a.ID != remote || hash("renew/"+domain+"/"+a.ShortUUID) != proof {
		return "", errSession
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback()
	var current int64
	if tx.QueryRowContext(ctx, `SELECT published FROM franchise_services WHERE id=$1 FOR UPDATE`, id).Scan(&current) != nil || current != epoch {
		return "", errSession
	}
	code, err := s.issueLink(ctx, tx, id, chat, c, "")
	if err != nil || tx.Commit() != nil {
		return "", ErrUnavailable
	}
	return code, nil
}

func (s Service) linkDetails(ctx context.Context, domain, squad, code string) (string, error) {
	digest, err := s.paymentDigest(domain, code)
	if err != nil {
		return "", errSession
	}
	var selected string
	err = s.DB.QueryRowContext(ctx, `SELECT t.plan_id FROM franchise_store_sessions t
 JOIN franchise_services s ON t.service=s.id AND t.epoch=s.published
 JOIN franchise_clients c ON c.service=s.id AND c.chat=t.chat AND NOT c.banned
 WHERE s.running AND s.deletion IS NULL AND s.live->>'Domain'=$1 AND s.live->>'External'=$2
 AND t.digest=$3 AND t.expires>now()`, domain, squad, digest).Scan(&selected)
	if err != nil {
		return "", errSession
	}
	return selected, nil
}

type linkDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s Service) paymentButtons(ctx context.Context, tx linkDB, id string, chat int64, c Config, rows [][]obj) [][]obj {
	var link string
	var attempted bool
	result := rows[:0]
	for _, row := range rows {
		buttons := row[:0]
		for _, b := range row {
			if b["callback_data"] == "buy" {
				if !attempted && c.offersWeb() {
					attempted = true
					if code, err := s.issueLink(ctx, tx, id, chat, c, ""); err == nil {
						link = "https://" + c.Domain + "/shop#code=" + code
					}
				}
				if link == "" {
					continue
				}
				delete(b, "callback_data")
				b["url"] = link
			}
			buttons = append(buttons, b)
		}
		if len(buttons) > 0 {
			result = append(result, buttons)
		}
	}
	return result
}
