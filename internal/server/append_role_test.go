package server

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"strings"
	"testing"

	"github.com/jclement/nanos3/internal/buckets"
)

// appendSigner mints an append-only credential on the test bucket and returns a
// signer for it.
func appendSigner(t *testing.T, e *env) *testSigner {
	t.Helper()
	k, err := e.registry.CreateKey(testBucket, buckets.RoleAppend, "the backup box")
	if err != nil {
		t.Fatal(err)
	}
	return &testSigner{accessKey: k.ID, secretKey: k.Secret, region: "us-east-1"}
}

func (e *env) putAs(t *testing.T, s *testSigner, key string, body []byte) *http.Response {
	t.Helper()
	return doSigned(t, e.srv.Client(), s, "PUT", e.url("/"+testBucket+"/"+key), body, nil, "")
}

func TestAppendRoleCanCreateNewObjects(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)
	resp := e.putAs(t, ap, "backups/day1.tar", []byte("first"))
	wantStatus(t, resp, http.StatusOK)
}

// The whole point of the role: an existing object cannot be replaced.
func TestAppendRoleCannotOverwrite(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)

	wantStatus(t, e.putAs(t, ap, "backups/day1.tar", []byte("first")), http.StatusOK)
	resp := e.putAs(t, ap, "backups/day1.tar", []byte("second"))
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("append-only credential overwrote an existing object")
	}
	readBody(t, resp)

	// ...and the original bytes are still there.
	got := wantStatus(t, doSigned(t, e.srv.Client(), e.signer, "GET",
		e.url("/"+testBucket+"/backups/day1.tar"), nil, nil, ""), http.StatusOK)
	if got != "first" {
		t.Errorf("object body = %q, want the original", got)
	}
}

func TestAppendRoleCannotDelete(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)
	wantStatus(t, e.putAs(t, ap, "backups/day1.tar", []byte("first")), http.StatusOK)

	resp := doSigned(t, e.srv.Client(), ap, "DELETE",
		e.url("/"+testBucket+"/backups/day1.tar"), nil, nil, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("DELETE status = %d, want 403", resp.StatusCode)
	}
	readBody(t, resp)
}

// DeleteObjects is a POST, so it bypasses the DELETE-method gate entirely and
// needs its own check. Without one, an append-only key could empty a bucket.
func TestAppendRoleCannotBatchDelete(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)
	wantStatus(t, e.putAs(t, ap, "backups/day1.tar", []byte("first")), http.StatusOK)

	body := []byte(`<Delete><Object><Key>backups/day1.tar</Key></Object></Delete>`)
	resp := doSigned(t, e.srv.Client(), ap, "POST", e.url("/"+testBucket+"/?delete"), body, nil, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("batch delete status = %d, want 403", resp.StatusCode)
	}
	readBody(t, resp)

	// The object survived.
	wantStatus(t, doSigned(t, e.srv.Client(), e.signer, "HEAD",
		e.url("/"+testBucket+"/backups/day1.tar"), nil, nil, ""), http.StatusOK)
}

// A copy is a write to its destination and obeys the same rule.
func TestAppendRoleCannotOverwriteViaCopy(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)
	wantStatus(t, e.putAs(t, ap, "a.txt", []byte("aaa")), http.StatusOK)
	wantStatus(t, e.putAs(t, ap, "b.txt", []byte("bbb")), http.StatusOK)

	// Copying a.txt over the existing b.txt must fail...
	resp := doSigned(t, e.srv.Client(), ap, "PUT", e.url("/"+testBucket+"/b.txt"), nil,
		map[string]string{"x-amz-copy-source": "/" + testBucket + "/a.txt"}, "")
	if resp.StatusCode == http.StatusOK {
		t.Error("append-only credential replaced an object with a copy")
	}
	readBody(t, resp)

	// ...while copying to a fresh key is fine.
	resp = doSigned(t, e.srv.Client(), ap, "PUT", e.url("/"+testBucket+"/c.txt"), nil,
		map[string]string{"x-amz-copy-source": "/" + testBucket + "/a.txt"}, "")
	wantStatus(t, resp, http.StatusOK)
}

