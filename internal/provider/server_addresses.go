package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// Deleting a server releases every public address on it, and a released address
// is lost. Only the one the server was given with primary_ipv4 goes with it; any
// other is detached first and stays in the project.

// ownKey is the private state entry naming that address.
const ownKey = "own_address"

// ownAddress is the ID of the server's own address, empty when it has none.
type ownAddress struct {
	ID string `json:"id"`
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

// mainAddresses returns the addresses that can be the server's own: those made
// without a description and seen to be on the main interface.
func mainAddresses(server *manageit.Server) []manageit.FloatingIP {
	private, all := privateAddresses(server)
	if !server.PrimaryIPv4 || !all {
		return nil
	}
	var found []manageit.FloatingIP
	for _, ip := range server.FloatingIPs {
		if ip.Description == "" && ip.FixedIPAddress != "" && !private[ip.FixedIPAddress] {
			found = append(found, ip)
		}
	}
	return found
}

// addressesToDetach returns the addresses that must outlive the server. own is
// what was recorded when the server was created. Without that record, as for an
// imported server, an address counts as the server's own only when it was made
// while the server was being provisioned; anything doubtful is kept.
func addressesToDetach(server *manageit.Server, own *ownAddress) []manageit.FloatingIP {
	released := map[string]bool{}
	if own != nil {
		private, _ := privateAddresses(server)
		for _, ip := range server.FloatingIPs {
			// Moved to a private network, it is no longer the server's own.
			if ip.ID == own.ID && !private[ip.FixedIPAddress] {
				released[ip.ID] = true
			}
		}
	} else if found := mainAddresses(server); len(found) == 1 && !server.CreatedAt.IsZero() {
		for _, ip := range found {
			// Strictly after: what was there in the same second as the server
			// was brought in with it.
			if ip.CreatedAt.After(server.CreatedAt) && !ip.CreatedAt.After(server.CreatedAt.Add(provisioningWindow)) {
				released[ip.ID] = true
			}
		}
	}
	var keep []manageit.FloatingIP
	for _, ip := range server.FloatingIPs {
		if !released[ip.ID] {
			keep = append(keep, ip)
		}
	}
	return keep
}

// recordOwn remembers the server's own address; id is empty when it has none.
func recordOwn(ctx context.Context, private privateState, id string, diags *diag.Diagnostics) {
	raw, err := json.Marshal(ownAddress{ID: id})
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

// detachAddresses takes off the server every address that must outlive it, and
// returns them. An error means the server must not be deleted; the addresses
// returned with it are already off.
func (d *providerData) detachAddresses(ctx context.Context, project, id string, own *ownAddress) ([]manageit.FloatingIP, error) {
	server, err := d.client.Servers.Get(ctx, project, id)
	if manageit.IsNotFound(err) {
		// The delete that follows settles whether it is gone.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	keep := addressesToDetach(server, own)
	if len(keep) == 0 {
		return nil, nil
	}
	for i, ip := range keep {
		err := d.client.RetryOnConflict(ctx, func() error {
			_, err := d.client.FloatingIPs.Disassociate(ctx, project, ip.ID)
			return err
		})
		if err := d.deleted(ctx, project, err); err != nil {
			return keep[:i], fmt.Errorf("detaching %s: %w", addressList([]manageit.FloatingIP{ip}), err)
		}
	}
	// Looked at again, so that nothing attached meanwhile or left behind goes.
	server, err = d.client.Servers.Get(ctx, project, id)
	if manageit.IsNotFound(err) {
		return keep, nil
	}
	if err != nil {
		return keep, err
	}
	if left := addressesToDetach(server, own); len(left) > 0 {
		return keep, fmt.Errorf("still on the server: %s", addressList(left))
	}
	return keep, nil
}
