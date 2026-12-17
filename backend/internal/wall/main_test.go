package wall_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"
)

// The family's time zone, whatever the machine's: the calendar's days are local ones.
func TestMain(m *testing.M) {
	zurich, err := time.LoadLocation("Europe/Zurich")
	if err == nil {
		time.Local = zurich
		err = pictures.Start()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
