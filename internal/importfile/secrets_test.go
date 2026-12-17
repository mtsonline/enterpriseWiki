package importfile

import (
	"encoding/json"
	"testing"
)

// Settings whose name says they hold a secret are left out at any depth;
// everything else stays as it is.
func TestWithoutSecrets(t *testing.T) {
	dropped := 0
	in := map[string]any{
		"title": "T", "apiKey": "k1", "API_KEY": "k2", "password": "p", "items": []any{map[string]any{"webhook_url": "u", "text": "x"}},
		"attrs": map[string]string{"token": "t", "id": "7"}, "nested": map[string]any{"client_secret": "s", "n": 1.0},
	}
	data, _ := json.Marshal(WithoutSecrets(in, func() { dropped++ }))
	if want := `{"attrs":{"id":"7"},"items":[{"text":"x"}],"nested":{"n":1},"title":"T"}`; string(data) != want || dropped != 6 {
		t.Errorf("got %s (%d dropped), want %s (6 dropped)", data, dropped, want)
	}
}
