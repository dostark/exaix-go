package schemas_test

import (
	"encoding/json"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

type presenceSample struct {
	Name  schemas.Field[string]   `json:"name,omitzero"`
	Count schemas.Field[int64]    `json:"count,omitzero"`
	Tags  schemas.Field[[]string] `json:"tags,omitzero"`
}

func TestFieldJSONKeepsAbsentNullAndSetApart(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want presenceSample
		out  string
	}{
		{"absent", `{}`, presenceSample{}, `{}`},
		{"null", `{"name":null}`, presenceSample{Name: schemas.Null[string]()}, `{"name":null}`},
		{
			"set",
			`{"name":"a","count":0,"tags":[]}`,
			presenceSample{
				Name:  schemas.Set("a"),
				Count: schemas.Set(int64(0)),
				Tags:  schemas.Set([]string{}),
			},
			`{"name":"a","count":0,"tags":[]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got presenceSample
			if err := json.Unmarshal([]byte(tc.in), &got); err != nil {
				t.Fatalf("unmarshal %s: %v", tc.in, err)
			}
			if got.Name != tc.want.Name || got.Count != tc.want.Count || got.Tags.State != tc.want.Tags.State {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tc.out {
				t.Fatalf("marshal = %s, want %s", encoded, tc.out)
			}
		})
	}
}

func TestFieldJSONRejectsAWrongValueType(t *testing.T) {
	t.Parallel()

	var got presenceSample
	if err := json.Unmarshal([]byte(`{"count":"many"}`), &got); err == nil {
		t.Fatal("a string must not decode into an integer field")
	}
}
