package opt_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/opt"
)

type trial struct {
	Shop  opt.Of[string] `json:"shop"`
	Price opt.Of[int64]  `json:"price"`
}

func TestOptTellsMissingFromNull(t *testing.T) {
	for body, want := range map[string]opt.Of[string]{
		`{}`:            {},
		`{"shop":null}`: {Set: true, Null: true},
		`{"shop":"x"}`:  {Set: true, Value: "x"},
		`{"shop":""}`:   {Set: true},
	} {
		var got trial
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.Shop != want {
			t.Errorf("%s: %+v, %v; want %+v", body, got.Shop, err, want)
		}
	}
}

// The error ends up in the 422, which never repeats what was sent.
func TestOptRefusesWithoutRepeatingWhatWasSent(t *testing.T) {
	var got trial
	err := json.Unmarshal([]byte(`{"price":4711.5}`), &got)
	if err == nil {
		t.Fatalf("4711.5 was taken as %+v", got.Price)
	}
	if strings.Contains(err.Error(), "4711") {
		t.Errorf("the error repeats the value: %v", err)
	}
	if got.Price.Set {
		t.Errorf("a refused value counts as sent: %+v", got.Price)
	}
}
