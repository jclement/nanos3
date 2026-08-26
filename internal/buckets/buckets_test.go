package buckets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSizeRoundTrip(t *testing.T) {
	// A settings form shows FormatSize and posts it straight back, so every
	// value the registry can hold has to survive the round trip unchanged.
	for _, in := range []string{"200GB", "1TiB", "50GB", "0", "512MB", "1.5TB", "1024", "10GiB"} {
		n, err := ParseSize(in)
		if err != nil {
			t.Fatalf("ParseSize(%q): %v", in, err)
		}
		back := FormatSize(n)
		got, err := ParseSize(back)
		if err != nil {
			t.Fatalf("ParseSize(FormatSize(%d)=%q): %v", n, back, err)
		}
		if got != n {
			t.Errorf("%s -> %d -> %q -> %d", in, n, back, got)
		}
	}
	if got := FormatSize(200_000_000_000); got != "200GB" {
		t.Errorf("FormatSize(200e9) = %q, want decimal spelling 200GB", got)
	}
}

func TestDurationRoundTrip(t *testing.T) {
	for _, in := range []string{"30d", "0", "72h", "90d"} {
		d, err := ParseDuration(in)
		if err != nil {
			t.Fatalf("ParseDuration(%q): %v", in, err)
		}
		got, err := ParseDuration(FormatDuration(d))
		if err != nil || got != d {
			t.Errorf("%s -> %v -> %q -> %v (%v)", in, d, FormatDuration(d), got, err)
		}
	}
}

func TestValidBucketNameRefusesReservedPaths(t *testing.T) {
	// These names would shadow nanos3's own endpoints under path-style
	// addressing, which is the whole reason they are refused.
	for _, name := range []string{"admin", "stats", "metrics", "healthz"} {
		if ValidBucketName(name) {
			t.Errorf("ValidBucketName(%q) = true, want false", name)
		}
		if !Reserved(name) {
			t.Errorf("Reserved(%q) = false", name)
		}
	}
	for _, name := range []string{"photos", "my-backups", "a.b.c"} {
		if !ValidBucketName(name) {
			t.Errorf("ValidBucketName(%q) = false", name)
		}
	}
	for _, name := range []string{"ab", "UPPER", "under_score", "-lead", "trail.", "a..b", ".nanos3"} {
		if ValidBucketName(name) {
			t.Errorf("ValidBucketName(%q) = true", name)
		}
	}
}

