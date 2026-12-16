package api_test

import (
	"os"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
)

// testdata/routes.txt is what the contract check (scripts/contract_session.py) takes for the routes there are: it
// compares them with Python's and wants each to be met.
func TestTheContractCheckKnowsEveryRoute(t *testing.T) {
	var routes strings.Builder
	for _, route := range api.Routes(apitest.New(t, nil).Handler) {
		routes.WriteString(route.Method + " " + route.Path + "\n")
	}
	known, err := os.ReadFile("testdata/routes.txt")
	if err != nil || string(known) != routes.String() {
		t.Errorf("testdata/routes.txt (%v) isn't the API's list, which is:\n%s", err, &routes)
	}
}