// Read-only is unchanged by the new role.
func TestReadOnlyRoleStillCannotWrite(t *testing.T) {
	e := newEnv(t, false, 0)
	resp := doSigned(t, e.srv.Client(), e.roSigner, "PUT",
		e.url("/"+testBucket+"/nope.txt"), []byte("x"), nil, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("read-only PUT status = %d, want 403", resp.StatusCode)
	}
	readBody(t, resp)
}

// Read-write is unchanged too: it may still replace.
func TestReadWriteRoleCanStillOverwrite(t *testing.T) {
	e := newEnv(t, false, 0)
	wantStatus(t, e.put(t, "x.txt", []byte("one"), nil), http.StatusOK)
	wantStatus(t, e.put(t, "x.txt", []byte("two"), nil), http.StatusOK)
}

// The bucket flag and the key role are independent guarantees: an append-only
// bucket refuses a replace even from a read-write credential, which is what
// makes it survive a stolen key.
func TestAppendOnlyBucketBindsReadWriteCredential(t *testing.T) {
	e := newEnv(t, true, 0)
	wantStatus(t, e.put(t, "x.txt", []byte("one"), nil), http.StatusOK)
	resp := e.put(t, "x.txt", []byte("two"), nil)
	if resp.StatusCode == http.StatusOK {
		t.Error("append-only bucket allowed a read-write credential to overwrite")
	}
	readBody(t, resp)
}

func TestRoleValidAndLabels(t *testing.T) {
	for _, r := range []buckets.Role{buckets.RoleRW, buckets.RoleRO, buckets.RoleAppend} {
		if !r.Valid() {
			t.Errorf("%q should be valid", r)
		}
	}
	if buckets.Role("wat").Valid() {
		t.Error("unknown role reported valid")
	}
	for role, want := range map[buckets.Role]struct{ write, replace bool }{
		buckets.RoleRW:     {true, true},
		buckets.RoleAppend: {true, false},
		buckets.RoleRO:     {false, false},
	} {
		if role.CanWrite() != want.write || role.CanReplace() != want.replace {
			t.Errorf("%q: CanWrite=%v CanReplace=%v", role, role.CanWrite(), role.CanReplace())
		}
	}
}

// A multipart upload lands its object only at completion, so that is where the
// create-only condition has to hold. Reported as an untested path by review.
func TestAppendRoleCannotOverwriteViaMultipart(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)

	// The key already exists...
	wantStatus(t, e.putAs(t, ap, "big.bin", []byte("original")), http.StatusOK)

	// ...so a multipart upload aiming at it may be initiated and its parts
	// accepted (they are staging, not the key), but completion must fail.
	resp := doSigned(t, e.srv.Client(), ap, "POST", e.url("/"+testBucket+"/big.bin?uploads"), nil, nil, "")
	var init initiateMultipartUploadResult
	if err := xml.Unmarshal([]byte(wantStatus(t, resp, http.StatusOK)), &init); err != nil {
		t.Fatal(err)
	}

	part := bytes.Repeat([]byte("B"), 5<<20)
	resp = doSigned(t, e.srv.Client(), ap, "PUT",
		e.url("/"+testBucket+"/big.bin?partNumber=1&uploadId="+init.UploadID), part, nil, "")
	wantStatus(t, resp, http.StatusOK)
	etag := resp.Header.Get("ETag")

	completeXML := `<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` +
		etag + `</ETag></Part></CompleteMultipartUpload>`
	resp = doSigned(t, e.srv.Client(), ap, "POST",
		e.url("/"+testBucket+"/big.bin?uploadId="+init.UploadID), []byte(completeXML), nil, "")
	if resp.StatusCode == http.StatusOK {
		t.Error("append-only credential replaced an object by completing a multipart upload")
	}
	readBody(t, resp)

	// The original bytes are untouched.
	got := wantStatus(t, doSigned(t, e.srv.Client(), e.signer, "GET",
		e.url("/"+testBucket+"/big.bin"), nil, nil, ""), http.StatusOK)
	if got != "original" {
		t.Errorf("object body = %q, want the original", got)
	}
}

