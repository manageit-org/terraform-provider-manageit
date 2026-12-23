package compute_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

// Lengths are counted in characters, as the API counts them.
func TestNamesAreCountedInCharacters(t *testing.T) {
	f := fakeapi.New(t)
	name := strings.Repeat("\u0628", 200)
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, volume(name, 10, fmt.Sprintf("  description = %q", strings.Repeat("\u0628", 400))))},
	)
}
