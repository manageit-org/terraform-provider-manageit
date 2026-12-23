package fakeapi

import (
	"fmt"
	"net/http"
	"slices"
)

// A server is stored with "_" fields; view builds what the API returns.
func (f *Fake) view(server Object) Object {
	project := str(server, "_project")
	out := public(server)

	networks := strs(server["_networks"])
	if num(server, "_stale") > 0 {
		networks = strs(server["_oldNetworks"])
	}
	ready := num(server, "_step") >= 3 || str(server, "status") == "ACTIVE" && num(server, "_step") == 0
	nets, ports, addresses := []Object{}, []Object{}, []Object{}
	for _, id := range networks {
		address := f.address(server, id)
		n := Object{"id": id}
		if ready {
			n["ip_address"] = address
			ports = append(ports, Object{"id": "port-" + str(server, "id") + "-" + id, "fixed_ips": []Object{{"ip_address": address}}})
			addresses = append(addresses, Object{"network": id, "address": address, "version": 4, "type": "fixed"})
		}
		nets = append(nets, n)
	}
	if ready && flag(server, "primary_ipv6") {
		addresses = append(addresses, Object{"network": "public", "address": "2001:db8::" + str(server, "id")[3:], "version": 6, "type": "fixed"})
	}

	ips := []Object{}
	for _, ip := range f.filter("floating-ips", child("_server", str(server, "id"))) {
		// Nested addresses do not say what they are on.
		n := public(ip)
		delete(n, "server")
		ips = append(ips, n)
	}
	groups := []Object{}
	for _, id := range strs(server["_firewalls"]) {
		groups = append(groups, Object{"id": id, "name": "group"})
	}

	out["networks"], out["ports"], out["addresses"] = nets, ports, addresses
	out["floating_ips"], out["security_groups"] = ips, groups
	out["image"] = byID(images, num(server, "_image"))
	out["flavor"] = byID(plans, num(server, "_plan"))
	out["region"] = byID(regions, num(server, "_region"))
	out["keypair"], out["placement_group"] = nil, nil
	if id := str(server, "_keypair"); id != "" && f.get("keypairs", project, id) != nil {
		out["keypair"] = Object{"id": id, "name": "key"}
	}
	if id := str(server, "_placement_group"); id != "" {
		out["placement_group"] = Object{"id": id, "name": "group", "policy": "spread"}
	}
	out["password"] = "s3cret-root-password"
	out["username"] = "root"
	out["traffic"] = Object{"public": Object{"rx_bytes": f.seq, "tx_bytes": f.seq}}
	return out
}

func (f *Fake) address(server Object, network string) string {
	subnet := f.find("subnets", child("_network", network))
	third := "10.99.0"
	if subnet != nil {
		cidr := str(subnet, "cidr")
		for i := len(cidr) - 1; i >= 0; i-- {
			if cidr[i] == '.' {
				third = cidr[:i]
				break
			}
		}
	}
	host := 0
	for _, c := range str(server, "id") {
		if c >= '0' && c <= '9' {
			host = (host*10 + int(c-'0')) % 200
		}
	}
	return fmt.Sprintf("%s.%d", third, host+10)
}

// advance moves a server's running operation on by one read.
func (f *Fake) advance(server Object) {
	if n := num(server, "_stale"); n > 0 {
		server["_stale"] = n - 1
	}
	step := num(server, "_step")
	switch str(server, "status") {
	case "BUILD":
		server["_step"] = step + 1
		if step+1 < 2 {
			return
		}
		if fault := str(server, "_fault"); fault != "" {
			server["status"], server["fault_kind"], server["fault_message"] = "ERROR", "error", fault
			return
		}
		server["status"], server["task_state"], server["progress"] = "ACTIVE", nil, 100
		if flag(server, "_noPublicIP") {
			server["fault_kind"], server["fault_message"] = "public_ip_unavailable", "No public IP is free."
		} else if flag(server, "primary_ipv4") {
			f.add("floating-ips", str(server, "_project"), Object{"_server": str(server, "id"), "status": "ACTIVE", "created_at": addressedAt,
				"floating_ip_address": fmt.Sprintf("203.0.113.%d", f.seq%250), "fixed_ip_address": "10.0.0.5"})
		}
	case "ACTIVE":
		// Addresses appear a read after the server is running.
		if step > 0 && step < 3 {
			server["_step"] = step + 1
		}
	case "RESIZE":
		server["_step"] = step + 1
		if step+1 >= 2 {
			server["_plan"] = server["_target"]
			server["status"], server["task_state"], server["_step"] = "ACTIVE", nil, 0
		}
	}
}

