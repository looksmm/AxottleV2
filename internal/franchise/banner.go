package franchise

import (
	"bytes"
	"context"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const bannerPath = "/assets/franchise/banners/"

func (s Service) SaveBanner(ctx context.Context, pid, id, revision string, src io.Reader) (string, error) {
	raw, e := io.ReadAll(io.LimitReader(src, (2<<20)+1))
	if e != nil || len(raw) > 2<<20 {
		return "", ErrConflict
	}
	cfg, e := jpeg.DecodeConfig(bytes.NewReader(raw))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 2560 || cfg.Height > 2560 {
		return "", ErrConflict
	}
	img, e := jpeg.Decode(bytes.NewReader(raw))
	if e != nil {
		return "", ErrConflict
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, img, &jpeg.Options{Quality: 91}) != nil || b.Len() > 3<<20 {
		return "", ErrConflict
	}
	return s.saveImage(ctx, pid, id, revision, b.Bytes(), ".jpg")
}
func (s Service) saveImage(ctx context.Context, pid, id, revision string, data []byte, ext string) (string, error) {
	digest := hash(string(data))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", ErrUnavailable
	}
	defer tx.Rollback()
	var host string
	// Serialize uploads with saves, restores and publication. Read references
	// in a new statement after acquiring the lock, including queued saves.
	err = tx.QueryRowContext(ctx, `SELECT draft->>'Domain' FROM franchise_services
 WHERE project_id=$1 AND id=$2 AND revision::text=$3 AND deletion IS NULL AND draft->>'Domain'<>''
 AND (live->>'Domain'=draft->>'Domain' OR EXISTS (
 SELECT FROM franchise_claims h WHERE h.service=$2 AND h.resource='host:'||(draft->>'Domain'))) FOR UPDATE`, pid, id, revision).Scan(&host)
	if err != nil {
		return "", ErrConflict
	}
	// Touch deduplicated uploads too. The editor sends a batch of images
	// before saving their URLs together in the next draft.
	if _, err = tx.ExecContext(ctx, `INSERT INTO franchise_banners(service,digest,content)
 VALUES($1,$2,$3) ON CONFLICT(service,digest) DO UPDATE SET created_at=clock_timestamp()`, id, digest, data); err != nil {
		return "", ErrUnavailable
	}
	// Every revision can be restored by ID, even beyond the report page.
	// Keep referenced assets and a working set of the 32 newest uploads.
	// An archive with 100 referenced files must still accept new designs.
	if _, err = tx.ExecContext(ctx, `WITH candidates AS MATERIALIZED (
 SELECT digest FROM franchise_banners WHERE service=$1
 AND (SELECT count(*) FROM franchise_banners WHERE service=$1)>100
 ORDER BY created_at DESC,digest OFFSET 32
 ), configs AS (
 SELECT draft AS cfg FROM franchise_services WHERE id=$1
 UNION ALL SELECT live FROM franchise_services WHERE id=$1
 UNION ALL SELECT config FROM franchise_history WHERE service=$1
 ), referenced AS (
 SELECT DISTINCT m[1] AS digest FROM configs,
 LATERAL regexp_matches(cfg::text, '/assets/franchise/banners/([0-9a-f]{64})[.](?:jpg|ico)', 'g') m
 WHERE EXISTS (SELECT FROM candidates)
 )
 DELETE FROM franchise_banners b USING candidates c
 WHERE b.service=$1 AND b.digest=c.digest AND b.digest<>$2
 AND NOT EXISTS (SELECT FROM referenced r WHERE r.digest=b.digest)`, id, digest); err != nil || tx.Commit() != nil {
		return "", ErrUnavailable
	}
	return "https://" + host + bannerPath + digest + ext, nil
}

func bannerKey(path string) string {
	file, ok := strings.CutPrefix(path, bannerPath)
	name, ext := strings.CutSuffix(file, ".jpg")
	if ok && ext && len(name) == 64 && idRE.MatchString(name) {
		return name
	}
	return ""
}
func assetKey(path string) string {
	if strings.HasSuffix(path, ".ico") {
		if d := bannerKey(strings.TrimSuffix(path, ".ico") + ".jpg"); d != "" {
			return d + ".ico"
		}
		return ""
	}
	return bannerKey(path)
}

func siteLogo(c Config) string {
	if d := managedJPEG(c.Logo); d != "" && domainRE.MatchString(c.Domain) {
		return (&url.URL{Scheme: "https", Host: c.Domain, Path: bannerPath + d + ".jpg"}).String()
	}
	return c.Logo
}
func (s Service) banner(w http.ResponseWriter, r *http.Request, host, squad string, key string) {
	digest, icon := strings.CutSuffix(key, ".ico")
	var image []byte
	if s.DB.QueryRowContext(r.Context(), `SELECT b.content FROM franchise_banners b JOIN franchise_services s ON b.service=s.id JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1 WHERE s.live->>'Domain'=$1 AND s.live->>'External'=$2 AND s.deletion IS NULL AND b.digest=$3`, host, squad, digest).Scan(&image) != nil ||
		(icon && !bytes.HasPrefix(image, []byte{0, 0, 1, 0})) || (!icon && !validJPEG(image, digest)) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if icon {
		w.Header().Set("Content-Type", icoType)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(image)))
	w.Write(image)
}
func (g gate) banner(w http.ResponseWriter, r *http.Request, host, squad, key string) {
	res, e := g.storeRequest(r, "banner/"+key, host, squad)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	defer res.Body.Close()
	mime := "image/jpeg"
	if key == "favicon" || strings.HasSuffix(key, ".ico") {
		mime = icoType
	}
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != mime {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-cache")
	if res.ContentLength > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(res.Body, 3<<20))
}
