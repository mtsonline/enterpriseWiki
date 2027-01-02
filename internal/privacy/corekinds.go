package privacy

// coreKinds are the kinds of personal data of the core. Their texts are in
// the translations of the interface (privacy.core.<name>.*). Tables of
// core plugins are declared by the plugins (Host.RegisterPersonalData).
var coreKinds = []Kind{
	{Key: "core.account", TextKey: "privacy.core.account", Columns: []string{
		"users.id:own", "users.username:name", "users.email:email", "user_emails.user_id:own", "user_emails.email:email", "user_identities.user_id:own", "identity_changes.user_id:own",
		"user_groups.user_id:own", "user_roles.user_id:own", "instance_admins.user_id:own",
		"registrations_pending.email:email", "identity_links.email:email", "identity_links.username:name",
		"identity_changes.username:name", "user_identities.username:name",
	}},
	{Key: "core.signin", TextKey: "privacy.core.signin", Columns: []string{
		"sessions.user_id:own", "auth_challenges.user_id:own", "mfa_enroll.user_id:own", "mfa_pending.user_id:own",
		"password_resets.user_id:own", "feed_keys.user_id:own", "ssh_keys.user_id:own", "api_keys.user_id:own",
	}},
	{Key: "core.audit", TextKey: "privacy.core.audit", Columns: []string{
		"audit_log.user_id", "audit_log.actor:name", "change_events.actor_id", "sdk_events.actor_id", "sdk_job_runs.started_by", "import_runs.created_by", "import_runs.written_by", "mail_limits.created_by",
		// who made a token for a new node of the cluster
		"cluster_tokens.created_by",
	}},
	{Key: "core.content", TextKey: "privacy.core.content", Columns: []string{
		"categories.created_by", "categories.deleted_by",
		"elements.created_by", "elements.updated_by", "elements.deleted_by",
		"element_revisions.created_by", "element_revisions.definer_id",
		"element_drafts.created_by", "element_drafts.updated_by", "element_drafts.publish_by",
		"element_templates.owner_id", "element_templates.created_by",
		"element_lifecycle.set_by", "element_secrets.created_by",
		"files.created_by", "media.created_by", "media.deleted_by", "media_versions.created_by",
		"placements.updated_by", "ui_translations.updated_by", "feature_switches.updated_by",
		// a person in data of blocks (an assignee, an owner); the fields of
		// the type person in its JSON go with it on erasure
		"element_data.person",
		// who fetched a link preview stored for all readers
		"element_link_previews.fetched_by",
		// names of imports without an account assigned to an account: the
		// name of the source belongs to that person
		"import_name_assignments.user_id:own", "import_name_assignments.name:name", "import_name_assignments.created_by",
		"import_name_assigned_revisions.created_by_before", "import_name_assigned_elements.updated_by_before",
	}},
	{Key: "core.rights", TextKey: "privacy.core.rights", Columns: []string{
		"acl_rules.created_by", "instance_rules.created_by", "element_rules.created_by",
		"access_requests.user_id:own", "access_requests.handled_by", "media_access_tokens.user_id:own",
	}},
	{Key: "core.notifications", TextKey: "privacy.core.notifications", Columns: []string{
		"notifications.user_id:own", "notifications.actor_id",
		"watches.user_id:own", "watch_events.user_id:own", "watch_events.actor_id",
		"watch_assignments.created_by", "watch_optouts.user_id:own", "mail_outbox.owner_id",
		// notification channels of SDK plugins: the person's choice and the
		// deliveries waiting for the plugin
		"sdk_notify_choices.user_id:own", "sdk_notify_outbox.user_id:own",
	}},
	{Key: "core.consents", TextKey: "privacy.core.consents", Columns: []string{"consents.user_id:own", "privacy_exports.user_id:own",
		"privacy_erase_requests.user_id:own", "privacy_erase_requests.decided_by"}},
	{Key: "core.plugin_data", TextKey: "privacy.core.plugin_data", Columns: []string{"plugin_person_data.user_id:own"}},
	// mandates a person gave an SDK plugin to act in their name later
	{Key: "core.plugin_mandates", TextKey: "privacy.core.plugin_mandates", Columns: []string{"sdk_mandates.user_id:own"}},
	// page views passed to the analytics of SDK plugins (only of readers
	// who consented), waiting to be delivered
	// exports of pages in formats of SDK plugins, for the person who asked
	{Key: "core.exports", TextKey: "privacy.core.exports", Columns: []string{"plugin_exports.user_id:own"}},
	// e-mails to SDK plugins: who sent them, until the list is cleaned
	{Key: "core.plugin_mail", TextKey: "privacy.core.plugin_mail", Columns: []string{"sdk_inbound_mail.user_id:own", "sdk_inbound_mail.from_address:email", "sdk_act_choices.user_id:own"}},
	// the calendar a person chose and the events waiting for it
	{Key: "core.calendar", TextKey: "privacy.core.calendar", Columns: []string{"calendar_choices.user_id:own", "calendar_outbox.user_id:own"}},
	{Key: "core.analytics", TextKey: "privacy.core.analytics", Columns: []string{"analytics_outbox.user_id:own"}},
	{Key: "core.plugin_connections", TextKey: "privacy.core.plugin_connections", Columns: []string{
		"plugin_connections.user_id:own", "plugin_connections_instance.connected_by:handle",
		"plugin_connection_clients.updated_by:handle",
		// changes the person asked for in chat, until they decide
		"chat_confirmations.user_id:own",
		// lists from sources of plugins kept for the person who read them
		"sdk_source_kept.user_id:own"}},
	{Key: "core.signatures", TextKey: "privacy.core.signatures", Columns: []string{
		"signatures.user_id:own", "signature_pending.user_id:own",
	}},
	{Key: "core.keys", TextKey: "privacy.core.keys", Columns: []string{
		"key_policies.changed_by", "key_requests.requested_by", "key_votes.user_id:own",
		"key_backups.created_by", "key_emergency.created_by", "key_emergency.used_by", "key_trust_anchors.added_by",
		"sdk_packages.decided_by", "sdk_packages.submitted_by", "sdk_package_keys.added_by", "sdk_revocations.taken_by",
		"key_log.actor:handle",
	}},
}

// Exempt are columns that look like they name a person but do not, each
// with the reason (the completeness test skips them).
var Exempt = map[string]string{
	"sdk_outbox_done.uid": "the id of an entry of an outbox (a UUID), no person",
	"plugin_events.uid":   "the iCalendar UID of an event, no person",
	// the deadline of a workflow step in a person's calendar (the person
	// is user_id of the same row)
	"plugin_workflow_deadlines.uid": "the iCalendar UID of the event of a deadline, no person",
	// the record of an erasure: what SDK plugins still erase about an
	// account that is gone (handle and e-mail emptied once they confirmed)
	"privacy_erase_plugins.user_id":         "the number of an erased account, for the plugins that still erase",
	"plugin_connect_states.user_id":         "a sign-in at another service in progress, used once and removed within minutes",
	"plugin_connection_revocations.user_id": "a connection that went, until the service was asked to end it",
	"sdk_file_links.user_id":                "a link to a file of a plugin's area for one person, valid five minutes and removed within an hour",
	"privacy_erase_plugins.handle":          "the handle of an erased account, until every plugin confirmed",
	"privacy_erase_plugins.email":           "the address of an erased account, until every plugin confirmed",
}
