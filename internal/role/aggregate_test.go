package role

import (
	"fmt"
	"testing"
)

// L15: List() attached permissions with a nested scan of the whole role
// slice for every permission row (O(roles×perms), ~5k comparisons for the
// seeded set and far worse for custom roles). The grouping helper must stay
// correct while indexing by role id in one pass.
func TestAttachPermsGroupsByRoleID(t *testing.T) {
	roles := []RoleWithPerms{{ID: 1}, {ID: 2}, {ID: 3}}
	rows := []rolePermRow{
		{RoleID: 3, Key: "nodes:view"},
		{RoleID: 1, Key: "nodes:edit"},
		{RoleID: 99, Key: "orphan:perm"}, // stale row: must be ignored
		{RoleID: 3, Key: "containers:view"},
		{RoleID: 2, Key: "images:pull"},
	}

	attachPerms(roles, rows)

	want := map[int64][]string{
		1: {"nodes:edit"},
		2: {"images:pull"},
		3: {"nodes:view", "containers:view"},
	}
	for _, r := range roles {
		got := r.PermKeys
		exp := want[r.ID]
		if len(got) != len(exp) {
			t.Fatalf("role %d perms = %v, want %v", r.ID, got, exp)
		}
		for i := range exp {
			if got[i] != exp[i] {
				t.Errorf("role %d perm[%d] = %q, want %q", r.ID, i, got[i], exp[i])
			}
		}
	}
}

// The grouped result must not share the input roles slice with the caller's
// backing array in a way that duplicates entries on repeated calls.
func TestAttachPermsIsIdempotentPerCall(t *testing.T) {
	roles := []RoleWithPerms{{ID: 1}}
	rows := []rolePermRow{{RoleID: 1, Key: "a"}, {RoleID: 1, Key: "b"}}
	attachPerms(roles, rows)
	attachPerms(roles, rows)
	if len(roles[0].PermKeys) != 4 {
		t.Fatalf("append-only contract broken: %v", roles[0].PermKeys)
	}
}

// A large matrix must still line up (guards against off-by-one indexing).
func TestAttachPermsLargeMatrix(t *testing.T) {
	const n = 500
	roles := make([]RoleWithPerms, n)
	for i := range roles {
		roles[i].ID = int64(i + 1)
	}
	rows := make([]rolePermRow, 0, n*4)
	for i := 0; i < n; i++ {
		for _, k := range []string{"nodes:view", "containers:view", "images:view", "audit:view"} {
			rows = append(rows, rolePermRow{RoleID: int64(i + 1), Key: fmt.Sprintf("%s:%d", k, i)})
		}
	}
	attachPerms(roles, rows)
	for i, r := range roles {
		if len(r.PermKeys) != 4 {
			t.Fatalf("role %d has %d perms, want 4", r.ID, len(r.PermKeys))
		}
		for _, k := range r.PermKeys {
			if want := fmt.Sprintf("%d", i); k[len(k)-len(want):] != want {
				t.Fatalf("role %d got foreign perm %q", r.ID, k)
			}
		}
	}
}
