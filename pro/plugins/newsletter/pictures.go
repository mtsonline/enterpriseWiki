package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The pictures of an issue page go with the e-mail as parts of the
// message (cid:), so nothing is loaded from the wiki or elsewhere when the
// e-mail is read and no one learns who read it. The plugin reads each
// picture of the media library with the rights of the person who sends
// (Media.ReadMedium, scaled down to pictureWidth): a picture that person
// may not see, one that is not a picture the mail programs know, or one
// beyond the limits is left out and named by the check before sending.

const (
	pictureWidth = 1280 // twice the width of the e-mail, sharp on fine screens
	maxPictures  = 30   // the most pictures of one e-mail (the wiki's limit)
	pictureCIDs  = "pro.newsletter"
)

// mediaSrcRe finds the medium of a picture of the wiki (an address of the
// site, made absolute by emailHTML).
var mediaSrcRe = regexp.MustCompile(`/api/v1/media/([1-9][0-9]{0,17})/(view|file)(\?|$)`)

// picture is one picture of an issue as a part of the message.
type picture struct {
	CID         string `json:"cid"`
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"` // base64 in JSON
}

// pictureSet is the pictures of an issue and what was left out: the
// alternative texts (or addresses) of pictures that could not go with it.
type pictureSet struct {
	byMedium map[int64]picture
	size     int
	Skipped  []string
}

// list gives the pictures in a stable order (by medium).
func (s *pictureSet) list() []picture {
	out := make([]picture, 0, len(s.byMedium))
	for _, id := range slices.Sorted(maps.Keys(s.byMedium)) {
		out = append(out, s.byMedium[id])
	}
	return out
}

// embedPictures makes every picture of a prepared e-mail HTML a part of
// the message: pictures of the wiki become cid: references (read once per
// medium into set), the others are replaced by their alternative text. read
// reads a medium for the person who sends; maxBytes is what the wiki
// allows the pictures of one e-mail together.
func embedPictures(ctx context.Context, fragment string, set *pictureSet, maxBytes int, read func(ctx context.Context, id int64) ([]byte, error)) string {
	if !strings.Contains(fragment, "<img") {
		return fragment
	}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return fragment
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == html.ElementNode && c.DataAtom == atom.Img {
				if cid, ok := set.take(ctx, attr(c, "src"), maxBytes, read); ok {
					setAttr(c, "src", "cid:"+cid)
					removeAttr(c, "srcset")
				} else {
					// left out: its alternative text stays readable
					alt := strings.TrimSpace(attr(c, "alt"))
					label := alt
					if label == "" {
						label = attr(c, "src")
					}
					set.Skipped = append(set.Skipped, label)
					if alt != "" {
						n.InsertBefore(&html.Node{Type: html.TextNode, Data: "[" + alt + "]"}, c)
					}
					n.RemoveChild(c)
				}
			} else {
				walk(c)
			}
			c = next
		}
	}
	// one container, so a picture at the top level is handled as well
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	walk(root)
	var b bytes.Buffer
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&b, c); err != nil {
			return fragment
		}
	}
	return b.String()
}

// take makes the picture at src a part of the message: its cid, or false
// when it cannot go with the e-mail.
func (s *pictureSet) take(ctx context.Context, src string, maxBytes int, read func(ctx context.Context, id int64) ([]byte, error)) (string, bool) {
	m := mediaSrcRe.FindStringSubmatch(src)
	if m == nil {
		return "", false // not a picture of the wiki: nothing is loaded from elsewhere
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return "", false
	}
	if p, ok := s.byMedium[id]; ok {
		return p.CID, true
	}
	if len(s.byMedium) >= maxPictures {
		return "", false
	}
	data, err := read(ctx, id)
	if err != nil {
		return "", false
	}
	ct := http.DetectContentType(data)
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return "", false
	}
	if s.size+len(data) > maxBytes {
		return "", false
	}
	if s.byMedium == nil {
		s.byMedium = map[int64]picture{}
	}
	p := picture{CID: "m" + strconv.FormatInt(id, 10) + "@" + pictureCIDs, ContentType: ct, Data: data}
	s.byMedium[id] = p
	s.size += len(data)
	return p.CID, true
}

// readPicture reads a picture of the media library for the person of ctx
// (a call context), scaled down to pictureWidth.
func (n *newsletter) readPicture(ctx context.Context, id int64) ([]byte, error) {
	stream, err := n.host.Media.ReadMedium(ctx, &pluginv1.ReadMediumRequest{
		Ref: &pluginv1.ObjectRef{Kind: "medium", Id: strconv.FormatInt(id, 10)}, MaxWidth: pictureWidth})
	if err != nil {
		return nil, err
	}
	var data []byte
	for {
		c, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return data, nil
		}
		if err != nil {
			return nil, err
		}
		data = append(data, c.GetData()...)
	}
}

// pictureLimit is the size the pictures of one e-mail may have together,
// as the administration set it for the plugin (0 when HTML is not allowed).
func pictureLimit(ctx context.Context, db *sql.DB) (int, error) {
	var allowed bool
	var max int
	err := db.QueryRowContext(ctx, `SELECT mail_html, max_image_bytes FROM ewiki_outbox.config`).Scan(&allowed, &max)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !allowed {
		return 0, nil
	}
	return max, err
}

// putPictures keeps the pictures of an e-mail in the outbox within tx, as
// the set key names it (nothing for no pictures). It returns the key for
// the e-mail, or nil.
func putPictures(ctx context.Context, tx *sql.Tx, key string, set *pictureSet) (any, error) {
	if set == nil || len(set.byMedium) == 0 {
		return nil, nil
	}
	list := set.list()
	out := make([]map[string]string, len(list))
	for i, p := range list {
		out[i] = map[string]string{"cid": p.CID, "content_type": p.ContentType, "data": base64.StdEncoding.EncodeToString(p.Data)}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT ewiki_outbox.put_images($1, $2::jsonb)`, key, string(b)); err != nil {
		return nil, err
	}
	return key, nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

func removeAttr(n *html.Node, key string) {
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Key != key {
			kept = append(kept, a)
		}
	}
	n.Attr = kept
}