func (f *Fake) servers(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			list := []Object{}
			for _, s := range f.filter("servers", in(project)) {
				name, uuid := r.URL.Query().Get("name"), r.URL.Query().Get("system_uuid")
				if (name == "" || s["name"] == name) && (uuid == "" || s["system_uuid"] == uuid) {
					list = append(list, f.view(s))
				}
			}
			return data(list)
		}
		return f.createServer(project, body)
	}
	server := f.get("servers", project, rest[0])
	if server == nil {
		return notFound
	}
	if len(rest) == 1 {
		switch r.Method {
		case http.MethodPatch:
			if bad, ok := only(body, "name"); !ok {
				return bad
			}
			merge(server, body, "name")
		case http.MethodDelete:
			f.deleteServer(server)
			return noContent
		default:
			f.advance(server)
		}
		return data(f.view(server))
	}
	return f.serverAction(r, project, server, rest[1:], body)
}

func (f *Fake) createServer(project string, body Object) reply {
	if bad, ok := only(body, "name", "cycle", "region", "image", "plan", "volume_type", "primary_ipv4", "primary_ipv6", "keypair",
		"security_groups", "networks", "startup_script", "placement_group"); !ok {
		return bad
	}
	if len(strs(body["security_groups"])) == 0 {
		return invalid("security_groups", "The security groups field is required.")
	}
	volumeType := body["volume_type"]
	if volumeType == nil {
		volumeType = "ssd"
	}
	cycle := body["cycle"]
	if cycle == nil {
		cycle = "hourly"
	}
	ipv6 := body["primary_ipv6"] == true && num(body, "region") == 1
	id := f.newID("srv")
	server := Object{
		"id": id, "name": body["name"], "status": "BUILD", "task_state": "spawning", "progress": 0,
		"billing_cycle": cycle, "volume_type": volumeType, "system_uuid": "uuid-" + id,
		"primary_ipv4": body["primary_ipv4"] == true, "primary_ipv6": ipv6, "fault_kind": nil, "fault_message": nil,
		"_region": num(body, "region"), "_image": num(body, "image"), "_plan": num(body, "plan"),
		"_keypair": str(body, "keypair"), "_placement_group": str(body, "placement_group"),
		"_networks": strs(body["networks"]), "_firewalls": strs(body["security_groups"]),
		"_startup": str(body, "startup_script"), "_fault": f.ServerFault, "_noPublicIP": f.NoPublicIP,
	}
	f.ServerFault, f.NoPublicIP = "", false
	f.add("servers", project, server)
	return data(f.view(server))
}

func (f *Fake) deleteServer(server Object) {
	id := str(server, "id")
	// Addresses on the server are released, disks detached.
	for _, ip := range f.filter("floating-ips", child("_server", id)) {
		f.remove("floating-ips", ip)
	}
	for _, volume := range f.filter("volumes", child("_server", id)) {
		delete(volume, "_server")
		volume["server"], volume["status"] = nil, "available"
	}
	f.remove("servers", server)
	f.busy, f.teardown = f.BusyDeletes, f.Teardown
}

func (f *Fake) serverAction(r *http.Request, project string, server Object, rest []string, body Object) reply {
	change := func(key, id string, add bool) {
		list := slices.DeleteFunc(slices.Clone(strs(server[key])), func(v string) bool { return v == id })
		if add {
			list = append(list, id)
		}
		if key == "_networks" {
			server["_oldNetworks"], server["_stale"] = strs(server[key]), f.StaleReads
		}
		server[key] = list
	}
	switch rest[0] {
	case "security-groups":
		if r.Method == http.MethodPost {
			if bad, ok := only(body, "security_group"); !ok {
				return bad
			}
			change("_firewalls", str(body, "security_group"), true)
		} else {
			change("_firewalls", rest[1], false)
		}
	case "networks":
		if r.Method == http.MethodPost {
			if bad, ok := only(body, "network_id", "ip_address"); !ok {
				return bad
			}
			if f.get("networks", project, str(body, "network_id")) == nil {
				return invalid("network_id", "The selected network id is invalid.")
			}
			change("_networks", str(body, "network_id"), true)
		} else {
			change("_networks", rest[1], false)
		}
	case "resize":
		if bad, ok := only(body, "plan"); !ok {
			return bad
		}
		if byID(plans, num(body, "plan")) == nil || num(body, "plan") <= num(server, "_plan") {
			return invalid("plan", "The plan is not an upgrade.")
		}
		server["_target"], server["status"], server["task_state"], server["_step"] = num(body, "plan"), "RESIZE", "resizing", 0
	case "floating-ips":
		return f.attachPort(project, server, body)
	default:
		return reply{404, Object{"message": "Not found.", "code": "route_not_found"}}
	}
	return data(f.view(server))
}

