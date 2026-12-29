package storage_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func TestBucketLifecycle(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_bucket.a",
		Config:     `resource "manageit_bucket" "a" { name = "backups" }`,
		Updated:    "resource \"manageit_bucket\" \"a\" {\n name = \"backups\"\n visibility = \"public\"\n}",
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"id"},
		Create:     "/buckets",
		Collection: "buckets",
		Drift:      func(o fakeapi.Object) { o["visibility"] = "private" },
	}.Check(t)
}

func TestBucketWithObjectsIsNotDeleted(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `resource "manageit_bucket" "a" { name = "backups" }`)
	objects := func(n int) func() {
		return func() { f.Edit("buckets", func(o fakeapi.Object) { o["num_objects"] = n }) }
	}
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{PreConfig: objects(1), Config: acctest.Config(f), ExpectError: acctest.Error("The bucket is not empty")},
		resource.TestStep{PreConfig: objects(0), Config: acctest.Config(f)},
	)
	// One refused and one successful delete: a bucket with objects is not
	// retried.
	if n := len(f.All("buckets")); n != 0 {
		t.Fatalf("%d buckets left", n)
	}
}

// The account takes one change at a time, and Terraform sends several at once.
func TestBucketWaitsForABusyAccount(t *testing.T) {
	f := fakeapi.New(t)
	busy := func(method string) func() {
		return func() {
			for range 2 {
				f.FailWithCode(method, "/buckets", 409, "storage_account_busy")
			}
		}
	}
	acctest.Run(t,
		resource.TestStep{PreConfig: busy("POST"), Config: acctest.Config(f, `resource "manageit_bucket" "a" { name = "backups" }`)},
		resource.TestStep{PreConfig: busy("PATCH"), Config: acctest.Config(f, "resource \"manageit_bucket\" \"a\" {\n name = \"backups\"\n visibility = \"public\"\n}")},
		resource.TestStep{PreConfig: busy("DELETE"), Config: acctest.Config(f)},
	)
	if n := len(f.All("buckets")); n != 0 {
		t.Fatalf("%d buckets left", n)
	}
}

func TestBucketNeedsNoProject(t *testing.T) {
	f := fakeapi.New(t)
	config := fmt.Sprintf("provider \"manageit\" {\n token = %q\n base_url = %q\n}\n", fakeapi.Token, f.URL) +
		`resource "manageit_bucket" "a" { name = "backups" }`
	acctest.Run(t, resource.TestStep{Config: config})
}

// A bucket is not in a project, so it does not keep one from being deleted.
func TestBucketDoesNotBlockProjectDelete(t *testing.T) {
	f := fakeapi.New(t)
	bucket := `resource "manageit_bucket" "a" { name = "backups" }`
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, `resource "manageit_project" "a" { name = "lab" }`, bucket)},
		resource.TestStep{Config: acctest.Config(f, bucket)},
	)
}

// Another account may be refused a bucket; that is not the bucket being gone.
func TestRefusedBucketStaysInState(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `resource "manageit_bucket" "a" { name = "backups" }`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig:   func() { f.Fail("GET", "/object-storage/buckets/", 403, "This action is unauthorized.") },
			Config:      config,
			ExpectError: acctest.Error("This action is unauthorized"),
		},
		resource.TestStep{
			PreConfig:   func() { f.Fail("DELETE", "/object-storage/buckets/", 403, "This action is unauthorized.") },
			Config:      acctest.Config(f),
			ExpectError: acctest.Error("This action is unauthorized"),
		},
		resource.TestStep{Config: acctest.Config(f)},
	)
}
