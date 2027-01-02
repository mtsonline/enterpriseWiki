package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
)

// TestEmbedPictures: a picture of the wiki becomes a part of the message
// (read once per medium, also in another version); a picture from
// elsewhere, one the person may not see, one that is no picture and one
// beyond the size are left out with their alternative text.
func TestEmbedPictures(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	reads := 0
	read := func(_ context.Context, id int64) ([]byte, error) {
		reads++
		switch id {
		case 7:
			return buf.Bytes(), nil
		case 8:
			return []byte("<svg onload=alert(1)>"), nil
		}
		return nil, errors.New("not found")
	}
	set := &pictureSet{}
	page := `<div><p><img src="https://wiki.example.com/api/v1/media/7/view?v=2" alt="Logo" srcset="x 2x"></p>` +
		`<p><img src="https://elsewhere.example.com/t.gif" alt="Tracker"></p><p><img src="https://wiki.example.com/api/v1/media/9/file" alt="Secret"></p>` +
		`<p><img src="https://wiki.example.com/api/v1/media/8/view" alt="Drawing"></p></div>`
	got := embedPictures(context.Background(), page, set, 1<<20, read)
	if !strings.Contains(got, `src="cid:m7@pro.newsletter"`) || strings.Contains(got, "srcset") || strings.Contains(got, "elsewhere") ||
		!strings.Contains(got, "[Tracker]") || !strings.Contains(got, "[Secret]") || !strings.Contains(got, "[Drawing]") {
		t.Fatalf("the page: %s", got)
	}
	again := embedPictures(context.Background(), `<p><img src="https://wiki.example.com/api/v1/media/7/view" alt="Logo"></p>`, set, 1<<20, read)
	if !strings.Contains(again, "cid:m7@pro.newsletter") || reads != 3 {
		t.Fatalf("the same picture in another version: %s, %d reads", again, reads)
	}
	if l := set.list(); len(l) != 1 || l[0].ContentType != "image/png" || strings.Join(set.Skipped, ",") != "Tracker,Secret,Drawing" {
		t.Fatalf("the set: %+v %v", l, set.Skipped)
	}
	small := &pictureSet{}
	if got := embedPictures(context.Background(), page, small, 10, read); strings.Contains(got, "cid:") || len(small.list()) != 0 {
		t.Fatalf("beyond the size: %s", got)
	}
}
