package franchise

import (
	"bytes"
	"context"
	"image/jpeg"
	"io"
	"net/http"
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
	digest := hash(string(b.Bytes()))
	var host string
	e = s.DB.QueryRowContext(ctx, `WITH owner AS (SELECT id, draft->>'Domain' AS host FROM franchise_services WHERE project_id=$1 AND id=$2 AND revision::text=$3 AND deletion IS NULL AND draft->>'Domain'<>'' AND (live->>'Domain'=draft->>'Domain' OR (published IS NULL AND EXISTS (SELECT FROM franchise_claims h WHERE h.service=$2 AND h.resource='host:'||(draft->>'Domain')))) FOR UPDATE),
 saved AS (INSERT INTO franchise_banners(service,digest,content) SELECT id,$4,$5 FROM owner WHERE (SELECT count(*) FROM franchise_banners WHERE service=$2)<100 ON CONFLICT DO NOTHING)
 SELECT host FROM owner WHERE (SELECT count(*) FROM franchise_banners WHERE service=$2)<100 OR EXISTS(SELECT FROM franchise_banners WHERE service=$2 AND digest=$4)`, pid, id, revision, digest, b.Bytes()).Scan(&host)
	if e != nil {
		return "", ErrConflict
	}
	return "https://" + host + bannerPath + digest + ".jpg", nil
}
func bannerKey(path string) string {
	file, ok := strings.CutPrefix(path, bannerPath)
	name, ext := strings.CutSuffix(file, ".jpg")
	if ok && ext && len(name) == 64 && idRE.MatchString(name) {
		return name
	}
	return ""
}
func (s Service) banner(w http.ResponseWriter, r *http.Request, host, squad string, key string) {
	var image []byte
	if s.DB.QueryRowContext(r.Context(), `SELECT b.content FROM franchise_banners b JOIN franchise_services s ON b.service=s.id JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1 WHERE s.live->>'Domain'=$1 AND s.live->>'External'=$2 AND s.deletion IS NULL AND b.digest=$3`, host, squad, key).Scan(&image) != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Write(image)
}
func (g gate) banner(w http.ResponseWriter, r *http.Request, host, squad, key string) {
	res, e := g.storeRequest(r, "banner/"+key, host, squad)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(res.Body, 3<<20))
}
