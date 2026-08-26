package server

import (
	"testing"

	"github.com/jclement/nanos3/internal/buckets"
)

const testAdminPassword = "correct-horse-battery-staple"

// seedKeys mints the pair CreateBucket used to create implicitly.
func seedKeys(t *testing.T, reg *buckets.Registry, bucket string) []buckets.NewKey {
	t.Helper()
	var out []buckets.NewKey
	for _, spec := range []struct {
		role  buckets.Role
		label string
	}{{buckets.RoleRW, "read-write"}, {buckets.RoleRO, "read-only"}} {
		k, err := reg.CreateKey(bucket, spec.role, spec.label)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}
