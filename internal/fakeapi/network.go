package fakeapi

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

func (f *Fake) keypairs(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("keypairs", in(project)))
		}
		if bad, ok := only(body, "name", "public_key", "type"); !ok {
			return bad
		}
		if f.find("keypairs", func(o Object) bool { return str(o, "_project") == project && o["name"] == body["name"] }) != nil {
			return invalid("name", "The name has already been taken.")
		}
		return data(f.add("keypairs", project, Object{"name": body["name"], "public_key": body["public_key"], "type": "ssh", "fingerprint": "aa:bb:cc"}))
	}
	key := f.get("keypairs", project, rest[0])
	if key == nil {
		return notFound
	}
	if r.Method == http.MethodDelete {
		f.remove("keypairs", key)
		return noContent
	}
	return data(key)
}

func (f *Fake) networks(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("networks", in(project)))
		}
		if bad, ok := only(body, "name", "description", "mtu", "admin_state_up", "subnet"); !ok {
			return bad
		}
		mtu := body["mtu"]
		if mtu == nil {
			mtu = 1450
		}
		return data(f.add("networks", project, Object{"name": body["name"], "description": body["description"], "mtu": mtu, "status": "ACTIVE", "admin_state_up": true}))
	}
	network := f.get("networks", project, rest[0])
	if network == nil {
		return notFound
	}
	if len(rest) > 1 {
		return f.subnets(r, project, network, rest[2:], body)
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, "name", "description"); !ok {
			return bad
		}
		merge(network, body, "name", "description")
	case http.MethodDelete:
		if busy, yes := f.stillBusy(); yes {
			return busy
		}
		for _, server := range f.filter("servers", in(project)) {
			for _, n := range strs(server["_networks"]) {
				if n == rest[0] {
					return conflict("The network is in use.")
				}
			}
		}
		f.remove("networks", network)
		return noContent
	}
	return data(network)
}

func (f *Fake) subnets(r *http.Request, project string, network Object, rest []string, body Object) reply {
	networkID := str(network, "id")
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("subnets", child("_network", networkID)))
		}
		if bad, ok := only(body, "name", "cidr", "ip_version", "gateway_ip", "enable_dhcp", "dns_nameservers", "allocation_pools", "host_routes", "description"); !ok {
			return bad
		}
		if body["name"] == nil || body["ip_version"] == nil {
			return invalid("name", "The name and ip version fields are required.")
		}
		prefix, err := netip.ParsePrefix(str(body, "cidr"))
		if err != nil {
			return invalid("cidr", "The cidr is invalid.")
		}
		s := Object{"_network": networkID, "name": body["name"], "cidr": body["cidr"], "ip_version": body["ip_version"],
			"gateway_ip": body["gateway_ip"], "enable_dhcp": body["enable_dhcp"], "description": body["description"],
			"dns_nameservers": body["dns_nameservers"], "allocation_pools": body["allocation_pools"], "host_routes": body["host_routes"]}
		if s["gateway_ip"] == nil {
			s["gateway_ip"] = prefix.Addr().Next().String()
		}
		if s["enable_dhcp"] == nil {
			s["enable_dhcp"] = true
		}
		if s["allocation_pools"] == nil {
			s["allocation_pools"] = []any{Object{"start": prefix.Addr().Next().Next().String(), "end": strings.TrimSuffix(prefix.Addr().String(), ".0") + ".254"}}
		}
		// The platform does not keep the order of routes and pools.
		for _, key := range []string{"host_routes", "allocation_pools"} {
			if list, ok := s[key].([]any); ok {
				slices.Reverse(list)
			}
		}
		return data(f.add("subnets", project, s))
	}
	subnet := f.get("subnets", project, rest[0])
	if subnet == nil || str(subnet, "_network") != networkID {
		return notFound
	}
	if r.Method == http.MethodDelete {
		if busy, yes := f.stillBusy(); yes {
			return busy
		}
		if str(subnet, "_router") != "" {
			return conflict("The subnet is in use.")
		}
		f.remove("subnets", subnet)
		return noContent
	}
	return data(subnet)
}

func (f *Fake) routers(r *http.Request, project string, rest []string, body Object) reply {
	gateway := func(o Object) {
		o["external_gateway_ip"] = nil
		if flag(o, "external_gateway") {
			o["external_gateway_ip"] = "203.0.113.200"
		}
	}
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("routers", in(project)))
		}
		if bad, ok := only(body, "name", "description", "admin_state_up", "external_gateway"); !ok {
			return bad
		}
		o := Object{"name": body["name"], "description": body["description"], "status": "ACTIVE",
			"admin_state_up": body["admin_state_up"] != false, "external_gateway": body["external_gateway"] == true, "static_routes": []any{}}
		gateway(o)
		return data(f.add("routers", project, o))
	}
	router := f.get("routers", project, rest[0])
	if router == nil {
		return notFound
	}
	switch {
	case len(rest) == 1:
	case rest[1] == "activate" || rest[1] == "deactivate":
		router["admin_state_up"] = rest[1] == "activate"
		return data(router)
	case rest[1] == "subnets":
		switch {
		case r.Method == http.MethodGet:
			return data(f.filter("subnets", child("_router", rest[0])))
		case r.Method == http.MethodPost:
			if bad, ok := only(body, "subnet_id"); !ok {
				return bad
			}
			subnet := f.get("subnets", project, str(body, "subnet_id"))
			if subnet == nil {
				return invalid("subnet_id", "The selected subnet id is invalid.")
			}
			if str(subnet, "_router") != "" {
				return conflict("The subnet is already on a router.")
			}
			subnet["_router"] = rest[0]
			return data(router)
		default:
			subnet := f.get("subnets", project, rest[2])
			if subnet == nil || str(subnet, "_router") != rest[0] {
				return notFound
			}
			delete(subnet, "_router")
			return data(router)
		}
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, "name", "description", "external_gateway"); !ok {
			return bad
		}
		merge(router, body, "name", "description", "external_gateway")
		gateway(router)
	case http.MethodDelete:
		if busy, yes := f.stillBusy(); yes {
			return busy
		}
		if len(f.filter("subnets", child("_router", rest[0]))) > 0 {
			return conflict("The router still has subnets.")
		}
		f.remove("routers", router)
		return noContent
	}
	return data(router)
}

