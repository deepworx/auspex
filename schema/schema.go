// Package schema ships the forward-only ClickHouse migrations (golang-migrate
// naming) that the warehouse operator applies. Auspex itself never runs DDL;
// the embedded files exist so tests apply exactly what is shipped.
package schema

import (
	"embed"
	"io/fs"
	"sort"
	"strings"
)

//go:embed *.up.sql
var files embed.FS

// Database is the database name the shipped files assume.
const Database = "auspex"

// Statements returns every statement of every migration in version order,
// rewritten to target database instead of Database.
func Statements(database string) ([]string, error) {
	names, err := fs.Glob(files, "*.up.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)

	var stmts []string
	for _, name := range names {
		data, err := files.ReadFile(name)
		if err != nil {
			return nil, err
		}
		sql := strings.NewReplacer(
			Database+".", database+".",
			"'"+Database+"'", "'"+database+"'",
		).Replace(string(data))
		for stmt := range strings.SplitSeq(sql, ";") {
			if hasSQL(stmt) {
				stmts = append(stmts, strings.TrimSpace(stmt))
			}
		}
	}
	return stmts, nil
}

func hasSQL(stmt string) bool {
	for line := range strings.SplitSeq(stmt, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "--") {
			return true
		}
	}
	return false
}
