package limits

// Keys of the limits of the core.
const (
	RequestGuestKB             = "core.request.guest_kb"
	RequestBodyKB              = "core.request.body_kb"
	RequestContentKB           = "core.request.content_kb"
	RequestSSOKB               = "core.request.sso_kb"
	RequestImportMB            = "core.request.import_mb"
	ImportFileMB               = "core.import.file_mb"
	ImportOpenUploads          = "core.import.open_uploads"
	ImportLineKB               = "core.import.line_kb"
	ImportEntries              = "core.import.entries"
	ImportChunkMB              = "core.import.chunk_mb"
	ImportKeepDays             = "core.import.keep_days"
	ImportDeliverHours         = "core.import.deliver_hours"
	RequestUpload              = "core.request.upload" // marker: the route streams an upload (storage.max_upload_mb)
	LargeParallel              = "core.request.large_parallel"
	LargeWaitSeconds           = "core.request.large_wait_s"
	AuditValueGuest            = "core.audit.value_guest_bytes"
	AuditValue                 = "core.audit.value_bytes"
	WaitNoticeSeconds          = "core.ui.wait_notice_s"
	ReadabilityKB              = "core.ui.readability_kb"
	ListCountAhead             = "core.request.count_ahead"
	CategoryPickerAll          = "core.ui.category_picker_all"
	RateUser                   = "core.rate.user_per_second"
	RateUserBurst              = "core.rate.user_burst"
	RateGuest                  = "core.rate.guest_per_second"
	RateGuestBurst             = "core.rate.guest_burst"
	RateExpensive              = "core.rate.expensive_per_second"
	RateExpensiveBurst         = "core.rate.expensive_burst"
	WOPIRate                   = "core.office.wopi_rate"
	WOPIBurst                  = "core.office.wopi_burst"
	LivePersons                = "core.live.persons"
	LivePerPerson              = "core.live.connections_per_person"
	AuditSearchDays            = "core.audit.search_days"
	PrivacyExportRows          = "core.privacy.export_rows"
	PrivacyExportMB            = "core.privacy.export_mb"
	PrivacyExportsDay          = "core.privacy.exports_per_day"
	PrivacyExportPluginSeconds = "core.privacy.export_plugin_seconds"
	FeedKeysPerUser            = "core.feeds.keys_per_user"
	UploadQuotaMB              = "core.accounts.upload_quota_mb"
	PasskeyAutofill            = "core.auth.passkey_autofill_per_5min" // #nosec G101 -- name of a limit, not a credential
	RegisterPerHour            = "core.auth.register_per_hour"
	RegisterPending            = "core.auth.registrations_pending"
	ResetPerHour               = "core.auth.password_reset_per_hour"
	PeoplePerHour              = "core.people.views_per_hour"
	RollbackChanges            = "core.rollback.structure_changes"
	WatchQuietSeconds          = "core.watch.quiet_seconds"
	MailLimitsMax              = "core.mail.limits_max"
	PlacementRows              = "core.placements.rows"
	InventoryInstances         = "core.content.inventory_instances"
	ElementRules               = "core.elements.rules"
	CategoryGroups             = "core.categories.groups"
	CategoryPageSize           = "core.categories.page_size"
	CategoryFeatured           = "core.categories.featured"
	CategoryFull               = "core.categories.full"
	IncludesPerPage            = "core.content.includes_per_page"
	NotifyPopups               = "core.notify.popups"
	KeysApprovals              = "core.keys.approvals_max"
	KeysWaitHours              = "core.keys.wait_hours_max"
	KeysValidHours             = "core.keys.valid_hours_max"
	KeysApprovers              = "core.keys.approvers_max"
	KeysRequestsListed         = "core.keys.requests_listed"
	KeysEmergencyMax           = "core.keys.emergency_shares_max"
	KeysBackupShares           = "core.keys.backup_shares_max"
	KeysBackupPassword         = "core.keys.backup_password_min"
	SettingsCheck              = "core.settings.check_seconds"
	SDKCallBody                = "core.plugins.sdk_body_kb"
	SDKCallBodyMax             = "core.plugins.sdk_body_max_kb"
	SDKCallAnswer              = "core.plugins.sdk_answer_kb"
	SDKMemoryMB                = "core.plugins.sdk_memory_mb"
	SDKFileMB                  = "core.plugins.sdk_file_mb"
	SDKOpenFiles               = "core.plugins.sdk_open_files"
	SDKProcesses               = "core.plugins.sdk_processes"
	SDKDBConnections           = "core.plugins.sdk_db_connections"
	SDKDBQuerySeconds          = "core.plugins.sdk_db_query_seconds"
	SDKDBIdleTxSeconds         = "core.plugins.sdk_db_idle_tx_seconds"
	SDKDBTempMB                = "core.plugins.sdk_db_temp_mb"
	SDKOutboxKB                = "core.plugins.sdk_outbox_kb"
	SDKMailImagesKB            = "core.plugins.sdk_mail_images_kb"
	SDKMandateDays             = "core.plugins.sdk_mandate_days"
	SDKMandatesPerPerson       = "core.plugins.sdk_mandates_per_person"
	SDKOutboxOpen              = "core.plugins.sdk_outbox_open"
	SDKOutboxPerMinute         = "core.plugins.sdk_outbox_per_minute"
	SDKInboundPerMinute        = "core.plugins.sdk_inbound_per_minute"
	SDKInboundReplayHours      = "core.plugins.sdk_inbound_replay_hours"
	SDKPublicFormHour          = "core.plugins.sdk_public_form_hour"
	SDKPublicFormsHour         = "core.plugins.sdk_public_forms_hour"
	SDKPublicViewHour          = "core.plugins.sdk_public_view_hour"
	SDKOutboxAttempts          = "core.plugins.sdk_outbox_attempts"
	SDKPackageMB               = "core.plugins.sdk_package_mb"
	SDKPackageFileMB           = "core.plugins.sdk_package_file_mb"
	SDKPackageFiles            = "core.plugins.sdk_package_files"
	SDKPackageKeepDays         = "core.plugins.sdk_package_keep_days"
	SDKClusterWait             = "core.plugins.sdk_cluster_wait_seconds"
	SDKVerifySeconds           = "core.plugins.sdk_verify_seconds"
	SDKNotifyRecipients        = "core.plugins.sdk_notify_recipients"
	SDKMailRecipients          = "core.plugins.sdk_mail_recipients"
	SDKBulkPortion             = "core.plugins.sdk_bulk_portion"
	SDKMacroSeconds            = "core.plugins.sdk_macro_seconds"
	SDKScanSeconds             = "core.plugins.sdk_scan_seconds"
	SDKSignSeconds             = "core.plugins.sdk_sign_seconds"
	SDKViewSeconds             = "core.plugins.sdk_view_seconds"
	SDKViewNodes               = "core.plugins.sdk_view_nodes"
	SDKViewKB                  = "core.plugins.sdk_view_kb"
	SDKRemoteKB                = "core.plugins.sdk_remote_kb"
	SDKExportsDay              = "core.plugins.sdk_exports_per_day"
	SDKExportMB                = "core.plugins.sdk_export_mb"
	SDKMediaReadMB             = "core.plugins.sdk_media_read_mb"
	SDKAreaMB                  = "core.plugins.sdk_area_mb"
	SDKAreaFiles               = "core.plugins.sdk_area_files"
	SDKAreaFileMB              = "core.plugins.sdk_area_file_mb"
	SDKMailInKB                = "core.plugins.sdk_mail_in_kb"
	SDKMailInAttempts          = "core.plugins.sdk_mail_in_attempts"
	SDKMailInRepliesPerHour    = "core.plugins.sdk_mail_in_replies_per_hour"
	SDKMailInKeepDays          = "core.plugins.sdk_mail_in_keep_days"
	SDKCalendarAttempts        = "core.plugins.sdk_calendar_attempts"
	CalendarBusyPeople         = "core.calendar.busy_people"
	CalendarBusyDays           = "core.calendar.busy_days"
	SDKExportMinutes           = "core.plugins.sdk_export_minutes"
	SDKAnalyticsBatch          = "core.plugins.sdk_analytics_batch"
	SDKAnalyticsKeepDays       = "core.plugins.sdk_analytics_keep_days"
	SDKRemoteStartSeconds      = "core.plugins.sdk_remote_start_seconds"
	SDKCanvasPx                = "core.plugins.sdk_canvas_px"
	SDKIslandsPerPage          = "core.plugins.sdk_islands_per_page"
	SDKPreviewSeconds          = "core.plugins.sdk_preview_seconds"
	SDKPreviewMB               = "core.plugins.sdk_preview_mb"
	SDKSourceSeconds           = "core.plugins.sdk_source_seconds"
	ChatConfirmSeconds         = "core.plugins.chat_confirm_seconds"
	SDKSourceGuestDay          = "core.plugins.sdk_source_guest_day"
	SDKSourceGuestsDay         = "core.plugins.sdk_source_guests_day"
	SDKSourceKeepDays          = "core.plugins.sdk_source_keep_days"
	SDKSourceKeptLists         = "core.plugins.sdk_source_kept_lists"
	SDKSourceKeptKB            = "core.plugins.sdk_source_kept_kb"
	SDKMacroKB                 = "core.plugins.sdk_macro_kb"
	SDKPolicySeconds           = "core.plugins.sdk_policy_seconds"
	SDKMacroCache              = "core.plugins.sdk_macro_cache_seconds"
	SDKJobMinSeconds           = "core.plugins.job_min_seconds"
	SDKJobSeconds              = "core.plugins.sdk_job_seconds"
	EventCredit                = "core.plugins.event_credit" // #nosec G101 -- the key of a limit, not a credential
	EventAckSeconds            = "core.plugins.event_ack_seconds"
	EventMaxAttempts           = "core.plugins.event_max_attempts"
	EventRetentionDays         = "core.plugins.event_retention_days"
)

