package crossworkerintegration_test

import (
	"os"
	"testing"

	"github.com/leapmux/leapmux/util/accountpaths/accountpathstest"
)

// The tests keep the state of their instances out of the home directory of the
// person who runs them. See accountpathstest.Run.
func TestMain(m *testing.M) {
	os.Exit(accountpathstest.Run(m))
}
