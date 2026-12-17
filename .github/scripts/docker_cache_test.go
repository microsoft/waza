package scripts

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDockerGoCacheContract(t *testing.T) {
	data, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	check := func(source string) error {
		source = strings.ReplaceAll(source, "\r\n", "\n")
		if !strings.HasPrefix(source, "# syntax=docker/dockerfile:1\n") {
			return fmt.Errorf("Dockerfile must select the cache-mount frontend")
		}
		for _, command := range []string{
			"COPY .github/scripts/go_mod_download.sh .github/scripts/\nRUN --mount=type=cache,id=waza-go-mod,target=/go/pkg/mod \\\n    " + goModDownloadCommand + "\n",
			"RUN --mount=type=cache,id=waza-go-mod,target=/go/pkg/mod \\\n    --mount=type=cache,id=waza-go-build,target=/root/.cache/go-build \\\n    CGO_ENABLED=0 GOOS=linux go build -tags copilot_no_inprocess -ldflags '-s -w' -o waza ./cmd/waza\n",
			`RUN test "$(od -An -tx1 -N4 ./waza | tr -d ' \n')" = 7f454c46`,
			"ldd /bin/sh && ./waza --version && \\\n    if ldd ./waza >/tmp/waza-ldd.txt 2>&1; then",
			"grep -Fq './waza: Not a valid dynamic program' /tmp/waza-ldd.txt",
		} {
			if !strings.Contains(source, command) {
				return fmt.Errorf("Dockerfile cache/static-build contract changed: %s", command)
			}
		}
		_, runtime, found := strings.Cut(source, "# Runtime stage - minimal alpine image\n")
		if !found || runtime != dockerCacheRuntimeOracle {
			return fmt.Errorf("cache optimization must preserve runtime configuration and verify cache absence")
		}
		return nil
	}
	if err := check(source); err != nil {
		t.Fatal(err)
	}
	source = strings.ReplaceAll(source, "\r\n", "\n")
	t.Run("crlf-checkout", func(t *testing.T) {
		crlf := strings.ReplaceAll(source, "\n", "\r\n")
		if crlf == source || !strings.Contains(crlf, "\r\n") {
			t.Fatal("CRLF control did not change the production Dockerfile line endings")
		}
		if err := check(crlf); err != nil {
			t.Fatal(err)
		}
	})
	for _, mutation := range []struct {
		name, old, replacement string
	}{
		{"missing-frontend", "# syntax=docker/dockerfile:1\n", ""},
		{"missing-module-cache", "id=waza-go-mod", "id=another-module-cache"},
		{"missing-compiler-cache", "target=/root/.cache/go-build", "target=/unused"},
		{"forced-recompile", "go build -tags", "go build -a -tags"},
		{"obsolete-install-suffix", "go build -tags", "go build -installsuffix cgo -tags"},
		{"inprocess-ffi-linked", "-tags copilot_no_inprocess ", ""},
		{"dynamic-linking", "CGO_ENABLED=0", "CGO_ENABLED=1"},
		{"lost-linker-flags", "-ldflags '-s -w'", ""},
		{"missing-elf-admission", "= 7f454c46", "= 00000000"},
		{"missing-dynamic-control", "ldd /bin/sh", "true"},
		{"missing-static-inspection", "if ldd ./waza", "if true"},
		{"wrong-static-diagnostic", "./waza: Not a valid dynamic program", "cannot open file"},
		{"missing-runtime-cache-check", "for path in /go/pkg/mod /root/.cache/go-build /build", "for path in /unused"},
		{"missing-runtime-symlink-check", ` || [ -L "$path" ]`, ""},
		{"runtime-cache-leak", "COPY --from=builder /build/waza /usr/local/bin/waza",
			"COPY --from=builder /build/waza /usr/local/bin/waza\nCOPY --from=builder /go/pkg/mod /go/pkg/mod"},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			mutated := strings.Replace(source, mutation.old, mutation.replacement, 1)
			if mutated == source {
				t.Fatal("mutation did not change the production Dockerfile")
			}
			if err := check(mutated); err == nil {
				t.Fatal("invalid Dockerfile must fail the cache contract")
			}
		})
	}
}

