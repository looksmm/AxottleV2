package franchise

import "context"

// DeliveryDomain describes a published route, not a pending change to the bot.
// Only expose the public identifiers to the panel.
type DeliveryDomain struct {
	ID        string `json:"id"`
	Domain    string `json:"domain"`
	Squad     string `json:"-"`
	Page      string `json:"-"`
	Partner   bool   `json:"-"`
	Published string `json:"-"`
}

// DeliveryDomains uses the same ownership checks as the public site. A host
// or squad left over from an older publication is not a current binding.
func (s Service) DeliveryDomains(ctx context.Context, project, connection, service string) ([]DeliveryDomain, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT s.id, s.live->>'Domain', s.live->>'External', COALESCE(f.page,''), s.live @> '{"PartnerDomain":true}', s.published::text
 FROM franchise_services s
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||(s.live->>'Domain')
 JOIN franchise_claims x ON x.service=s.id AND x.resource='external:'||(s.live->>'External')
 LEFT JOIN franchise_setup f ON f.service=s.id AND f.connection=$2 AND f.squad=s.live->>'External'
 WHERE s.project_id=$1 AND s.live->>'Connection'=$2 AND s.deletion IS NULL AND s.published IS NOT NULL
 AND ($3='' OR s.id=$3)
 ORDER BY s.live->>'Domain',s.id`, project, connection, service)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []DeliveryDomain{}
	for rows.Next() {
		var d DeliveryDomain
		if err := rows.Scan(&d.ID, &d.Domain, &d.Squad, &d.Page, &d.Partner, &d.Published); err != nil {
			return nil, err
		}
		if !domainRE.MatchString(d.Domain) || len(d.Domain) > 253 || !uuidRE.MatchString(d.Squad) || !idRE.MatchString(d.ID) {
			return nil, ErrUnavailable
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

// CheckGateway performs only the public routing challenge. It must not issue
// domain grants, bind a domain, or change DNS (unlike publishing a franchise).
func (d DeliveryDomain) CheckGateway(ctx context.Context) bool {
	var proof string
	if d.Partner {
		cfg, err := coreEdge()
		if err != nil {
			return false
		}
		proof = cfg.proof(d.ID, d.Domain, d.Squad)
	}
	return domainRE.MatchString(d.Domain) && uuidRE.MatchString(d.Squad) &&
		verifyGateway(ctx, Config{Domain: d.Domain, External: d.Squad}, proof) == nil
}