// attachPort puts a free floating IP on one of the server's interfaces.
func (f *Fake) attachPort(project string, server, body Object) reply {
	if bad, ok := only(body, "floating_ip", "port"); !ok {
		return bad
	}
	ip := f.get("floating-ips", project, str(body, "floating_ip"))
	if ip == nil {
		return invalid("floating_ip", "The selected floating ip is invalid.")
	}
	if ip["server"] != nil {
		return conflict("The floating IP is already associated.")
	}
	for _, network := range strs(server["_networks"]) {
		if str(body, "port") == "port-"+str(server, "id")+"-"+network {
			subnet := f.find("subnets", child("_network", network))
			router := Object(nil)
			if subnet != nil {
				router = f.get("routers", project, str(subnet, "_router"))
			}
			if router == nil || !flag(router, "external_gateway") {
				return invalid("port", "The network is not connected to the internet.")
			}
			ip["_server"], ip["status"], ip["fixed_ip_address"] = str(server, "id"), "ACTIVE", f.address(server, network)
			ip["server"] = Object{"id": str(server, "id"), "name": server["name"]}
			return data(ip)
		}
	}
	return invalid("port", "The selected port is invalid.")
}

func (f *Fake) volumes(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("volumes", in(project)))
		}
		if bad, ok := only(body, "name", "size", "description", "volume_type"); !ok {
			return bad
		}
		kind := body["volume_type"]
		if kind == nil {
			kind = "ssd"
		}
		id := f.newID("vol")
		return data(f.add("volumes", project, Object{"id": id, "name": body["name"], "description": body["description"],
			"size": num(body, "size"), "volume_type": kind, "status": "creating", "serial": "serial-" + id, "server": nil}))
	}
	volume := f.get("volumes", project, rest[0])
	if volume == nil {
		return notFound
	}
	if len(rest) > 1 {
		switch rest[1] {
		case "attach":
			if bad, ok := only(body, "server"); !ok {
				return bad
			}
			server := f.get("servers", project, str(body, "server"))
			if server == nil {
				return invalid("server", "The selected server is invalid.")
			}
			if str(volume, "status") != "available" {
				return conflict("The volume is not available.")
			}
			volume["status"], volume["_next"] = "attaching", "in-use"
			volume["_server"], volume["server"] = str(server, "id"), Object{"id": str(server, "id"), "name": server["name"]}
		case "detach":
			if str(volume, "status") != "in-use" {
				return conflict("The volume is not attached.")
			}
			volume["status"], volume["_next"] = "detaching", "available"
		case "extend":
			if bad, ok := only(body, "size"); !ok {
				return bad
			}
			if num(body, "size") <= num(volume, "size") {
				return invalid("size", "The size must be larger.")
			}
			volume["_next"], volume["status"], volume["_size"] = str(volume, "status"), "extending", num(body, "size")
		}
		return data(volume)
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, "name", "description"); !ok {
			return bad
		}
		merge(volume, body, "name", "description")
	case http.MethodDelete:
		if str(volume, "status") == "in-use" {
			return conflict("The volume is attached.")
		}
		f.remove("volumes", volume)
		return noContent
	default:
		settle(volume)
	}
	return data(volume)
}

// settle finishes a volume's running operation on a read.
func settle(volume Object) {
	switch str(volume, "status") {
	case "creating":
		volume["status"] = "available"
	case "attaching", "detaching", "extending":
		volume["status"] = volume["_next"]
		if size := num(volume, "_size"); size > 0 {
			volume["size"], volume["_size"] = size, 0
		}
		if volume["status"] == "available" {
			delete(volume, "_server")
			volume["server"] = nil
		}
	}
}

func (f *Fake) floatingIPs(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter("floating-ips", in(project)))
		}
		if bad, ok := only(body, "description"); !ok {
			return bad
		}
		return data(f.add("floating-ips", project, Object{"description": body["description"], "status": "DOWN",
			"floating_ip_address": fmt.Sprintf("203.0.113.%d", f.seq%250), "fixed_ip_address": nil, "server": nil}))
	}
	ip := f.get("floating-ips", project, rest[0])
	if ip == nil {
		return notFound
	}
	switch {
	case len(rest) > 1 && rest[1] == "disassociate":
		delete(ip, "_server")
		ip["server"], ip["status"], ip["fixed_ip_address"] = nil, "DOWN", nil
	case r.Method == http.MethodDelete:
		f.remove("floating-ips", ip)
		return noContent
	}
	return data(ip)
}
