package fakeapi

import (
	"net/http"
	"sort"
	"strings"
)

// The collections whose resources keep a project from being deleted.
var owned = []string{"servers", "volumes", "floating-ips", "networks", "routers", "load-balancers", "buckets"}

func (f *Fake) project(r *http.Request, parts []string, body Object) reply {
	if len(parts) == 0 {
		switch r.Method {
		case http.MethodGet:
			list := []Object{}
			for _, p := range f.projects {
				list = append(list, p)
			}
			sort.Slice(list, func(i, j int) bool { return str(list[i], "id") < str(list[j], "id") })
			return data(list)
		case http.MethodPost:
			if bad, ok := only(body, "name", "description"); !ok {
				return bad
			}
			p := Object{"id": f.newID("prj"), "name": body["name"], "description": body["description"], "created_at": now}
			f.projects[str(p, "id")] = p
			return data(p)
		}
		return notFound
	}
	id := parts[0]
	p := f.projects[id]
	if p == nil {
		return notFound
	}
	if len(parts) > 1 {
		return f.resource(r, id, parts[1], parts[2:], body)
	}
	switch r.Method {
	case http.MethodGet:
		return data(p)
	case http.MethodPatch:
		if bad, ok := only(body, "name", "description"); !ok {
			return bad
		}
		merge(p, body, "name", "description")
		return data(p)
	case http.MethodDelete:
		remaining := Object{}
		for _, collection := range owned {
			if n := len(f.filter(collection, in(id))); n > 0 {
				remaining[strings.ReplaceAll(collection, "-", "_")] = n
			}
		}
		if f.teardown > 0 {
			f.teardown--
			remaining["servers"] = 1
		}
		if len(remaining) > 0 {
			return reply{409, Object{"message": "The project is not empty.", "remaining": remaining}}
		}
		delete(f.projects, id)
		return noContent
	}
	return notFound
}

// merge copies the given fields that the request names.
func merge(o, body Object, fields ...string) {
	for _, field := range fields {
		if v, ok := body[field]; ok {
			o[field] = v
		}
	}
}

func (f *Fake) resource(r *http.Request, project, kind string, rest []string, body Object) reply {
	switch kind {
	case "keypairs":
		return f.keypairs(r, project, rest, body)
	case "networks":
		return f.networks(r, project, rest, body)
	case "routers":
		return f.routers(r, project, rest, body)
	case "security-groups":
		return f.firewalls(r, project, rest, body)
	case "placement-groups":
		return f.placementGroups(r, project, rest, body)
	case "servers":
		return f.servers(r, project, rest, body)
	case "volumes":
		return f.volumes(r, project, rest, body)
	case "floating-ips":
		return f.floatingIPs(r, project, rest, body)
	case "load-balancers":
		return f.loadBalancers(r, project, rest, body)
	case "buckets":
		return f.buckets(r, project, rest, body)
	}
	return reply{404, Object{"message": "Not found.", "code": "route_not_found"}}
}

// stillBusy refuses a delete while a deleted server is torn down.
func (f *Fake) stillBusy() (reply, bool) {
	if f.busy > 0 {
		f.busy--
		return conflict("The resource is still in use."), true
	}
	return reply{}, false
}
