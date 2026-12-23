---
page_title: "Access and passwords"
---

# Access and passwords

## API token

Create a token at <https://console.manageit.dev/profile/tokens> and set it as
`MANAGEIT_TOKEN`. Avoid writing it into `.tf` files.

## Root password

The provider does **not** keep a server's root password in the state. Give the
server an SSH key with `keypair` and log in as `root`:

```shell
ssh root@SERVER_ADDRESS
```

If you need the password, read it on the server's page in the dashboard, or
from the API:

```shell
curl -H "Authorization: Bearer $MANAGEIT_TOKEN" \
  https://cloud.manageit.dev/api/v1/projects/PROJECT_ID/servers/SERVER_ID
```

## Startup scripts

`startup_script` is marked sensitive, but it is stored in the state like every
argument. `startup_script_wo` is never stored; it needs Terraform or OpenTofu
1.11 or later. The API does not return either. A script runs when the server is
created: changing it later does nothing to the server, and `-replace` creates
the server again.

## The state file

The state holds addresses and identifiers of your infrastructure, and any
`startup_script`. Keep it private.
