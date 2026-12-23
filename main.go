// Command terraform-provider-manageit is the Terraform and OpenTofu provider
// for ManageIT Cloud.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/manageit-org/terraform-provider-manageit/internal/provider"
)

// version is set by the release build.
var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "run with support for debuggers")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/manageit-org/manageit",
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