func (f *Fake) firewalls(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("security-groups", in(project)))
		}
		if bad, ok := only(body, "name", "description"); !ok {
			return bad
		}
		return data(f.add("security-groups", project, Object{"name": body["name"], "description": body["description"], "is_default": false}))
	}
	group := f.get("security-groups", project, rest[0])
	if group == nil {
		return notFound
	}
	if len(rest) > 1 {
		return f.rules(r, project, rest[0], rest[2:], body)
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, "name", "description"); !ok {
			return bad
		}
		merge(group, body, "name", "description")
	case http.MethodDelete:
		if busy, yes := f.stillBusy(); yes {
			return busy
		}
		for _, server := range f.filter("servers", in(project)) {
			for _, g := range strs(server["_firewalls"]) {
				if g == rest[0] {
					return conflict("The firewall is in use.")
				}
			}
		}
		f.remove("security-groups", group)
		return noContent
	}
	return data(group)
}

func (f *Fake) rules(r *http.Request, project, group string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("rules", child("_group", group)))
		}
		if bad, ok := only(body, "direction", "ethertype", "protocol", "port_range_min", "port_range_max", "remote_ip_prefix", "remote_group", "description"); !ok {
			return bad
		}
		prefix := str(body, "remote_ip_prefix")
		if prefix != "" && !strings.Contains(prefix, "/") {
			prefix += "/32"
		}
		protocol := body["protocol"]
		if protocol == "any" {
			protocol = nil
		}
		if body["ethertype"] == "IPv6" && (protocol == "icmp" || protocol == "icmpv6") {
			protocol = "ipv6-icmp"
		}
		if num(body, "port_range_min") == 1 && num(body, "port_range_max") == 65535 {
			delete(body, "port_range_min")
			delete(body, "port_range_max")
		}
		rule := Object{"_group": group, "direction": body["direction"], "ethertype": body["ethertype"], "protocol": protocol,
			"port_range_min": body["port_range_min"], "port_range_max": body["port_range_max"], "description": body["description"],
			"remote_ip_prefix": nil, "remote_group": nil}
		if prefix != "" {
			rule["remote_ip_prefix"] = prefix
		}
		if id := str(body, "remote_group"); id != "" {
			if f.get("security-groups", project, id) == nil {
				return invalid("remote_group", "The selected remote group is invalid.")
			}
			rule["remote_group"] = Object{"id": id, "name": "group"}
		}
		return data(f.add("rules", project, rule))
	}
	rule := f.get("rules", project, rest[0])
	if rule == nil || str(rule, "_group") != group {
		return notFound
	}
	if r.Method == http.MethodDelete {
		f.remove("rules", rule)
		return noContent
	}
	return data(rule)
}

func (f *Fake) placementGroups(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("placement-groups", in(project)))
		}
		if bad, ok := only(body, "name", "policy"); !ok {
			return bad
		}
		policy := body["policy"]
		if policy == nil {
			policy = "spread"
		}
		return data(f.add("placement-groups", project, Object{"name": body["name"], "policy": policy}))
	}
	group := f.get("placement-groups", project, rest[0])
	if group == nil {
		return notFound
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, "name"); !ok {
			return bad
		}
		merge(group, body, "name")
	case http.MethodDelete:
		if busy, yes := f.stillBusy(); yes {
			return busy
		}
		if f.find("servers", child("_placement_group", rest[0])) != nil {
			return conflict("The placement group still has servers.")
		}
		f.remove("placement-groups", group)
		return noContent
	}
	return data(group)
}

// Buckets belong to the account, not to a project.
func (f *Fake) buckets(r *http.Request, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("buckets", in("")))
		}
		if bad, ok := only(body, "name", "visibility"); !ok {
			return bad
		}
		visibility := body["visibility"]
		if visibility == nil {
			visibility = "private"
		}
		return data(f.add("buckets", "", Object{"name": body["name"], "visibility": visibility, "size": 0, "num_objects": 0}))
	}
	bucket := f.get("buckets", "", rest[0])
	if bucket == nil {
		return notFound
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, "visibility"); !ok {
			return bad
		}
		merge(bucket, body, "visibility")
	case http.MethodDelete:
		if num(bucket, "num_objects") > 0 {
			return conflict("The bucket is not empty.")
		}
		f.remove("buckets", bucket)
		return noContent
	}
	return data(bucket)
}
