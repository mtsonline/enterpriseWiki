// Package licenses recognises the licenses of third-party components and
// knows which of them the product may contain (CLAUDE.md, section 2): used
// by tools/notices for the core and the frontend and by tools/procheck for
// the Pro plugins.
package licenses

import (
	"os"
	"path/filepath"
	"strings"
)

// Files returns LICENSE, COPYING and NOTICE files of a module directory.
func Files(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := strings.ToUpper(e.Name())
		if e.IsDir() || !(strings.HasPrefix(n, "LICENSE") || strings.HasPrefix(n, "LICENCE") || strings.HasPrefix(n, "COPYING") || strings.HasPrefix(n, "NOTICE")) {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil { // #nosec G304 -- license files of Go modules (build tool)
			out = append(out, string(b))
		}
	}
	return out
}

// Allowed are the licenses the product may contain.
var Allowed = map[string]bool{"MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "Apache-2.0": true, "ISC": true, "Zlib": true, "Unlicense": true, "CC0-1.0": true, "Unicode-3.0": true,
	// approved by the project owner on 11.12.2026 (CLAUDE.md, section 2)
	"0BSD": true, "MIT-0": true, "BlueOak-1.0.0": true, "Python-2.0": true, "BSL-1.0": true}

// Classify recognises the common license texts (conservatively: anything
// unknown is reported and must be reviewed).
func Classify(t string) string {
	t = strings.Join(strings.Fields(t), " ")
	has := func(s ...string) bool {
		for _, x := range s {
			if !strings.Contains(t, x) {
				return false
			}
		}
		return true
	}
	switch {
	case has("GNU AFFERO GENERAL PUBLIC LICENSE"):
		return "AGPL"
	case has("GNU LESSER GENERAL PUBLIC LICENSE"), has("GNU LIBRARY GENERAL PUBLIC LICENSE"):
		return "LGPL"
	case has("GNU GENERAL PUBLIC LICENSE"):
		return "GPL"
	case has("Server Side Public License"):
		return "SSPL"
	case has("Business Source License"):
		return "BUSL"
	case has("Mozilla Public License"):
		return "MPL-2.0"
	case has("Apache License", "Version 2.0"):
		return "Apache-2.0"
	case has("Permission is hereby granted, free of charge"):
		return "MIT"
	case has("Redistribution and use in source and binary forms", "Neither the name"), has("Redistribution and use in source and binary forms", "names of its contributors"):
		return "BSD-3-Clause"
	case has("Redistribution and use in source and binary forms"):
		return "BSD-2-Clause"
	case has("Permission to use, copy, modify, and/or distribute this software for any purpose"), has("Permission to use, copy, modify, and distribute this software for any purpose"):
		return "ISC"
	case has("This software is provided 'as-is'", "altered source versions must be plainly marked"):
		return "Zlib"
	case has("This is free and unencumbered software released into the public domain"):
		return "Unlicense"
	case has("CC0 1.0 Universal"):
		return "CC0-1.0"
	}
	return "unknown"
}
