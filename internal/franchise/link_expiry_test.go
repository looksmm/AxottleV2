package franchise

import (
	"context"
	"testing"
	"time"
)

func TestExpiredLinkCleanup(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		check(s.EnsureOrderIndexes(ctx))
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO projects(id,name) VALUES ('p','Sandbox');
 INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running)
 VALUES ('shop','p',1,'{}','{}',1,true);
 INSERT INTO franchise_clients(service,chat) SELECT 'shop',i FROM generate_series(1,1028)i;
 INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,provider)
 VALUES ('bill','shop',2,'{}',90000,'RUB','invoiced','cardlink');`)
	check(err)
	tables := []string{"franchise_store_sessions", "franchise_gifts"}
	for _, table := range tables {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO `+table+`(service,chat,digest,epoch,expires)
 SELECT service,chat,chat::text,1,now()+CASE WHEN chat=1028 THEN interval '1 day' ELSE -interval '1 hour' END
 FROM franchise_clients`)
		check(err)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	check(err)
	defer tx.Rollback()
	for _, table := range tables {
		_, err := tx.ExecContext(ctx, "UPDATE "+table+" SET expires=now()+interval '10 minutes' WHERE chat=1")
		check(err)
	}
	// The first sweep must finish even while the renewals are uncommitted.
	short, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	check(s.expireLinks(short))
	check(tx.Commit())
	count := func(want int) {
		t.Helper()
		for _, table := range tables {
			var n, valid int
			check(s.DB.QueryRowContext(ctx, "SELECT count(*), count(*) FILTER(WHERE chat IN (1,1028) AND expires>now()) FROM "+table).Scan(&n, &valid))
			if n != want || valid != 2 {
				t.Fatalf("%s retained %d records (%d valid), want %d (2 valid)", table, n, valid, want)
			}
		}
	}
	count(4)
	check(s.expireLinks(ctx))
	check(s.expireLinks(ctx))
	count(2)
	var customers int
	check(s.DB.QueryRowContext(ctx, `SELECT count(*) FROM franchise_clients WHERE EXISTS (
 SELECT FROM franchise_orders WHERE id='bill' AND amount=90000 AND status='invoiced')`).Scan(&customers))
	if customers != 1028 {
		t.Fatal("billing or customer records changed")
	}
}
