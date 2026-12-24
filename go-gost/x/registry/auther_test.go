package registry

import (
	"context"
	"testing"

	"github.com/go-gost/core/auth"
)

type testAuther struct{}

func (testAuther) Authenticate(_ context.Context, user, password string, _ ...auth.Option) (string, bool) {
	return user, password == "valid"
}

func TestNamedAutherFailsClosed(t *testing.T) {
	r := new(autherRegistry)
	a := r.Get("relay")
	if _, ok := a.Authenticate(t.Context(), "user", "valid"); ok {
		t.Fatal("missing authenticator allowed access")
	}
	if err := r.Register("relay", testAuther{}); err != nil {
		t.Fatal(err)
	}
	if id, ok := a.Authenticate(t.Context(), "user", "valid"); !ok || id != "user" {
		t.Fatal("valid credentials rejected")
	}
	if _, ok := a.Authenticate(t.Context(), "user", "invalid"); ok {
		t.Fatal("invalid credentials accepted")
	}
	r.Unregister("relay")
	if _, ok := a.Authenticate(t.Context(), "user", "valid"); ok {
		t.Fatal("unregistered authenticator allowed access")
	}
}
