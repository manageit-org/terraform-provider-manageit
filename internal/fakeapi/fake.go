// Package fakeapi is an in-memory stand-in for the ManageIT Cloud API, for
// tests. It copies the behaviour the provider depends on: trimmed input,
// asynchronous operations, conflicts while something is busy and the JSON
// shapes of the real API.
package fakeapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
)

// Token is the only token the fake accepts.
const Token = "test-token"

// Object is a resource as the API returns it.
type Object = map[string]any

// Fake is the API. Set the knobs before the request they should affect, under
// Lock when a test is running.
type Fake struct {
	// URL is the base address, including the version path.
	URL string

	mu  sync.Mutex
	seq int

	projects map[string]Object
	// items holds, by collection, every resource of every project.
	items map[string][]Object

	// Requests lists "METHOD /path" of every request.
	requests []string
	failures []*failure

	// SwapImage lists the new catalog entry of Ubuntu 24.04.
	SwapImage bool
	// NoLoadBalancerIP makes the next load balancer come up without its
	// public address.
	NoLoadBalancerIP bool
	// ServerFault makes the next server end in ERROR with this message.
	ServerFault string
	// NoPublicIP makes the next server come up without a public address.
	NoPublicIP bool
	// BusyDeletes is how many deletes of networks, firewalls, placement groups
	// and routers conflict after a server is deleted.
	BusyDeletes int
	// StaleReads is how many reads of a server still show the old networks
	// after one is attached or detached.
	StaleReads int
	// Teardown is how many project deletes are refused after its last server
	// was deleted.
	Teardown int

	// ReverseRegions lists the regions in the other order.
	ReverseRegions bool
	// Hook runs for every request before it is handled, outside the lock.
	Hook func(method, path string)

	busy     int
	teardown int
	drops    []*failure
	// answers holds the successful answer to each Idempotency-Key.
	answers map[string]reply
}

type failure struct {
	method, contains string
	status           int
	message          string
	code             string
}

// New starts a fake with one project, "prj1".
func New(t testing.TB) *Fake {
	f := &Fake{
		projects: map[string]Object{},
		items:    map[string][]Object{},
		answers:  map[string]reply{},
	}
	f.projects["prj1"] = Object{"id": "prj1", "name": "default", "description": nil, "created_at": now}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	f.URL = server.URL + "/api/v1"
	return f
}

const (
	now = "2026-01-02T03:04:05Z"
	// addressedAt is when a new server gets its public address.
	addressedAt = "2026-01-02T03:05:00Z"
)

// Lock holds the fake while a test looks at or changes it.
func (f *Fake) Lock() { f.mu.Lock() }

// Unlock releases the fake.
func (f *Fake) Unlock() { f.mu.Unlock() }

// Fail makes the next request with the method and a path containing the text
// fail.
func (f *Fake) Fail(method, contains string, status int, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = append(f.failures, &failure{method: method, contains: contains, status: status, message: message})
}

// FailWithCode is Fail with a machine-readable reason in the answer.
func (f *Fake) FailWithCode(method, contains string, status int, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = append(f.failures, &failure{method: method, contains: contains, status: status, message: "Refused.", code: code})
}

// Drop carries out the next request with the method and a path containing the
// text, and then closes the connection without answering.
func (f *Fake) Drop(method, contains string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drops = append(f.drops, &failure{method: method, contains: contains})
}

// ClearFailures drops the failures that were not used.
func (f *Fake) ClearFailures() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = nil
}

// Count reports how many requests had the method and a path ending in suffix.
func (f *Fake) Count(method, suffix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if strings.HasPrefix(r, method+" ") && strings.HasSuffix(r, suffix) {
			n++
		}
	}
	return n
}

// All returns the resources of a collection, such as "servers".
func (f *Fake) All(collection string) []Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.items[collection])
}

// Edit changes the first resource of a collection, as someone would in the
// dashboard.
func (f *Fake) Edit(collection string, change func(Object)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.items[collection]) > 0 {
		change(f.items[collection][0])
	}
}

// Delete removes the first resource of a collection, as someone would in the
// dashboard.
func (f *Fake) Delete(collection string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.items[collection]) > 0 {
		f.remove(collection, f.items[collection][0])
	}
}

// Items returns the resources of a collection to a caller holding the lock.
func (f *Fake) Items(collection string) []Object { return f.items[collection] }

// Add stores a resource in prj1 and returns its ID.
func (f *Fake) Add(collection string, o Object) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return str(f.add(collection, "prj1", o), "id")
}

func (f *Fake) newID(prefix string) string {
	f.seq++
	return fmt.Sprintf("%s%04d", prefix, f.seq)
}

func (f *Fake) add(collection, project string, o Object) Object {
	if o["id"] == nil {
		o["id"] = f.newID(collection[:3])
	}
	o["_project"] = project
	if o["created_at"] == nil {
		o["created_at"] = now
	}
	f.items[collection] = append(f.items[collection], o)
	return o
}

func (f *Fake) remove(collection string, o Object) {
	f.items[collection] = slices.DeleteFunc(f.items[collection], func(other Object) bool { return str(other, "id") == str(o, "id") })
}

