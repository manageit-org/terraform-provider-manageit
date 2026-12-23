package fakeapi

import "net/http"

// Every change leaves the load balancer pending until it has been read once.
func (f *Fake) loadBalancers(r *http.Request, project string, rest []string, body Object) reply {
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			list := []Object{}
			for _, lb := range f.filter("load-balancers", in(project)) {
				list = append(list, f.viewLB(lb))
			}
			return data(list)
		}
		if bad, ok := only(body, "name", "description", "subnet", "vip_address", "admin_state_up", "flavor", "cycle", "ipv4", "networks", "listeners"); !ok {
			return bad
		}
		vip := body["vip_address"]
		if vip == nil {
			vip = "10.10.0.100"
		}
		cycle := body["cycle"]
		if cycle == nil {
			cycle = "hourly"
		}
		flavor := num(body, "flavor")
		if flavor == 0 {
			flavor = 1
		}
		lb := f.add("load-balancers", project, Object{"name": body["name"], "description": body["description"], "vip_address": vip,
			"admin_state_up": body["admin_state_up"] != false, "billing_cycle": cycle, "vip_subnet": subnetRef(body["subnet"]), "provisioning_status": "PENDING_CREATE",
			"operating_status": "OFFLINE", "_flavor": flavor, "_networks": strs(body["networks"])})
		unavailable := f.NoLoadBalancerIP
		f.NoLoadBalancerIP = false
		if body["ipv4"] == true && !unavailable {
			f.add("floating-ips", project, Object{"_lb": str(lb, "id"), "floating_ip_address": "203.0.113.77", "status": "ACTIVE"})
		}
		return data(f.viewLB(lb))
	}
	lb := f.get("load-balancers", project, rest[0])
	if lb == nil {
		return notFound
	}
	if len(rest) == 1 {
		switch r.Method {
		case http.MethodPatch:
			if bad, ok := only(body, "name", "description", "admin_state_up"); !ok {
				return bad
			}
			if pending(lb) {
				return conflict("The load balancer is busy.")
			}
			merge(lb, body, "name", "description", "admin_state_up")
			lb["provisioning_status"] = "PENDING_UPDATE"
		case http.MethodDelete:
			if pending(lb) {
				return conflict("The load balancer is busy.")
			}
			for _, ip := range f.filter("floating-ips", child("_lb", rest[0])) {
				f.remove("floating-ips", ip)
			}
			for _, kind := range []string{"listeners", "pools", "members", "monitors"} {
				for _, o := range f.filter(kind, child("_lb", rest[0])) {
					f.remove(kind, o)
				}
			}
			f.remove("load-balancers", lb)
			return noContent
		default:
			view := f.viewLB(lb)
			if pending(lb) {
				lb["provisioning_status"] = "ACTIVE"
			}
			return data(view)
		}
		return data(f.viewLB(lb))
	}
	switch rest[1] {
	case "listeners":
		return f.lbPart(r, project, lb, "listeners", nil, rest[2:], body,
			[]string{"name", "description", "protocol", "protocol_port", "connection_limit", "default_pool", "admin_state_up"},
			[]string{"name", "description", "connection_limit", "admin_state_up"})
	case "pools":
		if len(rest) <= 3 {
			return f.lbPart(r, project, lb, "pools", nil, rest[2:], body,
				[]string{"name", "description", "protocol", "lb_algorithm", "admin_state_up"},
				[]string{"name", "description", "lb_algorithm", "admin_state_up"})
		}
		pool := f.get("pools", project, rest[2])
		if pool == nil || str(pool, "_lb") != str(lb, "id") {
			return notFound
		}
		if rest[3] == "members" {
			return f.lbPart(r, project, lb, "members", pool, rest[4:], body,
				[]string{"name", "address", "protocol_port", "weight", "subnet", "backup", "admin_state_up"},
				[]string{"name", "weight", "backup", "admin_state_up"})
		}
		return f.monitor(r, project, lb, pool, body)
	}
	return notFound
}

func pending(lb Object) bool { return str(lb, "provisioning_status") != "ACTIVE" }

func (f *Fake) viewLB(lb Object) Object {
	out := public(lb)
	out["flavor"] = byID(flavors, num(lb, "_flavor"))
	networks := []Object{}
	for _, id := range strs(lb["_networks"]) {
		networks = append(networks, Object{"id": id})
	}
	out["networks"] = networks
	out["floating_ips"] = publicAll(f.filter("floating-ips", child("_lb", str(lb, "id"))))
	return out
}

