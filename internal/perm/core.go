package perm

// Global permissions of the core. The category permissions view, edit,
// create, delete and manage are the bits of acl.Perm (see acl.Names); the
// parts of manage below can also be granted alone.
func init() {
	MustRegister("core", manageParts...)
	MustRegister("core", pageRights...)
	MustRegister("core",
		Def{Key: "core.categories.admin", Scope: Global, Label: "Category administrator",
			Description: "Create top-level categories, move categories to the top level and manage the structure, settings and permissions of all categories (content only with editor permissions).",
			Implies: []string{"core.users.list_all", "core.groups.list_all", "core.roles.list_all",
				"core.categories.create_top", "core.categories.arrange_top", "core.categories.settings_top", "core.categories.delete_top"}},
		Def{Key: "core.users.manage", Scope: Global, Label: "Manage users", Description: "Create, edit, disable and delete users, including their profiles.",
			Implies: []string{"core.users.list_all", "core.groups.list_all", "core.roles.list_all"}},
		// listing users, groups and roles (people pickers, permission and
		// share dialogs): all, only the own ones, or none without either
		Def{Key: "core.users.list_all", Scope: Global, Label: "List all users",
			Description: "Find every active user by name, e.g. in permission and share dialogs.", Implies: []string{"core.users.list_own"}},
		Def{Key: "core.users.list_own", Scope: Global, Label: "List users of the own groups",
			Description: "Find the users who share a group with oneself.", Presets: []string{"authenticated"}},
		Def{Key: "core.groups.list_all", Scope: Global, Label: "List all groups",
			Description: "See the names of all groups, e.g. in permission and share dialogs.", Implies: []string{"core.groups.list_own"}},
		Def{Key: "core.groups.list_own", Scope: Global, Label: "List the own groups",
			Description: "See the names of the groups one belongs to.", Presets: []string{"authenticated"}},
		Def{Key: "core.roles.list_all", Scope: Global, Label: "List all roles",
			Description: "See the names of all roles, e.g. in permission and share dialogs.", Implies: []string{"core.roles.list_own"}},
		Def{Key: "core.roles.list_own", Scope: Global, Label: "List the own roles",
			Description: "See the names of the roles one has (directly or through a group).", Presets: []string{"authenticated"}},
		// person pages and the menu on names: together with the rules
		// for finding people (core.users.list_all / list_own)
		Def{Key: "core.people.view", Scope: Global, Label: "Open people",
			Description: "Open the page of a person and the menu on names (business card), for the people one may find.", Presets: []string{"authenticated"}},
		Def{Key: "core.people.email", Scope: Global, Label: "See e-mail addresses of people",
			Description: "See the e-mail address on person pages when the settings show addresses only with this permission. Addresses people hide stay hidden."},
		Def{Key: "core.photos.view", Scope: Global, Label: "See all profile photos",
			Description: "See every profile photo, also those their owners show to nobody (e.g. for identity checks)."},
		Def{Key: "core.groups.manage", Scope: Global, Label: "Manage groups", Description: "Create and edit groups and their members.",
			Implies: []string{"core.users.list_all", "core.groups.list_all", "core.roles.list_all", "core.groups.publish"}},
		// groups of a category are managed there (core.categories.members);
		// using one on the whole site is a decision for the site
		Def{Key: "core.groups.publish", Scope: Global, Label: "Publish groups of categories",
			Description: "Let a group of a category be used on the whole site, or take that back."},
		Def{Key: "core.roles.manage", Scope: Global, Label: "Manage roles and their permissions",
			Description: "Create and edit roles, assign global permissions. Only administrators may grant permissions they do not have themselves.",
			Implies:     []string{"core.roles.list_all"}},
		Def{Key: "core.settings.manage", Scope: Global, Label: "Change settings", Description: "Site, languages, sign-in, retention and plugin settings."},
		Def{Key: "core.plugins.manage", Scope: Global, Label: "Manage plugins and updates", Description: "Enable, disable, install, build and update plugins, restart the server, background jobs."},
		Def{Key: "core.plugins.connections.shared.manage", Scope: Global, Label: "Set up connections of the wiki",
			Description: "Connect plugins at services for the whole wiki (connections of the instance) and remove such connections. Every reader of a page may then see what a block shows through it, guests too."},
		Def{Key: "core.plugins.connections.shared.use", Scope: Global, Label: "Let blocks use the connection of the wiki",
			Description: "Set a list from a source of a plugin to the connection of the wiki. Then every reader of the page sees it, guests too."},
		Def{Key: "core.mail.manage", Scope: Global, Label: "Manage e-mail", Description: "E-mail settings, outbox and test messages."},
		Def{Key: "core.webhooks.manage", Scope: Global, Label: "Manage webhooks"},
		Def{Key: "core.license.manage", Scope: Global, Label: "Manage the license"},
		Def{Key: "core.import.run", Scope: Global, Label: "Import content from other systems",
			Description: "Upload import files (.ewikiimport), check them and import their content. Every element is still checked with the own rights."},
		Def{Key: "core.system.manage", Scope: Global, Label: "System status", Description: "Database, guest cache and system information."},
		Def{Key: "core.audit.view", Scope: Global, Label: "View the audit log"},
		Def{Key: "core.keys.view", Scope: Global, Label: "View keys and certificates",
			Description: "The inventory of keys, certificates and secrets with the quantum traffic light (facts only, never a secret)."},
		Def{Key: "core.keys.manage", Scope: Global, Label: "Manage keys and certificates",
			Description: "Renew keys (a new version signs, the old one only verifies) and get the warnings before keys and certificates end.",
			Implies:     []string{"core.keys.view"}},
		Def{Key: "core.keys.approve", Scope: Global, Label: "Approve key actions",
			Description: "Approve or veto requests of others for critical key actions, such as renewing the seal, each vote with a signature.",
			Implies:     []string{"core.keys.view"}},
		Def{Key: "core.audit.manage", Scope: Global, Label: "Configure the audit log", Description: "What is logged, retention and forwarding to other systems.",
			Implies: []string{"core.audit.view"}},
		Def{Key: "core.i18n.manage", Scope: Global, Label: "Manage languages and translate the user interface",
			Description: "Add and remove languages, translate the user interface into all languages, import and export translations."},
		Def{Key: "core.trash.manage", Scope: Global, Label: "Empty the trash", Description: "Permanently delete objects in the trash."},
		Def{Key: "core.elements.admin", Scope: Global, Label: "Element overview", Description: "List all elements with their short URLs and tags and the types in use with their uses in the administration."},
		Def{Key: "core.watches.assign", Scope: Global, Label: "Assign watches", Description: "Make users, groups and roles watch categories and elements (mandatory or optional).",
			Implies: []string{"core.users.list_all", "core.groups.list_all", "core.roles.list_all"}},
		Def{Key: "core.templates.global", Scope: Global, Label: "Save templates for everybody"},
		// the top level in single permissions (decision of the project owner,
		// 04.12.2026); the category administrator has all of them. They act
		// on the top-level categories only, never on what lies below.
		Def{Key: "core.categories.create_top", Scope: Global, Label: "Create top-level categories",
			Description: "Create new top-level categories (and manage them), without managing all categories."},
		Def{Key: "core.categories.arrange_top", Scope: Global, Label: "Arrange the top level",
			Description: "Order the top-level categories, move categories to the top level and copy them there."},
		Def{Key: "core.categories.settings_top", Scope: Global, Label: "Edit all top-level categories",
			Description: "Change name, description, look and settings of every top-level category one may see (not the categories below)."},
		Def{Key: "core.categories.delete_top", Scope: Global, Label: "Delete top-level categories",
			Description: "Put top-level categories one may see in the trash and restore them."},
		Def{Key: "core.spaces.personal", Scope: Global, Label: "Create a personal space",
			Description: "Create one own space (top-level category) that only its owner sees until they share it."},
	)
}

