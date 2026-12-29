package registry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestIsRepositoryNotFoundClassifiesGitOutput(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{"github missing or private", "exit status 128: remote: Repository not found.\nfatal: repository 'https://github.com/acme/fact.git/' not found", true},
		{"generic http 404", "exit status 128: fatal: repository 'https://example.com/acme/fact.git/' not found", true},
		{"dns failure", "exit status 128: fatal: unable to access 'https://nohost.invalid/acme/fact.git/': Could not resolve host: nohost.invalid", false},
		{"tls failure", "exit status 128: fatal: unable to access 'https://example.com/acme/fact.git/': SSL certificate problem", false},
		{"auth failure", "exit status 128: fatal: Authentication failed for 'https://example.com/acme/fact.git/'", false},
		{"local path", "exit status 128: fatal: repository '/tmp/missing' does not exist", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRepositoryNotFound(errors.New(tc.output)); got != tc.want {
				t.Fatalf("isRepositoryNotFound(%q) = %v, want %v", tc.output, got, tc.want)
			}
		})
	}
}

func TestResolveRefReportsUnavailableModuleRepository(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "")
	}
	t.Setenv("NO_PROXY", "*")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")

	url := server.URL + "/acme/fact.git"
	resolver, err := NewResolver(
		WithCacheRoot(filepath.Join(t.TempDir(), "cache")),
		WithGitURLFunc(func(Ref) string { return url }),
	)
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}

	_, err = resolver.ResolveRef(context.Background(), "example.com/acme/fact#factuality@v1.0.0")
	var unavailable *ModuleUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("ResolveRef() error = %v, want ModuleUnavailableError", err)
	}
	want := "resolving example.com/acme/fact#factuality@v1.0.0: registry module example.com/acme/fact was not found at " + url +
		": the repository does not exist or is not accessible to you; check the host, owner and repo in the ref, and confirm access with \"git ls-remote " + url + "\""
	if err.Error() != want {
		t.Fatalf("ResolveRef() error =\n%s\nwant\n%s", err.Error(), want)
	}
	if unavailable.Unwrap() == nil {
		t.Fatal("ModuleUnavailableError lost the git cause")
	}
}
