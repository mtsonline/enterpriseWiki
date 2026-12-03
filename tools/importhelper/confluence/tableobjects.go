package confluence

import (
	"errors"
	"io"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// The Cloud variant exports its database as one table per file (CSV). The
// tables hold the same objects as the XML format, a row per object. To
// build the import file from them with the same code, every row is turned
// into the object the XML format would hold: tableObjects passes such
// objects to a function, table by table.

// tableClass says how the rows of a table become objects: the class, the
// column with the id, columns that become properties (column -> property)
// and columns that refer to another object (column -> property, class).
type tableClass struct {
	class string
	id    string
	props map[string]string
	refs  map[string][2]string
}

const userClass = "ConfluenceUserImpl"

// rowClasses: value of the column contenttype -> class.
var rowClasses = map[string]string{"PAGE": "Page", "BLOGPOST": "BlogPost", "COMMENT": "Comment", "ATTACHMENT": "Attachment", "SPACEDESCRIPTION": "SpaceDescription"}

// tableClasses are the tables the import file is built from, in the order
// they are read.
var tableClasses = []struct {
	table string
	tableClass
}{
	{"user_mapping", tableClass{class: userClass, id: "user_key", props: map[string]string{"username": "name"}}},
	{"cwd_user", tableClass{class: "InternalUser", id: "id", props: map[string]string{"user_name": "name", "display_name": "displayName", "email_address": "emailAddress"}}},
	{"cwd_group", tableClass{class: "InternalGroup", id: "id", props: map[string]string{"group_name": "name"}}},
	{"cwd_membership", tableClass{class: "HibernateMembership", id: "id", refs: map[string][2]string{"parent_id": {"parentGroup", "InternalGroup"}, "child_user_id": {"userMember", "InternalUser"}}}},
	{"spaces", tableClass{class: "Space", id: "spaceid", props: map[string]string{"spacename": "name", "spacekey": "key", "spacestatus": "spaceStatus", "spacetype": "spaceType"},
		refs: map[string][2]string{"homepage": {"homePage", "Page"}}}},
	{"content", tableClass{id: "contentid",
		props: map[string]string{"title": "title", "version": "version", "content_status": "contentStatus", "versioncomment": "versionComment",
			"creationdate": "creationDate", "lastmoddate": "lastModificationDate", "child_position": "position"},
		refs: map[string][2]string{"prevver": {"originalVersion", "Page"}, "parentid": {"parent", "Page"}, "spaceid": {"space", "Space"},
			"pageid": {"containerContent", "Page"}, "creator": {"creator", userClass}, "lastmodifier": {"lastModifier", userClass}}}},
	{"contentproperties", tableClass{class: "ContentProperty", id: "propertyid", props: map[string]string{"propertyname": "name", "stringval": "stringValue"},
		refs: map[string][2]string{"contentid": {"content", "Page"}}}},
	{"label", tableClass{class: "Label", id: "labelid", props: map[string]string{"name": "name", "namespace": "namespace"}}},
	{"content_label", tableClass{class: "Labelling", id: "id", props: map[string]string{"creationdate": "creationDate"},
		refs: map[string][2]string{"labelid": {"label", "Label"}, "contentid": {"content", "Page"}, "owner": {"owningUser", userClass}}}},
	{"spacepermissions", tableClass{class: "SpacePermission", id: "permid",
		props: map[string]string{"permtype": "type", "permgroupname": "group", "permalluserssubject": "allUsersSubject", "externalgroupid": "externalGroup", "active": "active"},
		refs:  map[string][2]string{"spaceid": {"space", "Space"}, "permusername": {"userSubject", userClass}}}},
	// roles of the Cloud variant: a role is a set of permissions, an
	// assignment gives a role to a person or a group in one space
	{"spaceroles", tableClass{class: "SpaceRole", id: "role_id", props: map[string]string{"name": "name", "translation_tag": "tag", "deleted_id": "deleted"}}},
	{"spacerole_permissions", tableClass{class: "SpaceRolePermission", id: "row_id", props: map[string]string{"role_id": "role", "permission_id": "permission", "deleted_id": "deleted"}}},
	{"spacerole_assignments", tableClass{class: "SpaceRoleAssignment", id: "row_id",
		props: map[string]string{"principal_id": "principal", "principal_type": "principalType", "role_id": "role", "groupname": "group", "deleted_id": "deleted"},
		refs:  map[string][2]string{"space_id": {"space", "Space"}}}},
	{"content_perm_set", tableClass{class: "ContentPermissionSet", id: "id", props: map[string]string{"cont_perm_type": "type"}, refs: map[string][2]string{"content_id": {"owningContent", "Page"}}}},
	{"content_perm", tableClass{class: "ContentPermission", id: "id", props: map[string]string{"cp_type": "type", "groupname": "groupName"},
		refs: map[string][2]string{"username": {"userSubject", userClass}, "cps_id": {"owningSet", "ContentPermissionSet"}}}},
	{"notifications", tableClass{class: "Notification", id: "notificationid", props: map[string]string{"creationdate": "creationDate"},
		refs: map[string][2]string{"contentid": {"content", "Page"}, "spaceid": {"space", "Space"}, "username": {"receiver", userClass}}}},
	{"likes", tableClass{class: "LikeEntity", id: "id", props: map[string]string{"creationdate": "creationDate"},
		refs: map[string][2]string{"contentid": {"content", "Page"}, "username": {"user", userClass}}}},
	{"pagetemplates", tableClass{class: "PageTemplate", id: "templateid", props: map[string]string{"templatename": "name", "templatedesc": "description", "content": "content"},
		refs: map[string][2]string{"spaceid": {"space", "Space"}}}},
	{"bodycontent", tableClass{class: "BodyContent", id: "bodycontentid", props: map[string]string{"body": "body", "bodytypeid": "bodyType"},
		refs: map[string][2]string{"contentid": {"content", "Page"}}}},
}

// cdata writes a value as a CDATA section.
func cdata(b *strings.Builder, v string) {
	b.WriteString("<![CDATA[" + strings.ReplaceAll(v, "]]>", "]]]]><![CDATA[>") + "]]>")
}

// rowObject builds the object of one row and reads it like an object of
// the XML format. It returns nil for rows that are no object the import
// file is built from.
func (e *Export) rowObject(tc *tableClass, rec map[string]string) (*Node, error) {
	class := tc.class
	if class == "" {
		if class = rowClasses[strings.ToUpper(rec["contenttype"])]; class == "" {
			return nil, nil
		}
	}
	id := rec[tc.id]
	if id == "" {
		return nil, nil
	}
	var b strings.Builder
	idName := "id"
	if class == userClass {
		idName = "key"
	}
	b.WriteString(`<object class="` + class + `" package="table"><id name="` + idName + `">`)
	cdata(&b, id)
	b.WriteString(`</id>`)
	for col, prop := range tc.props {
		if v, ok := rec[col]; ok && v != "" {
			b.WriteString(`<property name="` + prop + `">`)
			cdata(&b, v)
			b.WriteString(`</property>`)
		}
	}
	for col, ref := range tc.refs {
		if v := rec[col]; v != "" {
			name := "id"
			if ref[1] == userClass {
				name = "key"
			}
			b.WriteString(`<property name="` + ref[0] + `" class="` + ref[1] + `" package="table"><id name="` + name + `">`)
			cdata(&b, v)
			b.WriteString(`</id></property>`)
		}
	}
	b.WriteString(`</object>`)
	sc := xmlscan.NewString(b.String())
	tok, err := sc.Next()
	if err != nil {
		return nil, err
	}
	n := &Node{Start: tok}
	budget := e.lim.MaxObjectBytes
	if err := e.readNode(sc, n, 1, &budget); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return n, nil
}

// tableObjects passes the objects of the tables to object. With bodies it
// reads the bodies only, else everything but the bodies.
func (e *Export) tableObjects(bodies bool, object func(*Node) error) error {
	for i := range tableClasses {
		tc := &tableClasses[i]
		if (tc.class == "BodyContent") != bodies {
			continue
		}
		if _, err := e.readTable(tc.table, func(_ []string, rec map[string]string) error {
			n, err := e.rowObject(&tc.tableClass, rec)
			if err != nil || n == nil {
				return err
			}
			return object(n)
		}); err != nil {
			return err
		}
	}
	return nil
}