// pageRights are further category permissions (decision of the owner of
// 03.12.2026): given alone, in no template unless stated.
var pageRights = []Def{
	{Key: "core.elements.delete_own", Scope: Category, Label: "Delete own pages",
		Description: "Put the pages one created oneself in the trash, without the permission to delete."},
	{Key: "core.elements.restrict", Scope: Category, CategoryOnly: true, Label: "Set the rights of single pages",
		Description: "Give and change the rights of the pages one may view, without giving rights on the category."},
	// files: separate from editing the text of pages (decision of the
	// project owner, 04.12.2026); all three in the template editor
	{Key: "core.files.add", Scope: Category, Presets: []string{Editor}, Label: "Add files",
		Description: "Upload files to the media library of the category and attach files to pages."},
	{Key: "core.files.edit", Scope: Category, Presets: []string{Editor}, Label: "Edit files",
		Description: "Change the files of the category: texts, new versions, image editor."},
	{Key: "core.files.delete", Scope: Category, Presets: []string{Editor}, Label: "Delete files",
		Description: "Delete the files of the category and pages of the type file."},
}

// Parts of managing a category that code refers to by name.
const (
	PartSettings = "core.categories.settings"
	PartLook     = "core.categories.look"
	PartDelete   = "core.categories.delete"
)

