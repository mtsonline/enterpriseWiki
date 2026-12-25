package wordpress

import (
	"strings"
	"testing"
)

// Widgets of collections for the page builder that the mapping does not
// name: the texts readers saw stay in the page; a widget that is a form or
// shows something to members only, and a setting that names a recipient,
// never do. The whole widget stays in a block only editors see.
func TestTextsOfAddonWidgetsStayForReaders(t *testing.T) {
	w := func(id, typ, settings string) string {
		return `{"id":"` + id + `","elType":"widget","widgetType":"` + typ + `","settings":` + settings + `,"elements":[]}`
	}
	layout := `[{"id":"a1","elType":"container","settings":[],"elements":[` + strings.Join([]string{
		w("c1", "eael-info-box", `{"eael_infobox_title":"Opening hours","eael_infobox_text":"<p>Monday to <strong>Friday</strong></p>","infobox_button_text":"Read more","infobox_button_link_url":{"url":"https://old.example.org/hours/"},"eael_infobox_title_color":"#ff0000","eael_infobox_img_type":"img-on-top"}`),
		w("c2", "eael-adv-accordion", `{"eael_adv_accordion_tab":[{"_id":"x1","eael_adv_accordion_tab_title":"First question","eael_adv_accordion_tab_content":"<p>First answer</p>"},{"_id":"x2","eael_adv_accordion_tab_title":"Second question","eael_adv_accordion_tab_content":"<p>Second answer</p>"}]}`),
		w("c3", "elementskit-heading", `{"ekit_heading_title":"Our team","ekit_heading_sub_title":"People you meet","ekit_heading_title_tag":"h2"}`),
		w("c4", "eael-protected-content", `{"eael_protected_content":"<p>SECRET for members</p>","title":"SECRET members title"}`),
		w("c5", "eael-contact-form-7", `{"form_title":"SECRET form title","description":"SECRET form text"}`),
		w("c6", "ha-card", `{"title":"A card","description":"Card text","notify_email":"SECRETRECIPIENT@example.org","button_link":{"url":"https://partner.example.org/"}}`),
		w("c7", "acme-thing", `{"title":"SECRET unknown collection"}`),
	}, ",") + `]}]`
	_, lines := buildWXR(t, wxrItem("10", "page", "publish", "0", "Built", "built", "plain copy", meta("_elementor_edit_mode", "builder")+meta("_elementor_data", layout)))
	var got string
	for _, l := range ofKind(lines, "revision") {
		if l.Element == "e-10" {
			got = l.Body.Source
		}
	}
	// what readers see: the text outside the blocks only editors see
	visible := got
	for {
		i := strings.Index(visible, ":import-missing{")
		if i < 0 {
			break
		}
		j := strings.Index(visible[i:], "\n")
		if j < 0 {
			visible = visible[:i]
			break
		}
		visible = visible[:i] + visible[i+j:]
	}
	for _, want := range []string{"### Opening hours", "Monday to **Friday**", "Read more", "#### First question", "First answer", "#### Second question", "### Our team", "*People you meet*", "### A card", "Card text"} {
		if !strings.Contains(visible, want) {
			t.Errorf("readers lose %q", want)
		}
	}
	for _, never := range []string{"SECRET", "#ff0000", "img-on-top", "old.example.org/hours"} {
		if strings.Contains(visible, never) {
			t.Errorf("readers see %q", never)
		}
	}
	if t.Failed() {
		t.Log(got)
	}
	// every unknown widget stays whole in a block for editors
	if strings.Count(got, "restricted=true") != 7 {
		t.Errorf("blocks for editors: %d", strings.Count(got, "restricted=true"))
	}
}

func TestAddonSettingsThatAreNeverShown(t *testing.T) {
	for key, want := range map[string]int{
		"eael_infobox_title": 0, "ekit_heading_sub_title": 1, "eael_team_member_job_title": 1, "eael_adv_tabs_tab_content": 2,
		"notify_email": -1, "email_content": -1, "redirect_text": -1, "success_message": -1, "button_link_text_url": -1,
		"title_color": -1, "title_typography_font_size": -1, "api_key_title": -1, "_title": -1, "title_tag": -1,
	} {
		if got := addonRank(key); got != want {
			t.Errorf("%s: %d, want %d", key, got, want)
		}
	}
	for name, want := range map[string]bool{"eael-info-box": true, "eael-team-member": true, "eael-login-register": false, "eael-post-grid": false, "elementskit-mail-chimp": false,
		"ha-card": true, "jet-woo-products": false, "acme-box": false, "eael-wpforms": false, "premium-addon-maps": false} {
		if got := isAddonWidget(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
