// Package release_test checks what the release workflow depends on.
package release_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func workflow(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("../../../.github/workflows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

var (
	uses   = regexp.MustCompile(`(?m)uses:\s*(\S+)`)
	pinned = regexp.MustCompile(`^[\w./-]+@[0-9a-f]{40}$`)
	client = regexp.MustCompile(`(?m)repository: manageit-org/manageit-cloud-go\n(?:\s+\w[\w-]*:.*\n)*?\s+ref: [0-9a-f]{40}\b`)
)

// A tag can be moved to other code; a commit cannot.
func TestWorkflowsArePinned(t *testing.T) {
	for _, name := range []string{"release.yml", "test.yml"} {
		body := workflow(t, name)
		for _, match := range uses.FindAllStringSubmatch(body, -1) {
			if !pinned.MatchString(match[1]) {
				t.Errorf("%s: %s is not pinned to a commit", name, match[1])
			}
		}
		if !client.MatchString(body) {
			t.Errorf("%s: the client's ref is not pinned to a commit", name)
		}
	}
}

// A release built from a local replacement cannot be reproduced.
func TestReleaseRefusesReplace(t *testing.T) {
	body := workflow(t, "release.yml")
	_, script, found := strings.Cut(body, "name: Refuse a replaced module\n")
	if !found {
		t.Fatal("no step refuses a replace line")
	}
	if strings.Index(body, "name: Refuse a replaced module") > strings.Index(body, "goreleaser-action@") {
		t.Error("the check runs after the release")
	}
	pattern := regexp.MustCompile(`grep -En? '([^']+)' go\.mod`).FindStringSubmatch(script)
	if pattern == nil {
		t.Fatal("the step does not search go.mod")
	}
	line := regexp.MustCompile("(?m)" + pattern[1])
	for _, mod := range []string{"replace a/b => ../b\n", "replace (\n\ta/b => ../b\n)\n", "replace(\n"} {
		if !line.MatchString("module x\n\n" + mod) {
			t.Errorf("%q passes", mod)
		}
	}
	if line.MatchString("module x\n\nrequire a/replace v1.0.0\n") {
		t.Error("a module without replacements is refused")
	}
}