// The single permissions of the top level (global).
const (
	CreateTop   = "core.categories.create_top"
	ArrangeTop  = "core.categories.arrange_top"
	SettingsTop = "core.categories.settings_top"
	DeleteTop   = "core.categories.delete_top"
)

// The single permissions of files (see pageRights).
const (
	FilesAdd    = "core.files.add"
	FilesEdit   = "core.files.edit"
	FilesDelete = "core.files.delete"
)

// manageParts are the parts of managing a category (decision of the owner of
// 03.12.2026): whoever has manage has all of them, and each can be granted
// alone. Changing permissions (rules) and seeing invisible categories stay
// with manage itself, because whoever changes rules can give themselves
// everything.
var manageParts = []Def{
	{Key: "core.categories.settings", Scope: Category, ManagePart: true, Label: "Edit the category",
		Description: "Name, description, tags, short address, feed and translations of the category."},
	{Key: "core.categories.look", Scope: Category, ManagePart: true, Label: "Change the look of the category",
		Description: "Website template, logo, accent colour, navigation, placements and start page."},
	{Key: "core.categories.policy", Scope: Category, ManagePart: true, Label: "Set the rules of the category",
		Description: "Classification, file protection, toolbar, allowed element types and macros, and the language of new elements."},
	{Key: "core.categories.content", Scope: Category, ManagePart: true, Label: "Arrange the category",
		Description: "Create, reorder and copy subcategories, import below it, and its trash."},
	{Key: "core.categories.archive", Scope: Category, ManagePart: true, Label: "Archive the category",
		Description: "Archive the category with everything in it and restore it."},
	{Key: "core.categories.delete", Scope: Category, ManagePart: true, Label: "Delete the category",
		Description: "Move the category itself to the trash."},
	{Key: "core.categories.members", Scope: Category, ManagePart: true, Label: "Manage the members of the category",
		Description: "Answer requests for access and manage the groups of the category."},
	{Key: "core.templates.manage", Scope: Category, ManagePart: true, Label: "Manage page templates",
		Description: "Create, change and delete the page templates of the category."},
	{Key: "core.insights.view", Scope: Category, ManagePart: true, Label: "View the insights",
		Description: "Views, popular and outdated pages of the category."},
	{Key: "core.export.category", Scope: Category, ManagePart: true, Label: "Export the category",
		Description: "Export the category with everything below it."},
}
