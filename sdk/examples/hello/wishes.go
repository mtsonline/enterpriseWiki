package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
)

// The wish box: a public form and a confirmation page (manifest:
// public_forms and confirm_pages). Guests leave a wish through a block the
// wiki draws; each wish gets a token, and the list of wishes (for people
// with example.hello.use) shows the link of the confirmation page, built
// from the address of the site the call names. The wishes stay only in the
// memory of this process, at most maxWishes.

const maxWishes = 100

// privateToken makes the public block wish-state name an action that is not
// public (for the tests: the wiki must refuse the view).
const privateToken = "test-private-action"

type wish struct {
	Box       string `json:"box"`
	Wish      string `json:"wish"`
	Public    bool   `json:"public"`
	Confirmed bool   `json:"confirmed"`
	Link      string `json:"link,omitempty"`
	// Page is the title of the page the wish was left on, as the wiki names
	// it with the call (form_page)
	Page  string `json:"page"`
	token string
}

type wishBox struct {
	mu     sync.Mutex
	wishes []*wish
}

func (b *wishBox) routes(mux *http.ServeMux) {
	// POST wishes/{box}: the wiki checked the fields against the form and
	// filled {box} from the settings of the block
	mux.HandleFunc("POST /wishes/{box}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Fields struct {
				Wish   string `json:"wish"`
				Public bool   `json:"public"`
			} `json:"fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		b.mu.Lock()
		page := plugin.Call(r.Context()).GetFormPage().GetTitle()
		b.wishes = append(b.wishes, &wish{Box: r.PathValue("box"), Wish: in.Fields.Wish, Public: in.Fields.Public, Page: page, token: hex.EncodeToString(raw)})
		if len(b.wishes) > maxWishes {
			b.wishes = b.wishes[len(b.wishes)-maxWishes:]
		}
		b.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /wishes", func(w http.ResponseWriter, r *http.Request) {
		site := plugin.Call(r.Context()).GetSiteUrl()
		b.mu.Lock()
		out := make([]wish, 0, len(b.wishes))
		for _, x := range b.wishes {
			c := *x
			if !c.Confirmed && site != "" {
				c.Link = site + "/app/confirm/example.hello/wish?token=" + url.QueryEscape(x.token)
			}
			out = append(out, c)
		}
		b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"wishes": out})
	})
	// POST wish-confirmations: a token is used once (from the confirmation
	// page, or from the button of the public block wish-state)
	mux.HandleFunc("POST /wish-confirmations", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, x := range b.wishes {
			if !x.Confirmed && subtle.ConstantTimeCompare([]byte(x.token), []byte(in.Token)) == 1 {
				x.Confirmed = true
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		http.Error(w, "unknown token", http.StatusNotFound)
	})
}

// stateView is the tree of the public block wish-state (ui: wish-state,
// public): for everyone, guests too, how many wishes wait; with the token
// of a link (the page opened with ?t=…) the state of that wish and a button
// to confirm it, which calls the public action with the token as its body.
func (b *wishBox) stateView(paramsJSON string, t func(en, de string) map[string]string) (map[string]any, error) {
	type node = map[string]any
	var params struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(paramsJSON), &params); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	waiting := 0
	var mine *wish
	for _, x := range b.wishes {
		if !x.Confirmed {
			waiting++
		}
		if params.Token != "" && subtle.ConstantTimeCompare([]byte(x.token), []byte(params.Token)) == 1 {
			mine = x
		}
	}
	n := strconv.Itoa(waiting)
	children := []node{{"kind": "text", "text": t(n+" wishes wait for a confirmation.", n+" Wünsche warten auf eine Bestätigung.")}}
	switch {
	case params.Token == privateToken:
		// for the tests: a public view that names an action for signed-in
		// people only, which the wiki refuses to show
		children = append(children, node{"kind": "button", "label": t("Greet", "Grüßen"), "action": "example.hello.greeting"})
	case params.Token == "":
	case mine == nil:
		children = append(children, node{"kind": "notice", "tone": "warning", "text": t("This link does not name a wish.", "Dieser Link nennt keinen Wunsch.")})
	case mine.Confirmed:
		children = append(children, node{"kind": "notice", "tone": "success", "text": t("Your wish is confirmed.", "Ihr Wunsch ist bestätigt.")})
	default:
		children = append(children,
			node{"kind": "text", "text": t("Your wish: "+mine.Wish, "Ihr Wunsch: "+mine.Wish)},
			node{"kind": "button", "label": t("Confirm my wish", "Meinen Wunsch bestätigen"), "action": "example.hello.wish.confirm",
				"params": node{"token": params.Token}})
	}
	return node{"kind": "stack", "children": children}, nil
}
