package cardformula

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"
)

// The cases live in the web tree because both implementations read them: this file and
// web/src/lib/cardFormula.test.ts. A formula that the server accepts and the browser evaluates
// differently would show a reader a number nobody configured (ADR 0052 section 4).
type formulaCaseFile struct {
	Types map[string]string `json:"types"`
	Cases []struct {
		Formula string                     `json:"formula"`
		Refs    []string                   `json:"refs"`
		Text    bool                       `json:"text"`
		Env     map[string]json.RawMessage `json:"env"`
		Value   json.RawMessage            `json:"value"`
		Error   string                     `json:"error"`
		Pos     int                        `json:"pos"`
	} `json:"cases"`
}

func loadFormulaCases(t *testing.T) formulaCaseFile {
	t.Helper()
	raw, err := os.ReadFile("../../web/src/lib/cardFormulaCases.json")
	if err != nil {
		t.Fatal(err)
	}
	var f formulaCaseFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 40 {
		t.Fatalf("only %d cases: the shared table did not load", len(f.Cases))
	}
	return f
}

func TestCardFormulaSharedCases(t *testing.T) {
	t.Parallel()
	f := loadFormulaCases(t)
	for _, c := range f.Cases {
		p, ferr := Parse(c.Formula, f.Types)
		if c.Error != "" {
			if ferr == nil {
				t.Errorf("%q: accepted, want %s", c.Formula, c.Error)
				continue
			}
			if ferr.Code != c.Error || ferr.Pos != c.Pos {
				t.Errorf("%q: error %s at %d, want %s at %d", c.Formula, ferr.Code, ferr.Pos, c.Error, c.Pos)
			}
			continue
		}
		if ferr != nil {
			t.Errorf("%q: refused with %s at %d", c.Formula, ferr.Code, ferr.Pos)
			continue
		}
		if !slices.Equal(p.Refs, c.Refs) && !(len(p.Refs) == 0 && len(c.Refs) == 0) {
			t.Errorf("%q: refs %v, want %v", c.Formula, p.Refs, c.Refs)
		}
		if p.Text != c.Text {
			t.Errorf("%q: text %v, want %v", c.Formula, p.Text, c.Text)
		}
		env := map[string]Value{}
		for k, v := range c.Env {
			var n float64
			if json.Unmarshal(v, &n) == nil {
				env[k] = Value{Num: n, IsNum: true}
				continue
			}
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				t.Fatalf("%q: env %s: %v", c.Formula, k, err)
			}
			env[k] = Value{Str: s}
		}
		got, ok := p.Eval(env)
		var wantNum float64
		var wantStr string
		switch {
		case string(c.Value) == "null":
			if ok {
				t.Errorf("%q: value %+v, want none", c.Formula, got)
			}
		case json.Unmarshal(c.Value, &wantNum) == nil:
			if !ok || !got.IsNum || math.Abs(got.Num-wantNum) > 1e-12 {
				t.Errorf("%q: value %+v (ok=%v), want %v", c.Formula, got, ok, wantNum)
			}
		case json.Unmarshal(c.Value, &wantStr) == nil:
			if !ok || got.IsNum || got.Str != wantStr {
				t.Errorf("%q: value %+v (ok=%v), want %q", c.Formula, got, ok, wantStr)
			}
		default:
			t.Fatalf("%q: unreadable expected value %s", c.Formula, c.Value)
		}
	}
}
