package db

import (
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// Violation describes a Geo-Ready PostgreSQL schema guardrail failure.
type Violation struct {
	File    string
	Rule    string
	Message string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s [%s]: %s", v.File, v.Rule, v.Message)
}

var (
	reLineComment   = regexp.MustCompile(`--[^\n]*`)
	reBlockComment  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reCreateTable   = regexp.MustCompile(`(?is)^CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-zA-Z0-9_."]+)\s*\((.*)\)\s*$`)
	rePartitionBy   = regexp.MustCompile(`(?is)\s+PARTITION\s+BY\s+(?:RANGE|LIST|HASH)\s*\(([^)]+)\)\s*$`)
	rePrimaryKey    = regexp.MustCompile(`(?is)\bPRIMARY\s+KEY\s*\(([^)]+)\)`)
	reSerial        = regexp.MustCompile(`(?i)\b(?:SMALL|BIG)?SERIAL\b|\bGENERATED\s+(?:ALWAYS|BY\s+DEFAULT)\s+AS\s+IDENTITY\b`)
	reCreateIndex   = regexp.MustCompile(`(?is)^CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?[a-zA-Z0-9_."]+\s+ON\s+[a-zA-Z0-9_."]+\s*(?:USING\s+[a-zA-Z0-9_]+\s*)?\(([^)]+)\)`)
	reAdvisoryLock  = regexp.MustCompile(`(?i)\bpg_(?:try_)?advisory_(?:xact_)?lock(?:_shared)?\b`)
	reListenNotify  = regexp.MustCompile(`(?i)^\s*(?:LISTEN|NOTIFY)\b`)
	reCreateExt     = regexp.MustCompile(`(?i)^\s*CREATE\s+EXTENSION\b`)
	reWhitespace    = regexp.MustCompile(`\s+`)
	reColumnCleanup = regexp.MustCompile(`(?i)\s+(?:ASC|DESC|NULLS\s+FIRST|NULLS\s+LAST).*$`)
)

// ValidateMigrationsDir scans every *.sql file under root and checks all Geo-Ready guardrails.
func ValidateMigrationsDir(root string) ([]Violation, error) {
	fsys := os.DirFS(root)
	files, err := collectSQLFiles(fsys)
	if err != nil {
		return nil, err
	}
	var all []Violation
	for _, relPath := range files {
		raw, err := fs.ReadFile(fsys, relPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", relPath, err)
		}
		all = append(all, ValidateMigrationSQL(relPath, string(raw))...)
	}
	return all, nil
}

// ValidateMigrationSQL checks a single SQL migration script against Stravin's Geo-Ready guardrails.
func ValidateMigrationSQL(file, sqlText string) []Violation {
	cleaned := reBlockComment.ReplaceAllString(sqlText, "")
	cleaned = reLineComment.ReplaceAllString(cleaned, "")

	var violations []Violation
	for _, rawStmt := range strings.Split(cleaned, ";") {
		stmt := strings.TrimSpace(rawStmt)
		if stmt == "" {
			continue
		}

		if reAdvisoryLock.MatchString(stmt) {
			violations = append(violations, Violation{
				File:    file,
				Rule:    "no-advisory-locks",
				Message: "Postgres advisory locks are forbidden for YugabyteDB/CockroachDB compatibility",
			})
		}
		if reListenNotify.MatchString(stmt) {
			violations = append(violations, Violation{
				File:    file,
				Rule:    "no-listen-notify",
				Message: "LISTEN/NOTIFY is forbidden; use NATS JetStream for async events",
			})
		}
		if reCreateExt.MatchString(stmt) {
			violations = append(violations, Violation{
				File:    file,
				Rule:    "no-postgres-extensions",
				Message: "CREATE EXTENSION is forbidden in Geo-Ready migrations",
			})
		}

		tableStmt, partColsRaw := stmt, ""
		if pm := rePartitionBy.FindStringSubmatchIndex(stmt); pm != nil {
			partColsRaw = stmt[pm[2]:pm[3]]
			tableStmt = strings.TrimSpace(stmt[:pm[0]])
		}
		if m := reCreateTable.FindStringSubmatch(tableStmt); m != nil {
			tableName, body := m[1], m[2]
			violations = append(violations, validateCreateTable(file, tableName, body, partColsRaw)...)
		}

		if m := reCreateIndex.FindStringSubmatch(stmt); m != nil {
			cols := parseColumnList(m[1])
			if len(cols) == 0 || cols[0] != "tenant_id" {
				violations = append(violations, Violation{
					File:    file,
					Rule:    "index-leading-tenant-id",
					Message: fmt.Sprintf("secondary index must lead with tenant_id, got (%s)", strings.Join(cols, ", ")),
				})
			}
		}
	}
	return violations
}

func validateCreateTable(file, tableName, body, partColsRaw string) []Violation {
	var violations []Violation
	if reSerial.MatchString(body) {
		violations = append(violations, Violation{
			File:    file,
			Rule:    "no-serial-sequences",
			Message: fmt.Sprintf("table %s uses SERIAL/BIGSERIAL/IDENTITY; use ULID/UUIDv7 text IDs", tableName),
		})
	}

	pkMatch := rePrimaryKey.FindStringSubmatch(body)
	if pkMatch == nil {
		violations = append(violations, Violation{
			File:    file,
			Rule:    "composite-primary-key",
			Message: fmt.Sprintf("table %s must declare composite PRIMARY KEY (tenant_id, id)", tableName),
		})
		return violations
	}

	pkCols := parseColumnList(pkMatch[1])
	partCols := parseColumnList(partColsRaw)
	if len(partCols) == 0 {
		if len(pkCols) != 2 || pkCols[0] != "tenant_id" || pkCols[1] != "id" {
			violations = append(violations, Violation{
				File:    file,
				Rule:    "composite-primary-key",
				Message: fmt.Sprintf("table %s PRIMARY KEY must be (tenant_id, id), got (%s)", tableName, strings.Join(pkCols, ", ")),
			})
		}
		return violations
	}

	// Range/list/hash partitioned tables must still lead with (tenant_id, id) and include the partition key(s).
	wantCols := append([]string{"tenant_id", "id"}, partCols...)
	if len(pkCols) != len(wantCols) {
		violations = append(violations, Violation{
			File:    file,
			Rule:    "composite-primary-key",
			Message: fmt.Sprintf("partitioned table %s PRIMARY KEY must be (%s), got (%s)", tableName, strings.Join(wantCols, ", "), strings.Join(pkCols, ", ")),
		})
		return violations
	}
	for i := range wantCols {
		if pkCols[i] != wantCols[i] {
			violations = append(violations, Violation{
				File:    file,
				Rule:    "composite-primary-key",
				Message: fmt.Sprintf("partitioned table %s PRIMARY KEY must be (%s), got (%s)", tableName, strings.Join(wantCols, ", "), strings.Join(pkCols, ", ")),
			})
			break
		}
	}
	return violations
}

func parseColumnList(raw string) []string {
	parts := strings.Split(raw, ",")
	cols := make([]string, 0, len(parts))
	for _, p := range parts {
		col := strings.TrimSpace(p)
		col = reColumnCleanup.ReplaceAllString(col, "")
		col = strings.Trim(col, `"`)
		col = strings.ToLower(strings.TrimSpace(reWhitespace.ReplaceAllString(col, " ")))
		if col != "" {
			cols = append(cols, col)
		}
	}
	return cols
}
