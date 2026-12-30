//   Copyright 2026 The Tari Project
//   SPDX-License-Identifier: BSD-3-Clause

package cffi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func requireUnixScriptTools(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("maintainer shell scripts are tested on unix hosts")
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("skipping script test: %s not installed (%v)", tool, err)
		}
	}
}

func copyFileMode(t *testing.T, src, dst string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
	}
	if err := os.WriteFile(dst, data, mode); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

// TestBuildNativeScript_EscapesProvenanceJSONAndStripsANSIAndCR verifies scripts/build_native.sh
// strips CRLF from ootle_sdk.h, strips ANSI colour / CR from cargo native-static-libs output,
// and emits valid RFC 8259 JSON even when paths/remotes contain backslashes or quotes.
func TestBuildNativeScript_EscapesProvenanceJSONAndStripsANSIAndCR(t *testing.T) {
	requireUnixScriptTools(t, "bash", "python3")

	tmp := t.TempDir()
	fakeRepo := filepath.Join(tmp, "repo")
	copyFileMode(t, filepath.Join("..", "..", "scripts", "build_native.sh"), filepath.Join(fakeRepo, "scripts", "build_native.sh"), 0o755)
	copyFileMode(t, filepath.Join("..", "..", "scripts", "gen_provenance.sh"), filepath.Join(fakeRepo, "scripts", "gen_provenance.sh"), 0o755)

	// Include a commented mention above the real const to ensure ABI extraction takes the declaration.
	cffiStub := "// Note: ExpectedABIVersion = \"wrong/0\" in older docs\nconst ExpectedABIVersion = \"ootle-sdk-ffi-c/21\"\n"
	if err := os.MkdirAll(filepath.Join(fakeRepo, "internal", "cffi", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeRepo, "internal", "cffi", "cffi.go"), []byte(cffiStub), 0o644); err != nil {
		t.Fatal(err)
	}

	monorepo := filepath.Join(tmp, "monorepo")
	headerDir := filepath.Join(monorepo, "crates", "ootle_sdk_ffi_c", "include")
	targetDir := filepath.Join(monorepo, "target", "release")
	if err := os.MkdirAll(headerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(headerDir, "ootle_sdk.h"), []byte("/* header */\r\nint x;\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "libootle_sdk_ffi_c.a"), []byte("!<arch>\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Provide a minimal jq shim in binDir if the host lacks jq, validating strict JSON on every read.
	fakeJQ := "#!/usr/bin/env python3\n" +
		"import json, sys\n" +
		"args = [a for a in sys.argv[1:] if a != '-r']\n" +
		"expr = args[0]\n" +
		"data = json.load(open(args[1]) if len(args) > 1 else sys.stdin)\n" +
		"if 'packages' in expr:\n" +
		"    for p in data['packages']:\n" +
		"        if p['name'] == 'ootle_sdk_ffi_c': print(p['version'])\n" +
		"else:\n" +
		"    print(f\"| {data['platform']} | {data['crate_version']} | {data['abi']} | {data['monorepo_commit'][:12]} | {data['profile']} | 0.0MB | {data['sha256'][:16]}… |\")\n"
	if err := os.WriteFile(filepath.Join(binDir, "jq"), []byte(fakeJQ), 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake cargo emitting ANSI escapes, CR, and Windows-style backslash linker paths.
	fakeCargo := "#!/usr/bin/env bash\n" +
		"case \"$1\" in\n" +
		"  build) exit 0 ;;\n" +
		"  rustc) printf '\\x1b[32mnote\\x1b[0m: native-static-libs: -L C:\\\\msys64\\\\mingw64\\\\lib -lws2_32 -lbcrypt\\r\\n' ;;\n" +
		"  metadata) printf '{\"packages\":[{\"name\":\"ootle_sdk_ffi_c\",\"version\":\"0.57.0\"}]}\\n' ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(binDir, "cargo"), []byte(fakeCargo), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeStrip := "#!/usr/bin/env bash\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "strip"), []byte(fakeStrip), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGit := "#!/usr/bin/env bash\n" +
		"if [[ \"$*\" == *\"rev-parse HEAD\"* ]]; then\n" +
		"  echo 'abcdef0123456789abcdef0123456789abcdef01'\n" +
		"else\n" +
		"  echo 'C:\\\\src\\\\tari-ootle'\n" +
		"fi\n"
	if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(fakeGit), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", filepath.Join(fakeRepo, "scripts", "build_native.sh"))
	cmd.Env = append(os.Environ(),
		"OOTLE_MONOREPO="+monorepo,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build_native.sh failed: %v\noutput:\n%s", err, out)
	}

	headerOut, err := os.ReadFile(filepath.Join(fakeRepo, "internal", "cffi", "lib", "ootle_sdk.h"))
	if err != nil {
		t.Fatalf("read vendored header: %v", err)
	}
	if bytes.Contains(headerOut, []byte{'\r'}) {
		t.Errorf("vendored header retained CR bytes: %q", headerOut)
	}

	plat := runtime.GOOS + "_" + runtime.GOARCH
	provRaw, err := os.ReadFile(filepath.Join(fakeRepo, "internal", "cffi", "lib", plat, "provenance.json"))
	if err != nil {
		t.Fatalf("read provenance.json: %v", err)
	}
	var prov map[string]any
	if err := json.Unmarshal(provRaw, &prov); err != nil {
		t.Fatalf("provenance.json is invalid JSON: %v\nraw:\n%s", err, provRaw)
	}
	if got := prov["abi"]; got != "ootle-sdk-ffi-c/21" {
		t.Errorf("prov.abi = %v, want ootle-sdk-ffi-c/21", got)
	}
	nativeLibs, _ := prov["native_static_libs"].(string)
	if strings.Contains(nativeLibs, "\x1b") || strings.Contains(nativeLibs, "\r") {
		t.Errorf("prov.native_static_libs retained ANSI/CR: %q", nativeLibs)
	}
	if !strings.Contains(nativeLibs, `C:\msys64\mingw64\lib`) {
		t.Errorf("prov.native_static_libs = %q, want uncorrupted backslash path", nativeLibs)
	}
}

// TestVendorReleaseScript_RejectsArchiveSymlinks verifies scripts/vendor_release.sh refuses a
// release zip containing symlinks rather than following a symlink outside the extraction directory.
func TestVendorReleaseScript_RejectsArchiveSymlinks(t *testing.T) {
	requireUnixScriptTools(t, "bash", "unzip", "python3")

	tmp := t.TempDir()
	fakeRepo := filepath.Join(tmp, "repo")
	copyFileMode(t, filepath.Join("..", "..", "scripts", "vendor_release.sh"), filepath.Join(fakeRepo, "scripts", "vendor_release.sh"), 0o755)
	if err := os.MkdirAll(filepath.Join(fakeRepo, "internal", "cffi", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeRepo, "internal", "cffi", "cffi.go"), []byte("const ExpectedABIVersion = \"ootle-sdk-ffi-c/21\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origHeader := "/* original safe header */\n"
	headerDest := filepath.Join(fakeRepo, "internal", "cffi", "lib", "ootle_sdk.h")
	if err := os.WriteFile(headerDest, []byte(origHeader), 0o644); err != nil {
		t.Fatal(err)
	}

	outsideSecret := filepath.Join(tmp, "outside_secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("SENSITIVE_HOST_FILE"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Build a zip containing a Unix symlink entry (external_attr 0120777 << 16) pointing to outsideSecret.
	assetDir := filepath.Join(tmp, "assets")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	assetName := "ootle_sdk_ffi_c-0.57.0-deadbee-linux-x86_64.zip"
	zipPath := filepath.Join(assetDir, assetName)
	pyScript := fmt.Sprintf(`
import stat, zipfile
with zipfile.ZipFile(%q, "w") as zf:
    zf.writestr("libootle_sdk_ffi_c.a", b"!<arch>\n")
    zi = zipfile.ZipInfo("ootle_sdk.h")
    zi.create_system = 3
    zi.external_attr = (stat.S_IFLNK | 0o777) << 16
    zf.writestr(zi, %q)
`, zipPath, outsideSecret)
	if out, err := exec.Command("python3", "-c", pyScript).CombinedOutput(); err != nil {
		t.Fatalf("build symlink zip: %v\n%s", err, out)
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	shaContent := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)
	if err := os.WriteFile(zipPath+".sha256", []byte(shaContent), 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGH := fmt.Sprintf("#!/usr/bin/env bash\n"+
		"if [[ \"$1\" == \"release\" && \"$2\" == \"download\" ]]; then\n"+
		"  while [[ $# -gt 0 ]]; do\n"+
		"    if [[ \"$1\" == \"--dir\" ]]; then DST=\"$2\"; shift 2; else shift; fi\n"+
		"  done\n"+
		"  cp %q/* \"${DST}/\"\n"+
		"  exit 0\n"+
		"fi\n"+
		"exit 1\n", assetDir)
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", filepath.Join(fakeRepo, "scripts", "vendor_release.sh"),
		"--tari-platform", "linux-x86_64",
		"--goos", "linux",
		"--goarch", "amd64",
		"--tag", "v0.57.0",
		"--commit", "deadbeef01234567",
	)
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("vendor_release.sh accepted a zip containing symlinks; output:\n%s", out)
	}

	gotHeader, err := os.ReadFile(headerDest)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotHeader) != origHeader {
		t.Fatalf("vendor_release.sh overwrote ootle_sdk.h via symlink with %q", gotHeader)
	}
}