// normalise applies what the API does to a part before storing it.
func normalise(kind string, o Object) {
	switch kind {
	case "listeners":
		if num(o, "connection_limit") == -1 {
			o["connection_limit"] = nil
		}
		if o["admin_state_up"] == nil {
			o["admin_state_up"] = true
		}
	case "members":
		if o["weight"] == nil {
			o["weight"] = 1
		}
		o["backup"] = o["backup"] == true
		if id, ok := o["subnet"].(string); ok {
			o["subnet"] = Object{"id": id, "name": "subnet"}
		}
		if o["admin_state_up"] == nil {
			o["admin_state_up"] = true
		}
	default:
		if o["admin_state_up"] == nil {
			o["admin_state_up"] = true
		}
	}
}

func (f *Fake) lbPart(r *http.Request, project string, lb Object, kind string, pool Object, rest []string, body Object, create, update []string) reply {
	lbID := str(lb, "id")
	poolID := ""
	if pool != nil {
		poolID = str(pool, "id")
	}
	mine := func(o Object) bool { return str(o, "_lb") == lbID && str(o, "_pool") == poolID }
	if len(rest) == 0 {
		if r.Method == http.MethodGet {
			return data(f.filter(kind, mine))
		}
		if bad, ok := only(body, create...); !ok {
			return bad
		}
		if pending(lb) {
			return conflict("The load balancer is busy.")
		}
		for _, other := range f.filter(kind, mine) {
			if kind == "listeners" && num(other, "protocol_port") == num(body, "protocol_port") && other["protocol"] == body["protocol"] {
				return conflict("The port is already in use.")
			}
		}
		o := Object{"_lb": lbID, "_pool": poolID}
		for k, v := range body {
			o[k] = v
		}
		if kind == "listeners" {
			o["_default_pool"] = o["default_pool"]
			delete(o, "default_pool")
		}
		normalise(kind, o)
		lb["provisioning_status"] = "PENDING_UPDATE"
		return data(f.add(kind, project, o))
	}
	o := f.get(kind, project, rest[0])
	if o == nil || !mine(o) {
		return notFound
	}
	switch r.Method {
	case http.MethodPatch:
		if bad, ok := only(body, update...); !ok {
			return bad
		}
		if pending(lb) {
			return conflict("The load balancer is busy.")
		}
		merge(o, body, update...)
		normalise(kind, o)
		lb["provisioning_status"] = "PENDING_UPDATE"
	case http.MethodDelete:
		if pending(lb) {
			return conflict("The load balancer is busy.")
		}
		f.remove(kind, o)
		if kind == "pools" {
			for _, part := range []string{"members", "monitors"} {
				for _, p := range f.filter(part, child("_pool", rest[0])) {
					f.remove(part, p)
				}
			}
		}
		lb["provisioning_status"] = "PENDING_UPDATE"
		return noContent
	}
	view := public(o)
	if kind == "listeners" {
		view["default_pool"] = o["_default_pool"]
	}
	return data(view)
}

func (f *Fake) monitor(r *http.Request, project string, lb, pool Object, body Object) reply {
	monitor := f.find("monitors", child("_pool", str(pool, "id")))
	fields := []string{"name", "delay", "timeout", "max_retries", "max_retries_down", "http_method", "url_path", "expected_codes", "admin_state_up"}
	if r.Method == http.MethodGet {
		if monitor == nil {
			return notFound
		}
		return data(monitor)
	}
	if pending(lb) {
		return conflict("The load balancer is busy.")
	}
	switch r.Method {
	case http.MethodPost:
		if bad, ok := only(body, append(fields, "type")...); !ok {
			return bad
		}
		if monitor != nil {
			return conflict("The pool already has a health monitor.")
		}
		o := Object{"_lb": str(lb, "id"), "_pool": str(pool, "id"), "max_retries_down": 3}
		for k, v := range body {
			o[k] = v
		}
		if o["type"] == "HTTP" || o["type"] == "HTTPS" {
			for k, v := range map[string]any{"http_method": "GET", "url_path": "/", "expected_codes": "200"} {
				if o[k] == nil {
					o[k] = v
				}
			}
		}
		normalise("monitors", o)
		monitor = f.add("monitors", project, o)
	case http.MethodPut:
		if bad, ok := only(body, fields...); !ok {
			return bad
		}
		if monitor == nil {
			return notFound
		}
		merge(monitor, body, fields...)
	case http.MethodDelete:
		if monitor == nil {
			return notFound
		}
		f.remove("monitors", monitor)
		lb["provisioning_status"] = "PENDING_UPDATE"
		return noContent
	}
	lb["provisioning_status"] = "PENDING_UPDATE"
	return data(monitor)
}

func subnetRef(id any) any {
	if s, ok := id.(string); ok {
		return Object{"id": s, "name": "subnet"}
	}
	return nil
}
