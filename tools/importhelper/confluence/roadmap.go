package confluence

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/importfile"
)

// The roadmap planner keeps its whole plan (lanes, bars, markers) as
// URL-encoded JSON in the parameter "source". Shown as it is, a reader
// sees nothing of it. The conversion decodes the plan: the marked block
// carries it as data ("plan"), and its content lists lanes, bars and
// markers as text, so that the page still says what the plan said.

type roadmapPlan struct {
	Title    string `json:"title"`
	Timeline struct {
		DisplayOption string `json:"displayOption"`
	} `json:"timeline"`
	Lanes []struct {
		Title string `json:"title"`
		Bars  []struct {
			Title       string  `json:"title"`
			Description string  `json:"description"`
			StartDate   string  `json:"startDate"`
			Duration    float64 `json:"duration"`
		} `json:"bars"`
	} `json:"lanes"`
	Markers []struct {
		Title      string `json:"title"`
		MarkerDate string `json:"markerDate"`
	} `json:"markers"`
}

// maxRoadmapBytes limits the plan the conversion decodes.
const maxRoadmapBytes = 2 << 20

// day returns the day of a date of the plan ("2015-07-30 11:10:05").
func day(v string) string {
	if len(v) >= 10 && dateShape.MatchString(v) {
		return v[:10]
	}
	return ""
}

// roadmap converts a roadmap planner. It reports false when the plan
// cannot be read; the macro then stays a marked block as before.
func (c *converter) roadmap(b *strings.Builder, params map[string]string, inline bool) bool {
	src := params["source"]
	if src == "" || len(src) > maxRoadmapBytes {
		return false
	}
	decoded, err := url.QueryUnescape(strings.ReplaceAll(src, "+", "%2B"))
	if err != nil {
		return false
	}
	var plan roadmapPlan
	var raw map[string]any
	if json.Unmarshal([]byte(decoded), &plan) != nil || json.Unmarshal([]byte(decoded), &raw) != nil || len(plan.Lanes) == 0 {
		return false
	}
	unit := strings.ToLower(plan.Timeline.DisplayOption) // the unit of a duration: month or week
	if !keepShape[kToken].MatchString(unit) {
		unit = ""
	}
	// lines of text: a lane, then its bars; at the end the markers
	type line struct {
		head bool
		text string
	}
	var lines []line
	if t := strings.TrimSpace(plan.Title); t != "" {
		lines = append(lines, line{true, t})
	}
	for _, lane := range plan.Lanes {
		lines = append(lines, line{true, strings.TrimSpace(lane.Title)})
		for _, bar := range lane.Bars {
			text := strings.TrimSpace(bar.Title)
			var facts []string
			if d := day(bar.StartDate); d != "" {
				facts = append(facts, d)
			}
			if bar.Duration > 0 && unit != "" {
				facts = append(facts, strconv.FormatFloat(bar.Duration, 'f', 1, 64)+" "+unit)
			}
			if len(facts) > 0 {
				text += " (" + strings.Join(facts, ", ") + ")"
			}
			if d := strings.TrimSpace(bar.Description); d != "" {
				text += ": " + d
			}
			lines = append(lines, line{false, text})
		}
	}
	for _, m := range plan.Markers {
		text := strings.TrimSpace(m.Title)
		if d := day(m.MarkerDate); d != "" {
			text += " (" + d + ")"
		}
		lines = append(lines, line{false, text})
	}
	var out strings.Builder
	list := false
	for i, l := range lines {
		switch {
		case inline:
			if i > 0 {
				out.WriteString("<br>")
			}
			if l.head {
				out.WriteString("<strong>" + esc(l.text) + "</strong>")
			} else {
				out.WriteString(esc(l.text))
			}
		case l.head:
			if list {
				out.WriteString("</ul>")
				list = false
			}
			out.WriteString("<p><strong>" + esc(l.text) + "</strong></p>")
		default:
			if !list {
				out.WriteString("<ul>")
				list = true
			}
			out.WriteString("<li>" + esc(l.text) + "</li>")
		}
	}
	if list {
		out.WriteString("</ul>")
	}
	rest := map[string]string{}
	for k, v := range params {
		if k != "source" { // the plan holds it, decoded
			rest[k] = v
		}
	}
	c.lose("macro roadmap (kept as " + importfile.BlockMissing + " with the plan as data and as text)")
	c.block(b, importfile.BlockMissing, map[string]any{"source": "macro roadmap", "params": rest, "plan": raw}, out.String(), inline)
	return true
}
