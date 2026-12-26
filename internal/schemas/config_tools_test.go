package schemas

import (
	"errors"
	"testing"
)

func TestConfigMaxFileBytes(t *testing.T) {
	t.Parallel()

	const table = "[system]\n[tools]\n"
	accepted := map[string]int{
		table:                                 4194304,
		table + "max_file_bytes = 1024\n":     1024,
		table + "max_file_bytes = 33554432\n": 33554432,
	}
	for source, want := range accepted {
		if got := mustDecodeConfig(t, []byte(source)).Tools.MaxFileBytes; got != want {
			t.Errorf("max_file_bytes of %q = %d, want %d", source, got, want)
		}
	}
	if got := mustDecodeConfig(t, []byte("[system]\n")).Tools.MaxFileBytes; got != 4194304 {
		t.Errorf("default max_file_bytes = %d, want 4194304", got)
	}
	for _, value := range []string{"1023", "33554433", "2048.5", "-1", `"4096"`} {
		_, err := DecodeConfig([]byte(table+"max_file_bytes = "+value+"\n"), DefaultLimits())
		if _, ok := errors.AsType[*ValidationError](err); !ok {
			t.Errorf("max_file_bytes = %s error = %v, want a validation error", value, err)
		}
	}
}