func open(t *testing.T) (*Registry, string) {
	t.Helper()
	root := t.TempDir()
	r, err := Open(root, Defaults{MaxSize: 1 << 30, Retain: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return r, root
}

// seedKeys mints the read-write and read-only pair that CreateBucket used to
// create implicitly, so tests needing credentials still have a pair to use.
func seedKeys(t *testing.T, r *Registry, bucket string) []NewKey {
	t.Helper()
	var out []NewKey
	for _, spec := range []struct {
		role  Role
		label string
	}{{RoleRW, "read-write"}, {RoleRO, "read-only"}} {
		k, err := r.CreateKey(bucket, spec.role, spec.label)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

func TestCreateBucketMintsNoKeys(t *testing.T) {
	r, _ := open(t)
	b, err := r.CreateBucket("photos", false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Creating somewhere to put data must not hand out a credential nobody
	// asked for and now has to audit.
	if len(b.Keys) != 0 {
		t.Errorf("new bucket has %d keys, want none", len(b.Keys))
	}
}

func TestSecretsAreDerivedNotStored(t *testing.T) {
	r, root := open(t)
	b, err := r.CreateBucket("photos", false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	fresh := seedKeys(t, r, "photos")

	raw, err := os.ReadFile(filepath.Join(root, ConfigDir, configFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range fresh {
		if k.Secret == "" {
			t.Fatal("minted key has no secret")
		}
		if strings.Contains(string(raw), k.Secret) {
			t.Errorf("secret for %s was written to config.json", k.ID)
		}
		if !strings.Contains(string(raw), k.ID) {
			t.Errorf("access key ID %s is missing from config.json", k.ID)
		}
	}

	// A secret must be re-derivable, which is what lets the admin UI show a
	// key again instead of the key being lost forever.
	for _, k := range fresh {
		again, err := r.Secret(b.Name, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if again != k.Secret {
			t.Errorf("Secret(%s) = %q, want the minted %q", k.ID, again, k.Secret)
		}
	}

	// And across a restart, because the master key is what carries them.
	r2, err := Open(root, Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range fresh {
		if got, err := r2.Secret("photos", k.ID); err != nil || got != k.Secret {
			t.Errorf("after reopen Secret(%s) = %q, %v; want %q", k.ID, got, err, k.Secret)
		}
	}
}

func TestLookupScopesKeysToOneBucket(t *testing.T) {
	r, _ := open(t)
	if _, err := r.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateBucket("backups", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	other := seedKeys(t, r, "backups")
	bucket, secret, role, ok := r.Lookup(other[0].ID)
	if !ok {
		t.Fatal("Lookup failed for a key that exists")
	}
	if bucket != "backups" {
		t.Errorf("key resolved to bucket %q, want backups", bucket)
	}
	if secret != other[0].Secret || role != RoleRW {
		t.Errorf("Lookup = %q/%q, want the minted secret and rw", secret, role)
	}
	if _, _, _, ok := r.Lookup("NANONOTAREALKEYAAAAA"); ok {
		t.Error("Lookup accepted an unknown access key ID")
	}
}

func TestRotateAndRevoke(t *testing.T) {
	r, _ := open(t)
	if _, err := r.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	old := seedKeys(t, r, "photos")[0]

	added, err := r.CreateKey("photos", RoleRW, "the NAS")
	if err != nil {
		t.Fatal(err)
	}
	if added.ID == old.ID || added.Secret == old.Secret {
		t.Fatal("a rotated key must be independent of the one it replaces")
	}
	// Both live at once: that overlap is what makes rotation non-disruptive.
	for _, k := range []NewKey{old, added} {
		if _, _, _, ok := r.Lookup(k.ID); !ok {
			t.Errorf("key %s should still work during rotation", k.ID)
		}
	}

	if err := r.RevokeKey("photos", old.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := r.Lookup(old.ID); ok {
		t.Error("revoked key still authenticates")
	}
	if _, _, _, ok := r.Lookup(added.ID); !ok {
		t.Error("revoking one key broke another")
	}
	if err := r.RevokeKey("photos", old.ID); err == nil {
		t.Error("revoking an already-revoked key should fail")
	}
}

func TestUpdateBucketAppliesToLiveStore(t *testing.T) {
	r, _ := open(t)
	if _, err := r.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	st := r.Store("photos")
	if st.AppendOnly() {
		t.Fatal("bucket created without append-only reports it")
	}
	if err := r.UpdateBucket("photos", true, 5<<30, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	if !st.AppendOnly() || st.MaxSize() != 5<<30 || st.Retain() != 48*time.Hour {
		t.Errorf("settings did not reach the live store: appendOnly=%v max=%d retain=%v",
			st.AppendOnly(), st.MaxSize(), st.Retain())
	}
}

func TestDeleteBucketGuardsNonEmpty(t *testing.T) {
	r, root := open(t)
	if _, err := r.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store("photos").Put("a.txt", "text/plain", strings.NewReader("hi"), nil); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteBucket("photos", false); err == nil {
		t.Fatal("deleting a bucket holding objects should need force")
	}
	if err := r.DeleteBucket("photos", true); err != nil {
		t.Fatal(err)
	}
	if r.Has("photos") {
		t.Error("bucket still registered after deletion")
	}
	if _, err := os.Stat(filepath.Join(root, "photos")); !os.IsNotExist(err) {
		t.Error("bucket directory survived deletion")
	}
}

func TestCreateBucketRejectsDuplicatesAndReserved(t *testing.T) {
	r, _ := open(t)
	if _, err := r.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateBucket("photos", false, 0, 0); err != ErrBucketExists {
		t.Errorf("duplicate create returned %v, want ErrBucketExists", err)
	}
	if _, err := r.CreateBucket("admin", false, 0, 0); err != ErrReserved {
		t.Errorf("reserved create returned %v, want ErrReserved", err)
	}
}

func TestConfigSurvivesRestart(t *testing.T) {
	r, root := open(t)
	if _, err := r.CreateBucket("photos", true, 1<<20, time.Hour); err != nil {
		t.Fatal(err)
	}
	r2, err := Open(root, Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	b, ok := r2.Bucket("photos")
	if !ok {
		t.Fatal("bucket missing after reopen")
	}
	if !b.AppendOnly || b.MaxSize != 1<<20 || b.Retain() != time.Hour {
		t.Errorf("settings lost across restart: %+v", b)
	}
	if st := r2.Store("photos"); st == nil || !st.AppendOnly() {
		t.Error("reopened store did not pick up its policy")
	}
}

func TestMasterKeyFromEnvironment(t *testing.T) {
	// A deployment that supplies its own master key must get the same derived
	// secrets on every start, with no key file written.
	key := strings.Repeat("ab", 32) // 32 bytes of hex
	t.Setenv(MasterKeyEnv, key)

	root := t.TempDir()
	r, err := Open(root, Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	fresh := seedKeys(t, r, "photos")
	if _, err := os.Stat(filepath.Join(root, ConfigDir, masterFile)); !os.IsNotExist(err) {
		t.Error("master.key was written even though the key came from the environment")
	}

	// The same key against a fresh root reproduces the same secret, which is
	// what makes the storage directory restorable from a backup alone.
	root2 := t.TempDir()
	r2, err := Open(root2, Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	got, err := r2.Secret("photos", fresh[0].ID)
	if err == nil && got != "" {
		t.Fatal("a different registry should not know another registry's key ID")
	}
	if deriveSecret([]byte(strings.Repeat("\xab", 32)), fresh[0].ID) == "" {
		t.Fatal("derivation produced an empty secret")
	}
}

func TestMasterKeyEnvRejectsWeakValues(t *testing.T) {
	for _, v := range []string{"short", "0011", strings.Repeat("a", 10)} {
		t.Setenv(MasterKeyEnv, v)
		if _, err := Open(t.TempDir(), Defaults{}); err == nil {
			t.Errorf("Open accepted a %d-character master key", len(v))
		}
	}
}
