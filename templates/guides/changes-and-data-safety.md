---
page_title: "Changes and data safety"
---

# Changes and data safety

Read the plan before applying. A replacement destroys a server's boot disk, and
the provider adds a warning that says why.

## Servers

| Change | What happens |
| --- | --- |
| `name`, `firewalls`, `networks` | In place. A new interface may need configuring inside the system. |
| `plan` | Upgrade in place. **The server is stopped, moved and started again.** vCPU, RAM and disk may only stay or grow; anything else is refused at plan time. |
| `image` | **Replacement**, except a new catalog ID for the same system, or the image the server already runs. On an existing server it must be known at plan time. |
| `region`, `volume_type`, `cycle`, `primary_ipv4`, `primary_ipv6`, `placement_group`, `project` | **Replacement.** On an existing server all but `placement_group` and `project` must be known at plan time. |
| `keypair`, `startup_script`, `startup_script_wo` | Recorded only: they apply to new servers. |

The dashboard's rebuild reinstalls a server in place; the provider never calls
it, because it would hide a wiped disk behind an in-place change. After a
rebuild in the dashboard the plan shows nothing to do and warns; set `image` to
the new one to record it.

Because catalog image IDs can change, the examples use
`lifecycle { ignore_changes = [image] }`.

Select the region by name with the `manageit_region` data source, never by its
place in `manageit_regions`, and put `region` in `ignore_changes` as well: a
server in another region is a new server with an empty disk.

## Disks

`size` only grows, in place; grow the filesystem inside the server. A smaller
size is refused at plan time. Changing `volume_type` replaces the disk and
destroys its data.

## Protection

`deletion_protection = true` on a server, disk or public IP refuses to destroy
or replace it. To remove it, first apply `deletion_protection = false`, then
destroy. Terraform's `lifecycle { prevent_destroy = true }` works as well.

## Public addresses

The platform releases **every** public address on a server it deletes, and a
released address cannot be had again. So before the provider destroys or
replaces a server, it detaches every address that is not the server's own (the
one `primary_ipv4` gave it), and warns with their names. Detached addresses stay
in the project, **are still billed**, and keep the project from being deleted
until they are released. If an address cannot be detached, the server is not
deleted.

The provider remembers which address a server was created with. If a create was
interrupted before the address was seen, it is the one without a description on
the main interface that was made within 30 minutes after the server; if more than
one fits, all are kept.

**An imported server keeps every address**, its own included: nothing says which
one it was created with. Destroying it leaves that address in the project,
billed. Destroying an imported server together with its project therefore leaves
an address behind, and the project delete waits until its timeout and fails:
release the address in the dashboard and destroy again.

If you import a server's own address as `manageit_floating_ip`, detach it before
destroying the server.

Deleting a server in the dashboard or through the API releases every address on
it, including reserved ones.

A teardown that fails on the platform can bring a deleted server back, in error.
Terraform no longer has it then: delete it in the dashboard, or import it.

A server with `primary_ipv4` has its own address and takes no
`manageit_floating_ip_association`. To keep an address across servers, create
them with a private network only.

A server with both `primary_ipv4` and a private network has two interfaces. If
the private subnet's gateway leads nowhere, check the server's default route
(`ip route`). A server with the private network only and a reserved address, as
in the examples, has one interface and no such question.

## Other limits of this version

- Router static routes are not managed.
- A listener, pool, member or health monitor keeps its `name` when it is removed
  from the configuration.

## Replacing networks and subnets

Networks and subnets in use cannot be deleted. Where a change replaces one, add
`lifecycle { create_before_destroy = true }` to it.

## Interrupted applies

After Ctrl-C or a timeout the provider waits, up to 60 seconds, for the answer
to an order already sent, saves what was made and orders nothing more. A second
Ctrl-C kills the provider without that: check the dashboard afterwards. CI
runners often kill a job within seconds of cancelling it, which does the same.

## Deleted outside Terraform

A resource deleted in the dashboard is noticed and planned again. If the whole
project cannot be read, the provider reports an error and keeps the state, so
that a wrong token or address cannot make it forget your infrastructure. It
does the same for a bucket when the account's buckets cannot be listed.

## Buckets

Buckets belong to the account, not to a project. The provider's `project` does
not affect them, and deleting a project neither removes them nor is blocked by
them.

## Limits

The API allows 120 requests a minute and about one new server every five
seconds for each account. Large applies take longer; `-parallelism=4` can help.
An account without credit is refused with a message saying so.
