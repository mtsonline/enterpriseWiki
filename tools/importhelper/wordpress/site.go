package wordpress

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// What the conversion keeps of the export in memory: the site, its
// people, and every item without its content. The content is read a
// second time and written straight into the import file.

type author struct{ id, login, email, name string }

type itemTerm struct{ domain, slug, name string }

type item struct {
	id, typ, status, parent, title, slug, link, creator string
	date, modified                                      string // RFC 3339, UTC
	order                                               int
	protected, sticky                                   bool
	terms                                               []itemTerm
	meta                                                map[string]string
	attachment                                          string // address of the file of an attachment
	comments                                            int
	blocks                                              bool // written with the block editor
	bytes                                               int
	// restricted names the plugin that limits who may see the item; such
	// an item never arrives public
	restricted string
	// pluginType: the type belongs to a plugin and is content for readers;
	// draftType: such a type that always arrives as a draft
	pluginType, draftType bool
	form                  string // the list of fields of a form stored as JSON
	// fields are the values of custom fields of the item (see fields.go)
	fields []customField
	lang   string // language set by a plugin for several languages
	group  string // items with the same group are translations of each other
}

type site struct {
	active                         []string // slugs of the active plugins, from the tables of the database
	title, link, language, version string
	hosts                          map[string]bool // names of the old site, lower case
	authors                        []author
	terms                          map[string]int // taxonomy -> number of terms
	items                          []*item
	byID                           map[string]*item
	metaKeys                       map[string]int
	children                       map[string]int // elements inside the items, for the report
	// fieldTypes: key of a custom field ("field_…") -> its type, from the
	// definitions in the export
	fieldTypes map[string]string
}

var (
	itemID   = regexp.MustCompile(`^\d{1,18}$`)
	wpDate   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`)
	metaName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_:.-]{0,60}$`)
	hexTail  = regexp.MustCompile(`_[0-9a-f]{16,64}$`)
	typeName = regexp.MustCompile(`^[a-z0-9_-]{1,20}$`)
)

// keptMeta are the settings of an item the conversion uses. Every other
// setting only counts for the report, by name.
var keptMeta = map[string]bool{"_thumbnail_id": true, "_wp_attachment_image_alt": true, "_menu_item_type": true, "_menu_item_object_id": true,
	"_menu_item_object": true, "_menu_item_url": true, "_menu_item_menu_item_parent": true,
	// plugins for search engines: title, description, not to be listed
	"_yoast_wpseo_title": true, "_yoast_wpseo_metadesc": true, "_yoast_wpseo_meta-robots-noindex": true,
	"rank_math_title": true, "rank_math_description": true, "rank_math_robots": true,
	"_aioseo_title": true, "_aioseo_description": true, "_seopress_titles_title": true, "_seopress_titles_desc": true, "_seopress_robots_index": true,
	"_genesis_title": true, "_genesis_description": true, "_genesis_noindex": true,
	// a page that only leads to another address; dates of an event; a table
	"_links_to": true, "_EventStartDateUTC": true, "_EventEndDateUTC": true, "_EventAllDay": true, "_EventURL": true, "_tablepress_table_options": true,
	// two more events plugins, which store local times
	"mec_start_date": true, "mec_end_date": true, "mec_start_time_hour": true, "mec_start_time_minutes": true, "mec_start_time_ampm": true,
	"mec_end_time_hour": true, "mec_end_time_minutes": true, "mec_end_time_ampm": true, "mec_allday": true, "mec_read_more": true,
	"_event_start_time": true, "_event_end_time": true, "_event_venue_name": true, "_event_location": true,
	// a plugin that takes a post back at a date
	"_expiration-date": true, "_expiration-date-status": true,
	// events plugins: local dates, time zone, place, organizer, cost, series
	"_EventStartDate": true, "_EventEndDate": true, "_EventTimezone": true, "_EventVenueID": true, "_EventOrganizerID": true,
	"_EventCost": true, "_EventCurrencySymbol": true, "_EventRecurrence": true,
	"_VenueAddress": true, "_VenueCity": true, "_VenueCountry": true, "_VenueProvince": true, "_VenueState": true, "_VenueStateProvince": true, "_VenueZip": true,
	"_OrganizerPhone": true, "_OrganizerWebsite": true, "_OrganizerEmail": true,
	"_event_start": true, "_event_end": true, "_event_start_date": true, "_event_end_date": true, "_event_all_day": true, "_event_timezone": true,
	"_location_id": true, "_location_address": true, "_location_town": true, "_location_postcode": true, "_location_region": true, "_location_country": true,
	// the language, written by the export add-on of a plugin for several languages
	"_wpml_import_language_code": true, "_wpml_import_translation_group": true,
	// a form of a form plugin: its template, its e-mail settings, its second number
	"_form": true, "_mail": true, "_hash": true}

