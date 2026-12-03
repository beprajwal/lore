package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func releaseFixture(t *testing.T, osName, arch string) (string, string, []byte) {
	t.Helper()
	root := t.TempDir()
	name := "lore_1.2.3_" + osName + "_" + arch + ".tar.gz"
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	binary := []byte("#!/bin/sh\nprintf 'lore fixture\\n'\n")
	if err := tw.WriteHeader(&tar.Header{Name: "lore", Mode: 0755, Size: int64(len(binary))}); err != nil {
		t.Fatal(err)
	}
	tw.Write(binary)
	tw.Close()
	gz.Close()
	data := b.Bytes()
	if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	os.WriteFile(filepath.Join(root, "checksums.txt"), []byte(fmt.Sprintf("%x  %s\n", sum, name)), 0600)
	os.WriteFile(filepath.Join(root, "latest.json"), []byte(`{"tag_name":"v1.2.3"}`), 0600)
	return root, name, binary
}
func installScript(t *testing.T, fixtures, system, machine, version string) (string, string, string, error) {
	t.Helper()
	root := t.TempDir()
	mockBin := filepath.Join(root, "mock-bin")
	os.Mkdir(mockBin, 0700)
	curl := `#!/bin/sh
out=
need_out=
url=
for arg in "$@"; do
 if [ "$need_out" = 1 ]; then out=$arg; need_out=; continue; fi
 if [ "$arg" = -o ]; then need_out=1; else url=$arg; fi
done
case "$url" in
 https://api.github.com/repos/beprajwal/lore/releases/latest) file=latest.json ;;
 https://github.com/beprajwal/lore/releases/download/v1.2.3/*) file=${url##*/} ;;
 *) printf 'unexpected URL: %s\n' "$url" >&2; exit 9 ;;
esac
cp "$LORE_TEST_FIXTURES/$file" "$out"
`
	uname := `#!/bin/sh
case "$1" in -s) printf '%s\n' "$LORE_TEST_OS" ;; -m) printf '%s\n' "$LORE_TEST_ARCH" ;; *) exit 9 ;; esac
`
	os.WriteFile(filepath.Join(mockBin, "curl"), []byte(curl), 0700)
	os.WriteFile(filepath.Join(mockBin, "uname"), []byte(uname), 0700)
	dest := filepath.Join(root, "install dir")
	os.Mkdir(dest, 0700)
	target := filepath.Join(dest, "lore")
	os.WriteFile(target, []byte("existing installation"), 0700)
	scratch := filepath.Join(root, "scratch")
	os.Mkdir(scratch, 0700)
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", script)
	cmd.Env = append(os.Environ(), "PATH="+mockBin+string(os.PathListSeparator)+os.Getenv("PATH"), "LORE_TEST_FIXTURES="+fixtures, "LORE_TEST_OS="+system, "LORE_TEST_ARCH="+machine, "LORE_VERSION="+version, "LORE_INSTALL_DIR="+dest, "TMPDIR="+scratch)
	out, err := cmd.CombinedOutput()
	entries, e := os.ReadDir(scratch)
	if e != nil || len(entries) != 0 {
		t.Fatalf("temporary files left behind: %v %v", entries, e)
	}
	return target, string(out), root, err
}
func TestShellInstallerSupportedPlatforms(t *testing.T) {
	for _, tc := range []struct{ system, machine, platform, arch, version string }{{"Darwin", "arm64", "darwin", "arm64", ""}, {"Darwin", "x86_64", "darwin", "amd64", "1.2.3"}, {"Linux", "aarch64", "linux", "arm64", "v1.2.3"}, {"Linux", "amd64", "linux", "amd64", "1.2.3"}} {
		t.Run(tc.platform+"_"+tc.arch, func(t *testing.T) {
			fixture, _, binary := releaseFixture(t, tc.platform, tc.arch)
			target, out, _, err := installScript(t, fixture, tc.system, tc.machine, tc.version)
			if err != nil {
				t.Fatal(out, err)
			}
			got, e := os.ReadFile(target)
			if e != nil || !bytes.Equal(got, binary) {
				t.Fatal(string(got), e)
			}
			if st, e := os.Stat(target); e != nil || st.Mode().Perm() != 0755 {
				t.Fatal(st, e)
			}
		})
	}
}
func TestShellInstallerRejectsCorruptionWithoutTouchingTarget(t *testing.T) {
	for _, problem := range []string{"corrupt", "missing checksum", "duplicate checksum", "unsupported OS", "unsupported arch", "bad version", "multiline version"} {
		t.Run(problem, func(t *testing.T) {
			fixture, archive, _ := releaseFixture(t, "linux", "amd64")
			system, machine, version := "Linux", "x86_64", "1.2.3"
			switch problem {
			case "corrupt":
				os.WriteFile(filepath.Join(fixture, archive), []byte("corrupt archive"), 0600)
			case "missing checksum":
				os.WriteFile(filepath.Join(fixture, "checksums.txt"), []byte(""), 0600)
			case "duplicate checksum":
				data, _ := os.ReadFile(filepath.Join(fixture, "checksums.txt"))
				os.WriteFile(filepath.Join(fixture, "checksums.txt"), append(data, data...), 0600)
			case "unsupported OS":
				system = "FreeBSD"
			case "unsupported arch":
				machine = "mips64"
			case "bad version":
				version = "../../escape"
			case "multiline version":
				version = "1.2.3\n1.2.4"
			}
			target, out, _, err := installScript(t, fixture, system, machine, version)
			if err == nil {
				t.Fatal("accepted invalid release", out)
			}
			got, e := os.ReadFile(target)
			if e != nil || string(got) != "existing installation" {
				t.Fatal("existing target changed", string(got), e)
			}
			if problem == "multiline version" && !strings.Contains(out, "invalid release version") {
				t.Fatal(out)
			}
			if problem == "corrupt" && !strings.Contains(out, "checksum mismatch") {
				t.Fatal(out)
			}
		})
	}
}
