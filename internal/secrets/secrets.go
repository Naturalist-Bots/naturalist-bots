// Package secrets resolves secret references from config.
//
// A reference is one of:
//
//	env:NAME                                         read environment variable NAME
//	gcpsm:projects/P/secrets/S[/versions/V]          read Google Secret Manager (V defaults to latest)
//
// Plain values are rejected so secrets don't end up in config files by accident.
package secrets

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	secretmanager "cloud.google.com/go/secretmanager/apiv1"
	"cloud.google.com/go/secretmanager/apiv1/secretmanagerpb"
)

// Resolver resolves secret references.
type Resolver struct {
	mu     sync.Mutex
	gcp    *secretmanager.Client
	lookup func(string) (string, bool)
	// gcpAccess is overridable for tests.
	gcpAccess func(ctx context.Context, name string) (string, error)
}

// NewResolver returns a resolver using the process environment. The Secret Manager
// client is created once, on first use.
func NewResolver() *Resolver {
	r := &Resolver{lookup: os.LookupEnv}
	r.gcpAccess = r.accessGCP
	return r
}

// Resolve returns the secret value for ref.
func (r *Resolver) Resolve(ctx context.Context, ref string) (string, error) {
	scheme, rest, ok := strings.Cut(ref, ":")
	if !ok || rest == "" {
		return "", fmt.Errorf("secret reference %q must be env:NAME or gcpsm:projects/PROJECT/secrets/NAME", redact(ref))
	}
	switch scheme {
	case "env":
		v, ok := r.lookup(rest)
		if !ok || v == "" {
			return "", fmt.Errorf("environment variable %s is not set", rest)
		}
		return strings.TrimSpace(v), nil
	case "gcpsm":
		name := rest
		if !strings.HasPrefix(name, "projects/") || !strings.Contains(name, "/secrets/") {
			return "", fmt.Errorf("gcpsm reference must look like projects/P/secrets/S[/versions/V], got %q", name)
		}
		if !strings.Contains(name, "/versions/") {
			name += "/versions/latest"
		}
		v, err := r.gcpAccess(ctx, name)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		return strings.TrimSpace(v), nil
	default:
		return "", fmt.Errorf("unknown secret scheme %q (want env or gcpsm)", scheme)
	}
}

func (r *Resolver) accessGCP(ctx context.Context, name string) (string, error) {
	r.mu.Lock()
	if r.gcp == nil {
		c, err := secretmanager.NewClient(ctx)
		if err != nil {
			r.mu.Unlock()
			return "", err
		}
		r.gcp = c
	}
	c := r.gcp
	r.mu.Unlock()
	res, err := c.AccessSecretVersion(ctx, &secretmanagerpb.AccessSecretVersionRequest{Name: name})
	if err != nil {
		return "", err
	}
	return string(res.Payload.Data), nil
}

// Close releases the Secret Manager client, if one was created.
func (r *Resolver) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gcp != nil {
		return r.gcp.Close()
	}
	return nil
}

func redact(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return s[:2] + "****"
}