func (f *Fake) find(collection string, match func(Object) bool) Object {
	for _, o := range f.items[collection] {
		if match(o) {
			return o
		}
	}
	return nil
}

func (f *Fake) get(collection, project, id string) Object {
	return f.find(collection, func(o Object) bool { return str(o, "_project") == project && str(o, "id") == id })
}

func (f *Fake) filter(collection string, match func(Object) bool) []Object {
	out := []Object{}
	for _, o := range f.items[collection] {
		if match(o) {
			out = append(out, o)
		}
	}
	return out
}

func in(project string) func(Object) bool {
	return func(o Object) bool { return str(o, "_project") == project }
}

func child(field, id string) func(Object) bool {
	return func(o Object) bool { return str(o, field) == id }
}

func str(o Object, key string) string {
	s, _ := o[key].(string)
	return s
}

func num(o Object, key string) int {
	switch v := o[key].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return 0
}

func flag(o Object, key string) bool {
	b, _ := o[key].(bool)
	return b
}

func strs(v any) []string {
	out := []string{}
	switch list := v.(type) {
	case []string:
		return list
	case []any:
		for _, item := range list {
			s, _ := item.(string)
			out = append(out, s)
		}
	}
	return out
}

// public drops the fake's own fields.
func public(o Object) Object {
	out := Object{}
	for k, v := range o {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	return out
}

func publicAll(list []Object) []Object {
	out := make([]Object, len(list))
	for i, o := range list {
		out[i] = public(o)
	}
	return out
}

// clean does what Laravel does to input: strings are trimmed and empty ones
// become null.
func clean(v any) any {
	switch x := v.(type) {
	case string:
		if s := strings.TrimSpace(x); s != "" {
			return s
		}
		return nil
	case map[string]any:
		for k, item := range x {
			x[k] = clean(item)
		}
	case []any:
		for i, item := range x {
			x[i] = clean(item)
		}
	}
	return v
}

type reply struct {
	status int
	body   any
}

func data(v any) reply {
	switch x := v.(type) {
	case Object:
		return reply{200, Object{"data": public(x)}}
	case []Object:
		return reply{200, Object{"data": publicAll(x), "links": Object{"next": nil}}}
	}
	return reply{200, Object{"data": v}}
}

func message(status int, text string) reply { return reply{status, Object{"message": text}} }

var (
	notFound  = message(404, "Resource not found.")
	noContent = reply{status: 204}
)

func conflict(text string) reply { return message(409, text) }

func invalid(field, text string) reply {
	return reply{422, Object{"message": text, "errors": Object{field: []string{text}}}}
}

// only refuses fields the endpoint does not take, as the API does.
func only(body Object, fields ...string) (reply, bool) {
	unknown := []string{}
	for k := range body {
		if !slices.Contains(fields, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return invalid(unknown[0], "The "+unknown[0]+" field is prohibited."), false
	}
	return reply{}, true
}

// ServeHTTP implements http.Handler.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := Object{}
	_ = json.NewDecoder(r.Body).Decode(&body)
	clean(body)

	f.mu.Lock()
	hook := f.Hook
	f.mu.Unlock()
	if hook != nil {
		hook(r.Method, r.URL.Path)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	answer := f.once(r, body)
	for i, drop := range f.drops {
		if drop.method == r.Method && strings.Contains(r.URL.Path, drop.contains) {
			f.drops = slices.Delete(f.drops, i, i+1)
			panic(http.ErrAbortHandler)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(answer.status)
	if answer.body != nil {
		_ = json.NewEncoder(w).Encode(answer.body)
	}
}

// once replays the answer to a repeated Idempotency-Key instead of creating
// again.
func (f *Fake) once(r *http.Request, body Object) reply {
	key := r.Header.Get("Idempotency-Key")
	if answer, ok := f.answers[key]; ok && key != "" {
		f.requests = append(f.requests, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1"))
		return answer
	}
	answer := f.handle(r, body)
	if key != "" && answer.status < 300 {
		f.answers[key] = answer
	}
	return answer
}

func (f *Fake) handle(r *http.Request, body Object) reply {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	f.requests = append(f.requests, r.Method+" "+path)
	if r.Header.Get("Authorization") != "Bearer "+Token {
		return message(401, "Unauthenticated.")
	}
	for i, failure := range f.failures {
		if failure.method == r.Method && strings.Contains(path, failure.contains) {
			f.failures = slices.Delete(f.failures, i, i+1)
			if failure.code != "" {
				return reply{failure.status, Object{"message": failure.message, "code": failure.code}}
			}
			return message(failure.status, failure.message)
		}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch parts[0] {
	case "regions", "images", "load-balancer-flavors":
		return f.catalog(parts)
	case "projects":
		return f.project(r, parts[1:], body)
	case "object-storage":
		if len(parts) > 1 && parts[1] == "buckets" {
			return f.buckets(r, parts[2:], body)
		}
	}
	return reply{404, Object{"message": "Not found.", "code": "route_not_found"}}
}