// Completing a multipart upload at a key that does not exist still works for an
// append credential — the condition must block replacement, not creation.
func TestAppendRoleCanCompleteMultipartForNewKey(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)

	resp := doSigned(t, e.srv.Client(), ap, "POST", e.url("/"+testBucket+"/fresh.bin?uploads"), nil, nil, "")
	var init initiateMultipartUploadResult
	if err := xml.Unmarshal([]byte(wantStatus(t, resp, http.StatusOK)), &init); err != nil {
		t.Fatal(err)
	}
	part := bytes.Repeat([]byte("C"), 5<<20)
	resp = doSigned(t, e.srv.Client(), ap, "PUT",
		e.url("/"+testBucket+"/fresh.bin?partNumber=1&uploadId="+init.UploadID), part, nil, "")
	wantStatus(t, resp, http.StatusOK)
	etag := resp.Header.Get("ETag")

	completeXML := `<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` +
		etag + `</ETag></Part></CompleteMultipartUpload>`
	resp = doSigned(t, e.srv.Client(), ap, "POST",
		e.url("/"+testBucket+"/fresh.bin?uploadId="+init.UploadID), []byte(completeXML), nil, "")
	wantStatus(t, resp, http.StatusOK)
}

// A blocked overwrite has to say why. A bare 412 cannot be told apart from a
// conditional header the client sent itself, which is exactly the confusion an
// operator hits when a backup starts failing.
func TestAppendRoleOverwriteExplainsItself(t *testing.T) {
	e := newEnv(t, false, 0)
	ap := appendSigner(t, e)
	wantStatus(t, e.putAs(t, ap, "a.txt", []byte("one")), http.StatusOK)

	resp := e.putAs(t, ap, "a.txt", []byte("two"))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
	if !strings.Contains(body, "append-only") {
		t.Errorf("error did not explain the role: %s", body)
	}
}

// ...but a precondition the client actually asked for still answers the
// question it asked, rather than being relabelled.
func TestClientSuppliedPreconditionStillReports412(t *testing.T) {
	e := newEnv(t, false, 0)
	wantStatus(t, e.put(t, "a.txt", []byte("one"), nil), http.StatusOK)

	// A read-write key asking "only if absent" against an existing key.
	resp := e.put(t, "a.txt", []byte("two"), map[string]string{"If-None-Match": "*"})
	readBody(t, resp)
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("status = %d, want 412", resp.StatusCode)
	}

	// And the same from an append key: it asked the question, so it gets the
	// honest answer to it.
	ap := appendSigner(t, e)
	resp = doSigned(t, e.srv.Client(), ap, "PUT", e.url("/"+testBucket+"/a.txt"),
		[]byte("three"), map[string]string{"If-None-Match": "*"}, "")
	readBody(t, resp)
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("append+If-None-Match status = %d, want 412", resp.StatusCode)
	}
}

// The bucket flag must not relabel that answer either. Clients retry a
// create-once PUT whose response was lost, and recognise their own object by
// the 412; a 403 reads as a permission failure instead.
func TestAppendOnlyBucketReports412ForIfNoneMatch(t *testing.T) {
	e := newEnv(t, true, 0)
	wantStatus(t, e.put(t, "a.txt", []byte("one"), nil), http.StatusOK)

	resp := e.put(t, "a.txt", []byte("two"), map[string]string{"If-None-Match": "*"})
	readBody(t, resp)
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("If-None-Match status = %d, want 412", resp.StatusCode)
	}

	// Without the header the refusal is still the store's own.
	resp = e.put(t, "a.txt", []byte("two"), nil)
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "ObjectImmutable") {
		t.Errorf("plain overwrite = %d %s, want 403 ObjectImmutable", resp.StatusCode, body)
	}
}
