package content

import (
	"bytes"
	"context"
	"html"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

// Images of the media library in pages come in several sizes: the browser
// takes the smallest that fills its place (srcset with width descriptors),
// so a phone does not load the large file. The media library scales an
// image to a width (?w=, kept in the cache per width); the widths are the
// ones of media.image_widths, so the cache holds a few sizes per image only.
// Width and height come from the media library (the sanitized content has
// none), so the page also keeps the room of an image before it loads.

// mediaViewRe is an image of the media library as the editor writes it
// (optionally a fixed version).
var mediaViewRe = regexp.MustCompile(`^/api/v1/media/([1-9][0-9]{0,18})/view(\?v=([1-9][0-9]{0,8}))?$`)

// imageDims are width and height of images of the media library by "id|v"
// (v: the version in the address, 0 for the current one).
type imageDims map[string][2]int

// mediaImageRefs are the images of the media library in html as "id|v" with
// id and version, at most max different ones.
func mediaImageRefs(src string, max int) (keys []string, ids []int64, vers []int32) {
	seen := map[string]bool{}
	for _, m := range mediaImgSrcRe.FindAllStringSubmatch(src, -1) {
		mm := mediaViewRe.FindStringSubmatch(html.UnescapeString(m[1]))
		if mm == nil {
			continue
		}
		id, _ := strconv.ParseInt(mm[1], 10, 64)
		v, _ := strconv.ParseInt(mm[3], 10, 32)
		k := mm[1] + "|" + strconv.FormatInt(v, 10)
		if seen[k] {
			continue
		}
		if len(keys) >= max {
			break
		}
		seen[k] = true
		keys, ids, vers = append(keys, k), append(ids, id), append(vers, int32(v))
	}
	return
}

var mediaImgSrcRe = regexp.MustCompile(`<img\b[^>]*?\ssrc="(/api/v1/media/[^"]+)"`)

// maxSizedImages bounds the images of one page that get sizes (one query).
const maxSizedImages = 500

// sizedImages gives the images of the media library in html their width,
// height and the smaller sizes (one query for all images of the page; only
// the size of an image is read, the image itself is delivered with its
// permission check).
func (s *Service) sizedImages(ctx context.Context, src string) string {
	widths := s.cfg.Get().ImageWidths()
	if len(widths) == 0 {
		return src
	}
	dims := s.imageDims(ctx, src)
	if dims == nil {
		return src
	}
	return responsiveImages(widths, dims, src)
}

// ShownHTML prepares sanitized HTML that is not the body of an element
// (the texts of comments) for the reader as the body of a page: an image
// from a server that is not allowed becomes a note, the images of the media
// library get their sizes. One query for all pieces.
func (s *Service) ShownHTML(ctx context.Context, pieces []string, lang string) []string {
	cfg := s.cfg.Get()
	out := make([]string, len(pieces))
	var all strings.Builder
	for i, p := range pieces {
		out[i] = externalImages(cfg, p, lang)
		all.WriteString(out[i])
	}
	widths := cfg.ImageWidths()
	if len(widths) == 0 {
		return out
	}
	dims := s.imageDims(ctx, all.String())
	if dims == nil {
		return out
	}
	for i := range out {
		out[i] = responsiveImages(widths, dims, out[i])
	}
	return out
}

// imageDims reads width and height of the images of the media library in
// html (at most maxSizedImages, one query); nil when there are none.
func (s *Service) imageDims(ctx context.Context, src string) imageDims {
	if !strings.Contains(src, "/api/v1/media/") {
		return nil
	}
	keys, ids, vers := mediaImageRefs(src, maxSizedImages)
	if len(keys) == 0 {
		return nil
	}
	// acl: only width and height of images; their content is delivered by
	// the media library with its own permission check
	rows, err := s.pool.Query(ctx, `SELECT q.id, q.ver, v.width, v.height
		FROM unnest($1::bigint[], $2::int[]) AS q(id, ver)
		JOIN media m ON m.id = q.id AND m.deleted_at IS NULL
		JOIN media_versions v ON v.media_id = m.id AND v.version = CASE WHEN q.ver > 0 THEN q.ver ELSE m.current END
		WHERE v.mime IN ('image/png', 'image/jpeg', 'image/webp') AND v.width > 0 AND v.height > 0`, ids, vers)
	if err != nil {
		s.log.Warn("sizes of images", "err", err)
		return nil
	}
	dims := imageDims{}
	for rows.Next() {
		var id int64
		var ver, w, h int
		if rows.Scan(&id, &ver, &w, &h) == nil {
			dims[strconv.FormatInt(id, 10)+"|"+strconv.Itoa(ver)] = [2]int{w, h}
		}
	}
	rows.Close()
	return dims
}

// responsiveImages gives the images of the media library in html (with
// known sizes in dims) width and height, a srcset with the widths smaller
// than the image and sizes (shown at most that wide). Images without a
// smaller width, other images and images with a srcset stay as they are.
// html is sanitized already.
func responsiveImages(widths []int, dims imageDims, src string) string {
	if len(widths) == 0 || len(dims) == 0 {
		return src
	}
	z := xhtml.NewTokenizer(strings.NewReader(src))
	var out bytes.Buffer
	changed := false
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		raw := z.Raw()
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
			out.Write(raw)
			continue
		}
		tok := z.Token()
		if tok.Data != "img" {
			out.Write(raw)
			continue
		}
		var imgSrc string
		has, setW, setH := false, 0, 0
		for _, a := range tok.Attr {
			switch a.Key {
			case "src":
				imgSrc = a.Val
			case "width", "height":
				// a size of the page ({width=N height=N} in Markdown)
				n, err := strconv.Atoi(a.Val)
				switch {
				case err != nil || n <= 0:
					has = true
				case a.Key == "width":
					setW = n
				default:
					setH = n
				}
			case "srcset", "sizes":
				has = true
			}
		}
		m := mediaViewRe.FindStringSubmatch(imgSrc)
		if has || m == nil {
			out.Write(raw)
			continue
		}
		v := m[3]
		if v == "" {
			v = "0"
		}
		d, ok := dims[m[1]+"|"+v]
		if !ok {
			out.Write(raw)
			continue
		}
		width := d[0]
		// the size shown: as set on the page, the other side following the
		// picture, so the page reserves the room before the image is loaded
		show, height := width, d[1]
		switch {
		case setW > 0 && setH > 0:
			show, height = setW, setH
		case setW > 0:
			show, height = setW, (d[1]*setW+width/2)/width
		case setH > 0 && d[1] > 0:
			show, height = (width*setH+d[1]/2)/d[1], setH
		}
		base := "/api/v1/media/" + m[1] + "/view?"
		if m[3] != "" {
			base += "v=" + m[3] + "&"
		}
		var set []string
		for _, w := range widths {
			if w < width {
				set = append(set, base+"w="+strconv.Itoa(w)+" "+strconv.Itoa(w)+"w")
			}
		}
		attrs := tok.Attr[:0]
		for _, a := range tok.Attr {
			if a.Key != "width" && a.Key != "height" {
				attrs = append(attrs, a)
			}
		}
		tok.Attr = append(attrs,
			xhtml.Attribute{Key: "width", Val: strconv.Itoa(show)},
			xhtml.Attribute{Key: "height", Val: strconv.Itoa(height)})
		if len(set) > 0 {
			set = append(set, imgSrc+" "+strconv.Itoa(width)+"w")
			tok.Attr = append(tok.Attr,
				xhtml.Attribute{Key: "srcset", Val: strings.Join(set, ", ")},
				xhtml.Attribute{Key: "sizes", Val: "(max-width: " + strconv.Itoa(show) + "px) 100vw, " + strconv.Itoa(show) + "px"})
		} else if setW == 0 && setH == 0 {
			out.Write(raw)
			continue
		}
		changed = true
		out.WriteString(tagString(tok))
	}
	if !changed {
		return src
	}
	return out.String()
}
