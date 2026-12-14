package privacy

import (
	"regexp"
	"sort"
	"strings"
)

// PersonColumns finds the columns of the tables created in the SQL that
// name a person: a reference to users(id), a column whose name says it
// holds a person (user_id, created_by …), a number whose name says so
// without a reference (person, used_by, taken_by …: the account may be
// gone, so there is no reference) or an e-mail address. The
// completeness test runs it over all migrations; every column found must
// belong to a kind or be exempt.
func PersonColumns(sql string) []string {
	var out []string
	for _, m := range tableRe.FindAllStringSubmatch(sql, -1) {
		table := m[1]
		for _, line := range strings.Split(m[2], "\n") {
			line = strings.TrimSpace(line)
			f := strings.Fields(line)
			if len(f) < 2 || !identRe.MatchString(f[0]) || constraintWords[strings.ToUpper(f[0])] {
				continue
			}
			col := f[0]
			if usersRefRe.MatchString(line) || personNames[col] || (personNameRe.MatchString(col) && idTypes[strings.ToLower(strings.TrimRight(f[1], ","))]) {
				out = append(out, table+"."+col)
			}
		}
	}
	sort.Strings(out)
	return out
}

var (
	tableRe    = regexp.MustCompile(`(?s)CREATE TABLE (?:IF NOT EXISTS )?([a-z_][a-z0-9_]*) \((.*?)\n\);`)
	identRe    = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	usersRefRe = regexp.MustCompile(`REFERENCES users\s*\(\s*id\s*\)`)
	// personNames are names of columns that hold a person or a way to
	// reach one
	personNames = map[string]bool{
		"user_id": true, "uid": true, "created_by": true, "updated_by": true, "deleted_by": true,
		"changed_by": true, "actor_id": true, "author_id": true, "owner_id": true, "person_id": true,
		"set_by": true, "handled_by": true, "requested_by": true, "decided_by": true, "publish_by": true,
		"started_by": true, "definer_id": true, "email": true, "approved_by": true, "author": true,
		"username": true, "deputy_id": true, "actor": true,
	}
	// personNameRe: names of number columns that hold an account without
	// a reference (decision of 14.12.2026: "who did it" columns without a
	// reference to users were missed before)
	personNameRe    = regexp.MustCompile(`^(person|[a-z0-9_]*_person|[a-z0-9_]*person_id|[a-z0-9_]*_by|[a-z0-9_]*user_id|actor_id|owner_id)$`)
	idTypes         = map[string]bool{"bigint": true, "integer": true, "int": true, "int8": true, "int4": true}
	constraintWords = map[string]bool{"PRIMARY": true, "UNIQUE": true, "CHECK": true, "FOREIGN": true, "CONSTRAINT": true, "EXCLUDE": true}
)
