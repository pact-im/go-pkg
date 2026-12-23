package process_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// Minimal Quint ITF JSON decoders using encoding/json/v2 shared across the
// model replay tests.

type itfInt int64

func (n *itfInt) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw struct {
		BigInt string `json:"#bigint"`
	}
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return err
	}
	v, err := strconv.ParseInt(raw.BigInt, 10, 64)
	if err != nil {
		return err
	}
	*n = itfInt(v)
	return nil
}

type itfTag struct {
	Tag   string         `json:"tag"`
	Value jsontext.Value `json:"value"`
}

type itfOption[T any] struct {
	Value T
	Valid bool
}

func (o *itfOption[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw itfTag
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return err
	}
	switch raw.Tag {
	case "None":
		*o = itfOption[T]{}
		return nil
	case "Some":
		var v T
		if err := json.Unmarshal(raw.Value, &v); err != nil {
			return err
		}
		*o = itfOption[T]{Value: v, Valid: true}
		return nil
	default:
		return fmt.Errorf("unexpected option tag %q", raw.Tag)
	}
}

func (o itfOption[T]) must(t *testing.T) T {
	t.Helper()
	if !o.Valid {
		t.Fatal("expected Some pick, got None")
	}
	return o.Value
}

type itfMap[K comparable, V any] map[K]V

func (m *itfMap[K, V]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw struct {
		Entries [][2]jsontext.Value `json:"#map"`
	}
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return err
	}
	out := make(map[K]V, len(raw.Entries))
	for _, pair := range raw.Entries {
		var k K
		if err := json.Unmarshal(pair[0], &k); err != nil {
			return err
		}
		var v V
		if err := json.Unmarshal(pair[1], &v); err != nil {
			return err
		}
		out[k] = v
	}
	*m = out
	return nil
}

type itfTrace[S any] struct {
	name   string
	states []S
}

func loadITFTraces[S any](t *testing.T, pattern string) []itfTrace[S] {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", pattern))
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(paths) == 0 {
		t.Fatalf("no Quint traces matched testdata/%s", pattern)
	}
	traces := make([]itfTrace[S], 0, len(paths))
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open trace %s: %v", path, err)
		}
		var doc struct {
			States []S `json:"states"`
		}
		err = json.UnmarshalRead(f, &doc)
		_ = f.Close()
		if err != nil {
			t.Fatalf("unmarshal trace %s: %v", path, err)
		}
		traces = append(traces, itfTrace[S]{
			name:   filepath.Base(path),
			states: doc.States,
		})
	}
	return traces
}

func assertITFActionCoverage[S any](t *testing.T, traces []itfTrace[S], actionOf func(S) string, want []string) {
	t.Helper()
	seen := make(map[string]bool, len(want))
	for _, tr := range traces {
		for _, st := range tr.states {
			if act := actionOf(st); act != "" && act != "init" {
				seen[act] = true
			}
		}
	}
	wantSet := make(map[string]bool, len(want))
	var missing []string
	for _, act := range want {
		wantSet[act] = true
		if !seen[act] {
			missing = append(missing, act)
		}
	}
	var extra []string
	for act := range seen {
		if !wantSet[act] {
			extra = append(extra, act)
		}
	}
	slices.Sort(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("ITF action coverage mismatch: missing=%v extra=%v", missing, extra)
	}
}
