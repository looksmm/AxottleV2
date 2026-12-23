package franchise

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestDaysReactivateAndConfirmStatus(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	until := time.Now().UTC().Truncate(time.Millisecond).Add(-24 * time.Hour)
	name := f.access(11, 101, "main", until)
	limited := f.access(11, 102, "wl", until)
	a := f.users[name]
	a.Status = "EXPIRED"
	f.users[name] = a
	a = f.users[limited]
	a.Status = "LIMITED"
	f.users[limited] = a
	f.exec("INSERT INTO franchise_opening(service,chat,id,cutoff,days) VALUES ($1,11,'opening-expired',now(),4)", f.id)
	if more, err := f.nextReferral(f.ctx); !more || err != nil {
		t.Fatal(more, err)
	}
	if f.patches != 2 || f.users[name].Status != "ACTIVE" || f.users[limited].Status != "LIMITED" || time.Until(f.users[name].ExpireAt) < 95*time.Hour {
		t.Fatal("incorrect reactivation")
	}
	f.check("SELECT granted IS NOT NULL FROM franchise_opening")
	f.check("SELECT count(*)=1 FROM franchise_notices WHERE kind='days'")
}

func TestDaysRequireConfirmedReactivation(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	until := time.Now().UTC().Truncate(time.Millisecond).Add(24 * time.Hour)
	name := f.access(11, 101, "main", until)
	a := f.users[name]
	a.Status = "EXPIRED"
	f.users[name] = a
	target := map[string]dayTarget{"main": {101, until.Add(-24 * time.Hour), until}}
	f.exec("INSERT INTO franchise_opening(service,chat,id,cutoff,days,targets) VALUES ($1,11,'opening-stuck',now(),1,$2)", f.id, Encode(target))
	base := remoteClient.Transport
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "PATCH" {
			r.Body.Close()
			return response(`{"response":{}}`)
		}
		return base.RoundTrip(r)
	})}
	for i := 0; i < maxDayAttempts; i++ {
		if more, err := f.nextReferral(f.ctx); !more || err == nil {
			t.Fatal(i, more, err)
		}
		f.check("SELECT granted IS NULL FROM franchise_opening")
		if i+1 < maxDayAttempts {
			f.check("SELECT isfinite(retry) AND retry>now() FROM franchise_opening")
			f.exec("UPDATE franchise_opening SET retry=now()")
		}
	}
	f.check("SELECT retry='infinity' FROM franchise_opening")
	f.check("SELECT count(*)=0 FROM franchise_notices")
	var profile struct {
		Info struct{ Opening struct{ Review bool } }
	}
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "profile", Chat: 11}), &profile))
	if !profile.Info.Opening.Review {
		t.Fatal("missing manual review status")
	}
}

func TestDaysConflictDoesNotConsumeRewardOrBlockQueue(t *testing.T) {
	for _, delta := range []int{1, 30} {
		t.Run((time.Duration(delta*24) * time.Hour).String(), func(t *testing.T) {
			f := newNoticeTest(t)
			f.chat(11, "/start")
			f.chat(12, "/start 11")
			f.chat(13, "/start 11")
			before := time.Now().UTC().Truncate(time.Millisecond).Add(24 * time.Hour)
			name := f.access(11, 101, "main", before)
			add := func(id string, chat int64) {
				f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered) VALUES ($1,$2,$3,'{}',500,'RUB','delivered',now(),now())", id, f.id, chat)
				f.exec("INSERT INTO franchise_referrals(order_id,service,payer,recipient,percent,days) VALUES($1,$2,$3,11,5,3)", id, f.id, chat)
			}
			add("first", 12)
			old := remoteClient
			remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == "PATCH" {
					r.Body.Close()
					return nil, errRemote
				}
				return old.Transport.RoundTrip(r)
			})}
			if more, err := f.nextReferral(f.ctx); !more || err == nil {
				t.Fatal(more, err)
			}
			remoteClient = old
			f.check("SELECT granted IS NULL AND targets IS NOT NULL FROM franchise_referrals")
			a := f.users[name]
			a.ExpireAt = before.AddDate(0, 0, delta)
			f.users[name] = a
			f.exec("UPDATE franchise_referrals SET retry=now()")
			if more, err := f.nextReferral(f.ctx); !more || !errors.Is(err, ErrConflict) {
				t.Fatal(more, err)
			}
			f.check("SELECT granted IS NULL AND retry='infinity' FROM franchise_referrals")
			f.check("SELECT count(*)=0 FROM franchise_notices WHERE kind='days'")
			if f.patches != 0 || !f.users[name].ExpireAt.Equal(a.ExpireAt) {
				t.Fatal("unrelated change was overwritten")
			}
			var profile struct {
				Info struct{ Credits []struct{ Review bool } }
			}
			f.must(json.Unmarshal(f.audience(AudienceInput{Action: "profile", Chat: 11}), &profile))
			if len(profile.Info.Credits) != 1 || !profile.Info.Credits[0].Review {
				t.Fatal("missing reward review status")
			}
			f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES ('next',$1,11,'{}',500,'RUB','paid',now())", f.id)
			f.check("SELECT NOT " + awaitingDays + " FROM franchise_orders o WHERE o.id='next'")
			f.exec("DELETE FROM franchise_orders WHERE id='next'")
			add("second", 13)
			if more, err := f.nextReferral(f.ctx); !more || err != nil {
				t.Fatal(more, err)
			}
			if f.patches != 1 || !f.users[name].ExpireAt.Equal(a.ExpireAt.AddDate(0, 0, 3)) {
				t.Fatal("later day award was blocked")
			}
			f.check("SELECT granted IS NOT NULL FROM franchise_referrals WHERE order_id='second'")
			f.check("SELECT count(*)=1 AND min(source)='second' FROM franchise_notices WHERE kind='days'")
		})
	}
}

func TestSavedBonusWaitsWhileBanned(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	before := time.Now().UTC().Truncate(time.Millisecond).Add(time.Hour)
	f.access(11, 101, "main", before)
	targets := map[string]dayTarget{"main": {101, before, before.Add(24 * time.Hour)}}
	f.exec("INSERT INTO franchise_opening(service,chat,id,cutoff,days,targets) VALUES ($1,11,'opening-ban',now(),1,$2)", f.id, Encode(targets))
	f.audience(AudienceInput{Action: "ban", Chat: 11, Banned: true})
	if more, err := f.nextReferral(f.ctx); more || err != nil || f.patches != 0 {
		t.Fatal(more, err)
	}
	f.audience(AudienceInput{Action: "ban", Chat: 11})
	if more, err := f.nextReferral(f.ctx); !more || err != nil || f.patches != 1 {
		t.Fatal(more, err)
	}
}
