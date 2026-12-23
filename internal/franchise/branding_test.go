package franchise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// Run against the same isolated database and real Store as the cabinet.
func checkArtwork(t *testing.T, s Service, pid, id, host, logo string, c Config) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	old := callBot
	defer func() { callBot = old }()
	icon, err := encodeICO(func(_, n int) (image.Image, error) { return image.NewRGBA(image.Rect(0, 0, n, n)), nil })
	must(err)
	bad := bytes.Clone(icon)
	bad[18] = 255
	bad[19] = 255
	bad[20] = 255
	bad[21] = 255
	if _, e := s.SaveIcon(ctx, pid, id, "1", bytes.NewReader(bad)); e == nil {
		t.Fatal("accepted out of range PNG")
	}
	link, e := s.SaveIcon(ctx, pid, id, "1", bytes.NewReader(icon))
	must(e)
	c.BotAvatar = logo
	c.Logo = logo
	c.Favicon = link
	c.Screens = map[string]Screen{"active": {Image: logo}}
	profileCalls := 0
	reject := true
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		upload, ok := payload.(botpoll.PhotoUpload)
		if !ok || method != "setMyProfilePhoto" || upload.Fields["photo"].(obj)["photo"] != "attach://artwork" || hash(string(upload.JPEG)) != managedJPEG(logo) {
			t.Fatal("avatar upload")
		}
		profileCalls++
		if reject {
			return errors.New("reject")
		}
		*out.(*bool) = true
		return nil
	}
	apply := func(cfg Config) error {
		tx, e := s.DB.BeginTx(ctx, nil)
		must(e)
		defer tx.Rollback()
		if e = publishArtwork(ctx, tx, id, "test", cfg); e != nil {
			return e
		}
		return tx.Commit()
	}
	invalid := c
	invalid.BotAvatar = "https://other.invalid" + bannerPath + strings.Repeat("a", 64) + ".jpg"
	if apply(invalid) == nil || profileCalls != 0 {
		t.Fatal("unowned avatar uploaded")
	}
	if apply(c) == nil {
		t.Fatal("profile rejection ignored")
	}
	reject = false
	must(apply(c))
	must(apply(c))
	if profileCalls != 2 {
		t.Fatal("unnecessary upload", profileCalls)
	}
	oldLive := []byte{}
	must(s.DB.QueryRowContext(ctx, "SELECT live FROM franchise_services WHERE id=$1", id).Scan(&oldLive))
	defer func() {
		_, e := s.DB.ExecContext(ctx, "UPDATE franchise_services SET live=$1,profile_hash='' WHERE id=$2", oldLive, id)
		must(e)
	}()
	store := httptest.NewServer(http.HandlerFunc(s.Store))
	defer store.Close()
	g := gate{store: store.URL}
	for _, favicon := range []string{link, ""} {
		c.Favicon = favicon
		_, e := s.DB.ExecContext(ctx, "UPDATE franchise_services SET live=$1 WHERE id=$2", Encode(c), id)
		must(e)
		var o owner
		o.Live = c
		if !strings.Contains(cabinetPage(o), `href="/favicon.ico?v=`) {
			t.Fatal("missing icon link")
		}
		for _, squad := range []string{external, primary} {
			rr := httptest.NewRecorder()
			g.banner(rr, httptest.NewRequest("GET", "https://"+host+"/favicon.ico", nil), host, squad, "favicon")
			if squad == primary {
				if rr.Code != 404 {
					t.Fatal("wrong squad allowed")
				}
				continue
			}
			if rr.Code != 200 || rr.Header().Get("Content-Type") != icoType || !bytes.HasPrefix(rr.Body.Bytes(), []byte{0, 0, 1, 0, 4, 0}) {
				t.Fatal("bad icon", rr.Code)
			}
		}
	}
	rr := httptest.NewRecorder()
	g.banner(rr, httptest.NewRequest("GET", link, nil), host, external, iconKey(link)+".ico")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != icoType {
		t.Fatal("missing icon asset")
	}
	var methods []string
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		methods = append(methods, method)
		if len(methods) == 1 || len(methods) == 4 {
			f, ok := payload.(botpoll.PhotoUpload)
			if !ok || hash(string(f.JPEG)) != managedJPEG(logo) {
				t.Fatal("expected local JPEG")
			}
			if len(methods) == 1 && f.Fields["photo"] != "attach://artwork" {
				t.Fatal("send by URL")
			}
			if len(methods) == 4 && f.Fields["media"].(obj)["media"] != "attach://artwork" {
				t.Fatal("edit by URL")
			}
		} else if len(methods) == 2 && payload.(obj)["photo"] != "cached" {
			t.Fatal("did not reuse photo")
		}
		if len(methods) == 3 {
			return botpoll.ErrImage
		}
		return json.Unmarshal([]byte(`{"photo":[{"file_id":"cached","file_unique_id":"unique","width":1500,"height":900}]}`), out)
	}
	r := reply{Chat: 43, Image: logo, Text: "Example"}
	must(s.send(ctx, id, "test", r))
	r.ImageVersion = "123"
	must(s.send(ctx, id, "test", r))
	r.Message = 8
	r.Current = photoSize{File: "previous"}
	must(s.send(ctx, id, "test", r))
	if strings.Join(methods, ",") != "sendPhoto,sendPhoto,editMessageMedia,editMessageMedia" {
		t.Fatal(methods)
	}
}