// The types of items of the two form plugins whose forms are in the export.
const (
	templateFormType = "wpcf7_contact_form"
	listFormType     = "wpforms"
	maxFormBytes     = 1 << 20
)

var (
	langForm  = regexp.MustCompile(`^[a-z]{2,3}([_-][A-Za-z0-9]{2,8})?$`)
	groupForm = regexp.MustCompile(`^[A-Za-z0-9_-]{1,60}$`)
	// one plugin stores its limits for every post it ever showed its box
	// on; the limit is in force only with this switch
	customAccess = regexp.MustCompile(`_um_custom_access_settings";(s:1:"1"|b:1|i:1)`)
)

// restricts reports whether a setting by which a plugin limits who may
// see an item is in force. In doubt it is: the item then arrives as a
// draft, which a person can publish, never the other way round.
func restricts(key, value string) bool {
	value = strings.TrimSpace(value)
	if key == "um_content_restriction" {
		return customAccess.MatchString(value)
	}
	switch strings.ToLower(value) {
	case "", "0", "no", "false", "none", "a:0:{}", "[]":
		return false
	}
	return true
}

// moment turns a date of the export (UTC) into the notation of the import
// file. The export writes zeros for a date that was never set.
func moment(gmt, fallback string) string {
	for _, v := range []string{gmt, fallback} {
		if wpDate.MatchString(v) && !strings.HasPrefix(v, "0000") {
			if t, err := time.Parse("2006-01-02 15:04:05", v); err == nil {
				return t.UTC().Format(time.RFC3339)
			}
		}
	}
	return ""
}

