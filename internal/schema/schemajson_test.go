package schema

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"
)

func TestSchemaJSONMatchesTypeTable(t *testing.T) {
	b, err := os.ReadFile("../../envbouncer.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Defs struct {
			Rule struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"rule"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	props := s.Defs.Rule.Properties
	got := append([]string(nil), props["type"].Enum...)
	var want []string
	for name := range types {
		want = append(want, name)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("type enum %v, want %v", got, want)
	}
	wantProps := map[string]bool{"type": true, "required": true, "values": true}
	for k := range genericOpts {
		wantProps[k] = true
	}
	for _, ts := range types {
		for k := range ts.opts {
			wantProps[k] = true
		}
	}
	for k := range wantProps {
		if _, ok := props[k]; !ok {
			t.Errorf("schema.json lacks option %q", k)
		}
	}
	for k := range props {
		if !wantProps[k] {
			t.Errorf("schema.json has unknown option %q", k)
		}
	}
}
