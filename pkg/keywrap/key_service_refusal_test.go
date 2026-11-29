package keywrap

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Review round 6 (H1): a key the key service refuses for good (disabled,
// deleted, access denied, a missing encryption context) is
// ErrKeyServiceRefused, so adoption stops retrying it; an outage or a
// throttle is not.
func TestKeyServiceRefusalsArePermanentAndOutagesAreNot(t *testing.T) {
	bound := WrappedKey{Ciphertext: "d3JhcHBlZA==", Metadata: map[string]any{"key_id": testKMSKeyARN, "encryption_context": true}}
	for code, permanent := range map[string]bool{
		"DisabledException":                   true,
		"KMSInvalidStateException":            true,
		"AccessDeniedException":               true,
		"com.amazonaws.kms#NotFoundException": true,
		"ThrottlingException":                 false,
		"KMSInternalException":                false,
		"DependencyTimeoutException":          false,
	} {
		t.Run("AWS KMS "+code, func(t *testing.T) {
			wrapper, _ := newKMSWrapper(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Amzn-ErrorType", code)
				w.WriteHeader(http.StatusBadRequest)
			})
			_, err := wrapper.UnwrapKey(context.Background(), bound, []byte("some-aad"))
			if err == nil || errors.Is(err, ErrKeyServiceRefused) != permanent || errors.Is(err, ErrUnwrapAuthentication) {
				t.Fatalf("UnwrapKey = %v; want permanent %v, never an authentication failure", err, permanent)
			}
		})
	}
	t.Run("AWS KMS: a ciphertext without its encryption context", func(t *testing.T) {
		wrapper, _ := newKMSWrapper(t, func(http.ResponseWriter, *http.Request) {})
		_, err := wrapper.UnwrapKey(context.Background(), WrappedKey{Ciphertext: "d3JhcHBlZA==", Metadata: map[string]any{"key_id": testKMSKeyARN}}, []byte("some-aad"))
		if !errors.Is(err, ErrKeyServiceRefused) || err.Error() != "wrapped key was not sealed with a KMS encryption context" {
			t.Fatalf("UnwrapKey = %v", err)
		}
	})
	for status, permanent := range map[int]bool{
		http.StatusForbidden:           true,
		http.StatusNotFound:            true,
		http.StatusTooManyRequests:     false,
		http.StatusServiceUnavailable:  false,
		http.StatusInternalServerError: false,
	} {
		t.Run(fmt.Sprintf("Azure Key Vault %d", status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()
			wrapper, err := NewAzureKeyVaultKeyWrapper(server.URL+"/keys/wrapping-key/version", wrappingTestCredential{}, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			_, err = wrapper.UnwrapKey(context.Background(), WrappedKey{Ciphertext: "x"}, nil)
			if err == nil || errors.Is(err, ErrKeyServiceRefused) != permanent || err.Error() != fmt.Sprintf("Azure Key Vault unwrapkey returned %d", status) {
				t.Fatalf("UnwrapKey = %v; want permanent %v with the status-only message", err, permanent)
			}
		})
	}
}

// A ring is refused for good only when no key could still open the envelope:
// an outage of one key keeps the joined error retryable.
func TestKeyRingRefusalIsPermanentOnlyWhenNoKeyCanStillOpen(t *testing.T) {
	refused := keyServiceRefusal{errors.New("AWS KMS Decrypt returned 400 (DisabledException)")}
	authentication := fmt.Errorf("%w: another key", ErrUnwrapAuthentication)
	outage := errors.New("AWS KMS Decrypt: connection refused")
	for name, tc := range map[string]struct {
		errs      []error
		permanent bool
		auth      bool
	}{
		"refused and refused":          {[]error{refused, refused}, true, false},
		"refused and authentication":   {[]error{refused, authentication}, true, false},
		"refused and an outage":        {[]error{refused, outage}, false, false},
		"authentication only":          {[]error{authentication, authentication}, false, true},
		"authentication and an outage": {[]error{authentication, outage}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := joinKeyRingUnwrapErrors(tc.errs)
			if errors.Is(err, ErrKeyServiceRefused) != tc.permanent || errors.Is(err, ErrUnwrapAuthentication) != tc.auth {
				t.Fatalf("joined = %v: refused %v, authentication %v; want %v, %v", err, errors.Is(err, ErrKeyServiceRefused), errors.Is(err, ErrUnwrapAuthentication), tc.permanent, tc.auth)
			}
		})
	}
}