func host(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// readSite reads the export once and keeps everything but the content.
// content, when set, gets every item with its content.
func readSite(e *Export, content func(it *item, x *Elem) error) (*site, int64, error) {
	cat, err := plugins()
	if err != nil {
		return nil, 0, err
	}
	s := &site{hosts: map[string]bool{}, terms: map[string]int{}, byID: map[string]*item{}, metaKeys: map[string]int{}, children: map[string]int{}, fieldTypes: map[string]string{}}
	n, err := e.Read(func(x *Elem) error {
		switch x.Name {
		case "title":
			s.title = strings.TrimSpace(x.Text)
		case "link", "wp:base_site_url", "wp:base_blog_url":
			if x.Name == "link" {
				s.link = strings.TrimSpace(x.Text)
			}
			if h := host(strings.TrimSpace(x.Text)); h != "" {
				s.hosts[h] = true
			}
		case "language":
			s.language = strings.TrimSpace(x.Text)
		case "wp:wxr_version":
			s.version = strings.TrimSpace(x.Text)
		case "wp:author":
			s.authors = append(s.authors, author{id: x.Get("wp:author_id"), login: x.Get("wp:author_login"), email: x.Get("wp:author_email"), name: x.Get("wp:author_display_name")})
		case "wp:category":
			s.terms["category"]++
		case "wp:tag":
			s.terms["post_tag"]++
		case "wp:term":
			if t := x.Get("wp:term_taxonomy"); typeName.MatchString(t) {
				s.terms[t]++
			}
		case "item":
			it := &item{id: strings.TrimSpace(x.Get("wp:post_id")), typ: strings.TrimSpace(x.Get("wp:post_type")), status: strings.TrimSpace(x.Get("wp:status")),
				parent: strings.TrimSpace(x.Get("wp:post_parent")), title: strings.TrimSpace(x.Get("title")), slug: x.Get("wp:post_name"), link: strings.TrimSpace(x.Get("link")),
				creator: strings.TrimSpace(x.Get("dc:creator")), protected: x.Get("wp:post_password") != "", sticky: x.Get("wp:is_sticky") == "1",
				attachment: strings.TrimSpace(x.Get("wp:attachment_url")), meta: map[string]string{}}
			if !itemID.MatchString(it.id) || s.byID[it.id] != nil {
				return nil // without a number of its own nothing can refer to it
			}
			if !typeName.MatchString(it.typ) {
				it.typ = "other"
			}
			it.draftType = cat.draft[it.typ]
			it.pluginType = cat.content[it.typ] || it.draftType
			it.date = moment(x.Get("wp:post_date_gmt"), x.Get("wp:post_date"))
			it.modified = moment(x.Get("wp:post_modified_gmt"), x.Get("wp:post_modified"))
			it.order, _ = atoi(x.Get("wp:menu_order"))
			body := x.Get("content:encoded")
			it.blocks, it.bytes = strings.Contains(body, "<!-- wp:"), len(body)
			if it.typ == listFormType && len(body) <= maxFormBytes {
				it.form = body
			}
			if it.typ == fieldDefType && fieldKey.MatchString(it.slug) {
				s.fieldTypes[it.slug] = phpString(body, "type")
			}
			values, keys := map[string]string{}, map[string]string{}
			for _, k := range x.Kids {
				s.children[k.Name]++
				switch k.Name {
				case "category":
					switch d := k.Attrs["domain"]; {
					case d == "language" && langForm.MatchString(k.Attrs["nicename"]):
						it.lang = k.Attrs["nicename"]
					case d == "post_translations" && groupForm.MatchString(k.Attrs["nicename"]):
						it.group = k.Attrs["nicename"]
					case typeName.MatchString(d):
						it.terms = append(it.terms, itemTerm{domain: d, slug: k.Attrs["nicename"], name: strings.TrimSpace(k.Text)})
					}
				case "wp:postmeta":
					key := k.Get("wp:meta_key")
					if keptMeta[key] {
						if v := k.Get("wp:meta_value"); key == "_EventOrganizerID" && it.meta[key] != "" {
							it.meta[key] += "," + v // an event can have several organizers
						} else {
							it.meta[key] = v
						}
					}
					// a custom field stores its value under its name and the
					// key of its definition under "_" and its name
					if v := k.Get("wp:meta_value"); strings.HasPrefix(key, "_") && fieldKey.MatchString(v) {
						keys[key[1:]] = v
					} else if !strings.HasPrefix(key, "_") && len(v) <= maxFieldBytes && len(values) < maxFields {
						values[key] = v
					}
					if p := cat.restrict[key]; p != nil && it.restricted == "" && restricts(key, k.Get("wp:meta_value")) {
						it.restricted = p.ID
					}
					if metaName.MatchString(key) {
						// keys that end in a hash are one setting per address
						s.metaKeys[hexTail.ReplaceAllString(key, "_*")]++
					}
				case "wp:comment":
					it.comments++
				}
			}
			for _, name := range sortedKeys(keys) {
				if v, ok := values[name]; ok && fieldName.MatchString(name) {
					it.fields = append(it.fields, customField{name: name, key: keys[name], value: v})
				}
			}
			if v := it.meta["_wpml_import_language_code"]; it.lang == "" && langForm.MatchString(v) {
				it.lang = v
			}
			if v := it.meta["_wpml_import_translation_group"]; it.group == "" && groupForm.MatchString(v) {
				it.group = v
			}
			if db := e.db; db != nil {
				// what the tables of the database say about this post
				if it.lang == "" {
					it.lang = db.lang[it.id]
				}
				if it.group == "" {
					it.group = db.group[it.id]
				}
				if it.restricted == "" && db.limited(it) {
					it.restricted = "publishpress-permissions"
				}
			}
			s.items = append(s.items, it)
			s.byID[it.id] = it
			if content != nil {
				return content(it, x)
			}
		}
		return nil
	})
	if e.db != nil {
		s.active = e.db.active
	}
	return s, n, err
}

func atoi(v string) (int, bool) {
	n := 0
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 9 {
		return 0, false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// state says what an item becomes: "current", "draft", "trash", or ""
// when it is not carried over.
func (it *item) state() string {
	switch it.status {
	case "publish":
		// Security: a post behind a password, a post a plugin shows to
		// some people only, and a type of a plugin that is not meant for
		// everybody must not become public. They arrive as drafts; the
		// password itself is never carried over.
		if it.protected || it.restricted != "" || it.draftType {
			return "draft"
		}
		return "current"
	case "trash":
		return "trash"
	case "inherit", "auto-draft":
		return ""
	}
	// draft, pending, future, private, and every status a plugin added
	return "draft"
}

// carried reports whether the type of an item is content for readers:
// pages, posts and the types of plugins the catalogue names as content.
func (it *item) carried() bool { return it.typ == "page" || it.typ == "post" || it.pluginType }

var sizeSuffix = regexp.MustCompile(`-(\d{1,5}x\d{1,5}|scaled|rotated)$`)

// addressKey makes addresses comparable: the path without the name of
// the site, in lower case, without a slash at the end. ok is false for
// an address of another site.
func (s *site) addressKey(address string) (key string, query url.Values, ok bool) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || len(address) > 2000 {
		return "", nil, false
	}
	if u.Host != "" && !s.hosts[strings.ToLower(u.Host)] {
		return "", nil, false
	}
	if u.Host == "" && (u.Scheme != "" || !strings.HasPrefix(u.Path, "/")) {
		return "", nil, false // mailto:, an anchor, a path relative to the page
	}
	return strings.ToLower(strings.TrimRight(path.Clean("/"+u.Path), "/")), u.Query(), true
}

// pages returns the items of a type, in the order of the site.
func (s *site) ofType(typ string) []*item {
	var out []*item
	for _, it := range s.items {
		if it.typ == typ {
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}