// LargeBody is the size from which a request counts as large (limited
// number in parallel).
const LargeBody = 1 << 20

func init() {
	MustRegister("core",
		// how far lists and reports count beyond the entries shown: counting
		// all of 500 000 pages takes half a second, "more than …" does not
		Def{Key: ListCountAhead, Group: "requests", Unit: "count", Default: 1000, Min: 100, Max: 1000000,
			Label: "Entries counted ahead", Help: "How many entries beyond the current page lists and reports count. With more, they show \"more than\" this number."},
		// up to how many categories a picker gets the whole tree; above, the
		// upper levels and a search on the server (large wikis)
		Def{Key: CategoryPickerAll, Group: "requests", Unit: "count", Default: 2000, Min: 1, Max: 5000,
			Label: "Whole list of categories at once", Help: "Up to how many categories the menu editor gets them all in one answer. With more, it gets the upper levels and finds the others by a search. The tree of the category pickers reads level by level and is not limited by it."},
		Def{Key: RequestGuestKB, Group: "requests", Unit: "kb", Default: 64, Min: 4, Max: 4096,
			Label: "Request size without sign-in", Help: "Largest body of a request that carries no session and no API key (sign-in, forms of guests)."},
		Def{Key: RequestBodyKB, Group: "requests", Unit: "kb", Default: 1024, Min: 64, Max: 65536,
			Label: "Request size", Help: "Largest body of a request of a signed-in user. Routes that need more declare their own limit."},
		Def{Key: RequestContentKB, Group: "requests", Unit: "kb", Default: 4096, Min: 256, Max: 262144,
			Label: "Size of content", Help: "Largest body when saving pages, drafts, templates and previews."},
		Def{Key: RequestSSOKB, Group: "requests", Unit: "kb", Default: 1024, Min: 64, Max: 16384,
			Label: "Messages of identity providers", Help: "Largest SAML or OIDC message and SCIM request."},
		Def{Key: RequestImportMB, Group: "requests", Unit: "mb", Default: 64, Min: 1, Max: 4096,
			Label: "Size of imports", Help: "Largest file when importing categories or translations."},
		Def{Key: ImportFileMB, Group: "import", Unit: "mb", Default: 4096, Min: 1, Max: 1048576,
			Label: "Size of an import file", Help: "Largest import file (.ewikiimport) with content from another system. A larger one is refused."},
		Def{Key: ImportOpenUploads, Group: "import", Unit: "count", Default: 20, Min: 1, Max: 1000,
			Label: "Unfinished uploads of import files", Help: "How many uploads of import files may be unfinished at once. Another one is refused until one is finished or deleted."},
		Def{Key: ImportChunkMB, Group: "import", Unit: "mb", Default: 16, Min: 1, Max: 1024,
			Label: "Part of an import file", Help: "Largest part when an import file is uploaded in parts. An interrupted upload goes on after the last part received."},
		Def{Key: ImportLineKB, Group: "import", Unit: "kb", Default: 8192, Min: 64, Max: 65536,
			Label: "Line of an import file", Help: "Largest object in an import file: an element or a version with its content."},
		Def{Key: ImportEntries, Group: "import", Unit: "count", Default: 1000000, Min: 1000, Max: 100000000,
			Label: "Entries of an import file", Help: "Most entries in an import file: the files it holds and three more."},
		Def{Key: ImportDeliverHours, Group: "import", Unit: "hours", Default: 12, Min: 1, Max: 168,
			Label: "Delivery of an import by a plugin", Help: "How long a plugin may take to deliver an import file. A delivery that takes longer is stopped and can be started again."},
		Def{Key: ImportKeepDays, Group: "import", Unit: "days", Default: 365, Min: 0, Max: 3650,
			Label: "Keep imported versions", Help: "How many days after an import its versions are never thinned out or deleted by age, whatever their own date. 0: as all other versions."},
		Def{Key: LargeParallel, Group: "requests", Unit: "count", Default: 4, Min: 1, Max: 256,
			Label: "Large requests at the same time", Help: "How many requests larger than 1 MB are processed at once (uploads are streamed and do not count). Further ones wait."},
		Def{Key: LargeWaitSeconds, Group: "requests", Unit: "seconds", Default: 30, Min: 1, Max: 600,
			Label: "Waiting time of large requests", Help: "How long a large request waits for a free place before it is answered with \"busy\" (503). Nothing is stored in that case; the sender repeats it."},
		Def{Key: AuditValueGuest, Group: "audit", Unit: "bytes", Default: 1024, Min: 128, Max: 65536,
			Label: "Audit values without sign-in", Help: "Longest value in the audit log for events without a signed-in user (e.g. failed sign-ins). Longer values are shortened; the original length is noted."},
		Def{Key: AuditValue, Group: "audit", Unit: "bytes", Default: 65536, Min: 1024, Max: 16777216,
			Label: "Audit values", Help: "Longest before/after value in the audit log for events of signed-in users."},
		Def{Key: RegisterPerHour, Group: "rate", Unit: "count", Default: 10, Min: 1, Max: 10000,
			Label: "Registrations of an address", Help: "Requests for a new local account per address in one hour (only when registration is switched on)."},
		Def{Key: RegisterPending, Group: "rate", Unit: "count", Default: 10000, Min: 10, Max: 1000000,
			Label: "Unconfirmed registrations", Help: "Registrations waiting for their confirmation link at the same time. Beyond it new registrations wait; unconfirmed ones expire after 48 hours."},
		Def{Key: ResetPerHour, Group: "rate", Unit: "count", Default: 10, Min: 1, Max: 10000,
			Label: "Password resets of an address", Help: "Requests of \"Forgot your password?\" per sender address in one hour."},
		Def{Key: PeoplePerHour, Group: "rate", Unit: "count", Default: 600, Min: 10, Max: 100000,
			Label: "People opened by an account", Help: "Person pages and menus on names an account may open in one hour (administrators without limit). Protects the business cards and e-mail addresses from being collected in bulk."},
		Def{Key: PasskeyAutofill, Group: "rate", Unit: "count", Default: 600, Min: 10, Max: 100000,
			Label: "Passkey offers on the sign-in page", Help: "Passkey requests of the user name field per address in 5 minutes. Every view of the sign-in page starts one, so many people behind one address (company network) need a high value; a request alone signs nobody in."},
		Def{Key: WaitNoticeSeconds, Group: "requests", Unit: "seconds", Default: 5, Min: 1, Max: 300,
			Label: "Notice while waiting", Help: "After this time without an answer to a change the user is asked whether to keep waiting or to cancel. The entered content is kept in both cases."},
		Def{Key: ReadabilityKB, Group: "requests", Unit: "kb", Default: 512, Min: 16, Max: 10240,
			Label: "Text checked by the readability hint", Help: "The hint on long sentences and long words checks this much of a text while writing. The rest is not checked; the hint says so."},
		Def{Key: RateUser, Group: "rate", Unit: "per_second", Default: 50, Min: 1, Max: 100000,
			Label: "Requests of an account", Help: "Requests per second a signed-in account may send in the long run. Beyond it the answer is 429 with the time to wait."},
		Def{Key: RateUserBurst, Group: "rate", Unit: "count", Default: 500, Min: 1, Max: 1000000,
			Label: "Reserve of an account", Help: "Requests an account may send at once before the rate per second applies (opening a page sends several)."},
		Def{Key: RateGuest, Group: "rate", Unit: "per_second", Default: 20, Min: 1, Max: 100000,
			Label: "Requests of an address without sign-in", Help: "Requests per second of all guests behind one address. Behind a reverse proxy the address of the client counts (server.trusted_proxies)."},
		Def{Key: RateGuestBurst, Group: "rate", Unit: "count", Default: 200, Min: 1, Max: 1000000,
			Label: "Reserve of an address without sign-in", Help: "Requests an address may send at once before the rate per second applies."},
		Def{Key: RateExpensive, Group: "rate", Unit: "per_second", Default: 5, Min: 1, Max: 10000,
			Label: "Expensive requests", Help: "Searches, previews, exports and uploads per second of an account or address, on top of the general limit."},
		Def{Key: RateExpensiveBurst, Group: "rate", Unit: "count", Default: 50, Min: 1, Max: 100000,
			Label: "Reserve for expensive requests", Help: "Expensive requests an account or address may send at once."},
		Def{Key: WOPIRate, Group: "rate", Unit: "per_second", Default: 20, Min: 1, Max: 100000,
			Label: "Requests of an office server per document and person", Help: "Requests per second an office server may send with one access token in the long run. A token stands for one person and one document."},
		Def{Key: WOPIBurst, Group: "rate", Unit: "count", Default: 200, Min: 1, Max: 1000000,
			Label: "Reserve of an office server per document and person", Help: "Requests an office server may send at once with one access token (opening a document sends several)."},
		Def{Key: LivePersons, Group: "live", Unit: "count", Default: 50, Min: 2, Max: 1000,
			Label: "Persons per page", Help: "How many persons edit one page together at the same time. Further ones see the page and are told that it is full."},
		Def{Key: LivePerPerson, Group: "live", Unit: "count", Default: 5, Min: 1, Max: 50,
			Label: "Connections per person and page", Help: "How many windows or devices of one person edit the same page at once."},
		Def{Key: NotifyPopups, Group: "mail", Unit: "count", Default: 3, Min: 1, Max: 20,
			Label: "Pop-ups per page load", Help: "How many unread pop-up notifications a person sees at most when a page loads; further ones follow on the next page loads."},
		Def{Key: MailLimitsMax, Group: "mail", Unit: "count", Default: 100, Min: 1, Max: 1000,
			Label: "Limits of sending", Help: "How many limits of sending the administration may set. Each one is checked before every e-mail."},
		Def{Key: WatchQuietSeconds, Group: "mail", Unit: "seconds", Default: 120, Min: 0, Max: 3600,
			Label: "Quiet period of watch notifications", Help: "How long after the last change of an object an immediate watch notification waits, so that several saves in a row become one e-mail."},
		Def{Key: RollbackChanges, Group: "database", Unit: "count", Default: 10000, Min: 100, Max: 1000000,
			Label: "Changes undone by a rollback of the structure", Help: "Most moves and orders since the chosen point in time that one rollback of a category with its structure undoes; more are refused (choose a later point in time)."},
		Def{Key: PlacementRows, Group: "database", Unit: "count", Default: 300, Min: 20, Max: 5000,
			Label: "Placements per level", Help: "How many placements of building blocks one level (template, site, category, instance or person) may have."},
		Def{Key: InventoryInstances, Group: "database", Unit: "count", Default: 1000, Min: 50, Max: 100000,
			Label: "Instances of a kind in the content overview", Help: "How many menus, carousels or other instances of one kind Administration → Content lists at most."},
		Def{Key: CategoryPageSize, Group: "database", Unit: "count", Default: 100, Min: 10, Max: 1000,
			Label: "Pages per page of a category overview", Help: "How many pages the overview of a category shows at most at once; more are paged. A category may choose fewer."},
		Def{Key: CategoryFeatured, Group: "database", Unit: "count", Default: 20, Min: 1, Max: 200,
			Label: "Featured pages of a category", Help: "How many pages a category page shows in full (featured pages) at most."},
		Def{Key: CategoryFull, Group: "database", Unit: "count", Default: 30, Min: 1, Max: 200,
			Label: "Whole pages per page of a category overview", Help: "How many pages the views accordion, tabs and all on one page show in full at once; more are paged."},
		Def{Key: IncludesPerPage, Group: "database", Unit: "count", Default: 50, Min: 1, Max: 500,
			Label: "Included pages per page", Help: "How many pages one page may show with the block \"Include page\", counted over all levels. Further ones show a note."},
		Def{Key: ElementRules, Group: "database", Unit: "count", Default: 100, Min: 5, Max: 2000,
			Label: "Rules per page", Help: "How many own permission rules one page (element) may have."},
		Def{Key: CategoryGroups, Group: "database", Unit: "count", Default: 50, Min: 1, Max: 1000,
			Label: "Groups per category", Help: "How many groups of its own one category may have."},
		Def{Key: UploadQuotaMB, Group: "accounts", Unit: "mb", Default: 5120, Min: 0, Max: 1048576,
			Label: "Upload quota per account", Help: "How much one account may upload on a site (0: no limit). Roles and single accounts can have their own value."},
		Def{Key: FeedKeysPerUser, Group: "accounts", Unit: "count", Default: 50, Min: 1, Max: 1000,
			Label: "Feed keys per person", Help: "Personal feed links a person may have at the same time (one per feed reader or calendar app). Beyond it, an old one must be deleted first."},
		Def{Key: KeysApprovals, Group: "keys", Unit: "count", Default: 20, Min: 1, Max: 100,
			Label: "Approvals of a key action", Help: "How many approvals of other people a policy of a critical key action may ask for at most."},
		Def{Key: KeysWaitHours, Group: "keys", Unit: "hours", Default: 720, Min: 1, Max: 8760,
			Label: "Waiting time of a key action", Help: "The longest waiting time with veto a policy may set."},
		Def{Key: KeysValidHours, Group: "keys", Unit: "hours", Default: 720, Min: 1, Max: 8760,
			Label: "Validity of a request", Help: "The longest time a request for a key action may stay open."},
		Def{Key: KeysApprovers, Group: "keys", Unit: "count", Default: 50, Min: 1, Max: 500,
			Label: "Approvers of a policy", Help: "How many people, groups and roles each a policy may name as approvers."},
		Def{Key: KeysRequestsListed, Group: "keys", Unit: "count", Default: 200, Min: 10, Max: 2000,
			Label: "Listed requests", Help: "How many requests for key actions the list shows at most, open ones first."},
		Def{Key: KeysEmergencyMax, Group: "keys", Unit: "count", Default: 10, Min: 2, Max: 255,
			Label: "Shares of the emergency code", Help: "Into how many printed shares an emergency code may be split at most. At least two shares always give it back."},
		Def{Key: SDKCallBody, Group: "requests", Unit: "kb", Default: 1024, Min: 1, Max: 65536,
			Label: "Requests to SDK plugins", Help: "How large the body of a request to an SDK plugin may be. The wiki checks it before the plugin sees it."},
		Def{Key: SDKCallBodyMax, Group: "requests", Unit: "kb", Default: 32768, Min: 1, Max: 65536,
			Label: "Largest requests to SDK plugins", Help: "The highest limit an action of an SDK plugin may set for its requests, for example for an import. A plugin whose limit is larger by default is refused."},
		Def{Key: SDKCallAnswer, Group: "requests", Unit: "kb", Default: 10240, Min: 1, Max: 1048576,
			Label: "Answers of SDK plugins", Help: "How large the answer of an SDK plugin may be. A larger answer is broken off."},
		Def{Key: SDKMemoryMB, Group: "plugins", Unit: "mb", Default: 1024, Min: 64, Max: 65536,
			Label: "Memory of an SDK plugin", Help: "How much memory one SDK plugin may take (its data segment). Above it, the plugin gets no more memory. Applies from the next start of the plugin."},
		Def{Key: SDKFileMB, Group: "plugins", Unit: "mb", Default: 1024, Min: 1, Max: 1048576,
			Label: "File size of an SDK plugin", Help: "How large one file of an SDK plugin may be. No plugin can fill the disk with one file. Applies from the next start of the plugin."},
		Def{Key: SDKOpenFiles, Group: "plugins", Unit: "count", Default: 1024, Min: 64, Max: 65536,
			Label: "Open files of an SDK plugin", Help: "How many files and connections one SDK plugin may have open at the same time. Applies from the next start of the plugin."},
		Def{Key: SDKProcesses, Group: "plugins", Unit: "count", Default: 4096, Min: 64, Max: 1048576,
			Label: "Processes of an SDK plugin", Help: "Above how many processes and threads of the plugins' Linux user an SDK plugin may start no more. This stops a fork bomb. Without the plugin runner the wiki's own threads count too. Applies from the next start of the plugin."},
		Def{Key: SDKDBConnections, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 1000,
			Label: "Database connections of an SDK plugin", Help: "How many connections to its own database one SDK plugin may have open at the same time. Applies from the next start of the plugin."},
		Def{Key: SDKDBQuerySeconds, Group: "plugins", Unit: "seconds", Default: 60, Min: 1, Max: 86400,
			Label: "Query time of an SDK plugin", Help: "How long one query of an SDK plugin to its own database may run. The wiki cancels a longer one; the plugin cannot change this. Applies from the next start of the plugin."},
		Def{Key: SDKDBIdleTxSeconds, Group: "plugins", Unit: "seconds", Default: 60, Min: 1, Max: 3600,
			Label: "Open transaction of an SDK plugin", Help: "How long a transaction of an SDK plugin may stay open without a query. The wiki then ends the connection and the database rolls the transaction back. Applies from the next start of the plugin."},
		Def{Key: SDKOutboxKB, Group: "plugins", Unit: "kb", Default: 64, Min: 1, Max: 1024,
			Label: "Size of an outbox entry of an SDK plugin", Help: "How large one entry in the outbox of an SDK plugin may be (an audit event, later notifications and e-mail). A larger one fails the plugin's transaction. Applies from the next start of the plugin."},
		Def{Key: SDKMailImagesKB, Group: "plugins", Unit: "kb", Default: 5120, Min: 64, Max: 20480,
			Label: "Pictures of an e-mail of an SDK plugin", Help: "How large the pictures of one e-mail of an SDK plugin may be together. They are parts of the message, nothing is loaded from elsewhere. Applies from the next start of the plugin."},
		Def{Key: SDKMandateDays, Group: "plugins", Unit: "days", Default: 90, Min: 1, Max: 366,
			Label: "Mandates of SDK plugins", Help: "How far ahead, in days, an SDK plugin may act for a person. Example: a newsletter sent at a set time."},
		Def{Key: SDKMandatesPerPerson, Group: "plugins", Unit: "count", Default: 100, Min: 1, Max: 10000,
			Label: "Open mandates per person and plugin", Help: "How many mandates an SDK plugin may hold for one person at the same time."},
		Def{Key: SDKOutboxOpen, Group: "plugins", Unit: "count", Default: 10000, Min: 1, Max: 1000000,
			Label: "Waiting outbox entries of an SDK plugin", Help: "How many entries in the outbox of an SDK plugin may wait at the same time. Beyond that, the plugin's next entry fails; a plugin that floods its outbox slows only itself down. Applies from the next start of the plugin."},
		Def{Key: SDKOutboxPerMinute, Group: "plugins", Unit: "count", Default: 6000, Min: 1, Max: 1000000,
			Label: "Outbox entries of an SDK plugin per minute", Help: "How many entries an SDK plugin may write into its outbox per minute. Applies from the next start of the plugin."},
		// inbound endpoints of SDK plugins (internal/server/api_sdkinbound.go):
		// requests per minute and endpoint (per node), and how long a
		// signature without a timestamp is remembered against replays
		Def{Key: SDKInboundPerMinute, Group: "plugins", Unit: "count", Default: 600, Min: 1, Max: 100000,
			Label: "Requests to an inbound endpoint per minute", Help: "How many requests another system may send to one inbound endpoint of an SDK plugin per minute, on each server. More get the answer 429."},
		Def{Key: SDKInboundReplayHours, Group: "plugins", Unit: "hours", Default: 24, Min: 1, Max: 720,
			Label: "Memory against repeated requests", Help: "How long the wiki remembers the signature of a request to an inbound endpoint without a timestamp. The same request within this time is refused."},
		// public forms and confirmation pages of SDK plugins, open to guests
		// (per node): per address, and per form for all addresses together
		Def{Key: SDKPublicFormHour, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 10000,
			Label: "Public forms sent per address and hour", Help: "How often one address may send a public form of an SDK plugin or confirm a link per hour. This holds on each server. More get the answer 429."},
		Def{Key: SDKPublicFormsHour, Group: "plugins", Unit: "count", Default: 1000, Min: 1, Max: 1000000,
			Label: "Public forms sent per form and hour", Help: "How often one public form of an SDK plugin may be sent per hour, by all addresses together. This holds on each server. More get the answer 429."},
		Def{Key: SDKPublicViewHour, Group: "plugins", Unit: "count", Default: 120, Min: 1, Max: 100000,
			Label: "Public views of plugins per guest address and hour", Help: "How often one address without sign-in may open a public view of an SDK plugin per hour. It opens again after each button. This holds on each server. More get the answer 429."},
		Def{Key: SDKOutboxAttempts, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 100,
			Label: "Attempts for an outbox entry of an SDK plugin", Help: "How often the wiki tries to take over an entry of an SDK plugin's outbox, with a growing wait in between. After that the entry is failed: never lost, an administrator retries or discards it. Applies from the next start of the plugin."},
		Def{Key: SDKNotifyRecipients, Group: "plugins", Unit: "count", Default: 10000, Min: 1, Max: 1000000,
			Label: "Recipients of a notification of an SDK plugin", Help: "How many people one notification of an SDK plugin may reach, with the members of its groups. A larger one fails and waits for an administrator."},
		Def{Key: SDKMailRecipients, Group: "plugins", Unit: "count", Default: 10000, Min: 1, Max: 1000000,
			Label: "Recipients of an e-mail of an SDK plugin", Help: "How many people one e-mail of an SDK plugin may reach, with the members of its groups. A larger one fails and waits for an administrator."},
		Def{Key: SDKBulkPortion, Group: "plugins", Unit: "count", Default: 200, Min: 1, Max: 1000,
			Label: "Subscribers in one portion of list mail of an SDK plugin", Help: "How many subscribers one entry of list mail may reach. With the entries per minute it bounds how fast a plugin sends its list mail."},
		Def{Key: SDKMacroSeconds, Group: "plugins", Unit: "seconds", Default: 2, Min: 1, Max: 30,
			Label: "Time for a block of an SDK plugin", Help: "How long the wiki waits for an SDK plugin to render one of its blocks. After that the page shows a note instead of the block."},
		Def{Key: SDKScanSeconds, Group: "plugins", Unit: "seconds", Default: 30, Min: 1, Max: 600,
			Label: "Time for an upload scanner", Help: "How long the wiki waits for an upload scanner of an SDK plugin to check a file. After that its setting decides: refuse the file (the default) or store it."},
		Def{Key: SDKSignSeconds, Group: "plugins", Unit: "seconds", Default: 20, Min: 1, Max: 300,
			Label: "Time for a mail signer", Help: "How long the wiki waits for the mail signer of an SDK plugin to sign an e-mail. After that the e-mail stays in the queue and is tried again later."},
		Def{Key: SDKPreviewSeconds, Group: "plugins", Unit: "seconds", Default: 30, Min: 1, Max: 600,
			Label: "Time for a preview of an SDK plugin", Help: "How long the wiki waits for an SDK plugin to make the preview picture and search text of a file. After that it tries again later, at most 5 times."},
		Def{Key: SDKPreviewMB, Group: "plugins", Unit: "mb", Default: 100, Min: 1, Max: 4096,
			Label: "Largest file for a preview of an SDK plugin", Help: "Files above this size are not sent to an SDK plugin for a preview picture and search text."},
		Def{Key: SDKViewSeconds, Group: "plugins", Unit: "seconds", Default: 3, Min: 1, Max: 30,
			Label: "Time for a view of an SDK plugin", Help: "How long the wiki waits for an SDK plugin to describe one of its views. After that the page shows a note."},
		Def{Key: SDKViewNodes, Group: "plugins", Unit: "count", Default: 2000, Min: 50, Max: 20000,
			Label: "Building blocks of a view of an SDK plugin", Help: "The most building blocks one view of an SDK plugin may have. A larger view is not shown."},
		Def{Key: SDKViewKB, Group: "plugins", Unit: "kb", Default: 256, Min: 16, Max: 4096,
			Label: "Size of a view of an SDK plugin", Help: "The largest description of one view of an SDK plugin. A larger view is not shown."},
		Def{Key: SDKAnalyticsBatch, Group: "plugins", Unit: "count", Default: 500, Min: 10, Max: 5000,
			Label: "Page views per delivery to an SDK plugin", Help: "The most page views, searches and downloads the wiki hands an SDK plugin for its reports at once."},
		Def{Key: SDKAnalyticsKeepDays, Group: "plugins", Unit: "days", Default: 7, Min: 1, Max: 90,
			Label: "Keeping page views for SDK plugins", Help: "How long page views wait for an SDK plugin that does not take them. After that they are removed, with an entry in the audit log."},
		Def{Key: SDKExportsDay, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 1000,
			Label: "Exports by SDK plugins per person and day", Help: "How many exports of pages in a format of an SDK plugin one person may ask for in a day."},
		Def{Key: SDKExportMB, Group: "plugins", Unit: "mb", Default: 200, Min: 1, Max: 10240,
			Label: "Size of an export by an SDK plugin", Help: "The largest file an SDK plugin may make from pages for a person. A larger export fails."},
		// files of the media library an SDK plugin reads for a person (media.read)
		Def{Key: SDKMediaReadMB, Group: "plugins", Unit: "mb", Default: 100, Min: 1, Max: 10240,
			Label: "Size of a file an SDK plugin reads", Help: "How large a file of the media library may be that an SDK plugin reads for a person. Larger files are refused."},
		// the own file area of an SDK plugin (files@1, internal/app/sdkfiles.go);
		// read from the settings of the main site, as the area belongs to
		// the whole instance
		Def{Key: SDKAreaMB, Group: "plugins", Unit: "mb", Default: 1024, Min: 1, Max: 1048576,
			Label: "File area of an SDK plugin", Help: "How much an SDK plugin may store in its own file area. A file that would go beyond is refused."},
		Def{Key: SDKAreaFiles, Group: "plugins", Unit: "count", Default: 100000, Min: 1, Max: 10000000,
			Label: "Files of an SDK plugin", Help: "How many files an SDK plugin may keep in its own file area."},
		Def{Key: SDKAreaFileMB, Group: "plugins", Unit: "mb", Default: 100, Min: 1, Max: 10240,
			Label: "Size of a file of an SDK plugin", Help: "The largest single file an SDK plugin may store in its own file area."},
		// e-mail to SDK plugins (inbound_mail, internal/app/sdkinboundmail.go)
		// at most 3.5 MiB: the request to the plugin is one message of the
		// plugin protocol (sdk/plugin.MaxMessage, 4 MiB)
		Def{Key: SDKMailInKB, Group: "plugins", Unit: "kb", Default: 3072, Min: 16, Max: 3584,
			Label: "Size of an e-mail to an SDK plugin", Help: "The largest e-mail, with its attachments, that the wiki hands to an SDK plugin. A larger e-mail is refused. A plugin can set a lower limit."},
		Def{Key: SDKMailInAttempts, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 100,
			Label: "Attempts for an e-mail to an SDK plugin", Help: "How often the wiki tries to hand an e-mail to an SDK plugin, with a growing wait in between. After that the e-mail is failed: it is kept, an administrator can try again."},
		Def{Key: SDKMailInRepliesPerHour, Group: "plugins", Unit: "count", Default: 5, Min: 0, Max: 100,
			Label: "Answers of SDK plugins per sender and hour", Help: "How many answers by e-mail the SDK plugins may send to one sender per hour. 0 means no answers."},
		// events written into the calendars of people (calendar_providers,
		// internal/app/sdkcalendar.go)
		Def{Key: SDKCalendarAttempts, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 100,
			Label: "Attempts for an event in a person's calendar", Help: "How often the wiki tries to write an event into the calendar of a person, with a growing wait. After that the entry is failed: it is kept, an administrator can try again."},
		// when people are busy (FreeBusy of calendar_providers, internal/app/sdkfreebusy.go)
		Def{Key: CalendarBusyPeople, Group: "plugins", Unit: "count", Default: 20, Min: 1, Max: 100,
			Label: "People when finding a time", Help: "How many people one search for a common free time may ask about."},
		Def{Key: CalendarBusyDays, Group: "plugins", Unit: "days", Default: 14, Min: 1, Max: 62,
			Label: "Days when finding a time", Help: "How many days one search for a common free time may cover."},
		Def{Key: SDKMailInKeepDays, Group: "plugins", Unit: "days", Default: 14, Min: 1, Max: 365,
			Label: "Keeping the list of e-mails to SDK plugins", Help: "How many days the wiki keeps the list of e-mails to SDK plugins, with sender and state. The content goes as soon as the plugin took it."},
		Def{Key: SDKExportMinutes, Group: "plugins", Unit: "count", Default: 30, Min: 1, Max: 720,
			Label: "Time of an export by an SDK plugin", Help: "How many minutes an SDK plugin may take for an export. After that the export fails."},
		Def{Key: SDKRemoteKB, Group: "plugins", Unit: "kb", Default: 512, Min: 16, Max: 4096,
			Label: "Size of the script of a view of an SDK plugin", Help: "The largest script an SDK plugin may bring for a view that it draws in the browser. A larger script is not run."},
		Def{Key: SDKIslandsPerPage, Group: "plugins", Unit: "count", Default: 20, Min: 0, Max: 200,
			Label: "Live blocks of SDK plugins per page", Help: "How many live blocks of SDK plugins a page shows as their views. The others keep their plain content."},
		Def{Key: SDKCanvasPx, Group: "plugins", Unit: "count", Default: 4096, Min: 256, Max: 8192,
			Label: "Size of the canvas of a view of an SDK plugin", Help: "The largest width or height in pixels of the canvas an SDK plugin draws a view on. The wiki makes no larger canvas."},
		Def{Key: SDKRemoteStartSeconds, Group: "plugins", Unit: "seconds", Default: 2, Min: 1, Max: 30,
			Label: "Start of a view of an SDK plugin", Help: "How long the browser waits for the first drawing of a view that an SDK plugin draws itself. After that it shows a note."},
		Def{Key: ChatConfirmSeconds, Group: "plugins", Unit: "seconds", Default: 600, Min: 60, Max: 3600,
			Label: "Confirming changes asked for in chat", Help: "How long a person can confirm in the wiki a change asked for in chat. Then it expires and nothing happens."},
		Def{Key: SDKSourceSeconds, Group: "plugins", Unit: "seconds", Default: 3, Min: 1, Max: 30,
			Label: "Time for a list from a source of an SDK plugin", Help: "How long the wiki waits for an SDK plugin to answer a list from one of its sources. After that the reader sees a note that the source is not reachable."},
		Def{Key: SDKSourceGuestDay, Group: "plugins", Unit: "count", Default: 100, Min: 1, Max: 100000,
			Label: "Lists from sources per guest and day", Help: "How many lists read through the connection of the wiki one guest may load per day. Lists kept for the guest do not count."},
		Def{Key: SDKSourceGuestsDay, Group: "plugins", Unit: "count", Default: 10000, Min: 1, Max: 10000000,
			Label: "Lists from sources for all guests per day", Help: "How many lists read through the connection of the wiki all guests together may load per day. Above it, guests see a note."},
		Def{Key: SDKSourceKeepDays, Group: "plugins", Unit: "days", Default: 7, Min: 1, Max: 30,
			Label: "How long lists from sources are kept", Help: "The longest time a list from a source of an SDK plugin is kept for its reader. It applies also when the plugin is set to keep lists until new data is there."},
		Def{Key: SDKSourceKeptLists, Group: "plugins", Unit: "count", Default: 200, Min: 10, Max: 5000,
			Label: "Kept lists per person", Help: "How many lists from sources are kept for one person. Above it, the oldest go first."},
		Def{Key: SDKSourceKeptKB, Group: "plugins", Unit: "kb", Default: 2048, Min: 64, Max: 65536,
			Label: "Size of kept lists per person", Help: "How much space the kept lists from sources of one person may take. Above it, the oldest go first."},
		Def{Key: SDKPolicySeconds, Group: "plugins", Unit: "seconds", Default: 3, Min: 1, Max: 30,
			Label: "Time for a content policy of an SDK plugin", Help: "How long the wiki waits for a content policy of an SDK plugin before a change is saved. A policy may ask for less. After that the choice of the administration for the policy applies (refuse or allow)."},
		Def{Key: SDKMacroKB, Group: "plugins", Unit: "kb", Default: 256, Min: 1, Max: 4096,
			Label: "Size of a block of an SDK plugin", Help: "The largest HTML one block of an SDK plugin may give. A larger one is not shown."},
		Def{Key: SDKMacroCache, Group: "plugins", Unit: "seconds", Default: 300, Min: 0, Max: 86400,
			Label: "Keeping a block of an SDK plugin", Help: "How long the wiki reuses a rendered block of an SDK plugin before it asks again. The plugin may ask for a shorter time. 0: ask every time."},
		Def{Key: SDKJobMinSeconds, Group: "plugins", Unit: "seconds", Default: 60, Min: 10, Max: 86400,
			Label: "Shortest interval of a job of an SDK plugin", Help: "A job of an SDK plugin runs at most this often, even when its manifest asks for a shorter interval."},
		Def{Key: SDKJobSeconds, Group: "plugins", Unit: "seconds", Default: 600, Min: 1, Max: 86400,
			Label: "Longest run of a job of an SDK plugin", Help: "The wiki ends a run of a job of an SDK plugin after this time. A shorter time in its manifest comes first."},
		Def{Key: EventCredit, Group: "plugins", Unit: "count", Default: 100, Min: 1, Max: 10000,
			Label: "Events an SDK plugin may hold unacknowledged", Help: "How many events the wiki gives an SDK plugin before it acknowledges them. The plugin asks for at most this many."},
		Def{Key: EventAckSeconds, Group: "plugins", Unit: "seconds", Default: 60, Min: 5, Max: 3600,
			Label: "Time for an SDK plugin to acknowledge an event", Help: "An event that is not acknowledged in this time comes again."},
		Def{Key: EventMaxAttempts, Group: "plugins", Unit: "count", Default: 10, Min: 1, Max: 1000,
			Label: "Deliveries of an event to an SDK plugin", Help: "After this many deliveries without acknowledgement the event is failed. It is never lost: an administrator retries or discards it."},
		Def{Key: EventRetentionDays, Group: "plugins", Unit: "days", Default: 14, Min: 1, Max: 365,
			Label: "How long events wait for an SDK plugin", Help: "Events an SDK plugin did not fetch in this time are removed. The plugin is then told to sync again fully."},
		Def{Key: SDKPackageMB, Group: "plugins", Unit: "mb", Default: 256, Min: 1, Max: 4096,
			Label: "Size of the package of an SDK plugin", Help: "How large the package of an SDK plugin may be, with all its files. A larger one is refused."},
		Def{Key: SDKPackageFileMB, Group: "plugins", Unit: "mb", Default: 128, Min: 1, Max: 4096,
			Label: "Size of one file in the package of an SDK plugin", Help: "How large one file in the package of an SDK plugin may be, such as its program."},
		Def{Key: SDKPackageFiles, Group: "plugins", Unit: "count", Default: 1000, Min: 10, Max: 100000,
			Label: "Files in the package of an SDK plugin", Help: "How many files the package of an SDK plugin may hold."},
		Def{Key: SDKPackageKeepDays, Group: "plugins", Unit: "days", Default: 30, Min: 1, Max: 3650,
			Label: "How long refused packages of SDK plugins stay", Help: "A refused package of an SDK plugin stays visible for this many days; then it and its file are deleted."},
		Def{Key: SDKClusterWait, Group: "plugins", Unit: "seconds", Default: 120, Min: 10, Max: 3600,
			Label: "Waiting for the nodes when installing an SDK plugin", Help: "In a cluster, how long installing a package waits for every node to check it. A node that does not answer in time makes the installation fail."},
		Def{Key: SDKVerifySeconds, Group: "plugins", Unit: "seconds", Default: 300, Min: 30, Max: 3600,
			Label: "Time for the check of an SDK plugin", Help: "How long the check of an SDK plugin before its installation may take. Then it is ended and counts as failed."},
		Def{Key: SDKDBTempMB, Group: "plugins", Unit: "mb", Default: 1024, Min: 1, Max: 1048576,
			Label: "Temporary files of an SDK plugin", Help: "How large the temporary files of one database session of an SDK plugin may get (large sorts, for example). Needs a database user of the wiki that may set temp_file_limit. Applies from the next start of the plugin."},
		Def{Key: SettingsCheck, Group: "database", Unit: "seconds", Default: 30, Min: 5, Max: 3600,
			Label: "Comparing the settings", Help: "How often every server process compares its settings with the database. Each save announces itself at once; the comparison finds a change whose notice was lost."},
		Def{Key: KeysBackupShares, Group: "keys", Unit: "count", Default: 10, Min: 2, Max: 255,
			Label: "Shares of a key backup", Help: "Into how many printed shares a backup of the key file may be split at most. At least two shares always give it back."},
		Def{Key: KeysBackupPassword, Group: "keys", Unit: "count", Default: 16, Min: 12, Max: 128,
			Label: "Length of the recovery password", Help: "How many characters the password of a key backup needs at least."},
		Def{Key: AuditSearchDays, Group: "audit", Unit: "days", Default: 90, Min: 1, Max: 3650,
			Label: "Period of the text search", Help: "How far back the text search in before/after values of the audit log looks when no start date is given. With a start date any period is searched."},
		Def{Key: PrivacyExportRows, Group: "accounts", Unit: "count", Default: 100000, Min: 100, Max: 10000000,
			Label: "Entries per kind in a copy of personal data", Help: "How many entries of one table a copy of a person's data holds at most. The copy says when entries were left out."},
		Def{Key: PrivacyExportMB, Group: "accounts", Unit: "mb", Default: 512, Min: 1, Max: 16384,
			Label: "Size of a copy of personal data", Help: "How large the file with the copy of a person's data may get. A larger copy fails and is shown to the person as failed."},
		Def{Key: PrivacyExportsDay, Group: "accounts", Unit: "count", Default: 3, Min: 1, Max: 100,
			Label: "Copies of personal data per day", Help: "How often a person may ask for a copy of their data in 24 hours. Each copy takes work and space."},
		Def{Key: PrivacyExportPluginSeconds, Group: "accounts", Unit: "seconds", Default: 120, Min: 5, Max: 3600,
			Label: "Time of an SDK plugin for its part of a copy", Help: "How long the wiki waits for an SDK plugin's part of a copy of personal data. A plugin that takes longer is named in the copy as not answered."},
	)
}
