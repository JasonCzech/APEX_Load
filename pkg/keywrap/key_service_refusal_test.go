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
	// Round 7: a property of the envelope, not a refusal of the key.
	t.Run("AWS KMS: a ciphertext without its encryption context", func(t *testing.T) {
		wrapper, _ := newKMSWrapper(t, func(http.ResponseWriter, *http.Request) {})
		_, err := wrapper.UnwrapKey(context.Background(), WrappedKey{Ciphertext: "d3JhcHBlZA==", Metadata: map[string]any{"key_id": testKMSKeyARN}}, []byte("some-aad"))
		if !errors.Is(err, ErrEnvelopeUnusable) || errors.Is(err, ErrKeyServiceRefused) || err.Error() != "wrapped key was not sealed with a KMS encryption context" {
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
// an outage of one key keeps the joined error retryable. A refusal reads as
// this caller's (ErrKeyServiceRefused) only when the ACTIVE key is refused;
// when the active key rejected the envelope and the key that sealed it is
// refused, or the envelope lacks a binding, it is the envelope's
// (ErrEnvelopeUnusable). The active key's own error stays inspectable.
func TestKeyRingRefusalIsPermanentOnlyWhenNoKeyCanStillOpen(t *testing.T) {
	refused := &kmsStatusError{operation: "Decrypt", status: 400, errorType: "DisabledException"}
	authentication := fmt.Errorf("%w: wrapped key belongs to a different KMS key", ErrUnwrapAuthentication)
	unbound := envelopeUnusable{errors.New("wrapped key was not sealed with a KMS encryption context")}
	outage := errors.New("AWS KMS Decrypt: connection refused")
	throttled := &kmsStatusError{operation: "Decrypt", status: 400, errorType: "ThrottlingException"}
	for name, tc := range map[string]struct {
		errs                    []error
		refused, envelope, auth bool
		throttledActive         bool
	}{
		"active refused, previous refused":     {errs: []error{refused, refused}, refused: true},
		"active refused, previous rejects":     {errs: []error{refused, authentication}, refused: true},
		"active rejects, previous refused":     {errs: []error{authentication, refused}, envelope: true},
		"active rejects, envelope unbound":     {errs: []error{authentication, unbound}, envelope: true},
		"active unbound alone":                 {errs: []error{unbound}, envelope: true},
		"active refused, previous unreachable": {errs: []error{refused, outage}},
		"active rejects, previous unreachable": {errs: []error{authentication, outage}},
		"every key rejects":                    {errs: []error{authentication, authentication}, auth: true},
		"active throttled, previous rejects":   {errs: []error{throttled, authentication}, throttledActive: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := joinKeyRingUnwrapErrors(tc.errs)
			if errors.Is(err, ErrKeyServiceRefused) != tc.refused || errors.Is(err, ErrEnvelopeUnusable) != tc.envelope || errors.Is(err, ErrUnwrapAuthentication) != tc.auth {
				t.Fatalf("joined = %v: refused %v, envelope %v, authentication %v; want %v, %v, %v", err,
					errors.Is(err, ErrKeyServiceRefused), errors.Is(err, ErrEnvelopeUnusable), errors.Is(err, ErrUnwrapAuthentication), tc.refused, tc.envelope, tc.auth)
			}
			var ring *KeyRingError
			if !errors.As(err, &ring) || ring.Active != tc.errs[0] || len(ring.Previous) != len(tc.errs)-1 {
				t.Fatalf("joined = %#v; want the active key's own error kept", err)
			}
			if errors.Is(ring.Active, ErrKeyServiceThrottled) != tc.throttledActive {
				t.Fatalf("active throttled = %v", errors.Is(ring.Active, ErrKeyServiceThrottled))
			}
		})
	}
}

// A throttle is ErrKeyServiceThrottled, and an answer carries its status; a
// call that got no answer carries none.
func TestKeyServiceAnswersAreClassified(t *testing.T) {
	for _, tc := range []struct {
		err       error
		throttled bool
		status    int
		answered  bool
	}{
		{err: &kmsStatusError{operation: "Decrypt", status: 400, errorType: "ThrottlingException"}, throttled: true, status: 400, answered: true},
		{err: &kmsStatusError{operation: "Decrypt", status: 500, errorType: "KMSInternalException"}, status: 500, answered: true},
		{err: &azureStatusError{operation: "unwrapkey", status: 429}, throttled: true, status: 429, answered: true},
		{err: &azureStatusError{operation: "unwrapkey", status: 403}, status: 403, answered: true},
		{err: fmt.Errorf("Azure Key Vault unwrapkey: %w", errors.New("dial tcp: i/o timeout"))},
	} {
		status, answered := KeyServiceStatus(fmt.Errorf("wrapped: %w", tc.err))
		if errors.Is(tc.err, ErrKeyServiceThrottled) != tc.throttled || status != tc.status || answered != tc.answered {
			t.Errorf("%v: throttled %v, status %d %v; want %v, %d %v", tc.err, errors.Is(tc.err, ErrKeyServiceThrottled), status, answered, tc.throttled, tc.status, tc.answered)
		}
	}
}
