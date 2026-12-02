package sqlitefile

import (
	"slices"
	"testing"
)

func TestTokensPreserveQuotedText(t *testing.T) {
	source := "CREATE TABLE A /* ignored */ (k TEXT DEFAULT '--X''Y', [Mixed] INT) -- ignored\n"
	want := []string{"create", "table", "a", "(", "k", "text", "default", "'--X''Y'", ",", "[Mixed]", "int", ")"}
	if got := Tokens(source); !slices.Equal(got, want) {
		t.Fatalf("tokens = %q, want %q", got, want)
	}
}

func TestTokens(t *testing.T) {
	got := Tokens("CREATE TABLE [name]]extra")
	want := []string{"create", "table", "[name]", "]", "extra"}
	if !slices.Equal(got, want) {
		t.Fatalf("tokens = %q, want %q", got, want)
	}
}
