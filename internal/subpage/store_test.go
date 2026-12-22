package subpage

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/remnapage"
)

func fixture(t *testing.T) (object, Settings) {
	t.Helper()
	var cfg object
	err := json.Unmarshal([]byte(`{
 "version":"1",
 "brandingSettings":{"title":"Before","logoUrl":"","supportUrl":"https://example.org"},
 "baseSettings":{"metaTitle":"Title","metaDescription":"","hideGetLinkButton":false,"showConnectionKeys":false},
 "uiConfig":{"subscriptionInfoBlockType":"expanded","installationGuidesBlockType":"cards"},
 "svgLibrary":{"Icon":"<svg>hidden</svg>"},
 "platforms":{"ios":{"apps":[
 {"name":"Happ","featured":true,"blocks":[]},
 {"name":"INCY","featured":false,"private":"retain","blocks":[
 {"title":{"ru":"Импорт","en":"Import"},"description":{"ru":"Текст"},"buttons":[
 {"type":"subscriptionLink","link":"client://import/{subscriptionUrl}","text":{"ru":"Добавить"}},
 {"type":"external","link":"https://example.com","text":{"ru":"Скачать"}}]}]}]},
 "android":{"apps":[{"name":"INCY","featured":false,"blocks":[]}]}},
 "unknown":{"keep":true}
 }`), &cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Read(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, s
}

func TestEditNativePage(t *testing.T) {
	cfg, s := fixture(t)
	before := remnapage.Hash(cfg)
	public, _ := json.Marshal(s)
	for _, key := range []string{"<svg", "hidden", "client://", "private", "subscriptionUrl"} {
		if bytes.Contains(public, []byte(key)) {
			t.Fatal(key)
		}
	}
	same, err := Merge(cfg, s)
	if err != nil || remnapage.Hash(same) != before {
		t.Fatal("identity", err)
	}
	s.Brand = "New"
	s.Info = "cards"
	apps := s.Apps["ios"]
	apps[0], apps[1] = apps[1], apps[0]
	apps[0].Featured = true
	apps[0].Blocks[0].Title["ru"] = "Установка"
	apps[0].Blocks[0].Buttons[1].URL = "https://example.org/app"
	out, err := Merge(cfg, s)
	if err != nil || remnapage.Hash(cfg) != before {
		t.Fatal("mutated input", err)
	}
	platforms := section(cfg, "platforms")
	entries := list(section(platforms, "ios"), "apps")
	entries[0], entries[1] = entries[1], entries[0]
	a := entries[0].(object)
	a["featured"] = true
	b := list(a, "blocks")[0].(object)
	section(b, "title")["ru"] = "Установка"
	list(b, "buttons")[1].(object)["link"] = "https://example.org/app"
	section(cfg, "brandingSettings")["title"] = "New"
	section(cfg, "uiConfig")["subscriptionInfoBlockType"] = "cards"
	if remnapage.Hash(out) != remnapage.Hash(cfg) {
		t.Fatal("unrelated field changed")
	}
}

func TestRejectInvalidEdits(t *testing.T) {
	for label, edit := range map[string]func(*Settings){
		"missing platform": func(s *Settings) { delete(s.Apps, "android") },
		"missing app":      func(s *Settings) { s.Apps["ios"] = s.Apps["ios"][:1] },
		"missing block":    func(s *Settings) { s.Apps["ios"][1].Blocks = nil },
		"duplicate": func(s *Settings) {
			s.Apps["ios"][1].Index = 0
			s.Apps["ios"][1].Name = "Happ"
			s.Apps["ios"][1].Blocks = nil
		},
		"index":          func(s *Settings) { s.Apps["ios"][1].Index = -1 },
		"name":           func(s *Settings) { s.Apps["ios"][1].Name = "Other" },
		"locale":         func(s *Settings) { delete(s.Apps["ios"][1].Blocks[0].Title, "en") },
		"import":         func(s *Settings) { s.Apps["ios"][1].Blocks[0].Buttons[0].URL = "https://other.invalid" },
		"markup":         func(s *Settings) { s.Apps["ios"][1].Blocks[0].Title["ru"] = "<script>" },
		"unknown layout": func(s *Settings) { s.Guide = "unknown" },
		"invalid link":   func(s *Settings) { s.Apps["ios"][1].Blocks[0].Buttons[1].URL = "javascript:alert(1)" },
	} {
		t.Run(label, func(t *testing.T) {
			cfg, s := fixture(t)
			before := remnapage.Hash(cfg)
			edit(&s)
			if _, err := Merge(cfg, s); err == nil || before != remnapage.Hash(cfg) {
				t.Fatal("unsafe merge")
			}
		})
	}
	for _, bad := range []string{"javascript:alert(1)", "https://u:pw@example.org", "//example.org", "https://", "http://example.org", "https://example.org\\@test", "https://example.org/ bad"} {
		if https(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPanelEditorAssets(t *testing.T) {
	for _, p := range []string{oldChunk, previousChunk, newChunk, path + "page-axottle-horizon.js", "/axottle-assets/subscription-page.js"} {
		w := httptest.NewRecorder()
		if !Asset(w, httptest.NewRequest("GET", p, nil)) || w.Code != 200 || !strings.Contains(w.Body.String(), "/subscription-page/remnawave") || strings.Contains(w.Body.String(), "/subscription-theme/") {
			t.Fatal(p)
		}
	}
	for _, p := range []string{"/axottle-assets/subscription-horizon.js", "/subscription-theme/demo"} {
		if Asset(httptest.NewRecorder(), httptest.NewRequest("GET", p, nil)) {
			t.Fatal(p)
		}
	}
	raw := oldChunk + " " + strings.TrimPrefix(oldChunk, "/_next/")
	if got := AdjustLegacy([]byte(raw)); bytes.Count(got, []byte("page-axottle-subscription-130.js")) != 2 {
		t.Fatal(string(got))
	}
}

func TestSubscriptionEditorRevision(t *testing.T) {
	request := func(method, name string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		if !Asset(w, httptest.NewRequest(method, editorPrefix+name, nil)) || w.Code != status {
			t.Fatalf("%s %s: %d", method, name, w.Code)
		}
		return w
	}
	manifest := request("GET", "revision", 200)
	version := manifest.Body.String()
	if len(version) != 64 || !strings.Contains(manifest.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("invalid editor revision response")
	}
	if request("HEAD", "revision", 200).Body.Len() != 0 {
		t.Fatal("HEAD returned a body")
	}
	request("POST", "revision", 405)
	js := request("GET", version+".js", 200)
	if !bytes.Equal(js.Body.Bytes(), editor) || !strings.Contains(js.Body.String(), "Editor.assetVersion = \""+version+"\"") {
		t.Fatal("registration and current script differ")
	}
	request("GET", strings.Repeat("0", 64)+".js", 404)
	request("POST", version+".js", 405)
	_, first := versionEditor([]byte("a"), []byte("b"))
	_, style := versionEditor([]byte("a"), []byte("c"))
	_, code := versionEditor([]byte("d"), []byte("b"))
	if first == style || first == code {
		t.Fatal("stale script path after editor change")
	}
}

func TestGuideColors(t *testing.T) {
	cfg, _ := fixture(t)
	app := list(section(section(cfg, "platforms"), "ios"), "apps")[1].(object)
	block := list(app, "blocks")[0].(object)
	block["svgIconColor"] = "teal"
	s, err := Read(cfg)
	if err != nil || s.Apps["ios"][1].Blocks[0].Color != "teal" {
		t.Fatal(s, err)
	}
	for _, color := range []string{"", "#138579", "red;background:url(https://example.org)"} {
		s.Apps["ios"][1].Blocks[0].Color = color
		out, err := Merge(cfg, s)
		if strings.HasPrefix(color, "red") {
			if err == nil {
				t.Fatal("invalid color accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		actual, err := Read(out)
		if color == "" {
			color = "teal"
		}
		if err != nil || actual.Apps["ios"][1].Blocks[0].Color != color || block["svgIconColor"] != "teal" {
			t.Fatal("failed to preserve color", actual, err)
		}
	}
}
