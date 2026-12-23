// Package acctest runs the provider with a real Terraform or OpenTofu binary
// against the fake API.
//
// Set TF_ACC_TERRAFORM_PATH to the binary; without it these tests are skipped.
package acctest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
	"github.com/manageit-org/terraform-provider-manageit/internal/provider"
)

// Main prepares the environment of a test package.
func Main(m *testing.M) {
	for _, name := range []string{"MANAGEIT_TOKEN", "MANAGEIT_BASE_URL", "MANAGEIT_PROJECT"} {
		_ = os.Unsetenv(name)
	}
	if path := os.Getenv("TF_ACC_TERRAFORM_PATH"); strings.Contains(filepath.Base(path), "tofu") {
		_ = os.Setenv("TF_ACC_PROVIDER_HOST", "registry.opentofu.org")
	}
	_ = os.Setenv("CHECKPOINT_DISABLE", "1")
	os.Exit(m.Run())
}

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"manageit": providerserver.NewProtocol6WithError(provider.NewWithOptions("test", provider.Options{
		PollInterval:        5 * time.Millisecond,
		ProjectPollInterval: 5 * time.Millisecond,
	})()),
}

// Run runs the steps, in parallel with the package's other tests.
func Run(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" {
		t.Skip("set TF_ACC_TERRAFORM_PATH to a terraform or tofu binary to run this test")
	}
	t.Parallel()
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps})
}

// Config is the provider block for the fake followed by the resources.
func Config(f *fakeapi.Fake, resources ...string) string {
	return fmt.Sprintf(`
provider "manageit" {
  token    = %q
  base_url = %q
  project  = "prj1"
}
`, fakeapi.Token, f.URL) + strings.Join(resources, "\n")
}

// Plans expects the planned action for a resource.
func Plans(address string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, action)}}
}

// ImportID joins attributes of the resource into its import ID.
func ImportID(address string, attributes ...string) resource.ImportStateIdFunc {
	return func(state *terraform.State) (string, error) {
		r, ok := state.RootModule().Resources[address]
		if !ok {
			return "", fmt.Errorf("%s is not in the state", address)
		}
		parts := make([]string, len(attributes))
		for i, a := range attributes {
			parts[i] = r.Primary.Attributes[a]
		}
		return strings.Join(parts, "/"), nil
	}
}

// Lifecycle describes one resource for the test every resource gets.
type Lifecycle struct {
	// Address of the resource under test, such as "manageit_network.a".
	Address string
	// Base is what the resource needs; Config and Updated declare it.
	Base, Config, Updated string
	// Update is what Updated plans for the resource.
	Update plancheck.ResourceActionType
	// Import names the attributes of the import ID.
	Import []string
	// ImportIgnore names attributes the API cannot report.
	ImportIgnore []string
	// Create is part of the path that creates it.
	Create string
	// Collection of the fake that holds it.
	Collection string
	// Drift changes it as the dashboard would; nil when nothing can.
	Drift func(fakeapi.Object)
}

// Check fails a create, creates, imports, updates, detects drift and notices a
// deletion.
func (l Lifecycle) Check(t *testing.T) {
	t.Helper()
	f := fakeapi.New(t)
	config := Config(f, l.Base, l.Config)
	updated := config
	if l.Updated != "" {
		updated = Config(f, l.Base, l.Updated)
	}

	steps := []resource.TestStep{}
	if l.Base != "" {
		steps = append(steps, resource.TestStep{Config: Config(f, l.Base)})
	}
	steps = append(steps,
		resource.TestStep{
			PreConfig:   func() { f.Fail("POST", l.Create, 422, "The request was refused.") },
			Config:      config,
			ExpectError: regexpFor("The request was refused"),
		},
		resource.TestStep{Config: config, ConfigPlanChecks: Plans(l.Address, plancheck.ResourceActionCreate)},
		resource.TestStep{
			Config:                  config,
			ResourceName:            l.Address,
			ImportState:             true,
			ImportStateIdFunc:       ImportID(l.Address, l.Import...),
			ImportStateVerify:       true,
			ImportStateVerifyIgnore: l.ImportIgnore,
		})
	if len(l.ImportIgnore) == 0 {
		// Importing into a configuration plans no change.
		steps = append(steps, resource.TestStep{
			Config:            config,
			ResourceName:      l.Address,
			ImportState:       true,
			ImportStateKind:   resource.ImportBlockWithID,
			ImportStateIdFunc: ImportID(l.Address, l.Import...),
		})
	}
	if l.Updated != "" {
		steps = append(steps, resource.TestStep{Config: updated, ConfigPlanChecks: Plans(l.Address, l.Update)})
	}
	if l.Drift != nil {
		steps = append(steps, resource.TestStep{
			PreConfig:          func() { f.Edit(l.Collection, l.Drift) },
			Config:             updated,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		})
	}
	if l.Collection != "" {
		steps = append(steps, resource.TestStep{
			PreConfig:        func() { f.Delete(l.Collection) },
			Config:           updated,
			ConfigPlanChecks: Plans(l.Address, plancheck.ResourceActionCreate),
		})
	}
	Run(t, steps...)
}
