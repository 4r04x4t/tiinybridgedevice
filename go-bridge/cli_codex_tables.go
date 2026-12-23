//go:build !mips && !mipsle

package main

import (
	"fmt"
	"strings"
)

// tomlTable is one table of a TOML document.
type tomlTable struct {
	name []string // the header's key, one entry per part
	body []tomlStatement
	text string // header line and body, as written
}

// splitTOMLTables splits the part of a document that starts with a table
// header into its tables.
func splitTOMLTables(tables string) []tomlTable {
	var result []tomlTable
	for tables != "" {
		header, rest, _ := strings.Cut(tables, "\n")
		body, next := splitTOMLTopLevel(rest)
		result = append(result, tomlTable{
			name: tomlKeyParts(strings.TrimLeft(header, " \t[")),
			body: body,
			text: tables[:len(tables)-len(next)],
		})
		tables = next
	}
	return result
}

// tomlKeyParts splits the dotted key at the start of text. Quotes, and the
// spaces around the dots, are not part of the name: a."b" and a . b are one
// key.
func tomlKeyParts(text string) []string {
	var parts []string
	part := ""
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '.':
			parts, part = append(parts, part), ""
		case '"', '\'':
			end := tomlBasicStringEnd(text[i:])
			if c == '\'' {
				end = strings.IndexByte(text[i+1:], c) + 1
			}
			end = max(end, 1) // an unclosed quote at the end
			part += text[i+1 : i+end]
			i += end
		case ']', '=', '#', '\r', '\n':
			return append(parts, part)
		case ' ', '\t':
		default:
			part += text[i : i+1]
		}
	}
	return append(parts, part)
}

// tomlTableID makes a table name usable as a map key. A dot would not do: it
// may be part of a quoted name.
func tomlTableID(name []string) string { return strings.Join(name, "\x00") }

// definedTOMLTables returns the ids of all tables that doc defines: with a
// header, as an inline table or through a dotted key. The value is true for a
// key that is set with "=": TOML allows no table below it.
func definedTOMLTables(doc string) map[string]bool {
	top, tables := splitTOMLTopLevel(doc)
	defined := map[string]bool{}
	for _, table := range append([]tomlTable{{body: top}}, splitTOMLTables(tables)...) {
		defined[tomlTableID(table.name)] = false
		for _, statement := range table.body {
			if statement.key == "" {
				continue
			}
			name := append(table.name, tomlKeyParts(statement.key)...)
			for n := len(table.name) + 1; n <= len(name); n++ {
				defined[tomlTableID(name[:n])] = n == len(name)
			}
		}
	}
	return defined
}

// withoutDefinedTables drops the tables of snippet that existing defines
// already, because TOML forbids to define a table twice. It returns the
// headers it dropped. A table that existing leaves no room for is an error.
func withoutDefinedTables(snippet, existing string) (rest string, dropped []string, err error) {
	defined := definedTOMLTables(existing)
	_, tables := splitTOMLTopLevel(snippet)
	rest = strings.TrimSuffix(snippet, tables)
	for _, table := range splitTOMLTables(tables) {
		for n := 1; n < len(table.name); n++ {
			if parent := table.name[:n]; defined[tomlTableID(parent)] {
				key := strings.Join(parent, ".")
				return "", nil, fmt.Errorf("%s is an inline table, so nothing can be added to it; write it as [%s.<name>] tables and run the command again", key, key)
			}
		}
		if _, exists := defined[tomlTableID(table.name)]; !exists {
			rest += table.text
			continue
		}
		header, _, _ := strings.Cut(table.text, "\n")
		dropped = append(dropped, strings.TrimSpace(header))
	}
	return rest, dropped, nil
}
