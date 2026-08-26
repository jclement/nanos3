package buckets

import (
	"crypto/hmac"
	"crypto/sha256"
)

// sign is a domain-separated HMAC over the master key.
func sign(master []byte, context, payload string) []byte {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte(context))
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}
