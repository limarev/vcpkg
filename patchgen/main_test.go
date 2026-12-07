package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestScanPortfileFindsAllSelectedCalls(t *testing.T) {
	portDir := t.TempDir()
	portfile := filepath.Join(portDir, "portfile.cmake")
	portfileContents := `set(COMMIT "abc")
vcpkg_download_distfile(ARCHIVE
    URLS "https://example.test/source.tar.gz"
    FILENAME source.tar.gz
    SHA512 ignored
)
vcpkg_download_distfile(PATCH_ONE
    URLS "https://first.test/${VERSION}/x.patch?full_index=1" "https://second.test/x.patch"
    FILENAME "x-${VERSION}.patch"
    SHA512 aaa) # first URL only (keep this comment out of the call)
# a semicolon in a comment; must not change physical line numbers
vcpkg_download_distfile(DIFF_TWO
    URLS [=[https://example.test/y(1)]=] # ) does not end the call
    FILENAME y.data
    SHA512 bbb
)
vcpkg_download_distfile(PATCH_THREE URLS https://example.test/z.patch FILENAME z.patch SHA512 ccc)
`
	if err := os.WriteFile(portfile, []byte(portfileContents), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(portDir, "vcpkg.json"), []byte(`{"version":"1.2.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	records, err := scanPortfile("test-port", portfile)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3", len(records))
	}
	first := records[0]
	if first.url != "https://first.test/1.2.3/x.patch?full_index=1" || first.filename != "x-${VERSION}.patch" || first.sha512 != "aaa" || first.start != 7 || first.count != 4 {
		t.Fatalf("unexpected first record: %#v", first)
	}
	second := records[1]
	if second.variable != "DIFF_TWO" || second.url != "https://example.test/y(1)" || second.start != 12 || second.count != 5 {
		t.Fatalf("unexpected second record: %#v", second)
	}
	third := records[2]
	if third.variable != "PATCH_THREE" || third.sha512 != "ccc" || third.start != 17 || third.count != 1 {
		t.Fatalf("unexpected third record: %#v", third)
	}
}

func TestScanPortfileKeepsUnquotedFmtPatchQuery(t *testing.T) {
	const url = "https://github.com/fmtlib/fmt/commit/588b3a0f8f6a8bcf2a959cae882d5b2703e86737.patch?full_index=1"
	const checksum = "afda8fdfcdcb4b0dd5df4d4dae96a57a85fb9c4b65d0b49d51258f0913d4aed93ed146ebf96ed7b277490b1dde6c7117f43332013071441a96c3147520de8368"
	path := filepath.Join(t.TempDir(), "portfile.cmake")
	contents := `vcpkg_download_distfile(FMT_BACKPORT_4813_PATCH
    URLS ` + url + `
    FILENAME fmt-backport-4813.patch
    SHA512 ` + checksum + `
)
`
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	records, err := scanPortfile("fmt", path)
	if err != nil {
		t.Fatal(err)
	}
	want := record{
		port:     "fmt",
		variable: "FMT_BACKPORT_4813_PATCH",
		url:      url,
		filename: "fmt-backport-4813.patch",
		sha512:   checksum,
		start:    1,
		count:    5,
	}
	if len(records) != 1 || records[0] != want {
		t.Fatalf("got %#v, want %#v", records, want)
	}
}

func TestReplaceCallsPreservesLineEndings(t *testing.T) {
	input := []byte("before\r\nvcpkg_download_distfile(PATCH\r\n  URLS x\r\n  FILENAME x\r\n  SHA512 x\r\n)\r\nafter\r\n")
	want := []byte("before\r\nset(PATCH \"${CMAKE_CURRENT_LIST_DIR}/x.patch\")\r\nafter\r\n")
	got, err := replaceCalls(input, []edit{{2, 5, "PATCH", "x.patch"}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPromoteURLPreservesLineEndingsAndChangesOnlyURLsLine(t *testing.T) {
	input := []byte("before\r\n  URLS first\r\n    https://routed.test/file.tar.gz\r\n  FILENAME file.tar.gz\r\nafter\r\n")
	want := []byte("before\r\n  URLS \"https://routed.test/file.tar.gz\"\r\n    https://routed.test/file.tar.gz\r\n  FILENAME file.tar.gz\r\nafter\r\n")
	got, err := promoteURL(input, "https://routed.test/file.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPromoteURLRequiresExactlyOneMatch(t *testing.T) {
	for _, input := range []string{
		"URLS first\n",
		"URLS https://routed.test/x\nURLS https://routed.test/x\n",
	} {
		if _, err := promoteURL([]byte(input), "https://routed.test/x"); err == nil {
			t.Fatalf("promoteURL(%q) succeeded, want error", input)
		}
	}
}

func TestReadRouteOrigins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.txt")
	if err := os.WriteFile(path, []byte("https://z.test proxy/z\nhttps://a.test proxy/a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origins, err := readRouteOrigins(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(origins) != 2 || origins[0] != "https://z.test" || origins[1] != "https://a.test" {
		t.Fatalf("unexpected origins: %#v", origins)
	}
	if err := os.WriteFile(path, []byte("invalid route with spaces\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readRouteOrigins(path); err == nil {
		t.Fatal("invalid route succeeded, want error")
	}
}

func TestFirstRoutedURLToPromote(t *testing.T) {
	origins := []string{"https://routed.test"}
	tests := []struct {
		name   string
		values []string
		want   string
		fail   bool
	}{
		{"promotes routed URL after unrouted primary", []string{"https://origin.test/x", "https://routed.test/x"}, "https://routed.test/x", false},
		{"already routed", []string{"https://routed.test/x", "https://origin.test/x"}, "", false},
		{"no routed URL", []string{"https://origin.test/x"}, "", false},
		{"single unresolved URL", []string{"${URL}"}, "", false},
		{"ambiguous unresolved URL", []string{"${URL}", "https://routed.test/x"}, "", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := firstRoutedURLToPromote(test.values, origins)
			if (err != nil) != test.fail {
				t.Fatalf("firstRoutedURLToPromote() error = %v, want failure %v", err, test.fail)
			}
			if got != test.want {
				t.Fatalf("firstRoutedURLToPromote() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRunRequiresACommand(t *testing.T) {
	if err := run(nil); err == nil {
		t.Fatal("run(nil) succeeded, want error")
	}
	if err := run([]string{"unknown"}); err == nil {
		t.Fatal("unknown command succeeded, want error")
	}
}

func TestRunDownloadsCreatesEmptyPatchWhenNoDownloadsAreSelected(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	portDir := filepath.Join(root, "ports", "example")
	if err := os.MkdirAll(portDir, 0o755); err != nil {
		t.Fatal(err)
	}
	portfile := `vcpkg_download_distfile(RUNTIME
    URLS "https://example.test/runtime.dll"
    FILENAME "runtime.dll"
    SHA512 "checksum")
`
	if err := os.WriteFile(filepath.Join(portDir, "portfile.cmake"), []byte(portfile), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "downloads.patch")
	if err := run([]string{"downloads", "-upstream", root, "-output", output}); err != nil {
		t.Fatal(err)
	}
	patch, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(patch) != 0 {
		t.Fatalf("expected an empty patch, got %q", patch)
	}
}

func TestRunRoutesCreatesCombinedPatch(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	for _, port := range []string{"a-port", "z-port"} {
		directory := filepath.Join(root, "ports", port)
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
		contents := "before\nvcpkg_download_distfile(ARCHIVE\n  URLS https://origin.test/" + port + "\n    https://routed.test/" + port + "\n  FILENAME source.tar.gz\n  SHA512 \"checksum\") # closing parenthesis follows the checksum\nafter\n"
		if err := os.WriteFile(filepath.Join(directory, "portfile.cmake"), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	routes := filepath.Join(root, "routes.txt")
	if err := os.WriteFile(routes, []byte("https://routed.test proxy/routed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "promotions.patch")
	if err := run([]string{"routes", "-upstream", root, "-routes", routes, "-output", output}); err != nil {
		t.Fatal(err)
	}
	patch, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(patch, []byte("--- a/ports/a-port/portfile.cmake")) ||
		!bytes.Contains(patch, []byte("--- a/ports/z-port/portfile.cmake")) ||
		bytes.Contains(patch, []byte("diff --git")) || bytes.Contains(patch, []byte("index ")) ||
		bytes.Contains(patch, []byte("\n ")) {
		t.Fatalf("unexpected combined patch:\n%s", patch)
	}
	cmd := exec.Command(git, "apply", "--unidiff-zero", "--check", output)
	cmd.Dir = root
	if result, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply --check: %v: %s", err, result)
	}
}

func TestMinimalPatch(t *testing.T) {
	text := "diff --git b/ports/p/x.patch b/ports/p/x.patch\n" +
		"new file mode 100644\nindex 0000000..1234567\n--- /dev/null\n+++ b/ports/p/x.patch\n" +
		"@@ -0,0 +1,2 @@ extra heading\n+diff --git a/a b/a\r\n+body\r\n"
	binary := "diff --git b/ports/p/x.gz b/ports/p/x.gz\nnew file mode 100644\nGIT binary patch\nliteral 1\nA\n"
	wantText := "--- /dev/null\n+++ b/ports/p/x.patch\n@@ -0,0 +1,2 @@\n+diff --git a/a b/a\r\n+body\r\n"
	got := minimalPatch([]byte(text + binary))
	if !bytes.Equal(got, []byte(wantText+binary)) {
		t.Fatalf("got %q, want %q", got, wantText+binary)
	}
}

func TestGeneratedPatchIsAcceptedByGitWithoutApplyingIt(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	target := filepath.Join(root, "file.txt")
	if err := os.WriteFile(target, []byte("before\nold\nafter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw := []byte("diff --git a/file.txt b/file.txt\nindex 1111111..2222222 100644\n--- a/file.txt\n+++ b/file.txt\n@@ -2 +2 @@ heading\n-old\n+new\n")
	patch := filepath.Join(root, "change.patch")
	if err := os.WriteFile(patch, minimalPatch(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"--check", "--numstat"} {
		cmd := exec.Command(git, "apply", "--unidiff-zero", mode, patch)
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git apply %s: %v: %s", mode, err, output)
		}
	}
	contents, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "before\nold\nafter\n" {
		t.Fatal("validation modified the target file")
	}
}

func TestGeneratedPatchAppliesToCRLFWithAutoCRLFEnabled(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")

	root := t.TempDir()
	for _, directory := range []string{"a", "b", "target"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := []byte("before\r\nvcpkg_download_distfile(PATCH\r\n  URLS x\r\n)\r\nafter\r\n")
	after := []byte("before\r\nset(PATCH \"bundled.patch\")\r\nafter\r\n")
	for path, contents := range map[string][]byte{
		filepath.Join(root, "a", "portfile.cmake"):      before,
		filepath.Join(root, "b", "portfile.cmake"):      after,
		filepath.Join(root, "target", "portfile.cmake"): before,
	} {
		if err := os.WriteFile(path, contents, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rawPatch := filepath.Join(root, "raw.patch")
	if err := gitDiff(git, root, rawPatch, 0, false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(rawPatch)
	if err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(root, "change.patch")
	if err := os.WriteFile(patch, minimalPatch(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(git, "apply", "--unidiff-zero", patch)
	cmd.Dir = filepath.Join(root, "target")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v: %s", err, output)
	}
	contents, err := os.ReadFile(filepath.Join(root, "target", "portfile.cmake"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(contents, after) {
		t.Fatalf("got %q, want %q", contents, after)
	}
}

func TestDownloadAllRunsConcurrently(t *testing.T) {
	var active, peak atomic.Int32
	fetch := func(context.Context, string, string, string) error {
		current := active.Add(1)
		for current > peak.Load() {
			if previous := peak.Load(); current <= previous || peak.CompareAndSwap(previous, current) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		active.Add(-1)
		return nil
	}

	var downloads []downloadJob
	for i := range 4 {
		downloads = append(downloads, downloadJob{port: string(rune('a' + i)), destination: "unused"})
	}
	if err := downloadAll(downloads, 4, fetch); err != nil {
		t.Fatal(err)
	}
	if peak.Load() < 2 {
		t.Fatalf("downloads were serial; peak concurrency was %d", peak.Load())
	}
}
