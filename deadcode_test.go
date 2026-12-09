package maxminddb

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLinkerDropsUnusedMethods builds a client that decodes into a struct
// and checks that the linker dropped a method that the client does not call.
// A reflect.Type.Method call, or a MethodByName call with a name that is not
// a constant, makes the linker keep every exported method of every type.
//
// The test is in this package because the client imports it. The test cache
// then drops a result when this package or one of its imports changes.
func TestLinkerDropsUnusedMethods(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on PATH")
	}

	client := filepath.Join("internal", "decoder", "testdata", "deadcode")
	// The test cache tracks only a file that the test itself opens. Without
	// this read, a change to the client gets a cached result.
	_, err = os.ReadFile(filepath.Join(client, "main.go"))
	require.NoError(t, err)

	// The client reads the database, so the test cache needs this call to
	// track that file too.
	database := testFile("MaxMind-DB-test-ipv4-24.mmdb")
	_, err = os.Stat(database)
	require.NoError(t, err)

	binary := filepath.Join(t.TempDir(), "deadcode")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	//nolint:gosec // The arguments are the go tool and a file in t.TempDir.
	build := exec.CommandContext(
		t.Context(), goTool, "build",
		// GOFLAGS can strip the symbol table, and a version control error
		// can fail the build.
		"-ldflags=", "-buildvcs=false",
		"-o", binary, "./"+filepath.ToSlash(client),
	)
	// The test runs the client, so build it for the platform of the test
	// and not for a target that the environment names.
	build.Env = append(os.Environ(), "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))

	// The client must decode into its struct. If it did not, the linker
	// could drop the method for a different reason. The record for 1.1.1.3
	// holds 1.1.1.2, so the client cannot pass with its argument alone.
	//nolint:gosec // The binary is the client that this test built.
	run := exec.CommandContext(t.Context(), binary, database, "1.1.1.3")
	// The client writes its errors to stderr. Keep them apart from the
	// value on stdout, and show them when the client fails.
	var stderr strings.Builder
	run.Stderr = &stderr
	out, err = run.Output()
	require.NoError(t, err, stderr.String())
	require.Equal(t, "1.1.1.2", string(out))

	//nolint:gosec // The arguments are the go tool and a file in t.TempDir.
	out, err = exec.CommandContext(t.Context(), goTool, "tool", "nm", binary).CombinedOutput()
	require.NoError(t, err, string(out))
	// The symbol table is too long for a failure message.
	symbols := string(out)
	if !strings.Contains(symbols, "main.main") {
		t.Fatal("main.main is not in the binary")
	}
	if strings.Contains(symbols, "UnusedSentinelMethod") {
		t.Fatal("the linker kept a method that the client does not call")
	}
}
