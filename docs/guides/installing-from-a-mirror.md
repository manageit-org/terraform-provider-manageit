---
page_title: "Installing from a mirror"
---

# Installing from a mirror

`terraform init` downloads providers from `registry.terraform.io` (OpenTofu:
`registry.opentofu.org`), which may not be reachable from your network. Both
can install the provider from a directory or from your own web server instead.

In the paths below, `HOST` is `registry.terraform.io` for Terraform and
`registry.opentofu.org` for OpenTofu. The configuration stays the same:

```terraform
terraform {
  required_providers {
    manageit = {
      source = "manageit-org/manageit"
    }
  }
}
```

## From a directory

Download the archive for your system from the release page, check it against
the release's `SHA256SUMS`, and put it, still zipped, here:

```
~/terraform-mirror/HOST/manageit-org/manageit/terraform-provider-manageit_VERSION_OS_ARCH.zip
```

`OS_ARCH` is for example `linux_amd64`, `darwin_arm64` or `windows_amd64`. Then
add to `~/.terraformrc` (OpenTofu: `~/.tofurc`; Windows: `%APPDATA%\terraform.rc`):

```terraform
provider_installation {
  filesystem_mirror {
    path    = "/home/you/terraform-mirror"
    include = ["HOST/manageit-org/manageit"]
  }
  direct {
    exclude = ["HOST/manageit-org/manageit"]
  }
}
```

Other providers, such as `hashicorp/local`, are still downloaded directly. If
their registry is unreachable too, mirror them the same way. On a machine that
can reach it, `terraform providers mirror <directory>` collects them.

## From a web server

Serve this layout over HTTPS:

```
HOST/manageit-org/manageit/index.json
HOST/manageit-org/manageit/VERSION.json
HOST/manageit-org/manageit/terraform-provider-manageit_VERSION_linux_amd64.zip
```

`index.json`:

```json
{ "versions": { "0.1.0": {} } }
```

`0.1.0.json`:

```json
{
  "archives": {
    "linux_amd64": { "url": "terraform-provider-manageit_0.1.0_linux_amd64.zip" }
  }
}
```

And in the CLI configuration:

```terraform
provider_installation {
  network_mirror {
    url     = "https://mirror.example.com/"
    include = ["HOST/manageit-org/manageit"]
  }
  direct {
    exclude = ["HOST/manageit-org/manageit"]
  }
}
```

## Lock file

`.terraform.lock.hcl` records checksums of what was installed. If colleagues use
other systems, record theirs as well:

```shell
terraform providers lock -fs-mirror=/home/you/terraform-mirror -platform=linux_amd64 -platform=darwin_arm64 manageit-org/manageit
```
