package uni_campusonline

import (
	"encoding/json"
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
)

// routes registers the API of the plugin.
func (p *Plugin) routes(host *coreplugin.Host) {
	// GET /status – whether the connection is set up
	// action: uni.campusonline.status
	host.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connection(host)
		out := map[string]any{"configured": c != nil}
		if err != nil {
			out["error"] = err.Error()
		}
		return out, nil
	})

	// POST /test – get a token and read the types of course
	// action: uni.campusonline.test
	host.Handle("POST", "/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connected(host)
		if err != nil {
			return nil, err
		}
		var list struct {
			Items []CourseType `json:"items"`
		}
		// always asked anew: the test shows the state of now
		raw, err := c.fetch(r.Context(), c.courseAPI+"/course-types", true)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, apperr.Busy("CAMPUSonline answered in an unexpected form")
		}
		return map[string]any{"ok": true, "course_types": len(list.Items)}, nil
	})

	// GET /elements/{id}/courses?lang= – the courses of an element
	// action: uni.campusonline.courses.list
	host.Handle("GET", "/elements/{id}/courses", func(w http.ResponseWriter, r *http.Request) (any, error) {
		cfg, lang, cl, err := p.element(host, r)
		if err != nil {
			return nil, err
		}
		return p.listOf(r.Context(), host, cl, cfg, lang)
	})

	// GET /elements/{id}/courses/{uid}?lang= – details of a course of that list
	// action: uni.campusonline.courses.get
	host.Handle("GET", "/elements/{id}/courses/{uid}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		cfg, lang, cl, err := p.element(host, r)
		if err != nil {
			return nil, err
		}
		uid := r.PathValue("uid")
		if !reUID.MatchString(uid) {
			return nil, apperr.NotFound("course in this list")
		}
		list, err := p.listOf(r.Context(), host, cl, cfg, lang)
		if err != nil {
			return nil, err
		}
		return p.details(r.Context(), host, cl, list, uid, lang)
	})
}

// element loads the settings of element {id} for a caller who may view it,
// the language of the answer and the client.
func (p *Plugin) element(host *coreplugin.Host, r *http.Request) (*Config, string, *client, error) {
	eid, err := h.PathID(r, "id")
	if err != nil {
		return nil, "", nil, err
	}
	lang := r.URL.Query().Get("lang")
	typ, body, shown, _, err := host.Content.ElementBody(r.Context(), eid, lang)
	if err != nil {
		return nil, "", nil, err
	}
	if typ != TypeID {
		return nil, "", nil, apperr.NotFound("element of type " + TypeID)
	}
	cfg, err := decode(body)
	if err != nil {
		return nil, "", nil, err
	}
	if lang == "" {
		lang = shown
	}
	cl, err := p.connected(host)
	if err != nil {
		return nil, "", nil, err
	}
	return cfg, lang, cl, nil
}
