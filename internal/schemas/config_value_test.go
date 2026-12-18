package schemas

import (
	"reflect"
	"testing"
)

func TestDecodeConfigValueMatchesDecodeConfig(t *testing.T) {
	const document = "[system]\nlog_level = \"debug\"\nroot = \".\"\n" +
		"[planning]\ntools_enabled = true\nmax_tool_rounds = 3\n"
	fromBytes, err := DecodeConfig([]byte(document), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	value, err := DecodeTOML([]byte(document), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	fromValue, err := DecodeConfigValue(value, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromBytes, fromValue) {
		t.Fatalf("DecodeConfigValue = %+v, want %+v", fromValue, fromBytes)
	}
	deep := Value{Kind: KindString, Text: "x"}
	for range DefaultLimits().MaxNestingDepth + 1 {
		deep = Value{Kind: KindMap, Fields: map[string]Value{"a": deep}}
	}
	if _, err = DecodeConfigValue(deep, DefaultLimits()); err == nil {
		t.Fatal("over-deep value accepted")
	}
	wide := make([]Value, 0, DefaultLimits().MaxCollectionEntries+1)
	for range DefaultLimits().MaxCollectionEntries + 1 {
		wide = append(wide, Value{Kind: KindString, Text: "x"})
	}
	if _, err = DecodeConfigValue(Value{Kind: KindList, Items: wide}, DefaultLimits()); err == nil {
		t.Fatal("oversized collection accepted")
	}
}
