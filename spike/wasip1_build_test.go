package spike_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestValidationPackagesBuildForWasip1 ensures pkg/dto and pkg/validation remain
// compilable for the wasm validator target without git submodule init.
func TestValidationPackagesBuildForWasip1(t *testing.T) {
	t.Helper()
	repoRoot := repoRoot(t)

	cmd := exec.Command("go", "build", "-o", os.DevNull, "./pkg/dto/...", "./pkg/validation/...")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(),
		"GOOS=wasip1",
		"GOARCH=wasm",
		"CGO_ENABLED=0",
	)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wasip1 build failed: %v\n%s", err, out)
	}
}

// TestValidatorWasmMainBuildsForWasip1 ensures the spike validator entrypoint compiles for wasm.
func TestValidatorWasmMainBuildsForWasip1(t *testing.T) {
	t.Helper()
	repoRoot := repoRoot(t)

	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", os.DevNull, "./spike/validator-wasm/")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(),
		"GOOS=wasip1",
		"GOARCH=wasm",
		"CGO_ENABLED=0",
	)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("validator wasm main build failed: %v\n%s", err, out)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), ".."))
}
