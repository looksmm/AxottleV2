package franchise

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/looksmm/AxottleV2/internal/botpoll"
)

func validJPEG(b []byte, digest string) bool {
	return bytes.HasPrefix(b, []byte{0xff, 0xd8}) && hash(string(b)) == digest
}

func publishArtwork(ctx context.Context, tx *sql.Tx, id, key string, c Config) error {
	// All generated images must belong to this franchise, including when a
	// restored revision or a manually edited draft references the asset.
	imgs := map[string]bool{}
	for _, screen := range c.Screens {
		if d := managedJPEG(screen.Image); d != "" {
			imgs[d] = true
		}
	}
	if d := managedJPEG(c.Logo); d != "" {
		imgs[d] = true
	}
	if len(imgs) > 0 {
		keys := make([]string, 0, len(imgs))
		for d := range imgs {
			keys = append(keys, d)
		}
		var n int
		if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM franchise_banners WHERE service=$1 AND digest=ANY($2::text[]) AND substring(content from 1 for 2)=decode('ffd8','hex')", id, keys).Scan(&n); e != nil || n != len(imgs) {
			return errors.New("Баннер или логотип не найден в этой франшизе. Повторите загрузку.")
		}
	}
	if c.Favicon != "" {
		var exists bool
		if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM franchise_banners WHERE service=$1 AND digest=$2 AND substring(content from 1 for 4)=decode('00000100','hex'))", id, iconKey(c.Favicon)).Scan(&exists); e != nil || !exists {
			return errors.New("Значок сайта не найден. Повторите загрузку.")
		}
	}
	if c.BotAvatar == "" {
		return nil
	}
	d := managedJPEG(c.BotAvatar)
	var raw []byte
	var previous string
	if d == "" || tx.QueryRowContext(ctx, "SELECT b.content,s.profile_hash FROM franchise_banners b JOIN franchise_services s ON b.service=s.id WHERE b.service=$1 AND b.digest=$2 FOR UPDATE OF s", id, d).Scan(&raw, &previous) != nil || !validJPEG(raw, d) {
		return errors.New("Не удалось найти аватар этой франшизы.")
	}
	if previous == d {
		return nil
	}
	cfg, e := jpeg.DecodeConfig(bytes.NewReader(raw))
	if e != nil || cfg.Width != cfg.Height {
		return errors.New("Аватар Telegram должен быть квадратным.")
	}
	var accepted bool
	upload := botpoll.PhotoUpload{Fields: obj{"photo": obj{"type": "static", "photo": "attach://artwork"}}, JPEG: raw}
	if e = callBot(ctx, key, "setMyProfilePhoto", upload, &accepted); e != nil || !accepted {
		var retry *botpoll.RetryAfter
		if errors.As(e, &retry) {
			return errors.New("Telegram ограничил смену аватара. Повторите публикацию позже.")
		}
		return errors.New("Telegram не подтвердил смену аватара. Черновик сохранён, публикация остановлена.")
	}
	_, e = tx.ExecContext(ctx, "UPDATE franchise_services SET profile_hash=$2 WHERE id=$1", id, d)
	if e != nil {
		return ErrUnavailable
	}
	return nil
}

const icoType = "image/x-icon"

var icoSizes = []int{16, 32, 48, 256}

