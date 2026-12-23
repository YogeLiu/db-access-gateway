package sqlguard

import (
	"errors"
	"regexp"
	"strings"

	"github.com/xwb1989/sqlparser"
	"github.com/yogel/db-access-gateway/internal/authz"
)

var explainPrefix = regexp.MustCompile(`(?is)^EXPLAIN\s+(?:FORMAT\s*=\s*TRADITIONAL\s+)?(.+)$`)

func inspectExplain(sqlText, databaseName string) (Plan, error) {
	match := explainPrefix.FindStringSubmatch(sqlText)
	if match == nil {
		return Plan{}, errors.New("only EXPLAIN [FORMAT=TRADITIONAL] SELECT is allowed")
	}
	plan, err := inspectStatement(match[1], databaseName)
	if err != nil {
		return Plan{}, err
	}
	if plan.Kind != "select" {
		return Plan{}, errors.New("only EXPLAIN SELECT is allowed")
	}
	plan.ExplainedSQL = plan.SQL
	// Never inherit a session's JSON/TREE default, which can include predicate values.
	plan.SQL = "EXPLAIN FORMAT=TRADITIONAL " + plan.SQL
	plan.Kind = "explain"
	return plan, nil
}

func inspectShowIndex(sqlText, databaseName string) (Plan, error) {
	invalid := errors.New("only SHOW INDEX|INDEXES|KEYS FROM|IN table [FROM|IN database] is allowed")
	// Executable comments are expanded by Scan; exclude them before tokenization.
	if strings.Contains(sqlText, "/*") {
		return Plan{}, invalid
	}
	tokenizer := sqlparser.NewStringTokenizer(sqlText)
	type token struct {
		kind int
		text string
	}
	tokens := make([]token, 0, 8)
	for {
		kind, value := tokenizer.Scan()
		if kind == 0 {
			break
		}
		if kind == sqlparser.COMMENT || kind == sqlparser.LEX_ERROR || len(tokens) == 8 {
			return Plan{}, invalid
		}
		tokens = append(tokens, token{kind, string(value)})
	}
	if len(tokens) > 0 && tokens[len(tokens)-1].kind == ';' {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) < 4 || tokens[0].kind != sqlparser.SHOW {
		return Plan{}, invalid
	}
	indexKeyword := tokens[1].kind == sqlparser.INDEX || tokens[1].kind == sqlparser.KEYS ||
		tokens[1].kind == sqlparser.ID && strings.EqualFold(tokens[1].text, "indexes")
	sourceKeyword := tokens[2].kind == sqlparser.FROM || tokens[2].kind == sqlparser.IN
	if !indexKeyword || !sourceKeyword || tokens[3].kind != sqlparser.ID {
		return Plan{}, invalid
	}
	table, database := tokens[3].text, databaseName
	if len(tokens) == 6 && tokens[4].kind == '.' && tokens[5].kind == sqlparser.ID {
		database, table = table, tokens[5].text
	} else if len(tokens) == 6 && (tokens[4].kind == sqlparser.FROM || tokens[4].kind == sqlparser.IN) && tokens[5].kind == sqlparser.ID {
		database = tokens[5].text
	} else if len(tokens) != 4 {
		return Plan{}, invalid
	}
	if _, denied := systemSchemas[strings.ToLower(database)]; denied {
		return Plan{}, errors.New("system schema is not available")
	}
	if !strings.EqualFold(database, databaseName) {
		return Plan{}, errors.New("cross-database access is not allowed")
	}
	name := sqlparser.TableName{Qualifier: sqlparser.NewTableIdent(databaseName), Name: sqlparser.NewTableIdent(table)}
	return Plan{Action: authz.SchemaRead, Kind: "show_index", SQL: "SHOW INDEX FROM " + sqlparser.String(name)}, nil
}
