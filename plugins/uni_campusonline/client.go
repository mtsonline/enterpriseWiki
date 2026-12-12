package uni_campusonline

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// maxAnswer is the most bytes read of one answer of CAMPUSonline.
const maxAnswer = 4 << 20

// I18n is a text of CAMPUSonline in several languages (I18nValueResource):
// the keys are the languages of CAMPUSonline in capitals (DE, EN …).
type I18n struct {
	Value map[string]string `json:"value"`
}

// In returns the text in lang, else German, else English, else any.
func (t I18n) In(lang string) string {
	for _, k := range []string{strings.ToUpper(lang), "DE", "EN"} {
		if v := strings.TrimSpace(t.Value[k]); v != "" {
			return v
		}
	}
	for _, v := range t.Value {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// Course is a course (the fields of CourseResource the wiki shows).
type Course struct {
	UID                 string   `json:"uid"`
	Title               I18n     `json:"title"`
	SemesterKey         string   `json:"semesterKey"`
	CourseTypeKey       string   `json:"courseTypeKey"`
	OrganisationUID     string   `json:"organisationUid"`
	SemesterHours       float64  `json:"semesterHours"`
	Credits             *float64 `json:"credits,omitempty"`
	CourseCode          string   `json:"courseCode"`
	FormattedCourseCode string   `json:"formattedCourseCode"`
	MainLanguage        string   `json:"mainLanguageOfInstruction"`
}

// Code is the number of the course as CAMPUSonline shows it.
func (c *Course) Code() string {
	if c.FormattedCourseCode != "" {
		return c.FormattedCourseCode
	}
	return c.CourseCode
}

// Description is the description of a course (CourseDescriptionResource).
type Description struct {
	Content                   I18n `json:"content"`
	Objective                 I18n `json:"objective"`
	ExpectedPreviousKnowledge I18n `json:"expectedPreviousKnowledge"`
	FormOfAssessment          I18n `json:"formOfAssessment"`
	Note                      I18n `json:"note"`
}

// Lecturer is a lecturer of a course: only the name and titles are read.
type Lecturer struct {
	FunctionKey string  `json:"functionKey"`
	Sort        float64 `json:"sort"`
	Person      struct {
		GivenName   string `json:"givenName"`
		Surname     string `json:"surname"`
		TitlePrefix string `json:"titlePrefix"`
		TitleSuffix string `json:"titleSuffix"`
	} `json:"personClaims"`
}

// Name is the name of the lecturer with the academic titles.
func (l *Lecturer) Name() string {
	parts := []string{}
	for _, s := range []string{l.Person.TitlePrefix, l.Person.GivenName, l.Person.Surname} {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	name := strings.Join(parts, " ")
	if s := strings.TrimSpace(l.Person.TitleSuffix); s != "" && name != "" {
		name += ", " + s
	}
	return name
}

// CourseType is a type of course (lecture, seminar …).
type CourseType struct {
	Key       string `json:"key"`
	Name      I18n   `json:"name"`
	ShortName I18n   `json:"shortName"`
}

// client talks to the Course API with a token of the client.
type client struct {
	courseAPI string
	tokens    *tokens
	http      *http.Client
	cache     *cache
}

// get reads path (with query q) of the Course API into out, kept for ttl.
func (c *client) get(ctx context.Context, path string, q url.Values, ttl time.Duration, out any) error {
	u := c.courseAPI + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	if raw, ok := c.cache.get(u); ok {
		return json.Unmarshal(raw, out)
	}
	raw, err := c.fetch(ctx, u, true)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return apperr.Busy("CAMPUSonline answered in an unexpected form")
	}
	c.cache.put(u, raw, ttl)
	return nil
}

// fetch performs one GET with the token; a refused token is renewed once.
func (c *client) fetch(ctx context.Context, u string, retry bool) ([]byte, error) {
	tok, err := c.tokens.get(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil) // #nosec G704 -- below the Course API the administration set (https only, no redirects followed)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req) // #nosec G704 -- the Course API configured by the administration
	if err != nil {
		return nil, apperr.Busy("CAMPUSonline cannot be reached")
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusUnauthorized && retry:
		c.tokens.drop(tok)
		return c.fetch(ctx, u, false)
	case res.StatusCode == http.StatusNotFound:
		return nil, apperr.NotFound("course in CAMPUSonline")
	case res.StatusCode != http.StatusOK:
		return nil, apperr.Busy("CAMPUSonline answered with status %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return nil, apperr.Busy("CAMPUSonline cannot be reached")
	}
	if len(raw) > maxAnswer {
		return nil, apperr.Busy("the answer of CAMPUSonline is too large")
	}
	return raw, nil
}

// tokens gets and keeps the token of the client (client credentials).
type tokens struct {
	endpoint string
	clientID string
	secret   string
	http     *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// get returns a valid token (a new one shortly before the old one ends).
func (t *tokens) get(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Until(t.expires) > 30*time.Second {
		return t.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {t.clientID}, "client_secret": {t.secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, strings.NewReader(form.Encode())) // #nosec G704 -- the token address the administration set (https only, no redirects followed)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := t.http.Do(req) // #nosec G704 -- the token address configured by the administration
	if err != nil {
		return "", apperr.Busy("the token address of CAMPUSonline cannot be reached")
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out) != nil || out.AccessToken == "" {
		// a setting to correct, not a passing failure
		return "", apperr.Conflict("CAMPUSonline refused the client id or secret (%d)", res.StatusCode)
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 300
	}
	t.token, t.expires = out.AccessToken, time.Now().Add(time.Duration(out.ExpiresIn)*time.Second)
	return t.token, nil
}

// drop forgets token tok (refused by the API) so the next call gets a new one.
func (t *tokens) drop(tok string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token == tok {
		t.token = ""
	}
}

// cache keeps answers for a while, at most size of them (the oldest
// used goes first).
type cache struct {
	mu    sync.Mutex
	size  int
	order *list.List
	items map[string]*list.Element
}

type cacheEntry struct {
	key     string
	raw     []byte
	expires time.Time
}

func newCache(size int) *cache {
	return &cache{size: size, order: list.New(), items: map[string]*list.Element{}}
}

func (c *cache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	e := el.Value.(*cacheEntry)
	if time.Now().After(e.expires) {
		c.order.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.order.MoveToFront(el)
	return e.raw, true
}

func (c *cache) put(key string, raw []byte, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.Remove(el)
	}
	c.items[key] = c.order.PushFront(&cacheEntry{key: key, raw: raw, expires: time.Now().Add(ttl)})
	for c.order.Len() > c.size {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.items, last.Value.(*cacheEntry).key)
	}
}

func fmtNumber(f float64) string {
	s := fmt.Sprintf("%.2f", f)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}
