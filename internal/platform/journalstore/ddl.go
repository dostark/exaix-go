package journalstore

import "github.com/dostark/exaix-go/internal/platform/sqlitefile"

// pinnedDDLTokens is the accepted activity definition, as SQLite stores it.
func pinnedDDLTokens() []string {
	statements := splitSchemaStatements(journalSchemaSQL)
	tokens := sqlitefile.Tokens(statements[0])
	for index := 0; index+2 < len(tokens); index++ {
		if tokens[index] == "if" && tokens[index+1] == "not" && tokens[index+2] == "exists" {
			return append(tokens[:index:index], tokens[index+3:]...)
		}
	}
	return tokens
}