// The editor emits one PNG per size. Re-encode the four images and rebuild
// the directory. Do not publish arbitrary bytes from an uploaded container.
func encodeICO(get func(int, int) (image.Image, error)) ([]byte, error) {
	order := binary.LittleEndian
	out := make([]byte, 6+16*len(icoSizes))
	order.PutUint16(out[2:], 1)
	order.PutUint16(out[4:], uint16(len(icoSizes)))
	for i, n := range icoSizes {
		im, e := get(i, n)
		if e != nil {
			return nil, e
		}
		var img bytes.Buffer
		if e = png.Encode(&img, im); e != nil {
			return nil, e
		}
		h := out[6+16*i:]
		h[0], h[1] = byte(n), byte(n)
		order.PutUint16(h[4:], 1)
		order.PutUint16(h[6:], 32)
		order.PutUint32(h[8:], uint32(img.Len()))
		order.PutUint32(h[12:], uint32(len(out)))
		out = append(out, img.Bytes()...)
	}
	return out, nil
}
func (s Service) SaveIcon(ctx context.Context, pid, id, revision string, src io.Reader) (string, error) {
	raw, e := io.ReadAll(io.LimitReader(src, (1<<20)+1))
	if e != nil || len(raw) > 1<<20 || len(raw) < 70 || !bytes.Equal(raw[:6], []byte{0, 0, 1, 0, 4, 0}) {
		return "", ErrConflict
	}
	clean, e := encodeICO(func(i, n int) (image.Image, error) {
		h := raw[6+16*i:]
		size := int64(binary.LittleEndian.Uint32(h[8:]))
		offset := int64(binary.LittleEndian.Uint32(h[12:]))
		if offset < 70 || offset+size > int64(len(raw)) {
			return nil, ErrConflict
		}
		p := raw[offset : offset+size]
		cfg, e := png.DecodeConfig(bytes.NewReader(p))
		if e != nil || cfg.Width != n || cfg.Height != n {
			return nil, ErrConflict
		}
		return png.Decode(bytes.NewReader(p))
	})
	if e != nil {
		return "", ErrConflict
	}
	return s.saveImage(ctx, pid, id, revision, clean, ".ico")
}
func iconKey(raw string) string {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, ".ico") {
		return ""
	}
	return bannerKey(strings.TrimSuffix(u.Path, ".ico") + ".jpg")
}
func iconHref(icon, logo string) string {
	if d := iconKey(icon); d != "" {
		return "/favicon.ico?v=" + d
	}
	if d := managedJPEG(logo); d != "" {
		return "/favicon.ico?v=" + d
	}
	if goodURL(logo) {
		return logo
	}
	return ""
}
func (s Service) favicon(w http.ResponseWriter, r *http.Request, host, squad string) {
	var id, icon, logo string
	ctx := r.Context()
	if s.DB.QueryRowContext(ctx, `SELECT s.id,coalesce(live->>'Favicon',''),coalesce(live->>'Logo','') FROM franchise_services s
 JOIN franchise_claims h ON h.service=s.id AND h.resource='host:'||$1
 JOIN franchise_claims x ON x.service=s.id AND x.resource='external:'||$2
 WHERE live->>'Domain'=$1 AND live->>'External'=$2 AND deletion IS NULL`, host, squad).Scan(&id, &icon, &logo) != nil {
		http.NotFound(w, r)
		return
	}
	d := iconKey(icon)
	legacy := d == ""
	if legacy {
		d = managedJPEG(logo)
	}
	var b []byte
	if d == "" || s.DB.QueryRowContext(ctx, "SELECT content FROM franchise_banners WHERE service=$1 AND digest=$2", id, d).Scan(&b) != nil {
		http.NotFound(w, r)
		return
	}
	if legacy {
		// Existing published avatars predate separate site icons.
		im, e := jpeg.Decode(bytes.NewReader(b))
		if e != nil {
			http.NotFound(w, r)
			return
		}
		b, e = encodeICO(func(_, n int) (image.Image, error) {
			dst := image.NewRGBA(image.Rect(0, 0, n, n))
			for y := 0; y < n; y++ {
				for x := 0; x < n; x++ {
					dst.Set(x, y, im.At(x*im.Bounds().Dx()/n, y*im.Bounds().Dy()/n))
				}
			}
			return dst, nil
		})
		if e != nil {
			http.NotFound(w, r)
			return
		}
	}
	if !bytes.HasPrefix(b, []byte{0, 0, 1, 0}) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", icoType)
	w.Write(b)
}
