package core_template

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

// Design is a data template: rows of blocks with positions, design values
// and per view (tablet, mobile) changes. It is only data; the page skeleton
// and its CSS are built from it by the same code in the designer and in the
// wiki (web/engine.ts), so what is designed is what is shown.
type Design struct {
	Version int    `json:"version"`
	Tokens  Tokens `json:"tokens"`
	Rows    []Row  `json:"rows"`
	// Page: the layout of an element page in the content (read and edited
	// in this one layout); nil: the default layout of the core with all
	// positions of a page (web/src/core/pageLayout.ts)
	Page    *Page   `json:"page,omitempty"`
	Options Options `json:"options"`
	// CSS: own CSS of the template (only with ui.custom_css; see css.go)
	CSS string `json:"css,omitempty"`
	// Wishes: the default blocks the template wishes for at its positions
	// (blocks without content, empty instances; as template_wishes of a
	// template plugin, see content.TemplateWish)
	Wishes []content.TemplateWish `json:"wishes,omitempty"`
}

// OwnFontRe is the form of an uploaded font in the tokens (own-ID; that it
// exists is checked by the store, which knows the fonts).
var OwnFontRe = regexp.MustCompile(`^own-[1-9][0-9]{0,17}$`)

// OwnFonts returns the ids of the uploaded fonts a design uses.
func (d *Design) OwnFonts() []int64 {
	var out []int64
	for _, f := range []string{d.Tokens.Font, d.Tokens.HeadingFont} {
		if OwnFontRe.MatchString(f) {
			if n, err := strconv.ParseInt(f[4:], 10, 64); err == nil && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// Palette are the colors of a template in one scheme (light or dark).
type Palette struct {
	Bg       string `json:"bg"`
	BgSubtle string `json:"bg_subtle"`
	Text     string `json:"text"`
	// Heading: the colour of the headings in the content (a design saved
	// before there was one gets its text colour, see normalize)
	Heading    string `json:"heading"`
	TextMuted  string `json:"text_muted"`
	Border     string `json:"border"`
	Primary    string `json:"primary"`
	OnPrimary  string `json:"on_primary"`
	Link       string `json:"link"`
	Focus      string `json:"focus"`
	HeaderBg   string `json:"header_bg"`
	HeaderText string `json:"header_text"`
	FooterBg   string `json:"footer_bg"`
	FooterText string `json:"footer_text"`
}

// Tokens are the design values (CSS custom properties of the template).
type Tokens struct {
	// the light colors (always)
	Palette
	// Dark: the colors of the dark scheme; nil: the template has light
	// colors only, and the choice of a scheme does not apply to it
	Dark *Palette `json:"dark,omitempty"`
	// Font and HeadingFont: one of limits.fonts (only fonts of the wiki itself)
	Font        string `json:"font"`
	HeadingFont string `json:"heading_font"`
	// Scale: the size of the text in percent
	Scale int `json:"scale"`
	// Radius: rounded corners in px
	Radius int `json:"radius"`
	// ContentWidth: the width of rows with width "content", in rem
	ContentWidth int `json:"content_width"`
	// Logo: a picture of the wiki (/api/v1/files/…), empty: the logo of
	// Enterprise Wiki (like the templates of code)
	Logo string `json:"logo"`
	// Headings: the size of the headings in the content, one of
	// limits.headings ("normal" like the wiki, "large" like the website)
	Headings string `json:"headings"`
	// HeadingStyle: how the headings of the second level in the content
	// look, one of limits.heading_styles: plain (as they are), underline (a
	// line in the colour of the headings below them) or bar (a bar in the
	// main colour, the text in its colour; the pair is checked)
	HeadingStyle string `json:"heading_style"`
}

// Row is a row of the page with blocks side by side.
type Row struct {
	ID string `json:"id"`
	// Role: banner (the header of the page), contentinfo (the footer) or
	// none; adjacent rows of the same role form one landmark
	Role string `json:"role"`
	// Width: "full" (the whole window) or "content" (limited to ContentWidth)
	Width string `json:"width"`
	// Background: page, subtle, header, footer or primary (colors of the
	// tokens; primary: the main colour with the text in its colour, e.g. a
	// bar for the menu below the header)
	Background string `json:"background"`
	// Lines: lines across the row at its top and/or bottom edge, in the
	// colour of the borders (of the text on header, footer and primary)
	Lines  []string `json:"lines,omitempty"`
	Blocks []Block  `json:"blocks"`
	// Desktop: only the drawer (blocks behind a button, a menu as "burger"
	// also on the desktop); what is in it is behind a button in every view
	Desktop *View `json:"desktop,omitempty"`
	// Tablet and Mobile change the row for these views; nil: automatic
	Tablet *View `json:"tablet,omitempty"`
	Mobile *View `json:"mobile,omitempty"`
	// CollapseMobile: on the phone each block of this footer row opens and
	// closes under its name (footer rows only; every block needs a label)
	CollapseMobile bool `json:"collapse_mobile,omitempty"`
}

// Block is an area of a row.
type Block struct {
	ID string `json:"id"`
	// Kind: content (the content of the page, exactly once), area (with
	// positions) or brand (logo and name of the wiki, linked to the start)
	Kind string `json:"kind"`
	// Role for screen readers: navigation, complementary, region or none
	// (the content is always main; header and footer are roles of rows)
	Role string `json:"role"`
	// Label names the block for screen readers, per language
	Label map[string]string `json:"label,omitempty"`
	// Width in rem; 0 takes the rest of the row
	Width int `json:"width"`
	// Fit: as wide as its content (at least the minimum of its kind; it
	// may get narrower down to it when the row is full); Width must be 0
	Fit bool `json:"fit,omitempty"`
	// Positions offered in the block (in order); for the content those
	// before the content of the page
	Positions []string `json:"positions"`
	// After: positions after the content of the page (content only)
	After []string `json:"after,omitempty"`
	// Layout of the positions inside: row (side by side) or column
	Layout string `json:"layout"`
	// Align of the positions inside: start, center, end or between
	Align string `json:"align"`
	// Sticky: a side column stays in view while the page scrolls (desktop;
	// scrolls in itself when higher than the window); complementary only
	Sticky bool `json:"sticky,omitempty"`
	// Collapsible: a side column can be hidden with a button; the choice is
	// kept in the browser (desktop); complementary only
	Collapsible bool `json:"collapsible,omitempty"`
	// Height: the lowest height in rem (0: as high as its content; it
	// always grows with its content, so nothing is cut off)
	Height int `json:"height,omitempty"`
	// Lines: lines at the edges of the area (top, bottom, start, end), in
	// the colour of the borders of its row
	Lines []string `json:"lines,omitempty"`
}

// Page is the layout of an element page inside the content: rows of areas
// with the positions of the page (decision of the project owner,
// 29.11.2026: the content area is designed like the frame). Every position
// of a page is in at most one area; the required ones are always there.
type Page struct {
	Rows []PageRow `json:"rows"`
}

// PageRow is a row of areas side by side; what has no room goes to the
// next line (in every view, so nothing scrolls to the side).
type PageRow struct {
	ID     string      `json:"id"`
	Blocks []PageBlock `json:"blocks"`
}

// PageBlock is an area of a page.
type PageBlock struct {
	ID string `json:"id"`
	// Positions of the page (one of limits.page_positions each), in order
	Positions []string `json:"positions"`
	// Width in rem; 0 takes the rest of the row
	Width int `json:"width"`
	// Fit: as wide as its content; Width must be 0
	Fit bool `json:"fit,omitempty"`
	// Height: the lowest height in rem while it shows something (0: as high
	// as its content); it grows with its content
	Height int `json:"height,omitempty"`
	// Layout of the positions inside: row (side by side) or column
	Layout string `json:"layout"`
	// Align of the positions inside: start, center, end or between
	Align string `json:"align"`
}

// View changes a row for a view.
type View struct {
	// Stack: the blocks one below the other
	Stack bool `json:"stack"`
	// Hidden: blocks not shown in this view
	Hidden []string `json:"hidden,omitempty"`
	// Drawer: blocks behind a button that opens them (menu, side column)
	Drawer []string `json:"drawer,omitempty"`
	// Widths: the width of blocks in this view in rem (0: the rest of the
	// row); blocks not named keep their width
	Widths map[string]int `json:"widths,omitempty"`
}

// Options of the whole template.
type Options struct {
	// BackToTop: a button "to the top" at long pages
	BackToTop bool `json:"back_to_top"`
	// StickyHeader: the header (rows of the role banner) stays at the top
	StickyHeader bool `json:"sticky_header"`
	// HeaderShrink: the sticky header gets lower once the page is scrolled
	HeaderShrink bool `json:"header_shrink,omitempty"`
	// HeaderHide: the sticky header goes away while scrolling down and comes
	// back when scrolling up or when the keyboard focus is in it
	HeaderHide bool `json:"header_hide,omitempty"`
	// HeaderOverlay: on pages that begin with a hero banner right below the
	// header, the header lies on the banner, without its background and in
	// the color of the banner's text (the contrast the banner checked); it
	// gets its background back when a drawer of it opens or – sticky – when
	// the banner is scrolled away
	HeaderOverlay bool `json:"header_overlay,omitempty"`
	// PrintPlain: printing shows only the content (no header, footer, side
	// columns, drawer buttons)
	PrintPlain bool `json:"print_plain,omitempty"`
	// Boxed: the whole page (header, content, footer) is a box of the
	// content width in the middle of the window ("boxed" layout); without
	// it the rows span the window ("stretched")
	Boxed bool `json:"boxed,omitempty"`
	// ColorScheme: the scheme shown when the person has not chosen one
	// (system, light or dark; empty: system); only with dark colors
	ColorScheme string `json:"color_scheme,omitempty"`
}

// Scheme is the default scheme of the template for the wiki ("" = light
// colors only, see coreplugin.Manifest.ColorScheme).
func (d *Design) Scheme() string {
	if d.Tokens.Dark == nil {
		return ""
	}
	if d.Options.ColorScheme == "" {
		return "system"
	}
	return d.Options.ColorScheme
}

// Limits are the limits of data templates (limits.json, the same file the
// designer reads).
type Limits struct {
	RemPx int `json:"rem_px"`
	Views map[string]struct {
		MinPx         int `json:"min_px"`
		ContentMinRem int `json:"content_min_rem"`
	} `json:"views"`
	GapRem               float64        `json:"gap_rem"`
	PaddingRem           float64        `json:"padding_rem"`
	BlockMinRem          map[string]int `json:"block_min_rem"`
	BlockMaxRem          int            `json:"block_max_rem"`
	PositionMinRem       float64        `json:"position_min_rem"`
	PositionGapRem       float64        `json:"position_gap_rem"`
	StickyMaxVh          int            `json:"sticky_max_vh"`
	MaxRows              int            `json:"max_rows"`
	MaxBlocksPerRow      int            `json:"max_blocks_per_row"`
	MaxBlocks            int            `json:"max_blocks"`
	MaxPositionsPerBlock int            `json:"max_positions_per_block"`
	MaxPositions         int            `json:"max_positions"`
	LabelMax             int            `json:"label_max"`
	NameMax              int            `json:"name_max"`
	ScalePercent         [2]int         `json:"scale_percent"`
	RadiusPx             [2]int         `json:"radius_px"`
	ContentWidthRem      [2]int         `json:"content_width_rem"`
	ContrastText         float64        `json:"contrast_text"`
	ContrastUI           float64        `json:"contrast_ui"`
	ContrastPairs        []ContrastPair `json:"contrast_pairs"`
	Fonts                []string       `json:"fonts"`
	Headings             []string       `json:"headings"`
	HeadingStyles        []string       `json:"heading_styles"`
	PagePositions        []string       `json:"page_positions"`
	MaxPageRows          int            `json:"max_page_rows"`
	PageBlockMinRem      int            `json:"page_block_min_rem"`
	PageContentMinRem    int            `json:"page_content_min_rem"`
	HeightRem            [2]int         `json:"height_rem"`
	MaxBytes             int            `json:"max_bytes"`
	CSS                  struct {
		MaxBytes  int         `json:"max_bytes"`
		Forbidden [][2]string `json:"forbidden"`
		URL       string      `json:"url"`
	} `json:"css"`
}

//go:embed limits.json
var limitsJSON []byte

// limits are the parsed limits (the file is part of the program).
var limits = func() Limits {
	var l Limits
	if err := json.Unmarshal(limitsJSON, &l); err != nil {
		panic("core_template: limits.json: " + err.Error())
	}
	return l
}()

var (
	idRe    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	posRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	colorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	logoRe  = regexp.MustCompile(`^/api/v1/files/[A-Za-z0-9._-]{1,128}$`)
	langRe  = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)
)

// reservedPositions start the positions the pages create themselves.
var reservedPositions = []string{"element-", "category-", "dashboard-"}

var (
	roles       = []string{"navigation", "complementary", "region", "none"}
	rowRoles    = []string{"banner", "contentinfo", "none"}
	kinds       = []string{"content", "area", "brand"}
	widths      = []string{"full", "content"}
	backgrounds = []string{"page", "subtle", "header", "footer", "primary"}
	rowLines    = []string{"top", "bottom"}
	blockLines  = []string{"top", "bottom", "start", "end"}
	layouts     = []string{"row", "column"}
	aligns      = []string{"start", "center", "end", "between"}
)

// Problem is a reason a design cannot be saved: where and why, in words a
// person understands (the designer shows the same).
type Problem struct {
	Where string `json:"where"`
	Text  string `json:"text"`
}

func (p Problem) Error() string { return p.Where + ": " + p.Text }

// ParseDesign reads and checks a design (unknown fields are refused, so a
// typo is never silently ignored).
func ParseDesign(raw []byte) (*Design, error) {
	if len(raw) > limits.MaxBytes {
		return nil, apperr.BadRequest("a template has at most %d bytes", limits.MaxBytes)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var d Design
	if err := dec.Decode(&d); err != nil {
		return nil, apperr.BadRequest("the template is no valid JSON of a template: %v", err)
	}
	if dec.More() {
		return nil, apperr.BadRequest("the template is no valid JSON of a template: more than one value")
	}
	d.normalize()
	if err := d.Check(); err != nil {
		return nil, err
	}
	return &d, nil
}

// normalize gives a design the values that came after it was saved: the
// colour of headings is its text colour, the headings have their normal
// size and style. So every design stored before keeps its look and stays
// valid.
func (d *Design) normalize() {
	for _, p := range []*Palette{&d.Tokens.Palette, d.Tokens.Dark} {
		if p != nil && p.Heading == "" {
			p.Heading = p.Text
		}
	}
	if d.Tokens.Headings == "" {
		d.Tokens.Headings = limits.Headings[0]
	}
	if d.Tokens.HeadingStyle == "" {
		d.Tokens.HeadingStyle = limits.HeadingStyles[0]
	}
}

// Positions are all positions the template brings: those of its areas
// and those of the element page (without a layout of its own: all of them,
// as the default layout of the core has them).
func (d *Design) Positions() []string {
	var out []string
	for _, r := range d.Rows {
		for _, b := range r.Blocks {
			out = append(out, b.Positions...)
			out = append(out, b.After...)
		}
	}
	if d.Page == nil {
		return append(out, limits.PagePositions...)
	}
	for _, r := range d.Page.Rows {
		for _, b := range r.Blocks {
			out = append(out, b.Positions...)
		}
	}
	return out
}

// Check checks a design against the limits; the first problem is returned
// as a bad request with where and why.
func (d *Design) Check() error {
	if ps := d.Problems(); len(ps) > 0 {
		return apperr.BadRequest("%s", ps[0].Error())
	}
	return nil
}

// Problems lists all problems of a design (empty: it can be saved).
func (d *Design) Problems() []Problem {
	var out []Problem
	add := func(where, format string, args ...any) {
		out = append(out, Problem{where, fmt.Sprintf(format, args...)})
	}
	if d.Version != 1 {
		add("version", "must be 1")
	}
	d.Tokens.problems(add)
	cssProblems(d.CSS, add)
	if d.Options.ColorScheme != "" {
		if d.Tokens.Dark == nil {
			add("options.color_scheme", "only with dark colors (tokens.dark)")
		} else if !slices.Contains(coreplugin.ColorSchemes, d.Options.ColorScheme) {
			add("options.color_scheme", "one of system, light, dark")
		}
	}
	if (d.Options.HeaderShrink || d.Options.HeaderHide) && !d.Options.StickyHeader {
		add("options", "a header that gets lower or goes away while scrolling must be sticky (sticky_header)")
	}
	if len(d.Rows) == 0 || len(d.Rows) > limits.MaxRows {
		add("rows", "1 to %d rows", limits.MaxRows)
	}
	d.Page.problems(add)
	ids := map[string]bool{}
	positions := map[string]bool{}
	nBlocks, contents, others := 0, 0, 0
	contentRow := -1
	roleCount := map[string]int{}
	roleLabels := map[string][]map[string]string{}
	for ri, r := range d.Rows {
		where := fmt.Sprintf("row %d", ri+1)
		if !idRe.MatchString(r.ID) {
			add(where, "the id %q must be lowercase letters, digits and dashes, starting with a letter", r.ID)
		} else if ids[r.ID] {
			add(where, "the id %q is used twice", r.ID)
		}
		ids[r.ID] = true
		if !slices.Contains(rowRoles, r.Role) {
			add(where, "role: one of %v", rowRoles)
		}
		if !slices.Contains(widths, r.Width) {
			add(where, "width: one of %v", widths)
		}
		if !slices.Contains(backgrounds, r.Background) {
			add(where, "background: one of %v", backgrounds)
		}
		linesProblems(where, r.Lines, rowLines, add)
		if r.CollapseMobile && r.Role != "contentinfo" {
			add(where, "only a footer row (role contentinfo) opens and closes on the phone")
		}
		if len(r.Blocks) == 0 || len(r.Blocks) > limits.MaxBlocksPerRow {
			add(where, "1 to %d areas side by side", limits.MaxBlocksPerRow)
		}
		nBlocks += len(r.Blocks)
		for bi, b := range r.Blocks {
			bw := fmt.Sprintf("%s, area %d", where, bi+1)
			if !idRe.MatchString(b.ID) {
				add(bw, "the id %q must be lowercase letters, digits and dashes, starting with a letter", b.ID)
			} else if ids[b.ID] {
				add(bw, "the id %q is used twice", b.ID)
			}
			ids[b.ID] = true
			if !slices.Contains(kinds, b.Kind) {
				add(bw, "kind: one of %v", kinds)
				continue
			}
			if b.Kind == "content" {
				contents++
				contentRow = ri
				if b.Width != 0 || b.Fit {
					add(bw, "the content takes the rest of the row (width 0)")
				}
			} else {
				others++
				if !slices.Contains(roles, b.Role) {
					add(bw, "role: one of %v", roles)
				}
				roleCount[b.Role]++
				roleLabels[b.Role] = append(roleLabels[b.Role], b.Label)
				min := limits.BlockMinRem[b.Kind]
				if b.Fit && b.Width != 0 {
					add(bw, "an area as wide as its content has no width of its own (width 0)")
				}
				if b.Width != 0 && (b.Width < min || b.Width > limits.BlockMaxRem) {
					add(bw, "the width is %d to %d rem (or 0: the rest of the row)", min, limits.BlockMaxRem)
				} else if need := positionsRoom(b); b.Width != 0 && need > float64(b.Width) {
					add(bw, "its %d positions side by side need %.1f rem, the area is %d rem wide; make it wider or put the positions one below the other (layout column)", len(b.Positions), need, b.Width)
				}
				if len(b.After) > 0 {
					add(bw, "only the content has positions after it")
				}
			}
			heightProblems(bw, b.Height, add)
			linesProblems(bw, b.Lines, blockLines, add)
			if (b.Sticky || b.Collapsible) && (b.Kind == "content" || b.Role != "complementary") {
				add(bw, "only a side column (role complementary) can be sticky or collapsible")
			}
			if (b.Sticky || b.Collapsible) && r.Desktop != nil && slices.Contains(r.Desktop.Drawer, b.ID) {
				add(bw, "a side column behind a button on the desktop (drawer) cannot also be sticky or collapsible")
			}
			if r.CollapseMobile && len(b.Label) == 0 {
				add(bw, "a footer that opens and closes on the phone needs a name for every area (label)")
			}
			if !slices.Contains(layouts, b.Layout) {
				add(bw, "layout: one of %v", layouts)
			}
			if !slices.Contains(aligns, b.Align) {
				add(bw, "align: one of %v", aligns)
			}
			for l, v := range b.Label {
				if !langRe.MatchString(l) || strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > limits.LabelMax || strings.ContainsAny(v, "<>") {
					add(bw, "a label is plain text of 1 to %d characters per language", limits.LabelMax)
				}
			}
			all := append(slices.Clone(b.Positions), b.After...)
			if len(all) > limits.MaxPositionsPerBlock {
				add(bw, "at most %d positions in an area", limits.MaxPositionsPerBlock)
			}
			for _, p := range all {
				switch {
				case !posRe.MatchString(p):
					add(bw, "the position %q must be lowercase letters, digits and dashes, starting with a letter", p)
				case slices.ContainsFunc(reservedPositions, func(x string) bool { return strings.HasPrefix(p, x) }):
					add(bw, "the position %q belongs to the pages themselves (%v)", p, reservedPositions)
				case positions[p]:
					add(bw, "the position %q is used twice", p)
				}
				positions[p] = true
			}
		}
		d.fitProblems(ri, r, add)
	}
	if nBlocks > limits.MaxBlocks {
		add("rows", "at most %d areas in all", limits.MaxBlocks)
	}
	if len(positions) > limits.MaxPositions {
		add("rows", "at most %d positions in all", limits.MaxPositions)
	}
	if contents != 1 {
		add("rows", "exactly one area is the content of the page (%d now)", contents)
	}
	if others == 0 {
		add("rows", "besides the content at least one more area is needed (for the user menu and signing in)")
	}
	// header and footer: adjacent rows (one landmark each), the header
	// above the content, the footer below it; the content is in neither
	for _, role := range []string{"banner", "contentinfo"} {
		first, last, n := -1, -1, 0
		for ri, r := range d.Rows {
			if r.Role == role {
				if first < 0 {
					first = ri
				}
				last = ri
				n++
			}
		}
		name := map[string]string{"banner": "header", "contentinfo": "footer"}[role]
		switch {
		case n == 0:
		case last-first+1 != n:
			add("rows", "the rows of the %s must follow each other (they form one %s)", name, name)
		case contentRow >= 0 && first <= contentRow && contentRow <= last:
			add("rows", "the content cannot be in the %s", name)
		case role == "banner" && contentRow >= 0 && first > contentRow:
			add("rows", "the header must be above the content")
		case role == "contentinfo" && contentRow >= 0 && last < contentRow:
			add("rows", "the footer must be below the content")
		}
	}
	if d.Options.StickyHeader && !slices.ContainsFunc(d.Rows, func(r Row) bool { return r.Role == "banner" }) {
		add("options.sticky_header", "there is no header (a row with the role banner) to stay at the top")
	}
	if d.Options.HeaderOverlay && !slices.ContainsFunc(d.Rows, func(r Row) bool { return r.Role == "banner" }) {
		add("options.header_overlay", "there is no header (a row with the role banner) to lie on the hero banner")
	}
	// landmarks: several of a role need different labels, a region always
	// one (WCAG 1.3.1, 2.4.1)
	for role, labels := range roleLabels {
		if role == "none" {
			continue
		}
		if role == "region" || len(labels) > 1 {
			seen := map[string]bool{}
			for _, l := range labels {
				name := fmt.Sprint(l)
				if len(l) == 0 {
					add("rows", "every area with the role %s needs a label (it is named for screen readers)", role)
					break
				}
				if seen[name] {
					add("rows", "the areas with the role %s need different labels", role)
					break
				}
				seen[name] = true
			}
		}
	}
	// the default blocks it wishes for: at its own positions, no content
	if err := content.CheckTemplateWishes(ID, d.Positions(), d.Wishes); err != nil {
		add("wishes", "%s", err.Error())
	}
	return out
}

// linesProblems checks the edges with a line: each one of allowed, at most once.
func linesProblems(where string, lines, allowed []string, add func(where, format string, args ...any)) {
	seen := map[string]bool{}
	for _, l := range lines {
		if !slices.Contains(allowed, l) || seen[l] {
			add(where, "lines: each of %v at most once", allowed)
			return
		}
		seen[l] = true
	}
}

// heightProblems checks the lowest height of an area (0: none).
func heightProblems(where string, h int, add func(where, format string, args ...any)) {
	if h != 0 && (h < limits.HeightRem[0] || h > limits.HeightRem[1]) {
		add(where, "the height is %d to %d rem (or 0: as high as its content)", limits.HeightRem[0], limits.HeightRem[1])
	}
}

// problems checks the layout of an element page: rows of areas, every
// position of a page at most once, the required ones always (so nothing
// of the editing can get lost), widths and heights within the limits.
// Without a layout (nil) the default of the core applies.
func (p *Page) problems(add func(where, format string, args ...any)) {
	if p == nil {
		return
	}
	if len(p.Rows) == 0 || len(p.Rows) > limits.MaxPageRows {
		add("page", "1 to %d rows", limits.MaxPageRows)
	}
	// rows and areas each have ids of their own (a row and its only area
	// may have the same)
	rowIDs, ids := map[string]bool{}, map[string]bool{}
	seen := map[string]bool{}
	for ri, r := range p.Rows {
		where := fmt.Sprintf("page, row %d", ri+1)
		if !idRe.MatchString(r.ID) {
			add(where, "the id %q must be lowercase letters, digits and dashes, starting with a letter", r.ID)
		} else if rowIDs[r.ID] {
			add(where, "the id %q is used twice", r.ID)
		}
		rowIDs[r.ID] = true
		if len(r.Blocks) == 0 || len(r.Blocks) > limits.MaxBlocksPerRow {
			add(where, "1 to %d areas side by side", limits.MaxBlocksPerRow)
		}
		for bi, b := range r.Blocks {
			bw := fmt.Sprintf("%s, area %d", where, bi+1)
			if !idRe.MatchString(b.ID) {
				add(bw, "the id %q must be lowercase letters, digits and dashes, starting with a letter", b.ID)
			} else if ids[b.ID] {
				add(bw, "the id %q is used twice", b.ID)
			}
			ids[b.ID] = true
			if len(b.Positions) == 0 {
				add(bw, "an area has at least one position")
			}
			for _, pos := range b.Positions {
				switch {
				case !slices.Contains(limits.PagePositions, pos):
					add(bw, "%q is no position of a page (%v)", pos, limits.PagePositions)
				case seen[pos]:
					add(bw, "the position %q is used twice", pos)
				}
				seen[pos] = true
			}
			if b.Fit && b.Width != 0 {
				add(bw, "an area as wide as its content has no width of its own (width 0)")
			}
			if b.Width != 0 && (b.Width < limits.PageBlockMinRem || b.Width > limits.BlockMaxRem) {
				add(bw, "the width is %d to %d rem (or 0: the rest of the row)", limits.PageBlockMinRem, limits.BlockMaxRem)
			}
			heightProblems(bw, b.Height, add)
			if !slices.Contains(layouts, b.Layout) {
				add(bw, "layout: one of %v", layouts)
			}
			if !slices.Contains(aligns, b.Align) {
				add(bw, "align: one of %v", aligns)
			}
		}
	}
	for _, pos := range coreplugin.RequiredPagePositions {
		if !seen[pos] {
			add("page", "every template brings %v (%q is missing)", coreplugin.RequiredPagePositions, pos)
		}
	}
}

// fitProblems checks that the blocks of a row have room side by side: on
// the desktop always, on tablet and mobile when the view keeps them side by
// side; hidden and drawer blocks of the view must exist in the row.
func (d *Design) fitProblems(ri int, r Row, add func(where, format string, args ...any)) {
	where := fmt.Sprintf("row %d", ri+1)
	ids := map[string]Block{}
	for _, b := range r.Blocks {
		ids[b.ID] = b
	}
	if r.Desktop != nil && (r.Desktop.Stack || len(r.Desktop.Hidden) > 0 || len(r.Desktop.Widths) > 0) {
		add(where, "desktop: only areas behind a button can be chosen; the layout of the desktop is the row itself")
	}
	if need, room := d.needRoom(r, "desktop", r.Desktop), d.room(r, "desktop"); need > room {
		add(where, "the blocks need %.0f rem side by side, the desktop has %.0f rem here; make blocks narrower or move one to another row", need, room)
	}
	for _, v := range []struct {
		name string
		view *View
	}{{"desktop", r.Desktop}, {"tablet", r.Tablet}, {"mobile", r.Mobile}} {
		if v.view == nil {
			continue
		}
		for _, id := range append(slices.Clone(v.view.Hidden), v.view.Drawer...) {
			b, ok := ids[id]
			switch {
			case !ok:
				add(where, "%s: there is no block %q in this row", v.name, id)
			case b.Kind == "content":
				add(where, "%s: the content cannot be hidden or put in a drawer", v.name)
			}
		}
		for _, id := range v.view.Drawer {
			if b, ok := ids[id]; ok && b.Kind == "brand" {
				add(where, "%s: the logo cannot be put in a drawer", v.name)
			}
		}
		for id, w := range v.view.Widths {
			b, ok := ids[id]
			min := limits.BlockMinRem[b.Kind]
			switch {
			case !ok:
				add(where, "%s: there is no block %q in this row", v.name, id)
			case b.Kind == "content" && w != 0:
				add(where, "%s: the content takes the rest of the row (width 0)", v.name)
			case w != 0 && (w < min || w > limits.BlockMaxRem):
				add(where, "%s: the width of %q is %d to %d rem (or 0: the rest of the row)", v.name, id, min, limits.BlockMaxRem)
			case w != 0 && positionsRoom(b) > float64(w):
				add(where, "%s: the %d positions of %q side by side need %.1f rem, it is %d rem wide; make it wider or put the positions one below the other", v.name, len(b.Positions), id, positionsRoom(b), w)
			}
		}
		if !v.view.Stack && v.name != "desktop" {
			if need, room := d.needRoom(r, v.name, withDesktopDrawer(r, v.view)), d.room(r, v.name); need > room {
				add(where, "%s: the blocks need %.0f rem side by side, but there are only %.0f rem; let them go one below the other", v.name, need, room)
			}
		}
	}
}

// positionsRoom is the width (rem) the positions of a block need side by
// side (layout row): each at least position_min_rem, with the gap between
// them. A block one below the other (layout column) needs no more than one.
func positionsRoom(b Block) float64 {
	n := len(b.Positions)
	if b.Layout != "row" || n < 2 {
		return 0
	}
	return float64(n)*limits.PositionMinRem + float64(n-1)*limits.PositionGapRem
}

// minWidth is the narrowest a block without a width of its own can be: the
// minimum of its kind, or more when its positions stand side by side.
func minWidth(b Block) float64 {
	return max(float64(limits.BlockMinRem[b.Kind]), positionsRoom(b))
}

// withDesktopDrawer adds the drawer of the desktop to a view: what is behind
// a button on the desktop is behind one in every view.
func withDesktopDrawer(r Row, v *View) *View {
	if r.Desktop == nil || len(r.Desktop.Drawer) == 0 {
		return v
	}
	x := View{}
	if v != nil {
		x = *v
	}
	x.Drawer = slices.Clone(x.Drawer)
	for _, id := range r.Desktop.Drawer {
		if !slices.Contains(x.Drawer, id) {
			x.Drawer = append(x.Drawer, id)
		}
	}
	return &x
}

// needRoom is the width the blocks of a row need side by side in a view.
func (d *Design) needRoom(r Row, view string, v *View) float64 {
	sum, n := 0.0, 0
	for _, b := range r.Blocks {
		if v != nil && (slices.Contains(v.Hidden, b.ID) || slices.Contains(v.Drawer, b.ID)) {
			continue
		}
		n++
		w := b.Width
		if v != nil {
			if x, ok := v.Widths[b.ID]; ok {
				w = x
			}
		}
		if b.Kind == "content" {
			sum += float64(limits.Views[view].ContentMinRem)
		} else if w > 0 {
			sum += float64(w)
		} else {
			sum += minWidth(b)
		}
	}
	if n > 1 {
		sum += limits.GapRem * float64(n-1)
	}
	return sum
}

// room is the width a row has in the narrowest window of a view.
func (d *Design) room(r Row, view string) float64 {
	w := float64(limits.Views[view].MinPx) / float64(limits.RemPx)
	if (r.Width == "content" || d.Options.Boxed) && float64(d.Tokens.ContentWidth) < w {
		w = float64(d.Tokens.ContentWidth)
	}
	return w - 2*limits.PaddingRem
}

// problems checks the colors of a palette and the contrast of every pair
// (where: "tokens." or "tokens.dark.").
func (p *Palette) problems(where string, add func(where, format string, args ...any)) {
	colors := map[string]string{"bg": p.Bg, "bg_subtle": p.BgSubtle, "text": p.Text, "heading": p.Heading, "text_muted": p.TextMuted, "border": p.Border, "primary": p.Primary,
		"on_primary": p.OnPrimary, "link": p.Link, "focus": p.Focus, "header_bg": p.HeaderBg, "header_text": p.HeaderText, "footer_bg": p.FooterBg, "footer_text": p.FooterText}
	ok := true
	for _, k := range []string{"bg", "bg_subtle", "text", "heading", "text_muted", "border", "primary", "on_primary", "link", "focus", "header_bg", "header_text", "footer_bg", "footer_text"} {
		if !colorRe.MatchString(colors[k]) {
			add(where+k, "a color as #rrggbb (lowercase)")
			ok = false
		}
	}
	if ok {
		for _, pair := range ContrastPairs {
			if c := Contrast(colors[pair.Fore], colors[pair.Back]); c < pair.Min() {
				add(where+pair.Fore, "%s on %s has a contrast of %.2f:1, at least %.1f:1 is needed (WCAG %s)", pair.Fore, pair.Back, c, pair.Min(), pair.Rule)
			}
		}
	}
}

func (t *Tokens) problems(add func(where, format string, args ...any)) {
	t.Palette.problems("tokens.", add)
	if t.Dark != nil {
		t.Dark.problems("tokens.dark.", add)
	}
	if !slices.Contains(limits.Fonts, t.Font) && !OwnFontRe.MatchString(t.Font) {
		add("tokens.font", "one of %v or an uploaded font (own-ID)", limits.Fonts)
	}
	if !slices.Contains(limits.Fonts, t.HeadingFont) && !OwnFontRe.MatchString(t.HeadingFont) {
		add("tokens.heading_font", "one of %v or an uploaded font (own-ID)", limits.Fonts)
	}
	if t.Scale < limits.ScalePercent[0] || t.Scale > limits.ScalePercent[1] {
		add("tokens.scale", "%d to %d percent", limits.ScalePercent[0], limits.ScalePercent[1])
	}
	if t.Radius < limits.RadiusPx[0] || t.Radius > limits.RadiusPx[1] {
		add("tokens.radius", "%d to %d px", limits.RadiusPx[0], limits.RadiusPx[1])
	}
	if t.ContentWidth < limits.ContentWidthRem[0] || t.ContentWidth > limits.ContentWidthRem[1] {
		add("tokens.content_width", "%d to %d rem", limits.ContentWidthRem[0], limits.ContentWidthRem[1])
	}
	if !slices.Contains(limits.Headings, t.Headings) {
		add("tokens.headings", "one of %v", limits.Headings)
	}
	if !slices.Contains(limits.HeadingStyles, t.HeadingStyle) {
		add("tokens.heading_style", "one of %v", limits.HeadingStyles)
	}
	if t.Logo != "" && !logoRe.MatchString(t.Logo) {
		add("tokens.logo", "a picture of the wiki (/api/v1/files/…) or empty")
	}
}

// ContrastPair is a pair of colors whose contrast is checked.
type ContrastPair struct {
	Fore string `json:"fore"`
	Back string `json:"back"`
	// UI: a control or border (3:1, WCAG 1.4.11), else text (4.5:1, WCAG 1.4.3)
	UI   bool   `json:"ui"`
	Rule string `json:"rule"`
}

// Min is the contrast the pair needs.
func (p ContrastPair) Min() float64 {
	if p.UI {
		return limits.ContrastUI
	}
	return limits.ContrastText
}

// ContrastPairs are all pairs of the tokens that are shown together (from
// limits.json, so the designer checks the same pairs).
var ContrastPairs = limits.ContrastPairs

// Contrast is the contrast ratio of two colors #rrggbb (WCAG 2.2).
func Contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(hex string) float64 {
	var r, g, b int
	if _, err := fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return 0
	}
	ch := func(v int) float64 {
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(r) + 0.7152*ch(g) + 0.0722*ch(b)
}
