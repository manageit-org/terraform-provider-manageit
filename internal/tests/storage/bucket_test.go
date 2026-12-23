package storage_test

import (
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
		Import:     []string{"project", "id"},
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
