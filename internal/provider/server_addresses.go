package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// Deleting a server releases every public address on it, and a released address
// is lost. Only the one the server was given with primary_ipv4 goes with it; any
// other is detached first and stays in the project.

// ownKey is the private state entry about that address. A server this provider
// did not create has none.
const ownKey = "own_address"

// ownAddress is the ID of the server's own address, empty when it has none.
// Pending marks a server whose create was accepted and whose address was not
// seen yet.
type ownAddress struct {
	ID      string `json:"id"`
	Pending bool   `json:"pending,omitempty"`
}

// provisioningWindow is how long after its creation a server may still be given
// its own address.
const provisioningWindow = 30 * time.Minute

// privateAddresses returns the server's addresses on its private networks, and
// whether all of them are known.
func privateAddresses(server *manageit.Server) (map[string]bool, bool) {
	private, all := map[string]bool{}, true
	for _, n := range server.Networks {
		if n.IPAddress == "" {
			all = false
			continue
		}
		private[n.IPAddress] = true
	}
	return private, all
}

// mainAddresses returns the addresses that can be the server's own: made while
// it was being provisioned, without a description, and seen to be on the main
// interface. It is what both recording and guessing go by.
func mainAddresses(server *manageit.Server) []manageit.FloatingIP {
	private, all := privateAddresses(server)
	if !server.PrimaryIPv4 || !all || server.CreatedAt.IsZero() {
		return nil
	}
	var found []manageit.FloatingIP
	for _, ip := range server.FloatingIPs {
		// Strictly after: what was there in the same second as the server was
		// brought in with it.
		made := ip.CreatedAt.After(server.CreatedAt) && !ip.CreatedAt.After(server.CreatedAt.Add(provisioningWindow))
		if made && ip.Description == "" && ip.FixedIPAddress != "" && !private[ip.FixedIPAddress] {
			found = append(found, ip)
		}
	}
	return found
}

// addressesToDetach returns the addresses that must outlive the server. own is
// what was recorded when the server was created. Without a record, as for an
// imported server, nothing says which address is its own, so every one is kept.
func addressesToDetach(server *manageit.Server, own *ownAddress) []manageit.FloatingIP {
	released := ""
	switch {
	case own == nil:
	case own.Pending:
		if found := mainAddresses(server); len(found) == 1 {
			released = found[0].ID
		}
	default:
		// Moved to a private network, it is no longer the server's own.
		private, _ := privateAddresses(server)
		for _, ip := range server.FloatingIPs {
			if ip.ID == own.ID && !private[ip.FixedIPAddress] {
				released = ip.ID
			}
		}
	}
	var keep []manageit.FloatingIP
	for _, ip := range server.FloatingIPs {
		if released == "" || ip.ID != released {
			keep = append(keep, ip)
		}
	}
	return keep
}

// recordOwn remembers what is known of the server's own address.
func recordOwn(ctx context.Context, private privateState, own ownAddress, diags *diag.Diagnostics) {
	raw, err := json.Marshal(own)
	if err == nil {
		diags.Append(private.SetKey(ctx, ownKey, raw)...)
	}
}

func addressList(ips []manageit.FloatingIP) string {
	names := make([]string, len(ips))
	for i, ip := range ips {
		names[i] = ip.Address + " (" + ip.ID + ")"
	}
	return strings.Join(names, ", ")
}

// settle decides what a pending record means, the first time there is anything
// to decide, and records it: looked at again after some addresses were taken
// off, the one left would otherwise pass for the server's own.
func settle(ctx context.Context, server *manageit.Server, own *ownAddress, private privateState, diags *diag.Diagnostics) *ownAddress {
	if own == nil || !own.Pending {
		return own
	}
	found := mainAddresses(server)
	if len(found) == 0 {
		return own
	}
	settled := ownAddress{}
	if len(found) == 1 {
		settled.ID = found[0].ID
	}
	recordOwn(ctx, private, settled, diags)
	return &settled
}

// detachAddresses takes off the server every address that must outlive it, and
// returns them. An error means the server must not be deleted; the addresses
// returned with it are already off.
func (d *providerData) detachAddresses(ctx context.Context, project, id string, own *ownAddress, private privateState, diags *diag.Diagnostics) ([]manageit.FloatingIP, error) {
	server, err := d.client.Servers.Get(ctx, project, id)
	if manageit.IsNotFound(err) {
		// The delete that follows settles whether it is gone.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	own = settle(ctx, server, own, private, diags)
	keep := addressesToDetach(server, own)
	if len(keep) == 0 {
		return nil, nil
	}
	var detached []manageit.FloatingIP
	gone := map[string]bool{}
	for _, ip := range keep {
		err := d.client.RetryOnConflict(ctx, func() error {
			_, err := d.client.FloatingIPs.Disassociate(ctx, project, ip.ID)
			return err
		})
		switch {
		case err == nil:
			detached = append(detached, ip)
		case d.deleted(ctx, project, err) == nil:
			// Not there to detach, so it cannot be asked of it again.
			gone[ip.ID] = true
		default:
			return detached, fmt.Errorf("detaching %s: %w", addressList([]manageit.FloatingIP{ip}), err)
		}
	}
	// Looked at again, so that nothing attached meanwhile or left behind goes.
	server, err = d.client.Servers.Get(ctx, project, id)
	if manageit.IsNotFound(err) {
		return detached, nil
	}
	if err != nil {
		return detached, err
	}
	left := slices.DeleteFunc(addressesToDetach(server, own), func(ip manageit.FloatingIP) bool { return gone[ip.ID] })
	if len(left) > 0 {
		return detached, fmt.Errorf("still on the server, detach or release them: %s", addressList(left))
	}
	return detached, nil
}
