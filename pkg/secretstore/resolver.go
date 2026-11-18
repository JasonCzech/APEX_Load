package secretstore

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
)

// ResolverLayer is one scope a ScopedResolver reads, such as an application's
// secrets ahead of its project's.
type ResolverLayer struct {
	Store   Store
	ScopeID string
}

// ScopedResolverOptions configures NewScopedResolver.
type ScopedResolverOptions struct {
	// Fallback resolves secret VALUE keys that no layer holds (the read-only
	// environment and legacy Key Vault namespaces). Bound value keys never
	// reach it: those namespaces cannot carry bound values.
	Fallback engine.SecretResolver
	// OnMiss, when set, answers a key that is genuinely missing everywhere
	// (never a provider error). Development placeholder mode uses it.
	OnMiss func(key string) (string, bool)
	// LookupTimeout bounds one provider read; zero means 5 seconds.
	LookupTimeout time.Duration
}

// NewScopedResolver resolves script secret keys against layers in order.
//
// A value key (NAME) answers from the first layer holding a usable value,
// then the fallback. A bound value key (NAME:field) answers from the SAME row
// that answers NAME: when that row lacks the field the key is a miss, never a
// later layer's field. A provider error is a miss that does not fall through,
// so a transient failure never substitutes another scope's value.
//
// Within one resolver, NAME and NAME:field always come from one stored row:
// the first usable row found for a name is kept for the resolver's lifetime.
func NewScopedResolver(layers []ResolverLayer, options ScopedResolverOptions) engine.SecretResolver {
	timeout := options.LookupTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	resolver := &scopedResolver{
		layers:   append([]ResolverLayer(nil), layers...),
		fallback: options.Fallback,
		onMiss:   options.OnMiss,
		timeout:  timeout,
		rows:     map[string]scopedRow{},
	}
	return engine.ContextSecretResolverFunc(resolver.resolve)
}

type scopedRow struct {
	value    string
	metadata Metadata
}

type scopedResolver struct {
	layers   []ResolverLayer
	fallback engine.SecretResolver
	onMiss   func(string) (string, bool)
	timeout  time.Duration

	mu   sync.Mutex
	rows map[string]scopedRow
}

func (r *scopedResolver) resolve(parent context.Context, key string) (string, bool) {
	if parent == nil {
		parent = context.Background()
	}
	key = strings.TrimSpace(key)
	name, field, bound, err := engine.ParseSecretReferenceKey(key)
	if err != nil {
		return "", false
	}
	// Stores normalize names themselves; they are asked with the name as the
	// script spells it, as before bound values. The kept row is shared by
	// every spelling of one canonical name.
	spelled := key
	if bound {
		spelled = strings.TrimSpace(key[:strings.LastIndex(key, ":")])
	}
	row, found, failed := r.row(parent, name, spelled)
	if failed {
		return "", false
	}
	if bound {
		if found {
			if value, ok := row.metadata.BoundValue(field); ok {
				return value, true
			}
		}
		return r.miss(key)
	}
	if found {
		return row.value, true
	}
	if r.fallback != nil {
		if value, ok := engine.ResolveSecret(parent, r.fallback, key); ok {
			return value, true
		}
	}
	return r.miss(key)
}

func (r *scopedResolver) miss(key string) (string, bool) {
	if r.onMiss != nil {
		return r.onMiss(key)
	}
	return "", false
}

// row returns the first usable stored row for the canonical name. failed
// reports a provider error, which must not fall through to another layer.
func (r *scopedResolver) row(parent context.Context, name, spelled string) (scopedRow, bool, bool) {
	r.mu.Lock()
	if row, ok := r.rows[name]; ok {
		r.mu.Unlock()
		return row, true, false
	}
	r.mu.Unlock()
	for _, layer := range r.layers {
		if layer.Store == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(parent, r.timeout)
		value, metadata, err := layer.Store.Get(ctx, layer.ScopeID, spelled)
		cancel()
		switch {
		case err == nil && engine.IsUsableResolvedSecretValue(value):
			r.mu.Lock()
			// The first row kept wins, so concurrent readers agree.
			if existing, ok := r.rows[name]; ok {
				r.mu.Unlock()
				return existing, true, false
			}
			row := scopedRow{value: value, metadata: metadata}
			r.rows[name] = row
			r.mu.Unlock()
			return row, true, false
		case err == nil, errors.Is(err, ErrNotFound):
			continue
		default:
			// Neither the name nor the error is logged: both can carry
			// protected provider detail (see the monitoring disclosure tests).
			slog.Warn("secret provider read failed; the reference stays unresolved",
				"provider", layer.Store.Provider())
			return scopedRow{}, false, true
		}
	}
	return scopedRow{}, false, false
}
