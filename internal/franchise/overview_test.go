package franchise

import (
	"database/sql"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestProjectOverviewPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated engine schema")
	}
	ctx := t.Context()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Service{DB: db}
	if err = s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	p, other, a, b, c := uid(), uid(), uid(), uid(), uid()
	exec("INSERT INTO projects(id,name) VALUES($1,$1),($2,$2)", p, other)
	defer func() {
		exec("DELETE FROM franchise_reversals WHERE order_id IN (SELECT order_id FROM franchise_splits WHERE service IN ($1,$2,$3))", a, b, c)
		exec("DELETE FROM franchise_payouts WHERE service IN ($1,$2,$3)", a, b, c)
		exec("DELETE FROM projects WHERE id IN ($1,$2)", p, other)
	}()
	if rows, e := s.ProjectOverview(ctx, p); e != nil || rows == nil || len(rows) != 0 {
		t.Fatal("empty directory", rows, e)
	}
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft)
  VALUES($1,$4,1,'{}'),($2,$4,1,'{}'),($3,$5,1,'{}')`, a, b, c, p, other)
	exec(`INSERT INTO franchise_clients(service,chat,joined)
 VALUES($1,1,now()),($1,2,now()-interval '31 days'),($2,1,now()),($3,1,now())`, a, b, c)
	exec(`INSERT INTO franchise_access(service,chat,slot,remote_id,expires)
 VALUES($1,1,'main',1,now()+interval '1 day'),($1,1,'extra',2,now()+interval '1 day'),($1,2,'main',3,now()-interval '1 day')`, a)
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES ($1||'a',$1,1,'{}',90000,'RUB','delivered',now()-interval '8 days',now()),
 ($1||'b',$1,1,'{}',90000,'RUB','delivered',now(),now()),
 ($1||'c',$1,2,'{}',100,'XTR','delivered',now()-interval '31 days',now()),
 ($1||'d',$1,1,'{}',90000,'RUB','refunded',now(),now()),
 ($1||'e',$1,1,'{}',90000,'RUB','creating',null,null),
 ($2||'a',$2,1,'{}',1000,'RUB','delivered',now(),now()),
 ($3||'a',$3,1,'{}',999999,'RUB','delivered',now(),now())`, a, b, c)
	exec(`INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days,partner_funded)
 SELECT id,service,123,5000,100000,10000,40000,7,true FROM franchise_orders WHERE service=$1 AND currency='RUB'`, a)
	exec(`INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days)
 SELECT id,service,123,5000,amount,0,amount/2,0 FROM franchise_orders WHERE service=$1 OR service=$2 AND currency='XTR'`, b, a)
	exec(`INSERT INTO franchise_reversals(order_id,reference,amount,actor) VALUES($1,'part',9000,'test')`, a+"a")
	exec(`INSERT INTO franchise_payouts(id,service,beneficiary,currency,amount,reference,actor,state,contact) VALUES
 ($1||'r',$1,123,'RUB',1000,'request','bot','reserved','@partner'),
 ($1||'m',$1,123,'RUB',500,'manual','owner','reserved',''),
 ($1||'p',$1,123,'RUB',2000,'done','bot','paid','@partner'),
 ($1||'c',$1,123,'RUB',3000,'back','bot','cancelled','@partner'),
 ($2||'r',$2,123,'RUB',400,'another','bot','reserved','@other')`, a, c)
	var next time.Time
	if err := db.QueryRowContext(ctx, "SELECT paid+interval '168 hours' FROM franchise_orders WHERE id=$1", a+"b").Scan(&next); err != nil {
		t.Fatal(err)
	}
	want := map[string]Overview{
		a: {ID: a, Clients: 2, NewClients: 1, FirstOrders: 1, Active: 1, RUB: 171000, XTR: 100, Pending: 2, Balances: []Balance{
			{Beneficiary: "123", Currency: "RUB", Earned: 76000, Waiting: 40000, Reserved: 1500, Paid: 2000, Available: 32500, Next: &next},
			{Beneficiary: "123", Currency: "XTR", Earned: 50, Available: 50}}},
		b: {ID: b, Clients: 1, NewClients: 1, FirstOrders: 1, RUB: 1000, Balances: []Balance{
			{Beneficiary: "123", Currency: "RUB", Earned: 500, Available: 500}}},
	}
	rows, e := s.ProjectOverview(ctx, p)
	if e != nil || len(rows) != len(want) {
		t.Fatal(rows, e)
	}
	for _, v := range rows {
		if !reflect.DeepEqual(v, want[v.ID]) {
			t.Fatalf("got %+v, want %+v", v, want[v.ID])
		}
		detail, err := s.Summary(ctx, p, v.ID)
		if err != nil || !reflect.DeepEqual(v, detail.Overview) {
			t.Fatal(detail, err)
		}
		delete(want, v.ID)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	for _, id := range []string{"", c} {
		if _, err = s.Summary(ctx, p, id); !errors.Is(err, ErrAccess) {
			t.Fatal("invalid scope", id, err)
		}
	}
	// A fully returned sale or a share rounded down to zero cannot be
	// advertised as the next release. A pending refund freezes earnings.
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES ($1||'f',$1,1,'{}',90000,'RUB','delivered',now()-interval '6 days',now())`, a)
	exec(`INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days,partner_funded)
 VALUES ($1||'f',$1,123,5000,100000,10000,40000,7,true)`, a)
	reverse := func(ref string, amount int64) {
		exec(`INSERT INTO franchise_reversals(order_id,reference,amount,actor) VALUES($1,$2,$3,'test')`, a+"f", ref, amount)
	}
	checkNext := func(want *time.Time, waiting int64) {
		t.Helper()
		list, err := balances(ctx, db, a, 123)
		if err != nil || len(list) != 2 || list[0].Waiting != waiting || !reflect.DeepEqual(list[0].Next, want) {
			t.Fatalf("waiting %d, next %v, got %+v (%v)", waiting, want, list, err)
		}
	}
	reverse("partial", 89999)
	checkNext(&next, 40000)
	reverse("full", 1)
	checkNext(&next, 40000)
	exec("UPDATE franchise_orders SET status='refund_check' WHERE id=$1", a+"b")
	checkNext(nil, 40000)
}
