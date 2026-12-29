package sdkplugins

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The contract describes more than this host offers yet. A manifest that
// sets a field the host does nothing with is refused with the name of the
// field: a plugin must never believe a job, a translation or a statement
// about personal data is in place when nothing happens with it (CLAUDE.md,
// "Ehrlich"; decision of the project owner of 13.12.2026). Every field of
// the manifest is in exactly one of the two lists below; a test fails when
// the contract gains a field that is in neither, so each new field needs a
// decision: offered (and built), or refused.

// offeredManifestFields are the fields of the manifest this host acts on
// (or that only describe the plugin and are shown as such).
var offeredManifestFields = map[protoreflect.Name]bool{
	"manifest_version": true, "id": true, "version": true, "name": true, "description": true,
	"author": true, "homepage": true, "license": true, "sdk": true,
	"requires": true, "optional": true, "serves": true, "grants": true,
	"permissions": true, "limits": true, "settings": true, "actions": true, "jobs": true, "kinds": true,
	"notification_kinds": true, "database": true, "events": true,
	"element_types": true, "macros": true, "keys": true, "personal_data": true, "emits": true, "settings_per_site": true, "resources": true, "languages": true, "person_data": true, "connections": true,
	"element_data": true, "link_previews": true, "property_types": true, "editor_commands": true, "content_policies": true, "publish_options": true, "notification_channels": true, "form_field_types": true, "workflow_steps": true, "workflow_conditions": true, "workflow_triggers": true, "templates": true, "content_kinds": true, "upload_scanner": true, "thumbnails": true, "source_kinds": true, "audit_sink": true, "ui": true, "analytics_reports": true, "file_handlers": true, "exporters": true, "inbound_mail": true, "calendar_providers": true, "chat_integrations": true, "mail_signer": true, "public_forms": true, "confirm_pages": true, "chat_actions": true, "media_source": true, "importers": true,
}

// refusedManifestFields are the fields of the contract this host does not
// offer yet; a manifest that sets one is refused.
var refusedManifestFields = map[protoreflect.Name]bool{
	"license_feature":   true,
	"realtime_channels": true,
	"collab_documents":  true, "federation_messages": true,
	"auth_providers": true, "access_decisions": true,
	"search_backend": true, "search_sources": true, "suggestions": true,
	"storage_drivers": true,
	"office_programs": true,
	"ai_providers":    true, "ai_purposes": true,
	"signature_methods": true, "federation_provider": true, "themes": true,
}

// checkManifestFields refuses a manifest that sets a field this host does
// not offer, naming every such field.
func checkManifestFields(mf *pluginv1.Manifest) error {
	var refused []string
	mf.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !offeredManifestFields[fd.Name()] {
			refused = append(refused, string(fd.Name()))
		}
		return true
	})
	switch len(refused) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("the manifest uses %s, which this wiki does not offer to SDK plugins yet", refused[0])
	default:
		return fmt.Errorf("the manifest uses %s, which this wiki does not offer to SDK plugins yet", strings.Join(refused, ", "))
	}
}
