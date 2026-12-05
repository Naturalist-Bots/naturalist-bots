package secrets

import (
	"context"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	r := &Resolver{
		lookup: func(k string) (string, bool) {
			if k == "TOKEN" {
				return "abc\n", true
			}
			return "", false
		},
	}
	var gotName string
	r.gcpAccess = func(_ context.Context, name string) (string, error) {
		gotName = name
		return "from-gcp", nil
	}
	ctx := context.Background()

	if v, err := r.Resolve(ctx, "env:TOKEN"); err != nil || v != "abc" {
		t.Fatalf("env: %q %v", v, err)
	}
	if _, err := r.Resolve(ctx, "env:MISSING"); err == nil {
		t.Fatal("expected missing env error")
	}
	if v, err := r.Resolve(ctx, "gcpsm:projects/p/secrets/s"); err != nil || v != "from-gcp" || gotName != "projects/p/secrets/s/versions/latest" {
		t.Fatalf("gcpsm: %q %v %s", v, err, gotName)
	}
	if _, err := r.Resolve(ctx, "gcpsm:projects/p/secrets/s/versions/current"); err != nil || gotName != "projects/p/secrets/s/versions/current" {
		t.Fatalf("gcpsm version: %v %s", err, gotName)
	}
	_, err := r.Resolve(ctx, "supersecretvalue")
	if err == nil || strings.Contains(err.Error(), "supersecretvalue") {
		t.Fatalf("plain values must be rejected without echoing them: %v", err)
	}
	if _, err := r.Resolve(ctx, "gcpsm:nonsense"); err == nil {
		t.Fatal("expected bad gcpsm ref error")
	}
}
