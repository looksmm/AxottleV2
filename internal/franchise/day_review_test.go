package franchise

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func disputedDays(t *testing.T) (*noticeTest, AudienceInput, time.Time) {
	t.Helper()
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start 11")
	before := time.Now().UTC().Truncate(time.Millisecond).Add(24 * time.Hour)
	f.access(11, 101, "main", before)
	f.access(11, 102, "wl", before)
	until := before.AddDate(0, 0, 3)
	targets := Encode(map[string]dayTarget{"main": {101, before, until}, "wl": {102, before, until}})
	f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES('first',$1,12,'{}',500,'RUB','delivered',now(),now())`, f.id)
	f.exec(`INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days)
 VALUES('first',$1,11,0,500,0,0,0)`, f.id)
	f.exec(`INSERT INTO franchise_referrals(order_id,service,payer,recipient,percent,days,targets,retry)
 VALUES('first',$1,12,11,5,3,$2,'infinity')`, f.id, targets)
	f.exec(`INSERT INTO franchise_opening(service,chat,id,cutoff,days,targets,retry)
 VALUES($1,11,'opening-one',now()-interval '1 day',3,$2,'infinity')`, f.id, targets)
	return f, AudienceInput{ID: f.id, Project: f.pid, Chat: 11, Action: "retryDays",
		Reason: "  Сверены оба ключа  ", ReviewVersion: new(int), Reward: "first"}, until
}

func TestDayReviewDecisions(t *testing.T) {
	for _, action := range []string{"confirmDays", "cancelDays"} {
		t.Run(action, func(t *testing.T) {
			f, request, until := disputedDays(t)
			checkGroup := func(expected int) {
				t.Helper()
				var group struct{ Total int }
				f.must(json.Unmarshal(f.audience(AudienceInput{Action: "users", Filter: audienceFilter{Group: "dayReview"}}), &group))
				if group.Total != expected {
					t.Fatal(group.Total)
				}
			}
			type grant struct {
				ID       string
				Version  int
				Review   bool
				Granted  *time.Time
				Decision struct{ Actor, Reason, Action string }
				Dates    map[string]struct{ Before, Until time.Time }
			}
			profile := func() []grant {
				t.Helper()
				var data struct {
					Info struct {
						Balance int
						Opening grant
						Credits []grant
					}
				}
				raw := f.audience(AudienceInput{Action: "profile", Chat: 11})
				f.must(json.Unmarshal(raw, &data))
				if data.Info.Balance != 25 || len(data.Info.Credits) != 1 || strings.Contains(string(raw), "Failures") {
					t.Fatal(string(raw))
				}
				return append(data.Info.Credits, data.Info.Opening)
			}
			checkGroup(1)
			for i, g := range profile() {
				if !g.Review || g.Version != 0 || !g.Dates["main"].Until.Equal(until) || !g.Dates["wl"].Before.Equal(until.AddDate(0, 0, -3)) {
					t.Fatal(g)
				}
				request.Action, request.Reward = action, g.ID
				f.audience(request)
				*request.ReviewVersion = 1
				if _, err := f.Audience(f.ctx, "owner", request); !errors.Is(err, errStale) {
					t.Fatal("terminal decision repeated", err)
				}
				*request.ReviewVersion = 0
				checkGroup(1 - i)
			}
			f.must(f.Init(f.ctx))
			for _, g := range profile() {
				if g.Review || g.Version != 1 || g.Decision.Actor != "owner" || g.Decision.Reason != "Сверены оба ключа" ||
					g.Decision.Action != action || (g.Granted != nil) != (action == "confirmDays") {
					t.Fatal(g)
				}
			}
			if more, err := f.nextReferral(f.ctx); more || err != nil || f.patches != 0 {
				t.Fatal("manual decision scheduled a delivery", err)
			}
			f.check("SELECT count(*)=0 FROM franchise_notices")
			f.check("SELECT count(*)=2 FROM franchise_day_reviews")
			f.check("SELECT bool_and(days=3 AND targets IS NOT NULL AND retry='infinity') FROM (" + referralLedger + ") l")
		})
	}
}

func TestDayReviewRetryUsesSavedPair(t *testing.T) {
	for _, reward := range []string{"first", "opening-one"} {
		t.Run(reward, func(t *testing.T) {
			f, in, until := disputedDays(t)
			in.Reward = reward
			second := userName(f.id, 11, "wl")
			key := f.users[second]
			key.ExpireAt = until.AddDate(0, 0, 10)
			f.users[second] = key
			f.audience(in)
			if _, err := f.Audience(f.ctx, "owner", in); err != errStale {
				t.Fatal("duplicate request", err)
			}
			if more, err := f.nextReferral(f.ctx); !more || !errors.Is(err, ErrConflict) || f.patches != 0 {
				t.Fatal("patched before checking both slots", more, err)
			}
			if _, err := f.Audience(f.ctx, "owner", in); err != errStale {
				t.Fatal("a stale form requeued a later dispute", err)
			}
			*in.ReviewVersion = 1
			f.audience(in)
			old := remoteClient
			remoteClient = &http.Client{Transport: payTransport(func(*http.Request) (*http.Response, error) {
				return nil, errRemote
			})}
			if more, err := f.nextReferral(f.ctx); !more || err == nil {
				t.Fatal("missing failed retry", more, err)
			}
			remoteClient = old
			f.check("SELECT retry='infinity' FROM ("+referralLedger+") l WHERE order_id=$1", reward)
			// A lost response already applied the second slot. Only the first
			// key should change, and the notice must be delivered once.
			key.ExpireAt = until
			f.users[second] = key
			*in.ReviewVersion = 2
			f.audience(in)
			if more, err := f.nextReferral(f.ctx); !more || err != nil || f.patches != 1 {
				t.Fatal("retry failed", more, err, f.patches)
			}
			f.check("SELECT granted IS NOT NULL FROM ("+referralLedger+") l WHERE order_id=$1", reward)
			f.check("SELECT count(*)=1 AND min(source)=$1 FROM franchise_notices WHERE kind='days'", reward)
			f.check("SELECT count(*)=3 AND max(revision)=3 FROM franchise_day_reviews")
			f.check("SELECT count(*)=2 AND bool_and(expires=$1) FROM franchise_access", until)
		})
	}
}

func TestDayReviewGuards(t *testing.T) {
	f, in, _ := disputedDays(t)
	reject := func(in AudienceInput, want error) {
		t.Helper()
		if _, err := f.Audience(f.ctx, "admin", in); !errors.Is(err, want) {
			t.Fatalf("%s got %v want %v", in.Action, err, want)
		}
	}
	bad := in
	bad.Chat = 12
	reject(bad, errStale)
	bad = in
	bad.Project = uid()
	reject(bad, ErrAccess)
	bad = in
	bad.ReviewVersion = nil
	reject(bad, errAudience)
	bad = in
	bad.Reason = "  "
	reject(bad, errAudience)
	f.exec("UPDATE franchise_clients SET banned=true WHERE chat=11")
	reject(in, errDayRetry)
	f.exec("UPDATE franchise_clients SET banned=false")
	f.exec("UPDATE franchise_services SET running=false")
	reject(in, errDayRetry)
	f.exec("UPDATE franchise_services SET running=true")
	f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES('sale',$1,11,'{}',100,'RUB','paid',now())", f.id)
	reject(in, errDayRetry)
	f.check("SELECT NOT " + awaitingDays + " FROM franchise_orders o WHERE id='sale'")
	f.exec("DELETE FROM franchise_orders WHERE id='sale'")
	f.audience(in)
	bad = in
	bad.Reward = "opening-one"
	reject(bad, errDayRetry)
	f.exec("UPDATE franchise_referrals SET retry='infinity'")
	f.exec("INSERT INTO franchise_reversals(order_id,reference,amount,actor) VALUES('first','refund',500,'admin')")
	*in.ReviewVersion = 1
	for _, action := range []string{"retryDays", "confirmDays", "cancelDays"} {
		in.Action = action
		reject(in, errStale)
	}
	f.check("SELECT count(*)=1 FROM franchise_day_reviews")
}

func TestConcurrentDayReview(t *testing.T) {
	f, in, _ := disputedDays(t)
	results := make(chan error, 2)
	for _, action := range []string{"cancelDays", "confirmDays"} {
		go func(q AudienceInput) {
			q.Action = action
			_, err := f.Audience(f.ctx, "admin", q)
			results <- err
		}(in)
	}
	first, second := <-results, <-results
	if !(first == nil && second == errStale || first == errStale && second == nil) {
		t.Fatal(first, second)
	}
	f.check("SELECT count(*)=1 FROM franchise_day_reviews")
}
