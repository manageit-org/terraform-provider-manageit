// Package examples_test applies the examples against the fake API with the
// built provider, so that they cannot drift from it.
package examples_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

const root = "../../../examples"

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

var (
	// The tests configure the provider themselves and have no other providers.
	setupBlocks = regexp.MustCompile(`(?ms)^(terraform|provider "manageit") \{.*?^\}\n`)
	localFile   = regexp.MustCompile(`(?ms)^resource "local_file" "(\w+)" \{\n.*?  content = (.*?)^\}\n`)
)

const requirements = `
terraform {
  required_providers {
    manageit = {
      source = "manageit-org/manageit"
    }
  }
}
`

var (
	build     sync.Once
	buildDir  string
	buildFail error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

// workspace is a directory the real CLI runs in, with the provider built from
// this repository.
type workspace struct {
	t    *testing.T
	dir  string
	path string
}

func newWorkspace(t *testing.T) *workspace {
	t.Helper()
	path := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if path == "" {
		t.Skip("set TF_ACC_TERRAFORM_PATH to a terraform or tofu binary to run this test")
	}
	t.Parallel()
	build.Do(func() {
		if buildDir, buildFail = os.MkdirTemp("", "provider"); buildFail != nil {
			return
		}
		output, err := exec.Command("go", "build", "-o", filepath.Join(buildDir, "terraform-provider-manageit"), "../../..").CombinedOutput()
		if err != nil {
			buildFail = fmt.Errorf("%w: %s", err, output)
		}
	})
	if buildFail != nil {
		t.Fatal(buildFail)
	}
	w := &workspace{t: t, dir: t.TempDir(), path: path}
	w.write("cli.tfrc", fmt.Sprintf("provider_installation {\n  dev_overrides {\n    \"manageit-org/manageit\" = %q\n  }\n  direct {}\n}\n", buildDir))
	return w
}

func (w *workspace) write(name, content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *workspace) run(args ...string) string {
	w.t.Helper()
	cmd := exec.Command(w.path, args...)
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+filepath.Join(w.dir, "cli.tfrc"), "CHECKPOINT_DISABLE=1",
		"MANAGEIT_TOKEN=", "MANAGEIT_BASE_URL=", "MANAGEIT_PROJECT=")
	output, err := cmd.Output()
	if err != nil {
		stderr := ""
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			stderr = string(exit.Stderr)
		}
		w.t.Fatalf("%s: %v\n%s%s", strings.Join(args, " "), err, output, stderr)
	}
	return string(output)
}

// apply applies the configuration and expects nothing left to change.
func (w *workspace) apply(config string) {
	w.t.Helper()
	w.write("main.tf", config)
	w.run("apply", "-auto-approve", "-no-color")
	w.run("plan", "-detailed-exitcode", "-no-color")
}

func (w *workspace) destroy() {
	w.t.Helper()
	w.run("destroy", "-auto-approve", "-no-color")
}

func keyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "id.pub")
	if err := os.WriteFile(path, []byte("ssh-ed25519 AAAA test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// example turns an example directory into a test configuration.
func example(t *testing.T, f *fakeapi.Fake, dir string, values map[string]string, files ...string) string {
	t.Helper()
	body := ""
	for _, file := range files {
		body += setupBlocks.ReplaceAllString(read(t, dir+"/"+file), "")
	}
	body = localFile.ReplaceAllString(body, "output \"$1\" {\n  value = $2}\n")
	absolute, err := filepath.Abs(filepath.Join(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	body = strings.ReplaceAll(body, "${path.module}/templates", absolute+"/templates")
	for name, value := range values {
		// A default makes the variable optional in the test.
		header := regexp.MustCompile(`(?ms)^variable "` + name + `" \{\n(.*?)^\}\n`)
		body = header.ReplaceAllStringFunc(body, func(block string) string {
			block = regexp.MustCompile(`(?m)^  default\s*=.*\n`).ReplaceAllString(block, "")
			return strings.TrimSuffix(block, "}\n") + "  default = " + value + "\n}\n"
		})
	}
	return requirements + config(f, body)
}

func config(f *fakeapi.Fake, body string) string {
	return fmt.Sprintf("provider \"manageit\" {\n  token    = %q\n  base_url = %q\n  project  = \"prj1\"\n}\n", fakeapi.Token, f.URL) + body
}

func reorder(f *fakeapi.Fake) {
	f.Lock()
	defer f.Unlock()
	f.ReverseRegions = true
}

var serverBlock = regexp.MustCompile(`(?ms)^resource "manageit_server" "(\w+)" \{.*?^\}\n`)

// A server whose region or image follows a list would be replaced when the
// list changes.
func TestServerExamplesDoNotFollowLists(t *testing.T) {
	var files []string
	for _, pattern := range []string{"*/*.tf", "*/*/*.tf"} {
		matched, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matched...)
	}
	servers := 0
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "regions[0]") {
			t.Errorf("%s picks a region by its place in the list", file)
		}
		for _, block := range serverBlock.FindAllString(string(body), -1) {
			servers++
			if !regexp.MustCompile(`ignore_changes\s*=\s*\[image, region\]`).MatchString(block) {
				t.Errorf("%s: a server does not ignore changes of image and region", file)
			}
		}
	}
	if servers < 5 {
		t.Errorf("only %d servers found", servers)
	}
}

func TestWebServer(t *testing.T) {
	w := newWorkspace(t)
	f := fakeapi.New(t)
	w.apply(example(t, f, "web-server", map[string]string{
		"project":         `"prj1"`,
		"region":          `"Tehran"`,
		"admin_cidr":      `"203.0.113.7/32"`,
		"public_key_file": `"` + keyFile(t) + `"`,
	}, "main.tf"))
	// The order of the region list must not decide where the servers are.
	reorder(f)
	w.run("plan", "-detailed-exitcode", "-no-color")
	if got := w.run("output", "-raw", "address"); !strings.HasPrefix(got, "203.0.113.") {
		t.Errorf("address %q", got)
	}
	w.destroy()
	if n := len(f.All("servers")) + len(f.All("networks")) + len(f.All("security-groups")) + len(f.All("floating-ips")); n != 0 {
		t.Errorf("%d resources left", n)
	}
}

func TestKubespray(t *testing.T) {
	for name, count := range map[string]string{"one": "1", "three": "3"} {
		t.Run(name, func(t *testing.T) {
			w := newWorkspace(t)
			f := fakeapi.New(t)
			w.apply(example(t, f, "kubespray", map[string]string{
				"project":             `"prj1"`,
				"region":              `"Tehran"`,
				"admin_cidr":          `"203.0.113.7/32"`,
				"public_key_file":     `"` + keyFile(t) + `"`,
				"control_plane_count": count,
				// "three" also takes the mirror and is prepared for the drivers.
				"kube_image_repo":         map[string]string{"1": "null", "3": `"mirror.example.com"`}[count],
				"external_cloud_provider": map[string]string{"1": "false", "3": "true"}[count],
			}, "main.tf", "variables.tf"))

			matches := func(output, pattern string) {
				if got := w.run("output", "-raw", output); !regexp.MustCompile(pattern).MatchString(got) {
					t.Errorf("%s does not match %s:\n%s", output, pattern, got)
				}
			}
			matches("inventory", `(?s)\[bastion\]\nbastion ansible_host=203\.0\.113\.\d+\n.*\[kube_control_plane\]\nk8s-cp-1 ansible_host=10\.10\.0\.\d+ ip=10\.10\.0\.\d+ etcd_member_name=k8s-cp-1\n.*\[etcd:children\]\nkube_control_plane\n\n\[kube_node\]\nk8s-worker-1 `)
			matches("group_vars_cluster", `(?s)calico_vxlan_mode: 'Always'.*calico_mtu: 1400\n`)
			if count == "3" {
				matches("group_vars_all", `loadbalancer_apiserver:\n  address: 10\.10\.0\.100\n  port: 6443`)
				matches("group_vars_all", `\nkube_image_repo: mirror\.example\.com\ncloud_provider: external\nexternal_cloud_provider: manual\ncsi_snapshot_controller_enabled: true\n`)
				matches("group_vars_cluster", `supplementary_addresses_in_ssl_keys:\n  - 10\.10\.0\.100\n`)
			}
			// Load balancers reach the services only through these.
			plan := w.run("state", "list")
			if got, want := strings.Count(plan, "manageit_firewall_rule.node_ports["), map[string]int{"1": 0, "3": 2}[count]; got != want {
				t.Errorf("%d rules for service ports, want %d", got, want)
			}
			reorder(f)
			w.run("plan", "-detailed-exitcode", "-no-color")
			w.destroy()
			if n := len(f.All("servers")) + len(f.All("networks")) + len(f.All("load-balancers")) + len(f.All("floating-ips")); n != 0 {
				t.Errorf("%d resources left", n)
			}
		})
	}
}

// Every resource and data source example, applied together.
func TestReferenceExamples(t *testing.T) {
	w := newWorkspace(t)
	f := fakeapi.New(t)
	collect := func(kind, file string) string {
		paths, err := filepath.Glob(filepath.Join(root, kind, "*", file))
		if err != nil || len(paths) == 0 {
			t.Fatal("no examples", err)
		}
		body := ""
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body += string(data) + "\n"
		}
		return body
	}
	// The server example reads images and plans itself.
	resources := collect("resources", "resource.tf") + `
resource "manageit_server" "private" {
  name      = "private-1"
  region    = 1
  plan      = 1
  image     = 10
  firewalls = [manageit_firewall.example.id]
  networks  = [manageit_subnet.example.network]
}
`
	resources = strings.Replace(resources, "variable \"region\" {\n", "variable \"region\" {\n  default = \"Tehran\"\n", 1)
	resources = strings.ReplaceAll(resources, `"~/.ssh/id_ed25519.pub"`, `"`+keyFile(t)+`"`)
	resources = strings.ReplaceAll(resources, "deletion_protection = true", "deletion_protection = false")
	sources := regexp.MustCompile(`(?ms)^data "manageit_image" "ubuntu" \{.*?\}\n`).ReplaceAllString(collect("data-sources", "data-source.tf"), "")
	sources = strings.ReplaceAll(sources, `"g2-4gb"`, `"cloud-m"`)
	sources += "\ndata \"manageit_image\" \"other\" {\n  os_family = \"debian\"\n}\n"

	w.apply(requirements + config(f, resources))
	w.apply(requirements + config(f, resources+sources))
	w.destroy()
}
