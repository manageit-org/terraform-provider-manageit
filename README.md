# Terraform provider for ManageIT Cloud

Create servers, networks, firewalls, disks, public IPs, load balancers and
buckets on [ManageIT Cloud](https://console.manageit.dev) with Terraform or
OpenTofu.

```terraform
terraform {
  required_providers {
    manageit = {
      source = "manageit-org/manageit"
    }
  }
}

provider "manageit" {
  project = var.project # token: MANAGEIT_TOKEN
}
```

New load balancers cannot be ordered yet: the API refuses them for now.
Everything else works.

Documentation is in [docs](docs): [access and passwords](docs/guides/access-and-passwords.md),
[changes and data safety](docs/guides/changes-and-data-safety.md) and
[installing from a mirror](docs/guides/installing-from-a-mirror.md).

Examples are in [examples](examples), among them a
[web server](examples/web-server) and machines for
[Kubernetes with Kubespray](examples/kubespray).

## Settings

| Argument | Environment | |
| --- | --- | --- |
| `token` | `MANAGEIT_TOKEN` | API token |
| `base_url` | `MANAGEIT_BASE_URL` | Ends in `/api/v1`. Default `https://cloud.manageit.dev/api/v1` |
| `project` | `MANAGEIT_PROJECT` | Default project of resources |

## Development

    go build ./...
    go test ./...

The unit tests need nothing else. The tests that drive the provider through a
real CLI run against an in-memory API and are skipped unless a binary is named:

    TF_ACC_TERRAFORM_PATH=$(command -v tofu) go test ./...

To try a local build, point the CLI at it in a file such as `dev.tfrc`:

```terraform
provider_installation {
  dev_overrides {
    "manageit-org/manageit" = "/path/to/the/directory/with/the/binary"
  }
  direct {}
}
```

then

    go build -o bin/terraform-provider-manageit .
    export TF_CLI_CONFIG_FILE=$PWD/dev.tfrc
    terraform plan   # no "terraform init" for an overridden provider

The pages in `docs` are generated with
[tfplugindocs](https://github.com/hashicorp/terraform-plugin-docs) from the
schemas, `examples` and `templates`.

## Releases

Pushing a `v*` tag builds, checksums and signs the archives. The workflow needs
the secrets `GPG_PRIVATE_KEY`, `GPG_PASSPHRASE` and, while the client is
private, `CLIENT_REPO_TOKEN`.

The job stops while `go.mod` still has a `replace` line, so a release needs the
client published first. Third-party actions and the client are pinned to
commits: to update one, take the commit of the new tag, and move `ref:` in both
workflows when the provider starts using a newer client.