func TestDockerRuntimeCacheProbe(t *testing.T) {
	data, err := os.ReadFile("../workflows/docker-ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(data), "\r\n", "\n")
	check := func(source string) error {
		var workflow struct {
			Jobs map[string]releaseJob
		}
		if err := yaml.Unmarshal([]byte(source), &workflow); err != nil {
			return err
		}
		found := 0
		for _, step := range workflow.Jobs["docker-build"].Steps {
			if step.Name != "Verify" {
				continue
			}
			found++
			if step.If != "" || step.ContinueOnError || strings.TrimSpace(step.Run) != dockerRuntimeProbeOracle {
				return fmt.Errorf("Docker verification must run the version check and fail-closed loaded-image cache probe")
			}
		}
		if found != 1 {
			return fmt.Errorf("expected one Docker Verify step, found %d", found)
		}
		return nil
	}
	if err := check(source); err != nil {
		t.Fatal(err)
	}
	t.Run("crlf-workflow", func(t *testing.T) {
		crlf := strings.ReplaceAll(source, "\n", "\r\n")
		if crlf == source {
			t.Fatal("CRLF control did not change the production workflow")
		}
		if err := check(crlf); err != nil {
			t.Fatal(err)
		}
	})
	for _, mutation := range []struct {
		name, old, replacement string
	}{
		{"missing-version", "docker run --rm waza:ci-${{ github.sha }} --version", "true"},
		{"wrong-image", "--entrypoint /bin/sh waza:ci-${{ github.sha }}", "--entrypoint /bin/sh waza:other"},
		{"network-enabled", "--network=none", "--network=bridge"},
		{"writable-root", "--read-only", ""},
		{"registry-fallback", "--pull=never", "--pull=always"},
		{"missing-module-path", "/go/pkg/mod", "/unused-mod"},
		{"missing-compiler-path", "/root/.cache/go-build", "/unused-build"},
		{"missing-source-path", "/build; do", "/unused-source; do"},
		{"missing-directory-check", `[ -e "$path" ]`, `[ -f "$path" ]`},
		{"missing-symlink-check", ` || [ -L "$path" ]`, ""},
		{"ignored-failure", "exit 1", "true"},
		{"skipped-verification", "      - name: Verify\n", "      - name: Verify\n        if: 'false'\n"},
		{"allowed-failure", "      - name: Verify\n", "      - name: Verify\n        continue-on-error: true\n"},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			mutated := strings.Replace(source, mutation.old, mutation.replacement, 1)
			if mutated == source {
				t.Fatal("mutation did not change the production workflow")
			}
			if err := check(mutated); err == nil {
				t.Fatal("invalid loaded-image cache probe must fail")
			}
		})
	}
}

const dockerRuntimeProbeOracle = `docker run --rm waza:ci-${{ github.sha }} --version
docker run --rm --pull=never --network=none --read-only \
  --entrypoint /bin/sh waza:ci-${{ github.sha }} \
  -c 'for path in /go/pkg/mod /root/.cache/go-build /build; do
    if [ -e "$path" ] || [ -L "$path" ]; then
      echo "Build cache or source leaked into runtime image: $path" >&2
      exit 1
    fi
  done
  echo "Runtime cache and source paths absent"'`

const dockerCacheRuntimeOracle = `FROM alpine:3.19

# Install CA certificates for HTTPS
RUN apk --no-cache add ca-certificates

WORKDIR /workspace

# Copy the binary from builder
COPY --from=builder /build/waza /usr/local/bin/waza

# Verify installation
RUN waza --version && \
    for path in /go/pkg/mod /root/.cache/go-build /build; do \
        if [ -e "$path" ] || [ -L "$path" ]; then \
            echo "Build cache or source leaked into runtime image: $path" >&2; \
            exit 1; \
        fi; \
    done

# Default command shows help
ENTRYPOINT ["waza"]
CMD ["--help"]
`
